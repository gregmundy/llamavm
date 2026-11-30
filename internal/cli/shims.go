package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// shimNames returns the sorted llama-* entries in shimsDir. Other entries
// are ignored: llamavm never created them. A missing dir yields no names.
func shimNames(shimsDir string) ([]string, error) {
	entries, err := os.ReadDir(shimsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read shims dir: %w", err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), llamaBinaryPrefix) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// versionProvides reports whether the installed version tag ships the
// llama-* binary name.
func versionProvides(store Store, tag, name string) bool {
	_, err := os.Stat(filepath.Join(store.VersionDir(tag), "bin", name))
	return err == nil
}

// shimProviders returns the installed tags (in store.List order) that ship
// name. An empty result means the shim is an orphan: it cannot resolve
// under any installed version.
func shimProviders(store Store, tags []string, name string) []string {
	var providers []string
	for _, tag := range tags {
		if versionProvides(store, tag, name) {
			providers = append(providers, tag)
		}
	}
	return providers
}

// orphanShims returns the llama-* shims that no installed version provides.
func orphanShims(store Store) ([]string, error) {
	names, err := shimNames(store.ShimsDir())
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, nil
	}
	tags, err := store.List()
	if err != nil {
		return nil, fmt.Errorf("list installed: %w", err)
	}
	var orphans []string
	for _, name := range names {
		if len(shimProviders(store, tags, name)) == 0 {
			orphans = append(orphans, name)
		}
	}
	return orphans, nil
}

// cleanupOrphanedShims removes every llama-* shim that no installed version
// provides and returns the names it removed. A shim backed by at least one
// install is kept, even if the active version lacks it, so switching to
// that version with `llamavm use` keeps working. A failed remove is
// reported as a warning and does not stop the pass.
func cleanupOrphanedShims(deps *Deps) ([]string, error) {
	orphans, err := orphanShims(deps.Store)
	if err != nil {
		return nil, err
	}
	shimsDir := deps.Store.ShimsDir()
	var removed []string
	for _, name := range orphans {
		if err := os.Remove(filepath.Join(shimsDir, name)); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(deps.Stderr, "llamavm: warning: remove orphan shim %s: %v\n", name, err)
			continue
		}
		removed = append(removed, name)
	}
	return removed, nil
}
