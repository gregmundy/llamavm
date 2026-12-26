package manifest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeProber answers probes from a table keyed by "<basename> <args...>".
// Unlisted probes fail the way exec does for an unrunnable file.
type fakeProber struct {
	results map[string]ProbeResult
	calls   []string
	// deadlines records how long each probe was allowed to run.
	deadlines []time.Duration
}

func (f *fakeProber) Probe(ctx context.Context, path string, args []string) ProbeResult {
	key := strings.Join(append([]string{filepath.Base(path)}, args...), " ")
	f.calls = append(f.calls, key)
	if dl, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, time.Until(dl))
	}
	if r, ok := f.results[key]; ok {
		return r
	}
	return ProbeResult{ExitCode: -1, Err: errors.New("fork/exec: exec format error")}
}

func ok(stdout, stderr string) ProbeResult {
	return ProbeResult{Stdout: stdout, Stderr: stderr}
}

// versionDir builds <tmp>/versions/<tag>/bin with an executable file per name.
func versionDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "versions", "b13718")
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func build(t *testing.T, dir string, p Prober) Manifest {
	t.Helper()
	m, err := Build(context.Background(), Input{Tag: "b13718", Dir: dir, SourceCommit: "5595b90"}, p, Options{
		Timeout: 3 * time.Second,
		Now:     func() time.Time { return time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return m
}

func wantFlags(t *testing.T, m Manifest, want Status, flags ...string) {
	t.Helper()
	for _, f := range flags {
		if got := m.Server.Flags[f]; got != want {
			t.Errorf("flag %s = %q, want %q", f, got, want)
		}
	}
}

// removedByB13718 are tracked flags that b13718's server no longer has.
var removedByB13718 = []string{"--ctx-size-draft"}

// wantB13718Flags checks the tracked flags against b13718's server help.
func wantB13718Flags(t *testing.T, m Manifest) {
	t.Helper()
	if len(m.Server.Flags) != len(TrackedServerFlags) {
		t.Fatalf("flags = %v, want one entry per tracked flag", m.Server.Flags)
	}
	for _, f := range TrackedServerFlags {
		want := Present
		if slices.Contains(removedByB13718, f) {
			want = Absent
		}
		wantFlags(t, m, want, f)
	}
}

func wantAllFlags(t *testing.T, m Manifest, want Status) {
	t.Helper()
	if len(m.Server.Flags) != len(TrackedServerFlags) {
		t.Fatalf("flags = %v, want one entry per tracked flag", m.Server.Flags)
	}
	wantFlags(t, m, want, TrackedServerFlags...)
}

func TestBuild_LegacyOnly(t *testing.T) {
	dir := versionDir(t, "llama-server", "llama-cli", "llama-bench")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama-server --help":    ok(readFixture(t, "b13718-llama-server-help.txt"), ""),
		"llama-server --version": ok("", readFixture(t, "b13718-version.txt")),
	}}
	m := build(t, dir, p)

	if m.SchemaVersion != 1 || m.Tag != "b13718" || m.VersionDir != dir {
		t.Fatalf("header = %d %q %q", m.SchemaVersion, m.Tag, m.VersionDir)
	}
	if m.SourceCommit == nil || *m.SourceCommit != "5595b90" {
		t.Errorf("source_commit = %v", m.SourceCommit)
	}
	if !m.GeneratedAt.Equal(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("generated_at = %v", m.GeneratedAt)
	}
	if got, want := m.Executables.Names, []string{"llama-bench", "llama-cli", "llama-server"}; !slices.Equal(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
	if m.Executables.Unified != Absent || m.Executables.LegacyServer != Present {
		t.Errorf("executables = %+v", m.Executables)
	}
	if m.Unified.Probe != nil || m.Unified.Serve != Absent || m.Unified.ServeChild != Absent || m.Unified.Subcommands != nil {
		t.Errorf("unified = %+v, want absent and not probed", m.Unified)
	}
	if m.Server.Entrypoint != EntrypointLegacy {
		t.Fatalf("entrypoint = %q", m.Server.Entrypoint)
	}
	if got, want := m.Server.Command, []string{filepath.Join(dir, "bin", "llama-server")}; !slices.Equal(got, want) {
		t.Errorf("command = %v, want %v", got, want)
	}
	if m.Server.Probe == nil || m.Server.Probe.Status != ProbeOK {
		t.Fatalf("server probe = %+v", m.Server.Probe)
	}
	wantB13718Flags(t, m)
	if !slices.Contains(m.Server.Options, "--port") {
		t.Errorf("options missing --port")
	}
	if m.Version.Info == nil || m.Version.Info.Commit != "5595b90" || m.Version.Info.Version != "1.2.0-dev" {
		t.Errorf("version info = %+v", m.Version.Info)
	}
	if m.Version.Probe == nil || m.Version.Probe.Status != ProbeOK ||
		!slices.Equal(m.Version.Probe.Command, []string{filepath.Join(dir, "bin", "llama-server"), "--version"}) {
		t.Errorf("version probe = %+v", m.Version.Probe)
	}
	if !strings.HasPrefix(m.Version.Output, "version: 1.2.0-dev") {
		t.Errorf("version output = %q", m.Version.Output)
	}
}

func TestBuild_FlagMissingFromRecognizedHelpIsAbsent(t *testing.T) {
	var kept []string
	for _, line := range strings.Split(readFixture(t, "b13718-llama-server-help.txt"), "\n") {
		if !strings.HasPrefix(line, "--ple") && !strings.HasPrefix(line, "-lzm") {
			kept = append(kept, line)
		}
	}
	dir := versionDir(t, "llama-server")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama-server --help": ok(strings.Join(kept, "\n"), ""),
	}}
	m := build(t, dir, p)
	wantFlags(t, m, Absent, "--ple", "--lazy-mode")
	wantFlags(t, m, Present, "--load-mode", "--mmproj", "--models-dir")
}

func TestBuild_UnifiedAndLegacyPrefersLegacy(t *testing.T) {
	dir := versionDir(t, "llama", "llama-server", "llama-cli")
	serverHelp := readFixture(t, "b13718-llama-server-help.txt")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama help all":           ok(readFixture(t, "b13718-llama-help-all.txt"), ""),
		"llama serve-child --help": ok(serverHelp, ""),
		"llama --version":          ok(readFixture(t, "b13718-version.txt"), ""),
		"llama-server --help":      ok(serverHelp, ""),
	}}
	m := build(t, dir, p)

	if m.Executables.Unified != Present || m.Executables.LegacyServer != Present {
		t.Errorf("executables = %+v", m.Executables)
	}
	if m.Unified.Probe == nil || m.Unified.Probe.Status != ProbeOK || m.Unified.Serve != Present || m.Unified.ServeChild != Present {
		t.Errorf("unified = %+v", m.Unified)
	}
	for _, sub := range []string{"serve", "serve-child", "service"} {
		if !slices.Contains(m.Unified.Subcommands, sub) {
			t.Errorf("subcommands = %v, missing %s", m.Unified.Subcommands, sub)
		}
	}
	if m.Server.Entrypoint != EntrypointLegacy {
		t.Fatalf("entrypoint = %q", m.Server.Entrypoint)
	}
	if got, want := m.Server.Command, []string{filepath.Join(dir, "bin", "llama-server")}; !slices.Equal(got, want) {
		t.Errorf("command = %v, want %v", got, want)
	}
	wantB13718Flags(t, m)
	for _, c := range p.calls {
		if strings.HasPrefix(c, "llama serve") {
			t.Errorf("unified server probed although llama-server works: %v", p.calls)
		}
	}
	if m.Version.Probe == nil || filepath.Base(m.Version.Probe.Command[0]) != "llama" {
		t.Errorf("version should come from the unified binary; probe=%+v", m.Version.Probe)
	}
	if len(m.Probes) != len(p.calls) {
		t.Errorf("probes = %d entries, want one per call (%v)", len(m.Probes), p.calls)
	}
}

func TestBuild_UnifiedOnlyUsesServeChild(t *testing.T) {
	dir := versionDir(t, "llama")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama help all":           ok(readFixture(t, "b13718-llama-help-all.txt"), ""),
		"llama serve-child --help": ok(readFixture(t, "b13718-llama-server-help.txt"), ""),
		"llama --version":          ok(readFixture(t, "b13718-version.txt"), ""),
	}}
	m := build(t, dir, p)
	if m.Server.Entrypoint != EntrypointUnified {
		t.Fatalf("entrypoint = %q", m.Server.Entrypoint)
	}
	if got, want := m.Server.Command, []string{filepath.Join(dir, "bin", "llama"), "serve-child"}; !slices.Equal(got, want) {
		t.Errorf("command = %v, want %v", got, want)
	}
	wantB13718Flags(t, m)
	if slices.Contains(p.calls, "llama serve --help") {
		t.Errorf("llama serve must never be probed as a server; calls=%v", p.calls)
	}
}

// Before b13446 (e.g. stable v1.2.0) there is no serve-child. llama-server
// ships next to llama in every such build; without it there is no entrypoint.
func TestBuild_UnifiedWithoutServeChildIsNoEntrypoint(t *testing.T) {
	help := "Usage: llama <command> [options]\n\nAvailable commands:\n  serve           HTTP API server\n  service         Manage the background server\n  version         Show version\n\n"
	dir := versionDir(t, "llama")
	p := &fakeProber{results: map[string]ProbeResult{"llama help all": ok(help, "")}}
	m := build(t, dir, p)
	if m.Unified.Serve != Present || m.Unified.ServeChild != Absent {
		t.Errorf("unified = %+v", m.Unified)
	}
	if m.Server.Entrypoint != EntrypointNone || m.Server.Probe != nil {
		t.Errorf("server = %+v, want none", m.Server)
	}
	for _, c := range p.calls {
		if strings.HasPrefix(c, "llama serve") {
			t.Errorf("probed %q", c)
		}
	}
}

func TestBuild_UnifiedThatCannotStartFallsBackToLegacy(t *testing.T) {
	// The unified binary in a build tree can't find its dylibs.
	dyld := ProbeResult{ExitCode: -1, Err: errors.New("signal: abort trap"),
		Stderr: "dyld[53327]: Library not loaded: @rpath/libllama-cli-impl.dylib\n  Referenced from: ...\n"}
	dir := versionDir(t, "llama", "llama-server")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama help all":         dyld,
		"llama --version":        dyld,
		"llama-server --help":    ok(readFixture(t, "b13718-llama-server-help.txt"), ""),
		"llama-server --version": ok("", readFixture(t, "b13718-version.txt")),
	}}
	m := build(t, dir, p)

	if m.Unified.Probe == nil || m.Unified.Probe.Status != ProbeFailed {
		t.Fatalf("unified probe = %+v", m.Unified.Probe)
	}
	if !strings.Contains(m.Unified.Probe.Error, "Library not loaded") {
		t.Errorf("unified probe error = %q, want the dyld message", m.Unified.Probe.Error)
	}
	if m.Unified.Probe.ExitCode != nil {
		t.Errorf("exit_code = %v, want null for an abnormal exit", *m.Unified.Probe.ExitCode)
	}
	if m.Unified.Serve != Unknown || m.Unified.ServeChild != Unknown || m.Unified.Subcommands != nil {
		t.Errorf("unified = %+v, want serve and serve-child unknown and no subcommand list", m.Unified)
	}
	if m.Server.Entrypoint != EntrypointLegacy || m.Server.Probe.Status != ProbeOK {
		t.Fatalf("server = %+v", m.Server)
	}
	wantB13718Flags(t, m)
	if m.Version.Info == nil || filepath.Base(m.Version.Probe.Command[0]) != "llama-server" {
		t.Errorf("version = %+v", m.Version)
	}
}

func TestBuild_UnifiedWithoutServeSkipsUnifiedServer(t *testing.T) {
	help := "Usage: llama <command> [options]\n\nAvailable commands:\n  cli             Command-line interactive interface\n  version         Show version\n\n"
	dir := versionDir(t, "llama", "llama-server")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama help all":      ok(help, ""),
		"llama-server --help": ok(readFixture(t, "b13718-llama-server-help.txt"), ""),
	}}
	m := build(t, dir, p)
	if m.Unified.Serve != Absent {
		t.Errorf("serve = %q, want absent", m.Unified.Serve)
	}
	if slices.Contains(p.calls, "llama serve-child --help") || slices.Contains(p.calls, "llama serve --help") {
		t.Errorf("should not probe a subcommand the help says is absent; calls=%v", p.calls)
	}
	if m.Server.Entrypoint != EntrypointLegacy {
		t.Errorf("entrypoint = %q", m.Server.Entrypoint)
	}
}

func TestBuild_PartialInstallWithoutServer(t *testing.T) {
	dir := versionDir(t, "llama-cli", "llama-bench")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama-cli --version": ok("", readFixture(t, "b13718-version.txt")),
	}}
	m := build(t, dir, p)
	if m.Executables.LegacyServer != Absent || m.Executables.Unified != Absent {
		t.Errorf("executables = %+v", m.Executables)
	}
	if m.Server.Entrypoint != EntrypointNone || len(m.Server.Command) != 0 || m.Server.Probe != nil {
		t.Errorf("server = %+v, want no entrypoint and no probe", m.Server)
	}
	// No server executable at all is an observed fact, not a probe failure.
	wantAllFlags(t, m, Absent)
	if m.Version.Info == nil || filepath.Base(m.Version.Probe.Command[0]) != "llama-cli" {
		t.Errorf("version = %+v", m.Version)
	}
}

func TestBuild_HelpThatFailsLeavesFlagsUnknown(t *testing.T) {
	dir := versionDir(t, "llama-server")
	code := 1
	p := &fakeProber{results: map[string]ProbeResult{
		"llama-server --help": {ExitCode: code, Stderr: "error: invalid argument: --help\n"},
	}}
	m := build(t, dir, p)
	if m.Server.Entrypoint != EntrypointLegacy {
		t.Errorf("entrypoint = %q; an executable that exists is still the entrypoint", m.Server.Entrypoint)
	}
	if m.Server.Probe == nil || m.Server.Probe.Status != ProbeFailed ||
		m.Server.Probe.ExitCode == nil || *m.Server.Probe.ExitCode != 1 {
		t.Fatalf("probe = %+v", m.Server.Probe)
	}
	if !strings.Contains(m.Server.Probe.Error, "invalid argument") {
		t.Errorf("error = %q", m.Server.Probe.Error)
	}
	wantAllFlags(t, m, Unknown)
}

func TestBuild_HelpThatHangsLeavesFlagsUnknown(t *testing.T) {
	dir := versionDir(t, "llama-server")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama-server --help": {ExitCode: -1, TimedOut: true, Err: context.DeadlineExceeded},
	}}
	m := build(t, dir, p)
	if m.Server.Probe == nil || m.Server.Probe.Status != ProbeTimeout {
		t.Fatalf("probe = %+v", m.Server.Probe)
	}
	wantAllFlags(t, m, Unknown)
	for _, d := range p.deadlines {
		if d > 3*time.Second || d <= 0 {
			t.Errorf("probe deadline %s, want within the 3s timeout", d)
		}
	}
	if len(p.deadlines) != len(p.calls) {
		t.Errorf("every probe must be bounded: %d deadlines for %d calls", len(p.deadlines), len(p.calls))
	}
}

func TestBuild_UnrecognizedOutput(t *testing.T) {
	dir := versionDir(t, "llama-server")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama-server --help":    ok("¯\\_(ツ)_/¯ something else entirely\n", ""),
		"llama-server --version": ok("1.2.3\n", ""),
	}}
	m := build(t, dir, p)
	if m.Server.Probe.Status != ProbeUnrecognized {
		t.Errorf("server probe = %+v", m.Server.Probe)
	}
	wantAllFlags(t, m, Unknown)
	if m.Version.Probe.Status != ProbeUnrecognized || m.Version.Info != nil {
		t.Errorf("version = %+v", m.Version)
	}
	if m.Version.Output != "1.2.3" {
		t.Errorf("raw version output should be kept; got %q", m.Version.Output)
	}
}

func TestBuild_FlagSeenInFailedHelpIsStillPresent(t *testing.T) {
	dir := versionDir(t, "llama-server")
	p := &fakeProber{results: map[string]ProbeResult{
		"llama-server --help": {ExitCode: 1, Stdout: "--port PORT    port\n--mmproj FILE   projector\n"},
	}}
	m := build(t, dir, p)
	wantFlags(t, m, Present, "--mmproj")
	wantFlags(t, m, Unknown, "--ple", "--models-dir")
}

func TestBuild_SkipsDanglingAndNonExecutableEntries(t *testing.T) {
	dir := versionDir(t, "llama-cli")
	bin := filepath.Join(dir, "bin")
	if err := os.Symlink("../source/build/bin/llama-server", filepath.Join(bin, "llama-server")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "llama-notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "convert.py"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := build(t, dir, &fakeProber{})
	if got, want := m.Executables.Names, []string{"llama-cli"}; !slices.Equal(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
	if m.Server.Entrypoint != EntrypointNone {
		t.Errorf("entrypoint = %q", m.Server.Entrypoint)
	}
}

func TestBuild_MissingBinDirIsEmptyNotAnError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "versions", "b1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	m := build(t, dir, &fakeProber{})
	if len(m.Executables.Names) != 0 || m.Version.Probe != nil || m.Server.Entrypoint != EntrypointNone {
		t.Errorf("manifest = %+v", m)
	}
	if m.Executables.Names == nil {
		t.Error("names should be an empty list, not null")
	}
}

func TestBuild_NoSourceCommitIsNull(t *testing.T) {
	dir := versionDir(t)
	m, err := Build(context.Background(), Input{Tag: "b1", Dir: dir}, &fakeProber{}, Options{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if m.SourceCommit != nil {
		t.Errorf("source_commit = %q, want nil", *m.SourceCommit)
	}
}

// TestBuild_RealProcesses runs Build with ExecProber against shell-script
// stand-ins: a legacy llama-server that prints the real b13718 help, and a
// unified llama that hangs. The hang must time out and fall back to legacy.
func TestBuild_RealProcesses(t *testing.T) {
	dir := versionDir(t)
	bin := filepath.Join(dir, "bin")
	helpPath, err := filepath.Abs(filepath.Join("testdata", "b13718-llama-server-help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	versionPath, _ := filepath.Abs(filepath.Join("testdata", "b13718-version.txt"))
	server := "#!/bin/sh\ncase \"$1\" in\n  --help) cat '" + helpPath + "' ;;\n  --version) cat '" + versionPath + "' >&2 ;;\n  *) exit 2 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "llama-server"), []byte(server), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "llama"), []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	m, err := Build(context.Background(), Input{Tag: "b13718", Dir: dir}, ExecProber{}, Options{Timeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Build took %s", elapsed)
	}
	if m.Unified.Probe == nil || m.Unified.Probe.Status != ProbeTimeout {
		t.Errorf("unified probe = %+v", m.Unified.Probe)
	}
	if m.Server.Entrypoint != EntrypointLegacy || m.Server.Probe.Status != ProbeOK {
		t.Fatalf("server = %+v", m.Server)
	}
	wantB13718Flags(t, m)
	if m.Version.Info == nil || m.Version.Info.Commit != "5595b90" {
		t.Errorf("version = %+v", m.Version)
	}
}
