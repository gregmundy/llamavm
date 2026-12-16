package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
)

func newListRemoteCmd(deps *Deps) *cobra.Command {
	var limit int
	var all bool
	cmd := &cobra.Command{
		Use:   "list-remote",
		Short: "Show available llama.cpp release tags from GitHub (most recent first)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			channel, err := channelOption(cmd, "")
			if err != nil {
				return err
			}
			return runListRemote(cmd.Context(), deps, limit, all, channel)
		},
	}
	cmd.Flags().String("channel", "", "filter releases by stable, nightly or all (default all)")
	cmd.Flags().IntVar(&limit, "limit", 30, "number of tags to show (ignored with --all)")
	cmd.Flags().BoolVar(&all, "all", false, "list every release tag (potentially hundreds)")
	return cmd
}

func runListRemote(ctx context.Context, deps *Deps, limit int, all bool, channel string) error {
	if limit < 1 && !all {
		return fmt.Errorf("--limit must be >= 1: %w", ErrUserError)
	}
	rels, err := remoteReleases(ctx, deps, channel, limit, all)
	if err != nil {
		return err
	}
	for _, r := range rels {
		fmt.Fprintf(deps.Stdout, "%s (%s)\n", r.TagName, r.Channel())
	}
	return nil
}
