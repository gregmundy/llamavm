package shim

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Installer materializes shim binaries by copying a single source binary
// to ~/.llamavm/shims/<name> for each requested name.
type Installer struct {
	// Source returns the on-disk path of the llamavm-shim binary. Lazy
	// because the path is only needed when there is at least one name to
	// reconcile.
	Source func() (string, error)
}

// EnsureInstalled makes shimsDir/<name> a copy of the source shim binary
// for every name. It creates shimsDir if needed, writes missing shims, and
// replaces an existing shim whose bytes differ from the source, so a new
// llamavm-shim (after a llamavm upgrade) reaches shims that are already
// installed. A shim that already matches is not rewritten, which keeps the
// call idempotent. Shims outside names are left alone.
//
// The names argument is what the caller has discovered in the version's
// bin dir — typically every llama-* executable produced by the build.
func (i *Installer) EnsureInstalled(shimsDir string, names []string) error {
	if err := os.MkdirAll(shimsDir, 0o755); err != nil {
		return fmt.Errorf("create shims dir: %w", err)
	}
	if len(names) == 0 {
		return nil
	}
	src, err := i.Source()
	if err != nil {
		return fmt.Errorf("locate shim binary: %w", err)
	}
	for _, name := range names {
		dst := filepath.Join(shimsDir, name)
		current, err := sameContent(src, dst)
		if err != nil {
			return fmt.Errorf("compare shim %s: %w", name, err)
		}
		if current {
			continue
		}
		if err := installOne(src, dst); err != nil {
			return fmt.Errorf("install shim %s: %w", name, err)
		}
	}
	return nil
}

// sameContent reports whether dst is a regular file with the same bytes as
// src. Sizes are compared first so the common "different build" case costs
// two stats. A dst that is missing, not a regular file, or unreadable
// counts as different: installOne replaces it. Only a failure to read src
// is an error.
func sameContent(src, dst string) (bool, error) {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return false, err
	}
	dstInfo, err := os.Lstat(dst)
	if err != nil || !dstInfo.Mode().IsRegular() || dstInfo.Size() != srcInfo.Size() {
		return false, nil
	}

	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	out, err := os.Open(dst)
	if err != nil {
		return false, nil
	}
	defer out.Close()

	const chunk = 64 * 1024
	a, b := make([]byte, chunk), make([]byte, chunk)
	for {
		n, err := io.ReadFull(in, a)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return false, err
		}
		m, err := io.ReadFull(out, b)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return false, nil
		}
		if !bytes.Equal(a[:n], b[:m]) {
			return false, nil
		}
		if n < chunk {
			// Both files ended here: a short read on one side with a
			// longer read on the other fails the equality check above.
			return true, nil
		}
	}
}

// installOne copies src to dst atomically: write to a sibling temp file,
// chmod 0755, rename. Rename is atomic on the same filesystem.
func installOne(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".shim-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
