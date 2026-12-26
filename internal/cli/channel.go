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

// nightlyWindow is how many recent nightlies latestRemote compares: one
// GitHub page when nearly every release is a nightly.
const nightlyWindow = 100

func latestRemote(ctx context.Context, deps *Deps, channel string) (string, error) {
	if channel == "" {
		return deps.GitHub.Latest(ctx)
	}
	limit := 1
	if channel == "nightly" {
		// GitHub lists releases newest-created first, but publication order
		// can differ slightly, so compare a window of recent nightlies.
		// Scanning every page (~90) would exhaust the unauthenticated rate
		// limit of 60 requests an hour.
		limit = nightlyWindow
	}
	rels, err := remoteReleases(ctx, deps, channel, limit, false)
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
