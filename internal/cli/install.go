package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	gh "github.com/gregmundy/llamavm/internal/github"
	"github.com/gregmundy/llamavm/internal/version"
)

const llamaCppRepoURL = "https://github.com/ggml-org/llama.cpp.git"

// llamaBinaryPrefix is the namespace llamavm shims into PATH. Anything in
// build/bin that starts with this prefix and is executable gets a symlink
// in <version>/bin/ and a shim in ~/.llamavm/shims/. Other build artifacts
// (test runners, ggml utilities) are left alone.
const llamaBinaryPrefix = "llama-"

var validTagRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func newInstallCmd(deps *Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install <version>",
		Short: "Build and install a llama.cpp version from source",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			channel, err := channelOption(cmd, args[0])
			if err != nil {
				return err
			}
			return runInstall(cmd.Context(), deps, args[0], channel)
		},
	}
	cmd.Flags().String("channel", "", "select stable or nightly with latest")
	return cmd
}

func runInstall(ctx context.Context, deps *Deps, requested, channel string) error {
	tag := requested
	if tag == "latest" {
		resolved, err := latestRemote(ctx, deps, channel)
		if err != nil {
			return fmt.Errorf("resolve latest: %w", err)
		}
		tag = resolved
	}

	if !validTagRe.MatchString(tag) {
		return fmt.Errorf("invalid version format %q: %w", tag, ErrUserError)
	}

	if deps.Store.IsInstalled(tag) {
		fmt.Fprintf(deps.Stdout, "%s is already installed\n", tag)
		// Still leave a working setup behind: `install` is what doctor
		// and the shim's own error point at. No network, no rebuild.
		names, err := shimNames(filepath.Join(deps.Store.VersionDir(tag), "bin"))
		if err != nil {
			return fmt.Errorf("list %s binaries: %w", tag, err)
		}
		if len(names) > 0 {
			if err := deps.ShimInstaller.EnsureInstalled(deps.Store.ShimsDir(), names); err != nil {
				return fmt.Errorf("install shims: %w", err)
			}
		}
		return settleShimsAndActive(deps, tag)
	}

	if err := deps.GitHub.TagExists(ctx, tag); err != nil {
		if errors.Is(err, gh.ErrTagNotFound) {
			return fmt.Errorf("version %s not found upstream: %w", tag, ErrUserError)
		}
		return fmt.Errorf("validate %s: %w", tag, err)
	}

	if !deps.Platform.IsAppleSilicon() {
		return fmt.Errorf("llamavm v1 requires Apple Silicon (darwin/arm64): %w", ErrUserError)
	}

	staging := deps.Store.StagingDir(tag)
	source := filepath.Join(staging, "source")
	// Ensure no leftover from a previous failure.
	if err := deps.Store.RemoveStaging(tag); err != nil {
		return fmt.Errorf("clean staging: %w", err)
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return fmt.Errorf("create staging: %w", err)
	}

	var buildLog bytes.Buffer
	start := time.Now()
	fmt.Fprintf(deps.Stdout, "Installing %s...\n", tag)

	cleanup := func(phase string, runErr error) error {
		logPath, logErr := writeFailureLog(deps, tag, &buildLog)
		_ = deps.Store.RemoveStaging(tag)
		if logErr != nil {
			return fmt.Errorf("%s failed: %w (also failed to write log: %v)", phase, runErr, logErr)
		}
		return fmt.Errorf("%s failed: %w (build log: %s)", phase, runErr, logPath)
	}

	// git clone --depth 1 --branch <tag> <repo> <source>
	cloneArgs := []string{"clone", "--depth", "1", "--branch", tag, llamaCppRepoURL, source}
	if err := deps.Git.Run(ctx, "git", cloneArgs, "", &buildLog, &buildLog); err != nil {
		return cleanup("git clone", err)
	}

	if err := deps.Builder.Build(ctx, source, &buildLog); err != nil {
		return cleanup("build", err)
	}

	binDir := filepath.Join(source, "build", "bin")
	if err := relocateRpaths(ctx, deps.Git, binDir, &buildLog); err != nil {
		return cleanup("relocate rpaths", err)
	}

	discovered, err := discoverLlamaBinaries(binDir)
	if err != nil {
		return cleanup("discover binaries", err)
	}

	if err := symlinkBinaries(staging, source, discovered); err != nil {
		return cleanup("link binaries", err)
	}

	if err := deps.Store.PromoteStaging(tag); err != nil {
		return cleanup("promote staging", err)
	}

	if err := deps.ShimInstaller.EnsureInstalled(deps.Store.ShimsDir(), discovered); err != nil {
		return fmt.Errorf("install shims: %w", err)
	}

	elapsed := time.Since(start).Round(time.Second)
	fmt.Fprintf(deps.Stdout, "Installed %s in %s with %s\n", tag, elapsed, summarizeShims(discovered))
	return settleShimsAndActive(deps, tag)
}

// settleShimsAndActive finishes an install of tag, fresh or repeated:
// it prunes shims no installed version provides and makes tag active
// when nothing usable is, printing a line for each thing it changed.
func settleShimsAndActive(deps *Deps, tag string) error {
	// Typically tools an older build shipped and upstream has since
	// dropped. Non-fatal: the install itself succeeded.
	pruned, err := cleanupOrphanedShims(deps)
	if err != nil {
		fmt.Fprintf(deps.Stderr, "llamavm: warning: cleaning up shims: %v\n", err)
	}

	// Activate tag when nothing usable is active: either no active
	// version is set, or ~/.llamavm/current names a tag that is not
	// installed (a removed or never-finished build). An installed active
	// version is left alone.
	dangling := ""
	active, err := deps.Store.Active()
	switch {
	case errors.Is(err, version.ErrNoActiveVersion):
		if err := deps.Store.SetActive(tag); err != nil {
			return fmt.Errorf("set active: %w", err)
		}
	case err != nil:
		return fmt.Errorf("read active: %w", err)
	case !deps.Store.IsInstalled(active):
		if err := deps.Store.SetActive(tag); err != nil {
			return fmt.Errorf("set active: %w", err)
		}
		dangling = active
	}

	if len(pruned) > 0 {
		fmt.Fprintf(deps.Stdout, "Pruned shims that no installed version provides: %s\n", strings.Join(pruned, ", "))
	}
	if dangling != "" {
		fmt.Fprintf(deps.Stdout, "Active version was %s (not installed); now %s\n", dangling, tag)
	}
	return nil
}

// discoverLlamaBinaries returns the names (sorted) of all executable
// regular-file build artifacts in buildBinDir whose filename starts with
// llamaBinaryPrefix. Symlinks are skipped: cmake produces lib*.dylib
// symlink chains in this dir; we only want the underlying tool binaries.
//
// Returns an error when buildBinDir is missing (build problem) or when no
// matching binaries are found (the build succeeded but produced nothing
// useful).
func discoverLlamaBinaries(buildBinDir string) ([]string, error) {
	entries, err := os.ReadDir(buildBinDir)
	if err != nil {
		return nil, fmt.Errorf("read build/bin: %w", err)
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, llamaBinaryPrefix) {
			continue
		}
		// Regular files only — skip directories and symlinks.
		if e.Type()&(os.ModeDir|os.ModeSymlink) != 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.Mode()&0o111 == 0 {
			continue // not executable
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no %s* executables found in %s — the build succeeded but produced nothing usable", llamaBinaryPrefix, buildBinDir)
	}
	sort.Strings(names)
	return names, nil
}

// summarizeShims returns a one-line "with N shims: a, b, c, …" suffix
// suitable for the install completion line. Truncates to first 5 plus a
// "(... K more)" note to keep the line readable when llama.cpp ships a
// dozen+ tools.
func summarizeShims(names []string) string {
	const head = 5
	if len(names) <= head {
		return fmt.Sprintf("%d shims: %s", len(names), strings.Join(names, ", "))
	}
	return fmt.Sprintf("%d shims: %s (... %d more)",
		len(names), strings.Join(names[:head], ", "), len(names)-head)
}

// relocateRpaths rewrites every Mach-O LC_RPATH that points at binDir
// (the absolute build-output dir) to @loader_path, so binaries and dylibs
// find each other relative to their own location after the staging→final
// dir rename. CMAKE_BUILD_RPATH_USE_ORIGIN=ON is set in builder.go but
// llama.cpp's CMakeLists pins LC_RPATH to the build dir explicitly,
// overriding the cmake hint — hence this post-build pass via macOS's
// install_name_tool (already required as part of Xcode CLT).
//
// Touches all *.dylib files plus any executable starting with `llama-`.
// Other tools produced by the build (e.g. export-graph-ops) are left
// alone since they are not exposed via shims.
func relocateRpaths(ctx context.Context, runner CommandRunner, binDir string, logWriter io.Writer) error {
	entries, err := os.ReadDir(binDir)
	if err != nil {
		return fmt.Errorf("read build/bin: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			continue
		}
		// Skip symlinks: cmake produces a chain like
		//   libggml-base.dylib → libggml-base.0.dylib → libggml-base.0.10.2.dylib
		// where the first two are symlinks to the third. install_name_tool
		// dereferences them, so processing each name would call add_rpath
		// three times on the same underlying file and the second call fails
		// with "rpath already exists". Only touch the regular file.
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		if !shouldRelocate(name) {
			continue
		}
		path := filepath.Join(binDir, name)
		// Delete the absolute build-dir LC_RPATH then add @loader_path.
		// install_name_tool's exit codes don't distinguish "no such rpath"
		// from a real error, so on delete we tolerate failure (the file may
		// legitimately have no matching LC_RPATH, e.g. a dylib that didn't
		// link other dylibs) and let add proceed.
		_ = runner.Run(ctx, "install_name_tool",
			[]string{"-delete_rpath", binDir, path}, "", logWriter, logWriter)
		if err := runner.Run(ctx, "install_name_tool",
			[]string{"-add_rpath", "@loader_path", path}, "", logWriter, logWriter); err != nil {
			return fmt.Errorf("install_name_tool -add_rpath %s: %w", name, err)
		}
	}
	return nil
}

// shouldRelocate returns true for files we want to make position-independent:
// any dylib, plus any binary in the llama-* namespace.
func shouldRelocate(name string) bool {
	if filepath.Ext(name) == ".dylib" {
		return true
	}
	return strings.HasPrefix(name, llamaBinaryPrefix)
}

// symlinkBinaries creates staging/bin/<name> -> ../source/build/bin/<name>
// for each name in the discovered list. Targets are RELATIVE so the
// symlinks survive the staging→final dir rename in PromoteStaging — an
// absolute target would still spell `.staging-<tag>` after the parent's
// rename and dangle.
func symlinkBinaries(staging, source string, names []string) error {
	binDir := filepath.Join(staging, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return fmt.Errorf("create bin dir: %w", err)
	}
	for _, name := range names {
		absTarget := filepath.Join(source, "build", "bin", name)
		if _, err := os.Stat(absTarget); err != nil {
			return fmt.Errorf("missing built binary %s: %w", name, err)
		}
		link := filepath.Join(binDir, name)
		relTarget, err := filepath.Rel(binDir, absTarget)
		if err != nil {
			return fmt.Errorf("compute relative target for %s: %w", name, err)
		}
		if err := os.Symlink(relTarget, link); err != nil {
			return fmt.Errorf("symlink %s: %w", name, err)
		}
	}
	return nil
}

// writeFailureLog drains the in-memory build log into <logsDir>/<tag>-<ts>.log.
func writeFailureLog(deps *Deps, tag string, body io.Reader) (string, error) {
	now := time.Now().UTC()
	if deps.Now != nil {
		now = deps.Now().UTC()
	}
	ts := now.Format("20060102T150405")
	logsDir := deps.Store.LogsDir()
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(logsDir, fmt.Sprintf("%s-%s.log", tag, ts))
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(f, body); err != nil {
		return path, err
	}
	return path, nil
}
