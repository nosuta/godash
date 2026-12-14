package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Usage: gen_go_build_version <output_path>")
		os.Exit(1)
	}

	if err := os.MkdirAll(filepath.Dir(os.Args[1]), 0755); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	out, err := os.Create(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	defer out.Close()

	fmt.Fprintf(out, "class GoBuildVersion {\n")
	fmt.Fprintf(out, "  static const String version = '%d';\n", time.Now().Unix())
	fmt.Fprintf(out, "}\n")

	fmt.Fprintf(out, "class AppVersion {\n")
	fmt.Fprintf(out, "  static const String version = '%s';\n", appVersion("."))
	fmt.Fprintf(out, "}\n")
}

// appVersion is the version the app shows in its UI. The nearest git tag comes
// first because it also reports the distance from the release, but deploy
// checkouts are routinely shallow or tag-less (Cloudflare Pages clones without
// tags), where `git describe` fails. pubspec.yaml is committed in every
// checkout, so its version is the fallback that keeps a deploy from displaying
// a meaningless "latest"; "latest" remains the last resort for a build that
// has neither.
func appVersion(dir string) string {
	if v := gitDescribe(dir); v != "" {
		return v
	}
	if v := pubspecVersion(dir); v != "" {
		return v
	}
	return "latest"
}

// gitDescribe returns `git describe --tags` run in dir, or "" when the
// checkout has no reachable tags (or no git at all).
func gitDescribe(dir string) string {
	cmd := exec.Command("git", "describe", "--tags")
	cmd.Dir = dir
	b := bytes.Buffer{}
	cmd.Stdout = &b
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(b.String())
}

// pubspecVersion walks up from dir (the generator runs inside the project's Go
// module directory) to the project root and returns the pubspec version as a
// v-prefixed string without Dart's `+build` suffix, or "" when no pubspec.yaml
// carries a usable version.
func pubspecVersion(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		if data, err := os.ReadFile(filepath.Join(abs, "pubspec.yaml")); err == nil {
			return parsePubspecVersion(string(data))
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return ""
		}
		abs = parent
	}
}

// parsePubspecVersion extracts the top-level `version:` value from a pubspec
// and normalizes it for display: `0.2.7+10` and `v0.2.7` both become `v0.2.7`.
// Values that do not start with a digit (unexpanded template placeholders) are
// ignored.
func parsePubspecVersion(pubspec string) string {
	for _, line := range strings.Split(pubspec, "\n") {
		// A top-level pubspec key starts at column 0. An indented `version:`
		// belongs to a nested map (a dependency or asset entry) and must not be
		// mistaken for the package version.
		if line != strings.TrimLeft(line, " \t") {
			continue
		}
		rest, ok := strings.CutPrefix(line, "version:")
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		if i := strings.IndexAny(rest, " \t#"); i >= 0 {
			rest = rest[:i]
		}
		rest = strings.Trim(strings.TrimPrefix(rest, "v"), `"'`)
		if i := strings.IndexByte(rest, '+'); i >= 0 {
			rest = rest[:i]
		}
		if rest == "" || rest[0] < '0' || rest[0] > '9' {
			return ""
		}
		return "v" + rest
	}
	return ""
}
