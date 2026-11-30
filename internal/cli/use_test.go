package cli

import (
	"errors"
	"sort"
	"strings"
	"testing"
)

func TestUse_RequiresVersion(t *testing.T) {
	deps := &Deps{Store: &fakeStore{}}
	if _, _, err := runRoot(t, deps, "use"); err == nil {
		t.Fatal("expected error when version arg missing")
	}
}

func TestUse_HappyPath(t *testing.T) {
	store := &fakeStore{installed: []string{"b5046"}}
	deps := &Deps{Store: store}
	out, _, err := runRoot(t, deps, "use", "b5046")
	if err != nil {
		t.Fatalf("use: %v", err)
	}
	if !store.hasActive || store.active != "b5046" {
		t.Fatalf("active not set: hasActive=%v active=%q", store.hasActive, store.active)
	}
	if !strings.Contains(out, "b5046") {
		t.Fatalf("stdout = %q, want it to mention b5046", out)
	}
}

func TestUse_NotInstalled_IsUserError(t *testing.T) {
	store := &fakeStore{installed: []string{"b5489"}}
	deps := &Deps{Store: store}
	_, _, err := runRoot(t, deps, "use", "b5046")
	if err == nil {
		t.Fatal("expected error when version not installed")
	}
	if !errors.Is(err, ErrUserError) {
		t.Fatalf("err = %v, want chained ErrUserError", err)
	}
	if !strings.Contains(err.Error(), "llamavm install") {
		t.Fatalf("err = %v, want it to suggest 'llamavm install'", err)
	}
	if store.hasActive {
		t.Fatal("active should not be set when version is not installed")
	}
}

func TestUse_Latest_PicksHighestNumeric(t *testing.T) {
	// b10000 > b9999 numerically but lex-sorts after b1... — verify the
	// resolution sorts numerically for b<digits> tags so this future
	// crossover doesn't pick the wrong version.
	store := &fakeStore{installed: []string{"b9999", "b10000", "b5046"}}
	deps := &Deps{Store: store}
	out, _, err := runRoot(t, deps, "use", "latest")
	if err != nil {
		t.Fatalf("use latest: %v", err)
	}
	if store.active != "b10000" {
		t.Fatalf("active = %q, want b10000", store.active)
	}
	if !strings.Contains(out, "b10000") {
		t.Fatalf("stdout = %q, want it to mention b10000", out)
	}
}

func TestUse_Latest_ComparesSemverNumerically(t *testing.T) {
	// llama.cpp's releases moved from b<digits> to v<major>.<minor>.<patch>.
	// v1.10.0 is newer than v1.9.0 although it sorts first as a string.
	store := &fakeStore{installed: []string{"v1.9.0", "v1.10.0", "v1.2.3"}}
	deps := &Deps{Store: store}
	if _, _, err := runRoot(t, deps, "use", "latest"); err != nil {
		t.Fatalf("use latest: %v", err)
	}
	if store.active != "v1.10.0" {
		t.Fatalf("active = %q, want v1.10.0", store.active)
	}
}

func TestUse_Latest_SemverOutranksBuildTags(t *testing.T) {
	store := &fakeStore{installed: []string{"b9222", "v1.0.0", "b10000"}}
	deps := &Deps{Store: store}
	if _, _, err := runRoot(t, deps, "use", "latest"); err != nil {
		t.Fatalf("use latest: %v", err)
	}
	if store.active != "v1.0.0" {
		t.Fatalf("active = %q, want v1.0.0", store.active)
	}
}

func TestUse_Latest_ReleaseTagsOutrankUnrecognizedNames(t *testing.T) {
	// "master-abc1234" sorts after "b9222" as a string, but it is not a
	// release llamavm can place, so it must not win `use latest`.
	store := &fakeStore{installed: []string{"master-abc1234", "b9222"}}
	deps := &Deps{Store: store}
	if _, _, err := runRoot(t, deps, "use", "latest"); err != nil {
		t.Fatalf("use latest: %v", err)
	}
	if store.active != "b9222" {
		t.Fatalf("active = %q, want b9222", store.active)
	}
}

func TestTagLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		// b<digits>: numeric.
		{"b9999", "b10000", true},
		{"b10000", "b9999", false},
		{"b5046", "b5046", false},
		// v<major>.<minor>.<patch>: each component numeric.
		{"v1.9.0", "v1.10.0", true},
		{"v1.10.0", "v1.9.0", false},
		{"v1.10.0", "v2.0.0", true},
		{"v1.2.9", "v1.2.10", true},
		{"v9.0.0", "v10.0.0", true},
		{"v1.0.0", "v1.0.0", false},
		// Every semver tag outranks every build tag.
		{"b9222", "v1.0.0", true},
		{"v1.0.0", "b9222", false},
		{"b99999", "v0.0.1", true},
		{"v0.0.1", "b99999", false},
		// Anything else ranks below both and sorts as a string.
		{"master-abc1234", "b1", true},
		{"b1", "master-abc1234", false},
		{"zzz", "v0.0.1", true},
		{"alpha", "beta", true},
		// Near misses are not release tags.
		{"b-5", "b1", true},        // a sign is not a digit
		{"v1.0", "b1", true},       // two components
		{"v1.0.0-rc1", "b1", true}, // pre-release suffix
		{"v1.0.0.0", "b1", true},
		{"b", "b1", true},
	}
	for _, c := range cases {
		if got := tagLess(c.a, c.b); got != c.want {
			t.Errorf("tagLess(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestTagLess_SortsMixedTagsIntoOneOrder(t *testing.T) {
	tags := []string{"v1.10.0", "b10000", "master", "v1.9.0", "b9999", "v2.0.0", "v1.0.0-rc1", "b5046"}
	sort.Slice(tags, func(i, j int) bool { return tagLess(tags[i], tags[j]) })
	want := []string{"master", "v1.0.0-rc1", "b5046", "b9999", "b10000", "v1.9.0", "v1.10.0", "v2.0.0"}
	if strings.Join(tags, " ") != strings.Join(want, " ") {
		t.Fatalf("sorted = %v, want %v", tags, want)
	}
}

func TestUse_Latest_SingleInstalled(t *testing.T) {
	store := &fakeStore{installed: []string{"b5046"}}
	deps := &Deps{Store: store}
	if _, _, err := runRoot(t, deps, "use", "latest"); err != nil {
		t.Fatalf("use latest: %v", err)
	}
	if store.active != "b5046" {
		t.Fatalf("active = %q, want b5046", store.active)
	}
}

func TestUse_Latest_NoneInstalled(t *testing.T) {
	store := &fakeStore{installed: nil}
	deps := &Deps{Store: store}
	_, _, err := runRoot(t, deps, "use", "latest")
	if err == nil {
		t.Fatal("expected error when no versions installed")
	}
	if !errors.Is(err, ErrUserError) {
		t.Fatalf("err = %v, want chained ErrUserError", err)
	}
	if !strings.Contains(err.Error(), "llamavm install") {
		t.Fatalf("err = %v, want it to suggest 'llamavm install'", err)
	}
	if store.hasActive {
		t.Fatal("active should not be set when nothing is installed")
	}
}
