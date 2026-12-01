package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newUseCmd(deps *Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "use <version>",
		Short: "Set the global active llama.cpp version",
		Long: "Set the global active llama.cpp version. Pass 'latest' to pick " +
			"the newest installed version (resolved locally — does not contact " +
			"GitHub). v<major>.<minor>.<patch> tags rank above b<digits> tags.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUse(deps, args[0])
		},
	}
}

func runUse(deps *Deps, tag string) error {
	if tag == "latest" {
		resolved, err := latestInstalled(deps.Store)
		if err != nil {
			return err
		}
		tag = resolved
	}
	if !deps.Store.IsInstalled(tag) {
		return fmt.Errorf("%s is not installed; run 'llamavm install %s' first: %w", tag, tag, ErrUserError)
	}
	if err := deps.Store.SetActive(tag); err != nil {
		return fmt.Errorf("set active: %w", err)
	}
	fmt.Fprintf(deps.Stdout, "Active version: %s\n", tag)
	return nil
}

// latestInstalled returns the newest installed tag in tagLess order.
// Returns ErrUserError when no versions are installed.
func latestInstalled(store Store) (string, error) {
	tags, err := store.List()
	if err != nil {
		return "", fmt.Errorf("list versions: %w", err)
	}
	if len(tags) == 0 {
		return "", fmt.Errorf("no versions installed; run 'llamavm install latest' first: %w", ErrUserError)
	}
	sort.Slice(tags, func(i, j int) bool {
		return tagLess(tags[i], tags[j])
	})
	return tags[len(tags)-1], nil
}

// tagKind ranks the tag shapes llama.cpp has used for releases, oldest
// scheme first. Every tag of a higher kind is newer than every tag of a
// lower kind.
type tagKind int

const (
	// tagOther is any name that is not a recognized release tag.
	tagOther tagKind = iota
	// tagBuild is "b<digits>", llama.cpp's build-number releases.
	tagBuild
	// tagSemver is "v<major>.<minor>.<patch>", which replaced build numbers.
	tagSemver
)

// parsedTag is a tag reduced to what ordering needs. nums holds the build
// number in nums[0] for tagBuild and major, minor, patch for tagSemver.
type parsedTag struct {
	kind tagKind
	nums [3]int
}

// tagLess reports whether a is an older version than b. Semver tags
// compare by major, minor, patch as numbers (v1.10.0 > v1.9.0); build tags
// compare by build number (b10000 > b9999); every semver tag is newer than
// every build tag. Unrecognized names rank below both and sort as strings.
// The result is a strict weak ordering, so it is safe for sort.Slice.
func tagLess(a, b string) bool {
	pa, pb := parseLlamaTag(a), parseLlamaTag(b)
	if pa.kind != pb.kind {
		return pa.kind < pb.kind
	}
	for i := range pa.nums {
		if pa.nums[i] != pb.nums[i] {
			return pa.nums[i] < pb.nums[i]
		}
	}
	// Same kind and same numbers: unrecognized names, or spellings that
	// differ only in leading zeros. Fall back to the string so the order
	// stays deterministic.
	return a < b
}

// parseLlamaTag classifies s as a build tag, a semver tag, or neither.
// Only the exact shapes "b<digits>" and "v<digits>.<digits>.<digits>"
// count; a pre-release or build suffix (v1.0.0-rc1) makes it tagOther.
func parseLlamaTag(s string) parsedTag {
	if rest, ok := strings.CutPrefix(s, "b"); ok {
		if n, ok := parseTagNumber(rest); ok {
			return parsedTag{kind: tagBuild, nums: [3]int{n}}
		}
		return parsedTag{kind: tagOther}
	}
	if rest, ok := strings.CutPrefix(s, "v"); ok {
		parts := strings.Split(rest, ".")
		if len(parts) != 3 {
			return parsedTag{kind: tagOther}
		}
		var nums [3]int
		for i, part := range parts {
			n, ok := parseTagNumber(part)
			if !ok {
				return parsedTag{kind: tagOther}
			}
			nums[i] = n
		}
		return parsedTag{kind: tagSemver, nums: nums}
	}
	return parsedTag{kind: tagOther}
}

// parseTagNumber parses a non-empty run of ASCII digits. Unlike
// strconv.Atoi it rejects a leading sign, so "b-5" is not a build tag.
func parseTagNumber(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}
