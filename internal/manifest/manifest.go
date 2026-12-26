// Package manifest describes what an installed llama.cpp version can do,
// from what is on disk and from bounded `--help` / `--version` probes of its
// executables. It never loads a model, downloads anything or runs inference.
//
// A manifest is computed on request and never cached, so it cannot go stale
// when binaries are replaced. Every capability is reported as present,
// absent or unknown; a probe that fails, times out or prints something
// unrecognized yields unknown, never absent.
package manifest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// SchemaVersion is bumped on any incompatible change to the JSON shape.
const SchemaVersion = 1

// Status is a tri-state observation.
type Status string

// Status values.
const (
	Present Status = "present"
	Absent  Status = "absent"
	Unknown Status = "unknown"
)

// Probe statuses.
const (
	ProbeOK           = "ok"           // exited 0 and the output was understood
	ProbeUnrecognized = "unrecognized" // exited 0 but the output was not understood
	ProbeFailed       = "failed"       // could not start, or exited non-zero / abnormally
	ProbeTimeout      = "timeout"      // killed after the probe timeout
)

// Server entrypoints.
const (
	EntrypointUnified = "unified" // `llama serve-child`
	EntrypointLegacy  = "legacy"  // `llama-server`
	EntrypointNone    = "none"    // no standalone server entrypoint is installed
)

// UnifiedName is the unified llama.cpp executable; LegacyServerName is the
// standalone server it replaces.
const (
	UnifiedName      = "llama"
	LegacyServerName = "llama-server"
)

// TrackedServerFlags are the server options reported in Server.Flags. Any
// other option can be looked up in Server.Options.
var TrackedServerFlags = []string{
	"--ple",
	"--shard",
	"--ctx-size-draft",
	"--flash-attn",
	"--api-key-file",
	"--moe-cache-fit",
	"--load-mode",
	"--lazy-mode",
	"--mmproj",
	"--models-dir",
	"--models-preset",
	"--models-max",
	"--jinja",
	"--embedding",
	"--rerank",
	"--sleep-idle-seconds",
}

// Manifest is the machine-readable description of one installed version.
type Manifest struct {
	SchemaVersion int       `json:"schema_version"`
	Tag           string    `json:"tag"`
	VersionDir    string    `json:"version_dir"`
	GeneratedAt   time.Time `json:"generated_at"`
	// SourceCommit is `git rev-parse --short HEAD` of the preserved source
	// tree, or null when that is unavailable.
	SourceCommit *string        `json:"source_commit"`
	Executables  Executables    `json:"executables"`
	Version      VersionSection `json:"version"`
	Unified      UnifiedSection `json:"unified"`
	Server       ServerSection  `json:"server"`
	// Probes lists every command run, in order.
	Probes []ProbeRecord `json:"probes"`
}

// Executables lists what is installed in <version>/bin.
type Executables struct {
	// Names are the runnable `llama` / `llama-*` entries, sorted.
	Names        []string `json:"names"`
	Unified      Status   `json:"unified"`
	LegacyServer Status   `json:"legacy_server"`
}

// VersionSection is the result of the `--version` probe.
type VersionSection struct {
	// Probe is null when no executable could be asked.
	Probe *ProbeRecord `json:"probe"`
	// Info is null unless the output was understood.
	Info *VersionInfo `json:"info"`
	// Output is the trimmed stdout+stderr of the probe.
	Output string `json:"output"`
}

// UnifiedSection describes the unified `llama` executable.
type UnifiedSection struct {
	// Probe is `llama help all`, which also lists hidden commands such as
	// serve-child; null when the executable is absent.
	Probe *ProbeRecord `json:"probe"`
	// Subcommands are listed by `llama help all`; null unless the probe is ok.
	Subcommands []string `json:"subcommands"`
	// Serve is whether `llama serve` exists.
	Serve Status `json:"serve"`
	// ServeChild is whether `llama serve-child` exists: a standalone server.
	// It arrived in b13446 together with the change that makes `llama serve`
	// hand models to a shared background router, so it is the only unified
	// form reported as a server entrypoint.
	ServeChild Status `json:"serve_child"`
}

// ServerSection says how to launch the HTTP server and which options it takes.
type ServerSection struct {
	Entrypoint string `json:"entrypoint"`
	// Command is the argv prefix to launch the server; empty when none.
	Command []string `json:"command"`
	// Probe is the `--help` probe of Command; null when none.
	Probe *ProbeRecord `json:"probe"`
	// Flags reports each of TrackedServerFlags.
	Flags map[string]Status `json:"flags"`
	// Options are the long options parsed from the help output. The list is
	// authoritative only when Probe.Status is "ok".
	Options []string `json:"options"`
}

// ProbeRecord is one bounded command run.
type ProbeRecord struct {
	Command []string `json:"command"`
	Status  string   `json:"status"`
	// ExitCode is null when the process did not exit normally.
	ExitCode  *int   `json:"exit_code"`
	Error     string `json:"error,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Input identifies the installed version to describe.
type Input struct {
	Tag          string
	Dir          string // ~/.llamavm/versions/<tag>
	SourceCommit string // "" when unknown
}

// Options tunes Build.
type Options struct {
	// Timeout bounds each probe.
	Timeout time.Duration
	// Now stamps GeneratedAt; nil means time.Now.
	Now func() time.Time
}

// Build computes the manifest for in.Dir.
func Build(ctx context.Context, in Input, p Prober, opts Options) (Manifest, error) {
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	m := Manifest{
		SchemaVersion: SchemaVersion,
		Tag:           in.Tag,
		VersionDir:    in.Dir,
		GeneratedAt:   now().UTC(),
		Probes:        []ProbeRecord{},
	}
	if in.SourceCommit != "" {
		sc := in.SourceCommit
		m.SourceCommit = &sc
	}

	bin := filepath.Join(in.Dir, "bin")
	names, err := listExecutables(bin)
	if err != nil {
		return Manifest{}, err
	}
	m.Executables = Executables{
		Names:        names,
		Unified:      presence(slices.Contains(names, UnifiedName)),
		LegacyServer: presence(slices.Contains(names, LegacyServerName)),
	}

	b := builder{ctx: ctx, p: p, timeout: opts.Timeout, m: &m}
	unifiedPath := filepath.Join(bin, UnifiedName)
	legacyPath := filepath.Join(bin, LegacyServerName)

	// Unified executable: which subcommands it offers.
	m.Unified.Serve, m.Unified.ServeChild = Absent, Absent
	if m.Executables.Unified == Present {
		rec, out := b.probe([]string{unifiedPath, "help", "all"}, func(out string) bool {
			return len(ParseSubcommands(out)) > 0
		})
		m.Unified.Probe = rec
		m.Unified.Serve, m.Unified.ServeChild = Unknown, Unknown
		if rec.Status == ProbeOK {
			m.Unified.Subcommands = ParseSubcommands(out)
			m.Unified.Serve = presence(slices.Contains(m.Unified.Subcommands, "serve"))
			m.Unified.ServeChild = presence(slices.Contains(m.Unified.Subcommands, "serve-child"))
		}
	}

	// Server: prefer `llama-server`, fall back to `llama serve-child`, the
	// same order llamactl uses. `llama serve` is never an entrypoint: with a
	// model it starts or reuses llama.cpp's shared background router, which
	// outlives the process that launched it. The first candidate whose help
	// is understood wins, else the first stands with its failed probe.
	var candidates []serverCandidate
	if m.Executables.LegacyServer == Present {
		candidates = append(candidates, serverCandidate{EntrypointLegacy, []string{legacyPath}})
	}
	if m.Unified.ServeChild != Absent {
		candidates = append(candidates, serverCandidate{EntrypointUnified, []string{unifiedPath, "serve-child"}})
	}
	m.Server = ServerSection{Entrypoint: EntrypointNone, Command: []string{}, Options: []string{}}
	var chosenOut string
	for i, c := range candidates {
		rec, out := b.probe(append(slices.Clone(c.command), "--help"), func(out string) bool {
			return slices.Contains(ParseOptions(out), "--port")
		})
		if i == 0 || rec.Status == ProbeOK {
			m.Server.Entrypoint, m.Server.Command, m.Server.Probe = c.entrypoint, c.command, rec
			chosenOut = out
		}
		if rec.Status == ProbeOK {
			break
		}
	}
	m.Server.Options = ParseOptions(chosenOut)
	if m.Server.Options == nil {
		m.Server.Options = []string{}
	}
	m.Server.Flags = make(map[string]Status, len(TrackedServerFlags))
	for _, f := range TrackedServerFlags {
		switch {
		case m.Server.Probe == nil:
			// No server executable exists, so no server option can.
			m.Server.Flags[f] = Absent
		case slices.Contains(m.Server.Options, f):
			m.Server.Flags[f] = Present
		case m.Server.Probe.Status == ProbeOK:
			m.Server.Flags[f] = Absent
		default:
			m.Server.Flags[f] = Unknown
		}
	}

	// Version: ask the first of llama, llama-server, llama-cli that answers.
	for _, name := range []string{UnifiedName, LegacyServerName, "llama-cli"} {
		if !slices.Contains(names, name) {
			continue
		}
		rec, out := b.probe([]string{filepath.Join(bin, name), "--version"}, func(out string) bool {
			_, ok := ParseVersion(out)
			return ok
		})
		if m.Version.Probe == nil || rec.Status == ProbeOK {
			m.Version.Probe = rec
			m.Version.Output = strings.TrimSpace(out)
			m.Version.Info = nil
			if info, ok := ParseVersion(out); ok && rec.Status == ProbeOK {
				m.Version.Info = &info
			}
		}
		if rec.Status == ProbeOK {
			break
		}
	}
	return m, nil
}

type serverCandidate struct {
	entrypoint string
	command    []string
}

type builder struct {
	ctx     context.Context
	p       Prober
	timeout time.Duration
	m       *Manifest
}

// probe runs argv under the timeout, records it in m.Probes and returns
// the record plus the combined stdout and stderr.
func (b builder) probe(argv []string, recognized func(string) bool) (*ProbeRecord, string) {
	ctx, cancel := context.WithTimeout(b.ctx, b.timeout)
	defer cancel()
	res := b.p.Probe(ctx, argv[0], argv[1:])
	out := res.Stdout
	if res.Stderr != "" {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += res.Stderr
	}

	rec := ProbeRecord{Command: argv, Truncated: res.Truncated}
	if res.Err == nil && res.ExitCode >= 0 {
		code := res.ExitCode
		rec.ExitCode = &code
	}
	switch {
	case res.TimedOut:
		rec.Status = ProbeTimeout
		rec.Error = fmt.Sprintf("no exit within %s", b.timeout)
	case res.Err != nil || res.ExitCode != 0:
		rec.Status = ProbeFailed
		rec.Error = failureMessage(res)
	case !recognized(out):
		rec.Status = ProbeUnrecognized
	default:
		rec.Status = ProbeOK
	}
	b.m.Probes = append(b.m.Probes, rec)
	return &rec, out
}

// failureMessage is the first stderr line (e.g. a dyld error) if any, else
// the exec error or exit status.
func failureMessage(res ProbeResult) string {
	for _, line := range strings.Split(res.Stderr, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > 300 {
				line = line[:300] + "…"
			}
			return line
		}
	}
	if res.Err != nil {
		return res.Err.Error()
	}
	return fmt.Sprintf("exit status %d", res.ExitCode)
}

// listExecutables returns the sorted names in bin that are `llama` or
// `llama-*` and resolve (through symlinks) to executable regular files.
// A missing bin directory yields an empty list.
func listExecutables(bin string) ([]string, error) {
	names := []string{}
	entries, err := os.ReadDir(bin)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", bin, err)
	}
	for _, e := range entries {
		n := e.Name()
		if n != UnifiedName && !strings.HasPrefix(n, "llama-") {
			continue
		}
		info, err := os.Stat(filepath.Join(bin, n))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		names = append(names, n)
	}
	slices.Sort(names)
	return names, nil
}

func presence(b bool) Status {
	if b {
		return Present
	}
	return Absent
}
