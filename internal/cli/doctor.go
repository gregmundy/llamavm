package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

func newDoctorCmd(deps *Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose llamavm environment configuration",
		Long: "Verifies installation directory, shims, PATH, installed versions, " +
			"active version, and required toolchain (cmake, git, Xcode CLT). " +
			"Prints one line per check; exits non-zero if any check fails.",
		Args: cobra.NoArgs,
		// Doctor already prints a per-check transcript and a FAIL summary to
		// stdout; cobra's default `Error: ...` line on RunE failure would just
		// duplicate that on stderr, so silence it. Exit code still flows via
		// ErrUserError → main.go → os.Exit(2).
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDoctor(cmd.Context(), deps)
		},
	}
}

// runDoctor executes the eight PRD §3.11 checks in order and prints one
// pass/fail line per check. Returns an ErrUserError-wrapped error when any
// check fails so main.go maps to exit code 2.
func runDoctor(ctx context.Context, deps *Deps) error {
	checks := allDoctorChecks()
	failed := 0
	for _, c := range checks {
		res := c.evaluate(ctx, deps)
		if !res.ok {
			fmt.Fprintf(deps.Stdout, "✗ %s: %s\n", c.label, res.remediation)
			failed++
			continue
		}
		fmt.Fprintf(deps.Stdout, "✓ %s\n", c.label)
		if res.note != "" {
			fmt.Fprintf(deps.Stdout, "  note: %s\n", res.note)
		}
	}
	if failed > 0 {
		fmt.Fprintln(deps.Stdout, "FAIL")
		return fmt.Errorf("doctor: %d check(s) failed: %w", failed, ErrUserError)
	}
	fmt.Fprintln(deps.Stdout, "OK")
	return nil
}

// allDoctorChecks returns the ordered list of PRD §3.11 checks. Tasks 3–5
// progressively populate this slice; the empty starter form here just lets
// `llamavm doctor` parse and report OK while the implementation is wired up.
func allDoctorChecks() []doctorCheck {
	return []doctorCheck{
		checkRootDir(),
		checkShimFiles(),
		checkShimsOnPATH(),
		checkAtLeastOneVersion(),
		checkActiveVersionResolves(),
		checkLookPath("cmake", "brew install cmake"),
		checkLookPath("git", "install git via Xcode CLT or 'brew install git'"),
		checkXcodeCLT(),
	}
}

// doctorCheck pairs a human-readable label and remediation hint with the
// predicate that determines pass/fail. run returns true on pass.
//
// A check whose remedy depends on what it finds, or that can pass with a
// caveat, sets diagnose instead of run and remediation.
type doctorCheck struct {
	label       string
	remediation string
	run         func(ctx context.Context, deps *Deps) bool
	diagnose    func(ctx context.Context, deps *Deps) doctorResult
}

// doctorResult is the outcome of one check. remediation is printed when ok
// is false; note is printed under a passing check.
type doctorResult struct {
	ok          bool
	remediation string
	note        string
}

func (c doctorCheck) evaluate(ctx context.Context, deps *Deps) doctorResult {
	if c.diagnose != nil {
		return c.diagnose(ctx, deps)
	}
	return doctorResult{ok: c.run(ctx, deps), remediation: c.remediation}
}

func checkRootDir() doctorCheck {
	return doctorCheck{
		label:       "~/.llamavm directory exists",
		remediation: "run 'llamavm install <version>' to create it",
		run: func(_ context.Context, deps *Deps) bool {
			// Root is the parent of the shims dir by convention (Store layout).
			root := filepath.Dir(deps.Store.ShimsDir())
			info, err := os.Stat(root)
			return err == nil && info.IsDir()
		},
	}
}

// checkShimFiles verifies that every llama and llama-* shim can resolve
// under some installed version. It separates two situations the shim layer produces:
//
//   - Orphans: no installed version provides the binary, so the shim fails
//     whatever version is active. This fails the check and names them.
//   - Version skew: another installed version provides the binary but the
//     active one doesn't. The shim works after `llamavm use`, so this is a
//     note on a passing check.
func checkShimFiles() doctorCheck {
	return doctorCheck{
		label: "every ~/.llamavm/shims/llama and llama-* shim resolves to a binary in an installed version",
		diagnose: func(_ context.Context, deps *Deps) doctorResult {
			names, err := shimNames(deps.Store.ShimsDir())
			if err != nil {
				return doctorResult{remediation: err.Error()}
			}
			tags, err := deps.Store.List()
			if err != nil {
				return doctorResult{remediation: err.Error()}
			}
			if len(tags) == 0 {
				// Any shim present is an orphan. Install creates shims and
				// prunes orphans, so it is the one remedy needed.
				return doctorResult{remediation: "no version is installed, so no shim can resolve; run 'llamavm install latest'"}
			}
			// Need at least one llama tool shim to consider this check passing.
			// Installing an already-installed version is a no-op, so the
			// remedy has to say so.
			if len(names) == 0 {
				return doctorResult{remediation: "no shims found; run 'llamavm install <version>' (an already-installed version works too: it reinstalls the shims without rebuilding)"}
			}

			// Skew is judged against ~/.llamavm/current. Without a usable
			// active version there is nothing to compare; checks #4 and #5
			// report that state directly.
			active, _ := deps.Store.Active()
			if !deps.Store.IsInstalled(active) {
				active = ""
			}
			var orphans, skewed []string
			for _, name := range names {
				providers := shimProviders(deps.Store, tags, name)
				switch {
				case len(providers) == 0:
					orphans = append(orphans, name)
				case active != "" && !versionProvides(deps.Store, active, name):
					skewed = append(skewed, fmt.Sprintf("%s (in %s)", name, strings.Join(providers, ", ")))
				}
			}
			if len(orphans) > 0 {
				return doctorResult{remediation: fmt.Sprintf(
					"no installed version provides %s; run 'llamavm install <an installed tag>' to prune them, or remove with: rm %s",
					strings.Join(orphans, ", "), shimPathsForRm(orphans))}
			}
			res := doctorResult{ok: true}
			if len(skewed) > 0 {
				res.note = fmt.Sprintf("not in the active version %s, but provided by another installed version: %s",
					active, strings.Join(skewed, "; "))
			}
			return res
		},
	}
}

// shimPathsForRm renders names as arguments to rm, using the same
// ~/.llamavm/shims spelling as the check labels.
func shimPathsForRm(names []string) string {
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = "~/.llamavm/shims/" + name
	}
	return strings.Join(paths, " ")
}

func checkShimsOnPATH() doctorCheck {
	return doctorCheck{
		label:       "~/.llamavm/shims is on PATH",
		remediation: `add to your shell rc: export PATH="$HOME/.llamavm/shims:$PATH"`,
		run: func(_ context.Context, deps *Deps) bool {
			want := filepath.Clean(deps.Store.ShimsDir())
			for _, p := range filepath.SplitList(deps.Getenv("PATH")) {
				if filepath.Clean(p) == want {
					return true
				}
			}
			return false
		},
	}
}

func checkAtLeastOneVersion() doctorCheck {
	return doctorCheck{
		label:       "at least one version is installed",
		remediation: "run 'llamavm install latest'",
		run: func(_ context.Context, deps *Deps) bool {
			tags, err := deps.Store.List()
			return err == nil && len(tags) > 0
		},
	}
}

func checkActiveVersionResolves() doctorCheck {
	return doctorCheck{
		label:       "active version resolves to an installed tag",
		remediation: "run 'llamavm use <version>' or pin one with 'llamavm pin <version>'",
		run: func(_ context.Context, deps *Deps) bool {
			cwd, err := deps.Getwd()
			if err != nil {
				cwd = ""
			}
			tag, err := deps.Resolver.Resolve(cwd)
			if err != nil {
				return false
			}
			tags, err := deps.Store.List()
			if err != nil {
				return false
			}
			for _, t := range tags {
				if t == tag {
					return true
				}
			}
			return false
		},
	}
}

func checkLookPath(binary, remediation string) doctorCheck {
	return doctorCheck{
		label:       binary + " is on PATH",
		remediation: remediation,
		run: func(_ context.Context, deps *Deps) bool {
			_, err := deps.LookPath(binary)
			return err == nil
		},
	}
}

func checkXcodeCLT() doctorCheck {
	return doctorCheck{
		label:       "Xcode Command Line Tools are installed",
		remediation: "run 'xcode-select --install'",
		run: func(ctx context.Context, deps *Deps) bool {
			out, err := deps.XcodeSelectPath(ctx)
			return err == nil && out != ""
		},
	}
}
