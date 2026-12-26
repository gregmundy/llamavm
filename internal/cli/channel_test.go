package cli

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	gh "github.com/gregmundy/llamavm/internal/github"
)

type releaseTransport func(*http.Request) *http.Response

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func releaseFixture(t *testing.T, pages ...string) *gh.Client {
	page := 1
	transport := releaseTransport(func(r *http.Request) *http.Response {
		body := "{}"
		status := 200
		header := http.Header{}
		if !strings.Contains(r.URL.Path, "/releases/tags/") {
			if r.URL.Path != "/repos/ggml-org/llama.cpp/releases" || r.URL.Query().Get("page") != strconv.Itoa(page) || len(pages) == 0 {
				t.Fatalf("unexpected request %v", r.URL)
			}
			page++
			body, pages = pages[0], pages[1:]
			if body == "limited" {
				status = 429
				header.Set("X-RateLimit-Remaining", "0")
			}
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}
	})
	return &gh.Client{BaseURL: "https://fixture.invalid", HTTP: &http.Client{Transport: transport}}
}

const mixedReleases = `[
{"tag_name":"b99999","draft":true,"prerelease":true,"published_at":"2026-03-01T00:00:00Z"},
{"tag_name":"v2.0.0","draft":true},
{"tag_name":"b20000","draft":false,"prerelease":true,"published_at":"2026-01-01T00:00:00Z"},
{"tag_name":"v1.1.1","draft":false,"prerelease":false},
{"tag_name":"b9999","draft":false,"prerelease":true,"published_at":"2026-02-01T00:00:00Z"},
{"tag_name":"b10000","draft":false,"prerelease":true,"published_at":"2026-02-01T00:00:00Z"}
]`

func TestChannelInstall(t *testing.T) {
	for channel, want := range map[string]string{"nightly": "b10000", "stable": "v1.1.1"} {
		store := newRealPathStore(t)
		deps, _, _, _, _ := newInstallDeps(t, store)
		deps.GitHub = releaseFixture(t, mixedReleases)
		_, _, err := runRoot(t, deps, "install", "latest", "--channel", channel)
		if err != nil || !store.IsInstalled(want) {
			t.Errorf("%s want %s, err %v", channel, want, err)
		}
	}
}

func TestChannelUse(t *testing.T) {
	for channel, want := range map[string]string{"nightly": "b10000", "stable": "v1.10.0"} {
		s := &fakeStore{installed: []string{"b9999", "v1.9.0", "b10000", "v1.10.0", "v9.0.0-rc1"}}
		_, _, err := runRoot(t, &Deps{Store: s}, "use", "latest", "--channel", channel)
		if err != nil || s.active != want {
			t.Errorf("%s got %q, err %v", channel, s.active, err)
		}
	}
}

func TestChannelList(t *testing.T) {
	out, _, err := runRoot(t, &Deps{GitHub: releaseFixture(t, mixedReleases)}, "list-remote", "--channel", "all", "--all")
	if err != nil || out != "b20000 (nightly)\nv1.1.1 (stable)\nb9999 (nightly)\nb10000 (nightly)\n" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestChannelErrors(t *testing.T) {
	for _, args := range [][]string{
		{"install", "latest", "--channel", "all"},
		{"use", "b1", "--channel", "stable"},
		{"install", "b1", "--channel", "nightly"},
		{"list-remote", "--channel="},
		{"list-remote", "--channel", "bad"},
		{"use", "latest", "--channel", "nightly"},
		{"install", "latest", "--channel", "nightly"},
		{"list-remote", "--channel", "nightly"},
	} {
		_, _, err := runRoot(t, &Deps{Store: &fakeStore{installed: []string{"v1.0.0"}}, GitHub: releaseFixture(t, `[{"tag_name":"b123","draft":false,"prerelease":false}]`)}, args...)
		if !errors.Is(err, ErrUserError) {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestChannelPages(t *testing.T) {
	first := "[" + strings.Repeat(`{"tag_name":"b1","draft":false,"prerelease":true,"published_at":"2026-01-15T00:00:00Z"},`, 99) + `{"tag_name":"v3.0.0","draft":true}]`
	out, _, err := runRoot(t, &Deps{GitHub: releaseFixture(t, first, mixedReleases)}, "list-remote", "--channel", "stable", "--limit", "1")
	if err != nil || out != "v1.1.1 (stable)\n" {
		t.Fatalf("%q %v", out, err)
	}
	store := newRealPathStore(t)
	deps, _, _, _, _ := newInstallDeps(t, store)
	deps.GitHub = releaseFixture(t, first, mixedReleases)
	// Page 1 holds 99 nightlies, so the 100-nightly window continues onto
	// page 2 and stops at its first nightly (b20000, published before b1).
	_, _, err = runRoot(t, deps, "install", "latest", "--channel", "nightly")
	if err != nil || !store.IsInstalled("b1") || store.IsInstalled("b10000") {
		t.Fatalf("expected the newest build inside the window: %v", err)
	}
	deps.GitHub = releaseFixture(t, first, "limited")
	_, _, err = runRoot(t, deps, "install", "latest", "--channel", "nightly")
	if !errors.Is(err, ErrUserError) || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("rate limit: %v", err)
	}
}

func TestChannelNoFallback(t *testing.T) {
	for _, tc := range []struct{ channel, installed, page string }{
		{"stable", "b10000", `[{"tag_name":"v9.0.0","draft":false,"prerelease":true}]`},
		{"nightly", "v1.1.1", `[{"tag_name":"b10000","draft":false,"prerelease":true,"published_at":null}]`},
	} {
		s := &fakeStore{installed: []string{tc.installed}}
		for _, command := range []string{"use", "install"} {
			_, _, err := runRoot(t, &Deps{Store: s, GitHub: releaseFixture(t, tc.page)}, command, "latest", "--channel", tc.channel)
			if !errors.Is(err, ErrUserError) || !strings.Contains(err.Error(), tc.channel) || s.hasActive {
				t.Errorf("%s %s: active=%q err=%v", command, tc.channel, s.active, err)
			}
		}
	}
}

func TestChannelPublication(t *testing.T) {
	const invalid = `{"tag_name":"b9","draft":false,"prerelease":true,"published_at":"bad"},
	{"tag_name":"b8","draft":false,"prerelease":true,"published_at":42},
	{"tag_name":"b7","draft":false,"prerelease":true}`
	for _, extra := range []string{"", `,{"tag_name":"b2","draft":false,"prerelease":true,"published_at":"2026-01-01T00:00:00Z"}`} {
		deps := &Deps{GitHub: releaseFixture(t, "["+invalid+extra+"]")}
		got, err := latestRemote(t.Context(), deps, "nightly")
		if extra == "" {
			if got != "" || !errors.Is(err, ErrUserError) || !strings.Contains(err.Error(), "no published nightly") {
				t.Errorf("expected no published nightly, got %q, %v", got, err)
			}
		} else if got != "b2" || err != nil {
			t.Errorf("expected b2, got %q, %v", got, err)
		}
	}
}

// A full first page of nightlies must be enough: llama.cpp has ~90 pages of
// releases, and scanning them all exhausts the unauthenticated rate limit.
func TestChannelNightlyReadsOnePage(t *testing.T) {
	var rows []string
	for i := 0; i < 100; i++ {
		rows = append(rows, `{"tag_name":"b`+strconv.Itoa(20000-i)+`","draft":false,"prerelease":true,"published_at":"2026-01-01T00:`+strconv.Itoa(10+i%50)+`:00Z"}`)
	}
	page := "[" + strings.Join(rows, ",") + "]"
	store := newRealPathStore(t)
	deps, _, _, _, _ := newInstallDeps(t, store)
	deps.GitHub = releaseFixture(t, page) // a second page request fails the test
	if _, _, err := runRoot(t, deps, "install", "latest", "--channel", "nightly"); err != nil {
		t.Fatal(err)
	}
	if !store.IsInstalled("b19951") {
		t.Errorf("want b19951 (latest publish time, higher build wins the tie)")
	}
}
