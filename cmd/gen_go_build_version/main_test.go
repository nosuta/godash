package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParsePubspecVersion(t *testing.T) {
	cases := map[string]struct {
		pubspec string
		want    string
	}{
		"plain":         {"name: app\nversion: 1.2.3\n", "v1.2.3"},
		"build suffix":  {"version: 0.2.7+10\n", "v0.2.7"},
		"v prefix":      {"version: v0.2.7\n", "v0.2.7"},
		"quoted":        {"version: '0.2.7+10'\n", "v0.2.7"},
		"trailing note": {"version: 0.2.7 # release\n", "v0.2.7"},
		"placeholder":   {"version: {{version}}\n", ""},
		"missing":       {"name: app\n", ""},
		"empty":         {"version:\n", ""},
		"nested only":   {"dependencies:\n  foo:\n    version: 9.9.9\n", ""},
		"nested before top level": {
			"dependencies:\n  foo:\n    version: 1.0.0\nversion: 2.0.0\n",
			"v2.0.0",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := parsePubspecVersion(tc.pubspec); got != tc.want {
				t.Fatalf("parsePubspecVersion(%q) = %q, want %q", tc.pubspec, got, tc.want)
			}
		})
	}
}

// A deploy checkout has no tags, so the pubspec version must be found from the
// Go module directory the generator runs in.
func TestPubspecVersionWalksUp(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "pubspec.yaml"), "name: app\nversion: 3.4.5+6\n")
	goDir := filepath.Join(root, "go", "internal")
	if err := os.MkdirAll(goDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := pubspecVersion(goDir); got != "v3.4.5" {
		t.Fatalf("pubspecVersion = %q, want v3.4.5", got)
	}
	if got := pubspecVersion(t.TempDir()); got != "" {
		t.Fatalf("pubspecVersion without pubspec = %q, want empty", got)
	}
}

func TestAppVersionFallsBackToPubspecWithoutTags(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pubspec.yaml"), "version: 9.9.9+1\n")
	// No git repository here: `git describe` fails, so the pubspec wins.
	if got := appVersion(dir); got != "v9.9.9" {
		t.Fatalf("appVersion = %q, want v9.9.9", got)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
