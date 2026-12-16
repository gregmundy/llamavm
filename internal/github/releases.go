// Package github is a tiny REST client for the llama.cpp releases endpoint.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"time"
)

const defaultBaseURL = "https://api.github.com"

// Sentinel errors.
var (
	ErrTagNotFound = errors.New("tag not found")
	ErrRateLimited = errors.New("github rate limited")
)

// Client queries the public llama.cpp release endpoints.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Token   string // optional; falls back to GITHUB_TOKEN env at New()
}

// New returns a Client with sensible defaults.
func New() *Client {
	return &Client{
		BaseURL: defaultBaseURL,
		HTTP:    &http.Client{Timeout: 15 * time.Second},
		Token:   os.Getenv("GITHUB_TOKEN"),
	}
}

// Release contains the metadata needed for channel selection.
type Release struct {
	Draft       *bool           `json:"draft"`
	Prerelease  *bool           `json:"prerelease"`
	PublishedAt json.RawMessage `json:"published_at"`
	TagName     string          `json:"tag_name"`
}

func (r Release) Channel() string {
	if r.Draft == nil || *r.Draft || r.Prerelease == nil {
		return "unknown"
	}
	if *r.Prerelease {
		return "nightly"
	}
	return "stable"
}

// Latest uses GitHub's designated stable release.
func (c *Client) Latest(ctx context.Context) (string, error) {
	url := c.BaseURL + "/repos/ggml-org/llama.cpp/releases/latest"
	body, err := c.get(ctx, url)
	if err != nil {
		return "", err
	}
	// The latest endpoint also supports historical tag-only responses.
	var r struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("decode latest: %w", err)
	}
	if r.Draft || r.Prerelease {
		return "", fmt.Errorf("github: latest is a draft or prerelease")
	}
	if r.TagName == "" {
		return "", fmt.Errorf("github: empty tag_name in response")
	}
	return r.TagName, nil
}

// ListReleases returns tags in GitHub order.
func (c *Client) ListReleases(ctx context.Context, limit int, all bool) ([]string, error) {
	rels, err := c.Releases(ctx, "all", limit, all)
	if err != nil {
		return nil, err
	}
	var tags []string
	for _, r := range rels {
		tags = append(tags, r.TagName)
	}
	return tags, nil
}

// Releases applies the limit after filtering. Use full pages when searching
// for a specific channel, since many releases may be skipped.
func (c *Client) Releases(ctx context.Context, channel string, limit int, all bool) ([]Release, error) {
	const maxPerPage = 100
	perPage := maxPerPage
	if channel == "all" && !all && limit < perPage {
		perPage = limit
	}
	var matches []Release
	for page := 1; ; page++ {
		url := fmt.Sprintf("%s/repos/ggml-org/llama.cpp/releases?per_page=%d&page=%d",
			c.BaseURL, perPage, page)
		body, err := c.get(ctx, url)
		if err != nil {
			return nil, err
		}
		var rels []Release
		if err := json.Unmarshal(body, &rels); err != nil {
			return nil, fmt.Errorf("decode releases page %d: %w", page, err)
		}
		if rels == nil {
			return nil, fmt.Errorf("decode releases page %d: expected array, got null", page)
		}
		for _, r := range rels {
			if (r.Draft != nil && *r.Draft) || r.TagName == "" || (channel != "all" && r.Channel() != channel) {
				continue
			}
			matches = append(matches, r)
			if !all && len(matches) >= limit {
				return matches, nil
			}
		}
		// Short page signals last page (GitHub fills full pages while
		// more results remain).
		if len(rels) < perPage {
			return matches, nil
		}
	}
}

// TagExists returns nil if the tag exists, ErrTagNotFound on 404,
// ErrRateLimited when GitHub reports the request as rate-limited, or another
// error for other failures.
func (c *Client) TagExists(ctx context.Context, tag string) error {
	url := c.BaseURL + "/repos/ggml-org/llama.cpp/releases/tags/" + neturl.PathEscape(tag)
	_, err := c.get(ctx, url)
	return err
}

func (c *Client) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	switch resp.StatusCode {
	case http.StatusOK:
		return body, nil
	case http.StatusNotFound:
		return nil, ErrTagNotFound
	case http.StatusForbidden, http.StatusTooManyRequests:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return nil, ErrRateLimited
		}
		return nil, fmt.Errorf("github %d: %s", resp.StatusCode, body)
	default:
		return nil, fmt.Errorf("github %d: %s", resp.StatusCode, body)
	}
}
