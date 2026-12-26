package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClient_Latest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/ggml-org/llama.cpp/releases/latest" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"tag_name":"b5489","name":"b5489"}`))
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	got, err := c.Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if got != "b5489" {
		t.Fatalf("Latest = %q, want b5489", got)
	}
}

func TestClient_ListReleases_Limit(t *testing.T) {
	// Server returns 100 tags but the client requests only 5; the URL's
	// per_page should equal the limit when limit < 100 so we don't waste
	// bandwidth fetching unused entries.
	var seenPerPage string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/ggml-org/llama.cpp/releases" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		seenPerPage = r.URL.Query().Get("per_page")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[
			{"tag_name":"b9010"},
			{"tag_name":"b9009"},
			{"tag_name":"b9008"},
			{"tag_name":"b9007"},
			{"tag_name":"b9006"}
		]`))
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	got, err := listTags(c, 5, false)
	if err != nil {
		t.Fatalf("ListReleases: %v", err)
	}
	want := []string{"b9010", "b9009", "b9008", "b9007", "b9006"}
	if len(got) != len(want) {
		t.Fatalf("got %d tags, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if seenPerPage != "5" {
		t.Errorf("per_page = %q, want %q (limit should bound page size)", seenPerPage, "5")
	}
}

func TestClient_ListReleases_Pagination(t *testing.T) {
	// --all collects across pages until a short page signals end-of-list.
	var seenPages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPages = append(seenPages, r.URL.Query().Get("page"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("page") {
		case "1":
			// Full page of 100 (use synthetic shortened representation).
			w.Write([]byte(`[` + repeatTag("b9010", 100) + `]`))
		case "2":
			// Short page (3 entries) → signals last page.
			w.Write([]byte(`[{"tag_name":"a1"},{"tag_name":"a2"},{"tag_name":"a3"}]`))
		default:
			t.Errorf("unexpected page %q", r.URL.Query().Get("page"))
		}
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	got, err := listTags(c, 0, true)
	if err != nil {
		t.Fatalf("ListReleases all: %v", err)
	}
	if len(got) != 103 {
		t.Fatalf("got %d tags, want 103 (100 + 3)", len(got))
	}
	if len(seenPages) != 2 || seenPages[0] != "1" || seenPages[1] != "2" {
		t.Errorf("pages requested = %v, want [1 2]", seenPages)
	}
}

// repeatTag emits n copies of a JSON release object joined by commas.
func repeatTag(tag string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		if i > 0 {
			out += ","
		}
		out += `{"tag_name":"` + tag + `"}`
	}
	return out
}

func TestClient_ListReleases_RateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	_, err := listTags(c, 30, false)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
}

func TestClient_Latest_BadStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	if _, err := c.Latest(context.Background()); err == nil {
		t.Fatal("expected error on 500")
	}
}

func TestClient_TagExists_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/ggml-org/llama.cpp/releases/tags/b5046" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"tag_name":"b5046"}`))
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	if err := c.TagExists(context.Background(), "b5046"); err != nil {
		t.Fatalf("TagExists: %v", err)
	}
}

func TestClient_TagExists_NotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	err := c.TagExists(context.Background(), "bogus")
	if !errors.Is(err, ErrTagNotFound) {
		t.Fatalf("TagExists = %v, want ErrTagNotFound", err)
	}
}

func TestClient_Latest_MalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	if _, err := c.Latest(context.Background()); err == nil {
		t.Fatal("expected decode error on malformed JSON")
	}
}

func TestClient_RateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	_, err := c.Latest(context.Background())
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("Latest = %v, want ErrRateLimited", err)
	}
}

func TestClient_TagExists_RateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	if err := c.TagExists(context.Background(), "b5046"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("TagExists = %v, want ErrRateLimited", err)
	}
}

func TestClient_Forbidden_NotRateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 403 without X-RateLimit-Remaining: 0 → must NOT be classified as ErrRateLimited.
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	_, err := c.Latest(context.Background())
	if err == nil {
		t.Fatal("expected error on 403")
	}
	if errors.Is(err, ErrRateLimited) {
		t.Fatalf("403 without remaining=0 should not be ErrRateLimited, got %v", err)
	}
}

func TestClient_TokenHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer testtoken" {
			t.Errorf("Authorization = %q, want Bearer testtoken", got)
		}
		w.Write([]byte(`{"tag_name":"b1"}`))
	}))
	defer srv.Close()

	c := New()
	c.BaseURL = srv.URL
	c.Token = "testtoken"
	if _, err := c.Latest(context.Background()); err != nil {
		t.Fatalf("Latest: %v", err)
	}
}

type fixturePages []string

func (p *fixturePages) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(*p) == 0 {
		return nil, errors.New("unexpected request")
	}
	body := (*p)[0]
	*p = (*p)[1:]
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func fixtureClient(pages ...string) *Client {
	p := fixturePages(pages)
	return &Client{BaseURL: "https://fixture.invalid", HTTP: &http.Client{Transport: &p}}
}

func TestReleaseFixtureFlags(t *testing.T) {
	const body = `[
	{"tag_name":"a"},
	{"tag_name":"b","draft":false},
	{"tag_name":"c","draft":null,"prerelease":true},
	{"tag_name":"d","draft":false,"prerelease":null},
	{"tag_name":"e","prerelease":true},
	{"tag_name":"s","draft":false,"prerelease":false},
	{"tag_name":"n","draft":false,"prerelease":true},
	{"tag_name":"x","draft":true,"prerelease":false}]`
	for channel, want := range map[string]string{"all": "a:unknown b:unknown c:unknown d:unknown e:unknown s:stable n:nightly", "stable": "s:stable", "nightly": "n:nightly"} {
		rels, err := fixtureClient(body).Releases(t.Context(), channel, 0, true)
		var got []string
		for _, r := range rels {
			got = append(got, r.TagName+":"+r.Channel())
		}
		if strings.Join(got, " ") != want || err != nil {
			t.Errorf("%s: got %v, %v, want %s", channel, got, err, want)
		}
	}
	if _, err := fixtureClient(`[{"tag_name":"a","draft":"false","prerelease":false}]`).Releases(t.Context(), "stable", 1, false); err == nil {
		t.Error("accepted string draft")
	}
}

func TestReleaseFixtureLatest(t *testing.T) {
	for _, body := range []string{`{"tag_name":"b1"}`, `{"tag_name":"b1","published_at":"bad"}`} {
		if got, err := fixtureClient(body).Latest(t.Context()); got != "b1" || err != nil {
			t.Errorf("%s: %q %v", body, got, err)
		}
	}
	for _, body := range []string{`{"tag_name":"b1","draft":true}`, `{"tag_name":"b1","prerelease":true}`, `{"tag_name":"b1","prerelease":1}`, `{`} {
		if got, err := fixtureClient(body).Latest(t.Context()); got != "" || err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestReleaseFixturePages(t *testing.T) {
	const entry = `{"tag_name":"b1","draft":false,"prerelease":true,"published_at":"2026-01-01T00:00:00Z"}`
	first := "[" + strings.Repeat(entry+",", 99) + entry + "]"
	for _, body := range []string{"null", "{}", "true"} {
		got, err := fixtureClient(first, body).Releases(t.Context(), "nightly", 1, true)
		if got != nil || err == nil || !strings.Contains(err.Error(), "page 2") {
			t.Errorf("%s: got %d releases, %v", body, len(got), err)
		}
	}
	got, err := fixtureClient(`[{"tag_name":"s","draft":false,"prerelease":false,"published_at":"bad"}]`).Releases(t.Context(), "stable", 1, false)
	if err != nil || len(got) != 1 || got[0].TagName != "s" {
		t.Errorf("stable list: %v %v", got, err)
	}
}

// listTags returns the tags from an unfiltered Releases call.
func listTags(c *Client, limit int, all bool) ([]string, error) {
	rels, err := c.Releases(context.Background(), "all", limit, all)
	if err != nil {
		return nil, err
	}
	tags := make([]string, 0, len(rels))
	for _, r := range rels {
		tags = append(tags, r.TagName)
	}
	return tags, nil
}
