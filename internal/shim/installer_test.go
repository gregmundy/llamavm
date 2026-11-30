package shim

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// testShimNames is what the cli package would discover via
// `discoverLlamaBinaries` and pass into EnsureInstalled in real usage.
var testShimNames = []string{"llama-cli", "llama-server", "llama-quantize"}

// writeFakeShim writes a placeholder "binary" file and returns its path.
func writeFakeShim(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "llamavm-shim")
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstaller_WritesAllShims(t *testing.T) {
	src := writeFakeShim(t, "fake-shim-v1")
	shimsDir := filepath.Join(t.TempDir(), "shims")
	inst := &Installer{Source: func() (string, error) { return src, nil }}

	if err := inst.EnsureInstalled(shimsDir, testShimNames); err != nil {
		t.Fatalf("EnsureInstalled: %v", err)
	}
	for _, name := range testShimNames {
		got, err := os.ReadFile(filepath.Join(shimsDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(got) != "fake-shim-v1" {
			t.Fatalf("%s body = %q, want fake-shim-v1", name, string(got))
		}
		fi, err := os.Stat(filepath.Join(shimsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o100 == 0 {
			t.Fatalf("%s is not executable: mode=%v", name, fi.Mode())
		}
	}
}

func TestInstaller_HonoursDynamicNamesList(t *testing.T) {
	// A future llama.cpp release adds llama-embedding and llama-tokenize.
	// EnsureInstalled must shim every name in the supplied list — no
	// hardcoded subset.
	src := writeFakeShim(t, "v1")
	shimsDir := filepath.Join(t.TempDir(), "shims")
	inst := &Installer{Source: func() (string, error) { return src, nil }}
	names := []string{"llama-cli", "llama-server", "llama-quantize", "llama-bench", "llama-embedding", "llama-tokenize"}
	if err := inst.EnsureInstalled(shimsDir, names); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(shimsDir, name)); err != nil {
			t.Fatalf("expected shim %s to exist: %v", name, err)
		}
	}
}

func TestInstaller_IsIdempotent(t *testing.T) {
	// A second call with nothing changed must not rewrite any shim. A
	// rewrite goes through temp+rename, which yields a new file, so
	// os.SameFile on the before/after FileInfo detects it.
	src := writeFakeShim(t, "v1")
	shimsDir := filepath.Join(t.TempDir(), "shims")
	inst := &Installer{Source: func() (string, error) { return src, nil }}
	if err := inst.EnsureInstalled(shimsDir, testShimNames); err != nil {
		t.Fatal(err)
	}
	before := map[string]os.FileInfo{}
	for _, name := range testShimNames {
		fi, err := os.Stat(filepath.Join(shimsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		before[name] = fi
	}
	if err := inst.EnsureInstalled(shimsDir, testShimNames); err != nil {
		t.Fatal(err)
	}
	for _, name := range testShimNames {
		after, err := os.Stat(filepath.Join(shimsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(before[name], after) {
			t.Errorf("%s was rewritten although it already matched the source", name)
		}
	}
	entries, err := os.ReadDir(shimsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(testShimNames) {
		t.Errorf("shims dir has %d entries, want %d (leftover temp file?)", len(entries), len(testShimNames))
	}
}

func TestInstaller_ReplacesStaleShims(t *testing.T) {
	// After a llamavm upgrade the source shim binary changes. Shims that
	// are already installed must pick up the new bytes, or a fix to the
	// shim never reaches them.
	src := writeFakeShim(t, "shim-v2")
	shimsDir := filepath.Join(t.TempDir(), "shims")
	if err := os.MkdirAll(shimsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := map[string]string{
		"llama-cli":    "shim-v1",              // same size, different bytes
		"llama-server": "an-older-longer-shim", // different size
	}
	for name, body := range stale {
		if err := os.WriteFile(filepath.Join(shimsDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	inst := &Installer{Source: func() (string, error) { return src, nil }}
	if err := inst.EnsureInstalled(shimsDir, testShimNames); err != nil {
		t.Fatalf("EnsureInstalled: %v", err)
	}
	for _, name := range testShimNames {
		got, err := os.ReadFile(filepath.Join(shimsDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(got) != "shim-v2" {
			t.Errorf("%s body = %q, want shim-v2", name, string(got))
		}
		fi, err := os.Stat(filepath.Join(shimsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o100 == 0 {
			t.Errorf("%s is not executable after replacement: mode=%v", name, fi.Mode())
		}
	}
	entries, err := os.ReadDir(shimsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(testShimNames) {
		t.Errorf("shims dir has %d entries, want %d (leftover temp file?)", len(entries), len(testShimNames))
	}
}

func TestInstaller_ComparesWholeFileNotJustTheStart(t *testing.T) {
	// A real shim binary is a few MB, so the comparison spans many reads.
	// A same-size shim that differs only in its last byte is still stale;
	// an identical one must be left in place.
	body := bytes.Repeat([]byte("llamavm-shim"), 20000) // 240 KB
	src := filepath.Join(t.TempDir(), "llamavm-shim")
	if err := os.WriteFile(src, body, 0o755); err != nil {
		t.Fatal(err)
	}
	shimsDir := filepath.Join(t.TempDir(), "shims")
	if err := os.MkdirAll(shimsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := append([]byte(nil), body...)
	stale[len(stale)-1] ^= 0xff
	stalePath := filepath.Join(shimsDir, "llama-cli")
	samePath := filepath.Join(shimsDir, "llama-server")
	if err := os.WriteFile(stalePath, stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(samePath, body, 0o755); err != nil {
		t.Fatal(err)
	}
	sameBefore, err := os.Stat(samePath)
	if err != nil {
		t.Fatal(err)
	}

	inst := &Installer{Source: func() (string, error) { return src, nil }}
	if err := inst.EnsureInstalled(shimsDir, []string{"llama-cli", "llama-server"}); err != nil {
		t.Fatalf("EnsureInstalled: %v", err)
	}
	got, err := os.ReadFile(stalePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Error("shim differing only in its last byte was not replaced")
	}
	sameAfter, err := os.Stat(samePath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(sameBefore, sameAfter) {
		t.Error("identical multi-chunk shim was rewritten")
	}
}

func TestInstaller_LeavesShimsOutsideNamesAlone(t *testing.T) {
	// Only the requested names are reconciled; a stale shim for a tool
	// that only another installed version ships is not this call's job.
	src := writeFakeShim(t, "shim-v2")
	shimsDir := filepath.Join(t.TempDir(), "shims")
	if err := os.MkdirAll(shimsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(shimsDir, "llama-other")
	if err := os.WriteFile(other, []byte("shim-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	inst := &Installer{Source: func() (string, error) { return src, nil }}
	if err := inst.EnsureInstalled(shimsDir, testShimNames); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(other)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "shim-v1" {
		t.Errorf("llama-other body = %q, want it untouched", string(got))
	}
}

func TestInstaller_SourceErrorPropagates(t *testing.T) {
	inst := &Installer{Source: func() (string, error) { return "", errors.New("no shim source") }}
	err := inst.EnsureInstalled(filepath.Join(t.TempDir(), "shims"), testShimNames)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestInstaller_CreatesShimsDir(t *testing.T) {
	src := writeFakeShim(t, "v1")
	root := t.TempDir()
	shimsDir := filepath.Join(root, "deep", "shims")
	inst := &Installer{Source: func() (string, error) { return src, nil }}
	if err := inst.EnsureInstalled(shimsDir, testShimNames); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(shimsDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("expected shimsDir to be created, stat err=%v isDir=%v", err, fi != nil && fi.IsDir())
	}
}

func TestInstaller_StatExistingIsNotAnError(t *testing.T) {
	src := writeFakeShim(t, "v1")
	shimsDir := filepath.Join(t.TempDir(), "shims")
	if err := os.MkdirAll(shimsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shimsDir, "llama-cli"), []byte("pre-existing"), 0o755); err != nil {
		t.Fatal(err)
	}
	inst := &Installer{Source: func() (string, error) { return src, nil }}
	if err := inst.EnsureInstalled(shimsDir, testShimNames); err != nil {
		if errors.Is(err, fs.ErrExist) {
			t.Fatalf("EnsureInstalled returned fs.ErrExist on pre-existing shim: %v", err)
		}
		t.Fatalf("EnsureInstalled: %v", err)
	}
}

func TestInstaller_EmptyNamesListIsNoop(t *testing.T) {
	// Defensive: if no names are provided (shouldn't happen in practice
	// since discovery errors on empty), Source is never called and no
	// shims are created.
	inst := &Installer{Source: func() (string, error) {
		t.Fatal("Source must not be called when names is empty")
		return "", nil
	}}
	shimsDir := filepath.Join(t.TempDir(), "shims")
	if err := inst.EnsureInstalled(shimsDir, nil); err != nil {
		t.Fatalf("EnsureInstalled with nil names: %v", err)
	}
	entries, _ := os.ReadDir(shimsDir)
	if len(entries) != 0 {
		t.Fatalf("expected shims dir to be empty; got %d entries", len(entries))
	}
}
