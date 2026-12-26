package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/gregmundy/llamavm/internal/version"
)

// healthyDoctorDeps returns a Deps wired with stub implementations that make
// every doctor check pass. Individual tests below override one field at a
// time to drive a single check into the failing branch.
func healthyDoctorDeps(t *testing.T) *Deps {
	t.Helper()
	return &Deps{
		Store: &fakeStore{
			installed: []string{"b5046"},
			active:    "b5046",
			hasActive: true,
			shimsDir:  "/home/u/.llamavm/shims",
		},
		Resolver: &fakeResolver{tag: "b5046"},
		Getwd:    func() (string, error) { return "/work", nil },
		Getenv: func(key string) string {
			if key == "PATH" {
				return "/usr/bin:/home/u/.llamavm/shims:/opt/local/bin"
			}
			return ""
		},
		LookPath: func(name string) (string, error) {
			switch name {
			case "cmake":
				return "/opt/homebrew/bin/cmake", nil
			case "git":
				return "/usr/bin/git", nil
			case "llama-cli":
				return "/home/u/.llamavm/shims/llama-cli", nil
			}
			return "", errors.New("not found")
		},
		XcodeSelectPath: func(ctx context.Context) (string, error) {
			return "/Applications/Xcode.app/Contents/Developer", nil
		},
	}
}

func TestDoctor_AllChecksPass(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	out, _, err := runRoot(t, deps, "doctor")
	if err != nil {
		t.Fatalf("doctor: %v\noutput:\n%s", err, out)
	}
	passes := strings.Count(out, "✓")
	if passes != 8 {
		t.Fatalf("got %d ✓ markers, want 8\noutput:\n%s", passes, out)
	}
	if strings.Contains(out, "✗") {
		t.Fatalf("expected no ✗ markers in healthy output:\n%s", out)
	}
	// Anchor to the trailing line so a stray "OK" substring in some future
	// check label can't satisfy this assertion.
	if !strings.HasSuffix(strings.TrimRight(out, "\n"), "\nOK") {
		t.Fatalf("expected output to end with a line equal to OK, got:\n%s", out)
	}
}

// runDoctorWithFakeShims creates a temp shims dir AND a parallel version
// dir (so checkShimFiles can resolve each shim to a real on-disk binary
// in the active version's bin/). When populate is true, both shims and
// binaries are written; when false, neither is.
func runDoctorWithFakeShims(t *testing.T, populate bool) (*Deps, string) {
	t.Helper()
	root := t.TempDir()
	shimsDir := filepath.Join(root, ".llamavm", "shims")
	versionDir := filepath.Join(root, ".llamavm", "versions", "b5046")
	if populate {
		if err := os.MkdirAll(shimsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		versionBin := filepath.Join(versionDir, "bin")
		if err := os.MkdirAll(versionBin, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"llama-cli", "llama-server", "llama-quantize"} {
			if err := os.WriteFile(filepath.Join(shimsDir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			// And the corresponding binary in the active version's bin so
			// checkShimFiles' resolution lookup succeeds.
			if err := os.WriteFile(filepath.Join(versionBin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	deps := healthyDoctorDeps(t)
	deps.Store = &fakeStore{
		installed:    []string{"b5046"},
		active:       "b5046",
		hasActive:    true,
		shimsDir:     shimsDir,
		versionDirFn: func(_ string) string { return versionDir },
	}
	deps.Getenv = func(key string) string {
		if key == "PATH" {
			return "/usr/bin:" + shimsDir + ":/opt/local/bin"
		}
		return ""
	}
	return deps, shimsDir
}

func TestDoctor_RootMissing(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, false)
	deps.Store = &fakeStore{
		installed: []string{"b5046"},
		active:    "b5046",
		hasActive: true,
		shimsDir:  "/nonexistent/.llamavm/shims",
	}
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected non-nil err when root missing")
	}
	if !errors.Is(err, ErrUserError) {
		t.Fatalf("err = %v, want ErrUserError chain", err)
	}
	if !strings.Contains(out, "✗ ~/.llamavm directory exists") {
		t.Fatalf("expected root-missing fail line, got:\n%s", out)
	}
}

func TestDoctor_ShimsDirMissingShimFiles(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, false)
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected non-nil err when shim files missing")
	}
	if !strings.Contains(out, "✗ every ~/.llamavm/shims/llama and llama-* shim resolves") {
		t.Fatalf("expected shim-resolution fail line, got:\n%s", out)
	}
	if !strings.Contains(out, "llamavm install") {
		t.Fatalf("remediation should mention 'llamavm install', got:\n%s", out)
	}
}

// doctorDepsWithVersions builds healthy doctor deps over a temp tree where
// each installed tag ships the given llama-* binaries and the shims dir
// holds the given shims. active is both ~/.llamavm/current and what the
// resolver returns.
func doctorDepsWithVersions(t *testing.T, active string, versions map[string][]string, shims []string) *Deps {
	t.Helper()
	root := t.TempDir()
	shimsDir := filepath.Join(root, ".llamavm", "shims")
	versionsDir := filepath.Join(root, ".llamavm", "versions")
	if err := os.MkdirAll(shimsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range shims {
		if err := os.WriteFile(filepath.Join(shimsDir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var installed []string
	for tag, names := range versions {
		installed = append(installed, tag)
		bin := filepath.Join(versionsDir, tag, "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	sort.Strings(installed)
	deps := healthyDoctorDeps(t)
	deps.Store = &fakeStore{
		installed:    installed,
		active:       active,
		hasActive:    true,
		shimsDir:     shimsDir,
		versionDirFn: func(tag string) string { return filepath.Join(versionsDir, tag) },
	}
	deps.Resolver = &fakeResolver{tag: active}
	deps.Getenv = func(key string) string {
		if key == "PATH" {
			return "/usr/bin:" + shimsDir
		}
		return ""
	}
	return deps
}

// doctorLine returns the first output line containing substr, or "".
func doctorLine(out, substr string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}

func TestDoctor_OrphanShimIsNamedWithWorkingRemedy(t *testing.T) {
	// llama-gone was shimmed by an older build; the tool was dropped
	// upstream and no installed version has it.
	deps := doctorDepsWithVersions(t, "v1.0.0",
		map[string][]string{"v1.0.0": {"llama-server"}},
		[]string{"llama-server", "llama-gone"})
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatalf("expected doctor to fail on an orphan shim\noutput:\n%s", out)
	}
	line := doctorLine(out, "✗ every ~/.llamavm/shims/llama and llama-* shim")
	if line == "" {
		t.Fatalf("expected a failing shim line, got:\n%s", out)
	}
	if !strings.Contains(line, "llama-gone") {
		t.Errorf("shim line must name the orphan llama-gone: %q", line)
	}
	if strings.Contains(line, "llama-server") {
		t.Errorf("shim line must not name the healthy shim llama-server: %q", line)
	}
	// Installing an already-installed version is a no-op, so the old
	// remedy could never clear this.
	if strings.Contains(line, "llamavm install <version>") || strings.Contains(line, "reinstall") {
		t.Errorf("shim line offers a remedy that cannot work: %q", line)
	}
	if !strings.Contains(line, "rm ") {
		t.Errorf("shim line must say how to remove the orphan: %q", line)
	}
}

func TestDoctor_ShimFromOtherInstalledVersionIsNoteNotFailure(t *testing.T) {
	// llama-old exists only in b9009; the active b9010 dropped it. The shim
	// still works after `llamavm use b9009`, so this is skew, not breakage.
	deps := doctorDepsWithVersions(t, "b9010",
		map[string][]string{
			"b9009": {"llama-server", "llama-old"},
			"b9010": {"llama-server"},
		},
		[]string{"llama-server", "llama-old"})
	out, _, err := runRoot(t, deps, "doctor")
	if err != nil {
		t.Fatalf("version skew must not fail doctor: %v\noutput:\n%s", err, out)
	}
	if strings.Contains(out, "✗") {
		t.Fatalf("expected no ✗ markers, got:\n%s", out)
	}
	note := doctorLine(out, "llama-old")
	if note == "" {
		t.Fatalf("expected a note naming llama-old, got:\n%s", out)
	}
	if !strings.Contains(note, "b9009") || !strings.Contains(note, "b9010") {
		t.Errorf("note should name the active version and the one providing the shim: %q", note)
	}
	if !strings.HasSuffix(strings.TrimRight(out, "\n"), "\nOK") {
		t.Fatalf("expected output to end with OK, got:\n%s", out)
	}
}

func TestDoctor_NoSkewNoteWhenAllShimsInActiveVersion(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	out, _, err := runRoot(t, deps, "doctor")
	if err != nil {
		t.Fatalf("doctor: %v\noutput:\n%s", err, out)
	}
	if strings.Contains(out, "note:") {
		t.Fatalf("expected no note in healthy output:\n%s", out)
	}
}

func TestDoctor_ShimsNotOnPATH(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	deps.Getenv = func(key string) string {
		if key == "PATH" {
			return "/usr/bin:/opt/local/bin"
		}
		return ""
	}
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected non-nil err when shims not on PATH")
	}
	if !strings.Contains(out, "✗ ~/.llamavm/shims is on PATH") {
		t.Fatalf("expected PATH fail line, got:\n%s", out)
	}
	if !strings.Contains(out, `export PATH="$HOME/.llamavm/shims:$PATH"`) {
		t.Fatalf("expected exact PATH-export remediation, got:\n%s", out)
	}
}

func TestDoctor_NoVersionsInstalled(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	deps.Store.(*fakeStore).installed = nil
	deps.Store.(*fakeStore).hasActive = false
	deps.Resolver = &fakeResolver{err: version.ErrNoActiveVersion}
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected error when no versions installed")
	}
	if !strings.Contains(out, "✗ at least one version is installed") {
		t.Fatalf("expected versions fail line, got:\n%s", out)
	}
}

func TestDoctor_ActiveVersionUnresolved(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	deps.Resolver = &fakeResolver{err: version.ErrNoActiveVersion}
	deps.Store.(*fakeStore).hasActive = false
	deps.Store.(*fakeStore).active = ""
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected error when active version unresolved")
	}
	if !strings.Contains(out, "✗ active version resolves") {
		t.Fatalf("expected active-version fail line, got:\n%s", out)
	}
}

func TestDoctor_ActiveVersionPointsToUninstalled(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	deps.Resolver = &fakeResolver{tag: "b9999"} // not in installed list
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected error when active version not installed")
	}
	if !strings.Contains(out, "✗ active version resolves") {
		t.Fatalf("expected fail line for stale-active, got:\n%s", out)
	}
}

func TestDoctor_CmakeMissing(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	deps.LookPath = func(name string) (string, error) {
		if name == "cmake" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected error when cmake missing")
	}
	if !strings.Contains(out, "✗ cmake is on PATH") {
		t.Fatalf("expected cmake fail line, got:\n%s", out)
	}
	if !strings.Contains(out, "brew install cmake") {
		t.Fatalf("expected brew install cmake remediation, got:\n%s", out)
	}
}

func TestDoctor_GitMissing(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	deps.LookPath = func(name string) (string, error) {
		if name == "git" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected error when git missing")
	}
	if !strings.Contains(out, "✗ git is on PATH") {
		t.Fatalf("expected git fail line, got:\n%s", out)
	}
}

func TestDoctor_XcodeCLTMissing(t *testing.T) {
	deps, _ := runDoctorWithFakeShims(t, true)
	deps.XcodeSelectPath = func(ctx context.Context) (string, error) {
		return "", errors.New("xcode-select: error: unable to get active developer directory")
	}
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatal("expected error when xcode-select fails")
	}
	if !strings.Contains(out, "✗ Xcode Command Line Tools are installed") {
		t.Fatalf("expected xcode CLT fail line, got:\n%s", out)
	}
	if !strings.Contains(out, "xcode-select --install") {
		t.Fatalf("expected xcode-select --install remediation, got:\n%s", out)
	}
}

// The unified llama shim is checked like the llama-* shims: present only
// in a non-active version is a note.
func TestDoctor_LlamaShimInOtherVersionIsNote(t *testing.T) {
	deps := doctorDepsWithVersions(t, "b5046",
		map[string][]string{
			"b5046":  {"llama-cli"},
			"b13718": {"llama", "llama-cli"},
		},
		[]string{"llama", "llama-cli"})
	out, _, err := runRoot(t, deps, "doctor")
	if err != nil {
		t.Fatalf("doctor: %v\noutput:\n%s", err, out)
	}
	if !strings.Contains(doctorLine(out, "note:"), "llama (in b13718)") {
		t.Fatalf("expected a note naming llama (in b13718), got:\n%s", out)
	}
}

// ... and with no installed version shipping llama, it is an orphan.
func TestDoctor_OrphanLlamaShimFails(t *testing.T) {
	deps := doctorDepsWithVersions(t, "b5046",
		map[string][]string{"b5046": {"llama-cli"}},
		[]string{"llama", "llama-cli"})
	out, _, err := runRoot(t, deps, "doctor")
	if err == nil {
		t.Fatalf("expected doctor to fail on an orphan llama shim\noutput:\n%s", out)
	}
	line := doctorLine(out, "✗ every ")
	if !strings.Contains(line, "provides llama;") || !strings.Contains(line, "~/.llamavm/shims/llama") {
		t.Errorf("shim line must name the orphan llama: %q", line)
	}
}
