package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	gh "github.com/gregmundy/llamavm/internal/github"
	"github.com/spf13/cobra"
)

func channelOption(cmd *cobra.Command, tag string) (string, error) {
	if !cmd.Flags().Changed("channel") {
		return "", nil
	}
	channel, _ := cmd.Flags().GetString("channel")
	choices := "stable or nightly"
	if cmd.Name() == "list-remote" {
		choices = "stable, nightly or all"
		if channel == "all" {
			return channel, nil
		}
	} else if tag != "latest" {
		return "", fmt.Errorf("--channel requires latest: %w", ErrUserError)
	}
	if channel != "stable" && channel != "nightly" {
		return "", fmt.Errorf("invalid --channel %q; expected %s: %w", channel, choices, ErrUserError)
	}
	return channel, nil
}

func remoteReleases(ctx context.Context, deps *Deps, channel string, limit int, all bool) ([]gh.Release, error) {
	filter := channel
	if filter == "" {
		filter = "all"
	}
	rels, err := deps.GitHub.Releases(ctx, filter, limit, all)
	if errors.Is(err, gh.ErrRateLimited) {
		return nil, fmt.Errorf("github rate limited; set GITHUB_TOKEN to raise the limit: %w", ErrUserError)
	}
	if err != nil {
		return nil, fmt.Errorf("list releases: %w", err)
	}
	if len(rels) == 0 && channel != "" {
		return nil, fmt.Errorf("no releases found for --channel %s: %w", channel, ErrUserError)
	}
	return rels, nil
}

func latestRemote(ctx context.Context, deps *Deps, channel string) (string, error) {
	if channel == "" {
		return deps.GitHub.Latest(ctx)
	}
	// GitHub's list order can differ from publication order. Scan all
	// nightly candidates before deciding, even after a matching page.
	rels, err := remoteReleases(ctx, deps, channel, 1, channel == "nightly")
	if err != nil {
		return "", err
	}
	if channel == "stable" {
		return rels[0].TagName, nil
	}
	var best string
	var bestTime time.Time
	for _, r := range rels {
		var published time.Time
		if parseLlamaTag(r.TagName).kind != tagBuild || json.Unmarshal(r.PublishedAt, &published) != nil || published.IsZero() {
			continue
		}
		if published.After(bestTime) || (published.Equal(bestTime) && tagLess(best, r.TagName)) {
			best, bestTime = r.TagName, published
		}
	}
	if best == "" {
		return "", fmt.Errorf("no published nightly builds found: %w", ErrUserError)
	}
	return best, nil
}
