package manifest

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseVersion_UnifiedEraFormat(t *testing.T) {
	// Real `llama-server --version` output from b13718 (printed on stderr).
	got, ok := ParseVersion(readFixture(t, "b13718-version.txt"))
	if !ok {
		t.Fatal("ParseVersion: not recognized")
	}
	want := VersionInfo{
		Version:  "1.2.0-dev",
		Build:    "1",
		Commit:   "5595b90",
		Compiler: "AppleClang 21.0.0.21000503",
		Target:   "Darwin arm64",
	}
	if got != want {
		t.Fatalf("ParseVersion = %+v, want %+v", got, want)
	}
}

func TestParseVersion_BuildNumberFormat(t *testing.T) {
	// Synthetic: the pre-1.0 layout, where the version field is the build
	// number and the parentheses hold only the commit.
	out := "version: 4589 (6a2bc8bf)\nbuilt with Apple clang version 16.0.0 (clang-1600.0.26.6) for arm64-apple-darwin24.2.0\n"
	got, ok := ParseVersion(out)
	if !ok {
		t.Fatal("ParseVersion: not recognized")
	}
	want := VersionInfo{
		Version:  "4589",
		Commit:   "6a2bc8bf",
		Compiler: "Apple clang version 16.0.0 (clang-1600.0.26.6)",
		Target:   "arm64-apple-darwin24.2.0",
	}
	if got != want {
		t.Fatalf("ParseVersion = %+v, want %+v", got, want)
	}
}

func TestParseVersion_IgnoresLogNoiseAroundTheVersionLine(t *testing.T) {
	out := "ggml_metal_init: found device\nversion: 1.2.0 (build 7, commit abc1234)\n"
	got, ok := ParseVersion(out)
	if !ok || got.Version != "1.2.0" || got.Build != "7" || got.Commit != "abc1234" {
		t.Fatalf("ParseVersion = %+v, %v", got, ok)
	}
}

func TestParseVersion_Unrecognized(t *testing.T) {
	if got, ok := ParseVersion("error: unknown argument: --version\n"); ok {
		t.Fatalf("ParseVersion recognized garbage: %+v", got)
	}
}

func TestParseOptions_RealServerHelp(t *testing.T) {
	opts := ParseOptions(readFixture(t, "b13718-llama-server-help.txt"))
	for _, want := range []string{
		"--help", "--port", "--ple", "--shard", "--load-mode", "--lazy-mode",
		"--models-dir", "--models-preset", "--models-max", "--mmproj",
		"--no-mmproj", "--jinja", "--no-jinja", "--offline",
	} {
		if !slices.Contains(opts, want) {
			t.Errorf("options missing %s", want)
		}
	}
	if !slices.IsSorted(opts) {
		t.Error("options are not sorted")
	}
	if len(slices.Compact(slices.Clone(opts))) != len(opts) {
		t.Error("options contain duplicates")
	}
}

func TestParseOptions_IgnoresFlagsMentionedInDescriptions(t *testing.T) {
	help := "-m,    --model FNAME                    model path\n" +
		"                                        overrides --not-a-real-flag when set\n" +
		"--port PORT                             port to listen\n"
	got := ParseOptions(help)
	want := []string{"--model", "--port"}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseOptions = %v, want %v", got, want)
	}
}

func TestParseOptions_IndentedOldStyleHelp(t *testing.T) {
	// Synthetic: older llama.cpp help indented option lines by a few spaces.
	help := "usage: ./server [options]\n\noptions:\n" +
		"  -h, --help                show this help message and exit\n" +
		"  --port PORT               port to listen (default: 8080)\n" +
		"                            see also --path\n" +
		"  --mmproj MMPROJ_FILE      path to a multimodal projector file\n"
	got := ParseOptions(help)
	want := []string{"--help", "--mmproj", "--port"}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseOptions = %v, want %v", got, want)
	}
}

func TestParseOptions_Unrecognized(t *testing.T) {
	if got := ParseOptions("Segmentation fault\n"); len(got) != 0 {
		t.Fatalf("ParseOptions = %v, want none", got)
	}
}

func TestParseSubcommands_RealUnifiedHelp(t *testing.T) {
	got := ParseSubcommands(readFixture(t, "b13718-llama-help.txt"))
	want := []string{"cli", "download", "help", "licenses", "serve", "service", "version"}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseSubcommands = %v, want %v", got, want)
	}
}

func TestParseSubcommands_NoCommandsSection(t *testing.T) {
	if got := ParseSubcommands(readFixture(t, "b13718-llama-server-help.txt")); len(got) != 0 {
		t.Fatalf("ParseSubcommands = %v, want none", got)
	}
}
