package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gregmundy/llamavm/internal/manifest"
	"github.com/gregmundy/llamavm/internal/version"
)

// fakeProber answers probes keyed by "<basename> <args...>"; anything else
// fails as if the file could not be executed.
type fakeProber struct {
	results   map[string]manifest.ProbeResult
	calls     []string
	deadlines []time.Duration
}

func (f *fakeProber) Probe(ctx context.Context, path string, args []string) manifest.ProbeResult {
	key := strings.Join(append([]string{filepath.Base(path)}, args...), " ")
	f.calls = append(f.calls, key)
	if dl, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, time.Until(dl))
	}
	if r, ok := f.results[key]; ok {
		return r
	}
	return manifest.ProbeResult{ExitCode: -1, Err: errors.New("exec format error")}
}

const miniServerHelp = "-h,    --help, --usage                  print usage and exit\n" +
	"--port PORT                             port to listen (default: 8080)\n" +
	"-lm,   --load-mode MODE                 model loading mode (default: auto)\n" +
	"-mm,   --mmproj FILE                    path to a multimodal projector file\n"

// manifestDeps returns Deps for an installed b13718 whose bin/ holds names.
func manifestDeps(t *testing.T, prober *fakeProber, names ...string) (*Deps, string) {
	t.Helper()
	versionDir := installVersionDir(t, "b13718")
	bin := filepath.Join(versionDir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	deps := &Deps{
		Store: &fakeStore{
			installed:    []string{"b13718"},
			versionDirFn: func(string) string { return versionDir },
		},
		Resolver: &fakeResolver{tag: "b13718", source: version.SourceCurrent, sourcePath: "/h/.llamavm/current"},
		Git: &fakeCmdRunner{stdoutFn: func(name string, args []string, w io.Writer) {
			if name == "git" && len(args) > 0 && args[0] == "rev-parse" {
				_, _ = w.Write([]byte("5595b90\n"))
			}
		}},
		Prober: prober,
		Getwd:  func() (string, error) { return "/h/proj", nil },
		Now:    func() time.Time { return time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC) },
	}
	return deps, versionDir
}

func legacyProber() *fakeProber {
	return &fakeProber{results: map[string]manifest.ProbeResult{
		"llama-server --help":    {Stdout: miniServerHelp},
		"llama-server --version": {Stderr: "version: 1.2.0-dev (build 1, commit 5595b90)\nbuilt with AppleClang 21.0.0.21000503 for Darwin arm64\n"},
	}}
}

func TestManifest_JSONSchema(t *testing.T) {
	deps, versionDir := manifestDeps(t, legacyProber(), "llama-server", "llama-cli")
	out, _, err := runRoot(t, deps, "manifest", "b13718", "--json")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	at := func(path ...string) any {
		var v any = got
		for _, k := range path {
			obj, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("%v: not an object at %q", path, k)
			}
			v = obj[k]
		}
		return v
	}
	checks := []struct {
		path []string
		want any
	}{
		{[]string{"schema_version"}, float64(1)},
		{[]string{"tag"}, "b13718"},
		{[]string{"version_dir"}, versionDir},
		{[]string{"generated_at"}, "2026-12-26T10:00:00Z"},
		{[]string{"source_commit"}, "5595b90"},
		{[]string{"executables", "unified"}, "absent"},
		{[]string{"executables", "legacy_server"}, "present"},
		{[]string{"unified", "serve"}, "absent"},
		{[]string{"unified", "probe"}, nil},
		{[]string{"server", "entrypoint"}, "legacy"},
		{[]string{"server", "probe", "status"}, "ok"},
		{[]string{"server", "probe", "exit_code"}, float64(0)},
		{[]string{"server", "flags", "--load-mode"}, "present"},
		{[]string{"server", "flags", "--mmproj"}, "present"},
		{[]string{"server", "flags", "--ple"}, "absent"},
		{[]string{"version", "info", "version"}, "1.2.0-dev"},
		{[]string{"version", "info", "commit"}, "5595b90"},
		{[]string{"version", "probe", "status"}, "ok"},
	}
	for _, c := range checks {
		if v := at(c.path...); v != c.want {
			t.Errorf("%s = %#v, want %#v", strings.Join(c.path, "."), v, c.want)
		}
	}
	cmd, _ := at("server", "command").([]any)
	if len(cmd) != 1 || cmd[0] != filepath.Join(versionDir, "bin", "llama-server") {
		t.Errorf("server.command = %#v", at("server", "command"))
	}
	if probes, _ := at("probes").([]any); len(probes) != 2 {
		t.Errorf("probes = %#v, want 2 entries", at("probes"))
	}
}

func TestManifest_DefaultsToActiveVersion(t *testing.T) {
	deps, _ := manifestDeps(t, legacyProber(), "llama-server")
	out, _, err := runRoot(t, deps, "manifest", "--json")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if deps.Resolver.(*fakeResolver).lastCwd != "/h/proj" {
		t.Errorf("resolver not consulted with the cwd")
	}
	if !strings.Contains(out, `"tag": "b13718"`) {
		t.Errorf("output = %s", out)
	}
}

func TestManifest_TextOutput(t *testing.T) {
	p := legacyProber()
	p.results["llama help all"] = manifest.ProbeResult{ExitCode: -1, Err: errors.New("signal: abort trap"),
		Stderr: "dyld[1]: Library not loaded: @rpath/libllama-cli-impl.dylib\n"}
	deps, versionDir := manifestDeps(t, p, "llama", "llama-server", "llama-cli")
	out, _, err := runRoot(t, deps, "manifest", "b13718")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	for _, want := range []string{
		"Tag:          b13718",
		"Path:         " + versionDir,
		"Commit:       5595b90 (source tree)",
		"Version:      1.2.0-dev (build 1, commit 5595b90)",
		"Built with:   AppleClang 21.0.0.21000503 for Darwin arm64",
		"Executables:  3 (unified llama: present)",
		"Server:       legacy: " + filepath.Join(versionDir, "bin", "llama-server") + " (help: ok)",
		"  --load-mode           present",
		"  --ple                 absent",
		"llama help all: failed: dyld[1]: Library not loaded",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\nfull output:\n%s", want, out)
		}
	}
}

func TestManifest_TimeoutFlagBoundsEachProbe(t *testing.T) {
	p := legacyProber()
	deps, _ := manifestDeps(t, p, "llama-server")
	if _, _, err := runRoot(t, deps, "manifest", "b13718", "--json", "--timeout", "250ms"); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if len(p.deadlines) != len(p.calls) || len(p.calls) == 0 {
		t.Fatalf("deadlines=%v calls=%v", p.deadlines, p.calls)
	}
	for _, d := range p.deadlines {
		if d <= 0 || d > 250*time.Millisecond {
			t.Errorf("probe deadline %s, want within 250ms", d)
		}
	}
}

func TestManifest_NonPositiveTimeoutIsUserError(t *testing.T) {
	deps, _ := manifestDeps(t, legacyProber(), "llama-server")
	_, _, err := runRoot(t, deps, "manifest", "b13718", "--timeout", "0s")
	if !errors.Is(err, ErrUserError) {
		t.Fatalf("err = %v, want ErrUserError", err)
	}
}

func TestManifest_NotInstalledIsUserError(t *testing.T) {
	deps, _ := manifestDeps(t, legacyProber(), "llama-server")
	_, _, err := runRoot(t, deps, "manifest", "b1")
	if !errors.Is(err, ErrUserError) || !strings.Contains(err.Error(), "llamavm install b1") {
		t.Fatalf("err = %v", err)
	}
}

func TestManifest_NoActiveVersionIsUserError(t *testing.T) {
	deps, _ := manifestDeps(t, legacyProber(), "llama-server")
	deps.Resolver = &fakeResolver{err: version.ErrNoActiveVersion}
	_, _, err := runRoot(t, deps, "manifest")
	if !errors.Is(err, ErrUserError) {
		t.Fatalf("err = %v, want ErrUserError", err)
	}
}
