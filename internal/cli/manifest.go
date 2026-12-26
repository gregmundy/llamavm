package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/gregmundy/llamavm/internal/manifest"
)

const defaultProbeTimeout = 10 * time.Second

func newManifestCmd(deps *Deps) *cobra.Command {
	var asJSON bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "manifest [version]",
		Short: "Describe what an installed llama.cpp version can do",
		Long: "Reports the executables an installed version ships, whether to launch " +
			"its server as `llama serve` (unified) or `llama-server` (legacy), which " +
			"server options it accepts, and its version output. Without arguments it " +
			"describes the active version.\n\n" +
			"The manifest is computed on every run from the version directory and " +
			"bounded `--help` / `--version` probes (no model loading, network or " +
			"inference), so it is never stale. Each capability is present, absent " +
			"or unknown; a probe that fails, times out or prints something " +
			"unrecognized yields unknown, never absent.\n\n" +
			"Use --json for the machine-readable form (see README).",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout <= 0 {
				return fmt.Errorf("--timeout must be positive, got %s: %w", timeout, ErrUserError)
			}
			tag, _, err := resolveInfoTarget(deps, args)
			if err != nil {
				return err
			}
			if !deps.Store.IsInstalled(tag) {
				return fmt.Errorf("%s is not installed; run 'llamavm install %s' first: %w", tag, tag, ErrUserError)
			}
			versionDir := deps.Store.VersionDir(tag)
			sha := readBuildSHA(cmd.Context(), deps, versionDir)
			if sha == "(unknown)" {
				sha = ""
			}
			m, err := manifest.Build(cmd.Context(),
				manifest.Input{Tag: tag, Dir: versionDir, SourceCommit: sha},
				deps.Prober,
				manifest.Options{Timeout: timeout, Now: deps.Now})
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(deps.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(m)
			}
			printManifest(deps, m)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the manifest as JSON")
	cmd.Flags().DurationVar(&timeout, "timeout", defaultProbeTimeout, "time limit for each probe")
	return cmd
}

func printManifest(deps *Deps, m manifest.Manifest) {
	w := deps.Stdout
	fmt.Fprintf(w, "Tag:          %s\n", m.Tag)
	fmt.Fprintf(w, "Path:         %s\n", m.VersionDir)
	if m.SourceCommit != nil {
		fmt.Fprintf(w, "Commit:       %s (source tree)\n", *m.SourceCommit)
	} else {
		fmt.Fprintf(w, "Commit:       (unknown)\n")
	}

	switch {
	case m.Version.Info != nil:
		v := m.Version.Info
		var detail []string
		if v.Build != "" {
			detail = append(detail, "build "+v.Build)
		}
		if v.Commit != "" {
			detail = append(detail, "commit "+v.Commit)
		}
		line := v.Version
		if len(detail) > 0 {
			line += " (" + strings.Join(detail, ", ") + ")"
		}
		fmt.Fprintf(w, "Version:      %s\n", line)
		if v.Compiler != "" {
			fmt.Fprintf(w, "Built with:   %s for %s\n", v.Compiler, v.Target)
		}
	case m.Version.Probe != nil:
		fmt.Fprintf(w, "Version:      (unknown: %s)\n", m.Version.Probe.Status)
	default:
		fmt.Fprintf(w, "Version:      (unknown: no executable to ask)\n")
	}

	fmt.Fprintf(w, "Executables:  %d (unified llama: %s)\n", len(m.Executables.Names), m.Executables.Unified)
	if m.Server.Probe == nil {
		fmt.Fprintf(w, "Server:       none installed\n")
	} else {
		fmt.Fprintf(w, "Server:       %s: %s (help: %s)\n",
			m.Server.Entrypoint, strings.Join(m.Server.Command, " "), m.Server.Probe.Status)
	}
	fmt.Fprintln(w, "Server flags:")
	for _, f := range manifest.TrackedServerFlags {
		fmt.Fprintf(w, "  %-21s %s\n", f, m.Server.Flags[f])
	}

	var problems []manifest.ProbeRecord
	for _, p := range m.Probes {
		if p.Status != manifest.ProbeOK {
			problems = append(problems, p)
		}
	}
	if len(problems) > 0 {
		fmt.Fprintln(w, "Probe problems:")
		for _, p := range problems {
			argv := append([]string{filepath.Base(p.Command[0])}, p.Command[1:]...)
			line := fmt.Sprintf("  %s: %s", strings.Join(argv, " "), p.Status)
			if p.Error != "" {
				line += ": " + p.Error
			}
			fmt.Fprintln(w, line)
		}
	}
}
