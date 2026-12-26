package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// resetGoShim clears the cached Go shim so the next lookup honours the
// GODASH_GO value the test just set, and restores a fresh cache afterwards.
func resetGoShim(t *testing.T) {
	t.Helper()
	goShimOnce = sync.Once{}
	goShimDir = ""
	t.Cleanup(func() {
		if goShimDir != "" {
			_ = os.RemoveAll(goShimDir)
		}
		goShimOnce = sync.Once{}
		goShimDir = ""
	})
}

func TestExtractGoFlag(t *testing.T) {
	cases := []struct {
		name string
		args []string
		rest []string
		bin  string
	}{
		{name: "none", args: []string{"web", "build"}, rest: []string{"web", "build"}},
		{name: "before subcommand", args: []string{"--go", "/opt/go1.28/bin/go", "doctor"}, rest: []string{"doctor"}, bin: "/opt/go1.28/bin/go"},
		{name: "after subcommand", args: []string{"lib", "--go", "/opt/go/bin/go", "macos"}, rest: []string{"lib", "macos"}, bin: "/opt/go/bin/go"},
		{name: "equals form", args: []string{"prepare", "--go=go1.28rc1"}, rest: []string{"prepare"}, bin: "go1.28rc1"},
		{name: "after separator forwarded", args: []string{"web", "run", "--", "--go", "x"}, rest: []string{"web", "run", "--", "--go", "x"}},
		{name: "last wins", args: []string{"--go", "a", "--go=b", "doctor"}, rest: []string{"doctor"}, bin: "b"},
		{name: "only flag", args: []string{"--go", "/bin/go"}, rest: []string{}, bin: "/bin/go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rest, bin, err := extractGoFlag(tc.args)
			if err != nil {
				t.Fatalf("extractGoFlag(%q): %v", tc.args, err)
			}
			if bin != tc.bin {
				t.Errorf("bin = %q, want %q", bin, tc.bin)
			}
			if strings.Join(rest, " ") != strings.Join(tc.rest, " ") {
				t.Errorf("rest = %q, want %q", rest, tc.rest)
			}
		})
	}
	for _, args := range [][]string{{"--go"}, {"doctor", "--go="}} {
		if _, _, err := extractGoFlag(args); err == nil {
			t.Errorf("extractGoFlag(%q): expected missing-value error", args)
		}
	}
}

func TestResolveGoBinary(t *testing.T) {
	root := "/proj"
	cases := map[string]struct{ env, custom, want string }{
		"default":            {"", "", "go"},
		"env only":           {"/opt/go/bin/go", "", "/opt/go/bin/go"},
		"custom only":        {"", "go1.28rc1", "go1.28rc1"},
		"env beats custom":   {"/opt/go/bin/go", "go1.28rc1", "/opt/go/bin/go"},
		"custom absolute":    {"", "/Users/x/sdk/go/bin/go", "/Users/x/sdk/go/bin/go"},
		"custom relative":    {"", "../sdk/go/bin/go", filepath.Join(root, "../sdk/go/bin/go")},
		"whitespace ignored": {"  ", "  go1.28rc1  ", "go1.28rc1"},
	}
	for name, tc := range cases {
		if got := resolveGoBinary(tc.env, tc.custom, root); got != tc.want {
			t.Errorf("%s: resolveGoBinary(%q,%q) = %q, want %q", name, tc.env, tc.custom, got, tc.want)
		}
	}
}

// TestGoShimUsesGodashGo guards that shell scripts run by godash resolve
// `go` to the binary GODASH_GO selects (the --go flag's channel), via the
// PATH shim, without the scripts themselves changing.
func TestGoShimUsesGodashGo(t *testing.T) {
	binDir := t.TempDir()
	fakeGo := filepath.Join(binDir, "go1.28rc1")
	if err := os.WriteFile(fakeGo, []byte("#!/bin/sh\necho fake-go \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "gofmt"), []byte("#!/bin/sh\necho fake-gofmt\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(goBinaryEnv, fakeGo)
	resetGoShim(t)

	shim := goShimPath()
	if shim == "" {
		t.Fatal("expected a Go shim directory")
	}
	if st, err := os.Lstat(filepath.Join(shim, "go")); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("shim go missing or not a symlink: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(shim, "gofmt")); err != nil {
		t.Errorf("shim gofmt missing: %v", err)
	}

	out, err := runShellSimple(t.TempDir(), "go version")
	if err != nil {
		t.Fatalf("runShellSimple: %v (%q)", err, out)
	}
	if !strings.Contains(out, "fake-go version") {
		t.Errorf("shell `go version` = %q, want the GODASH_GO binary", out)
	}
	if !(tool{name: "go", check: []string{"version"}}).detect() {
		t.Error("doctor's go check must honour GODASH_GO")
	}
}

// TestGoShimMissingBinary ensures an unresolvable GODASH_GO degrades to the
// plain PATH environment (and the shell's own "go: not found" error) rather
// than a half-built shim.
func TestGoShimMissingBinary(t *testing.T) {
	t.Setenv(goBinaryEnv, "/nonexistent/go1.28rc1")
	resetGoShim(t)

	if shim := goShimPath(); shim != "" {
		t.Errorf("goShimPath() = %q, want empty for a missing binary", shim)
	}
	found := false
	for _, kv := range goShellEnv() {
		if strings.HasPrefix(kv, "PATH=") {
			found = true
			kv2 := strings.TrimPrefix(kv, "PATH=")
			if kv2 != os.Getenv("PATH") {
				t.Errorf("PATH changed without a shim: %q", kv2)
			}
		}
	}
	if !found {
		t.Error("goShellEnv lost PATH")
	}
	if (tool{name: "go", check: []string{"version"}}).detect() {
		t.Error("doctor's go check must fail for a nonexistent GODASH_GO")
	}
}

func TestParseGoVersionOutput(t *testing.T) {
	cases := map[string]struct {
		out          string
		major, minor int
		ok           bool
	}{
		"release":      {"go version go1.27.5 darwin/arm64", 1, 27, true},
		"release cand": {"go version go1.28rc1 darwin/arm64", 1, 28, true},
		"devel":        {"go version devel go1.29-abc123 linux/amd64", 1, 29, true},
		"garbage":      {"not a version", 0, 0, false},
		"empty":        {"", 0, 0, false},
	}
	for name, tc := range cases {
		major, minor, ok := parseGoVersionOutput(tc.out)
		if ok != tc.ok || major != tc.major || minor != tc.minor {
			t.Errorf("%s: parseGoVersionOutput(%q) = (%d,%d,%v), want (%d,%d,%v)",
				name, tc.out, major, minor, ok, tc.major, tc.minor, tc.ok)
		}
	}
}

func TestGowasmNeedsGo128(t *testing.T) {
	for v, want := range map[string]bool{
		"":                false,
		"mvp":             false,
		"stackswitch":     true,
		"mvp,stackswitch": true,
		" stackswitch ":   true,
		"stackswitchx":    false,
	} {
		if got := gowasmNeedsGo128(v); got != want {
			t.Errorf("gowasmNeedsGo128(%q) = %v, want %v", v, got, want)
		}
	}
}

// TestGoWasmEnvPrefix guards that the stackswitch opt-in only ever appears
// when GODASH_GOWASM is set, so default web builds are unchanged.
func TestGoWasmEnvPrefix(t *testing.T) {
	t.Setenv(godashGoWasmEnv, "")
	if got := gowasmEnvPrefix(); got != "" {
		t.Errorf("unset GODASH_GOWASM: prefix = %q, want empty", got)
	}
	t.Setenv(godashGoWasmEnv, "stackswitch")
	if got, want := gowasmEnvPrefix(), "GOWASM='stackswitch' "; got != want {
		t.Errorf("GODASH_GOWASM=stackswitch: prefix = %q, want %q", got, want)
	}
}

// TestCheckGoWasmVersion guards the 1.28 gate: stackswitch requested with
// an older selected toolchain must fail fast (the compiler would only say
// "invalid GOWASM" mid-build), and never fires when the opt-in is unused.
func TestCheckGoWasmVersion(t *testing.T) {
	fakeGo := func(versionLine string) string {
		p := filepath.Join(t.TempDir(), "go")
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho '"+versionLine+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Setenv(godashGoWasmEnv, "stackswitch")
	t.Setenv(goBinaryEnv, fakeGo("go version go1.27.5 darwin/arm64"))
	if err := checkGoWasmVersion(); err == nil {
		t.Error("stackswitch with go1.27 must be rejected")
	} else if !strings.Contains(err.Error(), "1.28") {
		t.Errorf("error should name the required version: %v", err)
	}

	t.Setenv(goBinaryEnv, fakeGo("go version go1.28rc1 darwin/arm64"))
	if err := checkGoWasmVersion(); err != nil {
		t.Errorf("stackswitch with go1.28rc1 must pass: %v", err)
	}

	t.Setenv(godashGoWasmEnv, "")
	t.Setenv(goBinaryEnv, fakeGo("go version go1.27.5 darwin/arm64"))
	if err := checkGoWasmVersion(); err != nil {
		t.Errorf("no opt-in must never be gated: %v", err)
	}
}
