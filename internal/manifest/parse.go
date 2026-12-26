package manifest

import (
	"regexp"
	"slices"
	"strings"
)

// VersionInfo is what ParseVersion extracts from `--version` output.
// Empty fields were not present in the output.
type VersionInfo struct {
	Version  string `json:"version"`
	Build    string `json:"build,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Compiler string `json:"compiler,omitempty"`
	Target   string `json:"target,omitempty"`
}

var (
	versionLineRE = regexp.MustCompile(`(?m)^version:\s*(\S+)\s*\(([^)]*)\)`)
	buildCommitRE = regexp.MustCompile(`^build\s+(\d+),\s*commit\s+([0-9a-f]+)$`)
	bareCommitRE  = regexp.MustCompile(`^[0-9a-f]{6,40}$`)
	builtWithRE   = regexp.MustCompile(`(?m)^built with (.+) for (.+?)\s*$`)
	longOptionRE  = regexp.MustCompile(`^--[A-Za-z0-9][A-Za-z0-9-]*$`)
	subcommandRE  = regexp.MustCompile(`^\s{2,}([a-z][a-z0-9-]*)(\s{2,}\S.*)?$`)
)

// ParseVersion extracts the llama.cpp version line ("version: X (...)") and
// the optional "built with <compiler> for <target>" line. It understands both
// "version: 1.2.0-dev (build 1, commit 5595b90)" and the older
// "version: 4589 (6a2bc8bf)". ok is false when no version line is found.
func ParseVersion(out string) (info VersionInfo, ok bool) {
	m := versionLineRE.FindStringSubmatch(out)
	if m == nil {
		return VersionInfo{}, false
	}
	info.Version = m[1]
	inner := strings.TrimSpace(m[2])
	if bc := buildCommitRE.FindStringSubmatch(inner); bc != nil {
		info.Build, info.Commit = bc[1], bc[2]
	} else if bareCommitRE.MatchString(inner) {
		info.Commit = inner
	}
	if bw := builtWithRE.FindStringSubmatch(out); bw != nil {
		info.Compiler, info.Target = bw[1], bw[2]
	}
	return info, true
}

// maxOptionIndent is the deepest indentation an option-definition line may
// have. Current llama.cpp help starts option lines in column 0 and wraps
// descriptions at column 40; older help indented options by two spaces.
// Lines indented further are descriptions, so a flag merely mentioned there
// ("overrides --foo") is not counted as an option.
const maxOptionIndent = 8

// ParseOptions returns the sorted, de-duplicated long options ("--port")
// declared in llama.cpp `--help` output. Only the leading run of dash
// tokens on an option-definition line counts: in
// "-m,    --model FNAME   model path" it returns "--model".
func ParseOptions(help string) []string {
	var opts []string
	for _, line := range strings.Split(help, "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		if len(line)-len(trimmed) > maxOptionIndent || !strings.HasPrefix(trimmed, "-") {
			continue
		}
		for _, field := range strings.Fields(trimmed) {
			if !strings.HasPrefix(field, "-") {
				break
			}
			field = strings.TrimRight(field, ",")
			if i := strings.IndexByte(field, '='); i > 0 {
				field = field[:i]
			}
			if longOptionRE.MatchString(field) {
				opts = append(opts, field)
			}
		}
	}
	slices.Sort(opts)
	return slices.Compact(opts)
}

// ParseSubcommands returns the sorted command names listed under a
// "... commands:" heading in the unified `llama --help` output, up to the
// next blank line. It returns nil when there is no such section.
func ParseSubcommands(help string) []string {
	var cmds []string
	inSection := false
	for _, line := range strings.Split(help, "\n") {
		if !inSection {
			inSection = strings.HasSuffix(strings.ToLower(strings.TrimSpace(line)), "commands:")
			continue
		}
		if strings.TrimSpace(line) == "" {
			if len(cmds) > 0 {
				break
			}
			continue
		}
		m := subcommandRE.FindStringSubmatch(line)
		if m == nil {
			break
		}
		cmds = append(cmds, m[1])
	}
	slices.Sort(cmds)
	return slices.Compact(cmds)
}
