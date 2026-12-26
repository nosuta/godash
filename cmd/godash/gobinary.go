package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// goBinaryEnv is the environment variable that selects the Go binary godash
// runs (builds, protoc plugin builds, `go mod`, ...). The --go flag sets it,
// and loadProjectEnvAt mirrors a custom.mk GODASH_GO into it, so it is the
// single source the shell runners and doctor consult.
const goBinaryEnv = "GODASH_GO"

// goBinaryFromEnv resolves the Go binary from GODASH_GO alone: a path to a
// binary (e.g. an SDK checkout's bin/go) or a bare name looked up on PATH
// (e.g. go1.28rc1). It defaults to "go".
func goBinaryFromEnv() string {
	return resolveGoBinary(os.Getenv(goBinaryEnv), "", "")
}

// resolveGoBinary picks the Go binary by precedence: the GODASH_GO
// environment value (which the --go flag sets), then the GODASH_GO value
// from the project's custom.mk, then plain "go" from PATH. A custom.mk
// value containing a path separator is resolved against the project root,
// like GODASH_PATH; a bare name is left for PATH lookup.
func resolveGoBinary(envVal, customVal, projectRoot string) string {
	if v := strings.TrimSpace(envVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(customVal); v != "" {
		if strings.ContainsRune(v, os.PathSeparator) && !filepath.IsAbs(v) {
			return filepath.Join(projectRoot, v)
		}
		return v
	}
	return "go"
}

// extractGoFlag removes godash's global --go flag from args and returns the
// remaining arguments plus the requested Go binary ("" when absent). Both
// "--go <path>" and "--go=<path>" are accepted, at any position before a
// literal "--": everything after "--" belongs to the forwarded command
// (e.g. Flutter), so `godash web run -- --go x` still forwards --go. When
// --go is repeated, the last value wins.
func extractGoFlag(args []string) ([]string, string, error) {
	rest := make([]string, 0, len(args))
	goBin := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case arg == "--go":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return nil, "", fmt.Errorf("--go needs a value (path to a Go binary)")
			}
			i++
			goBin = args[i]
		case strings.HasPrefix(arg, "--go="):
			v := strings.TrimSpace(strings.TrimPrefix(arg, "--go="))
			if v == "" {
				return nil, "", fmt.Errorf("--go needs a value (path to a Go binary)")
			}
			goBin = v
		default:
			rest = append(rest, arg)
		}
	}
	return rest, goBin, nil
}

var (
	goShimOnce sync.Once
	goShimDir  string
)

// goShimPath returns a directory containing a `go` (and `gofmt`, when the
// selected binary has one next to it) that forwards to the selected Go
// binary, or "" when no shim could be created (the binary is not found, or
// symlinks are unavailable). Prepending this directory to PATH makes every
// shell script godash runs use the selected toolchain — including child
// processes godash does not launch directly, such as Flutter invoking `go`.
//
// The shim is a symlink, not a copy or wrapper script: the Go toolchain
// resolves its real GOROOT through the symlink target, so only the `go`
// name on PATH changes, never the toolchain layout.
func goShimPath() string {
	goShimOnce.Do(func() { goShimDir = makeGoShim() })
	return goShimDir
}

func makeGoShim() string {
	abs, _ := exec.LookPath(goBinaryFromEnv())
	if abs == "" {
		return ""
	}
	if !filepath.IsAbs(abs) {
		if a, err := filepath.Abs(abs); err == nil {
			abs = a
		}
	}
	dir, err := os.MkdirTemp("", "godash-go-shim-*")
	if err != nil {
		return ""
	}
	if err := os.Symlink(abs, filepath.Join(dir, "go")); err != nil {
		_ = os.RemoveAll(dir)
		return ""
	}
	// Keep gofmt in step with the selected toolchain when it ships one
	// next to the go binary (a bare copied `go` binary may not have one).
	sibling := filepath.Join(filepath.Dir(abs), "gofmt")
	if st, err := os.Stat(sibling); err == nil && !st.IsDir() {
		_ = os.Symlink(sibling, filepath.Join(dir, "gofmt"))
	}
	return dir
}

// goShellEnv returns the process environment with the Go shim directory (if
// any) prepended to PATH, for child shell scripts. When no shim exists the
// environment is returned unchanged and a missing `go` fails in the shell
// exactly as before.
func goShellEnv() []string {
	dir := goShimPath()
	if dir == "" {
		return os.Environ()
	}
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	pathSet := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			out = append(out, "PATH="+dir+string(os.PathListSeparator)+strings.TrimPrefix(kv, "PATH="))
			pathSet = true
		} else {
			out = append(out, kv)
		}
	}
	if !pathSet {
		out = append(out, "PATH="+dir)
	}
	return out
}

// godashGoWasmEnv optionally selects extra GOWASM feature flags (Go 1.28+)
// for the web worker build, e.g. GODASH_GOWASM=stackswitch. It is off by
// default: as of December 2026 no engine enables WebAssembly stack
// switching by default, so a stackswitch module is rejected at load time
// by ordinary browsers (Chrome needs --js-flags=--wasm-wasmfx, Safari
// does not support it) and only made sense for controlled environments.
const godashGoWasmEnv = "GODASH_GOWASM"

var goVersionRe = regexp.MustCompile(`go(\d+)\.(\d+)`)

// parseGoVersionOutput extracts (major, minor) from `go version` output,
// covering release ("go1.27.5"), release-candidate ("go1.28rc1") and devel
// ("devel go1.29-...") builds.
func parseGoVersionOutput(out string) (major, minor int, ok bool) {
	m := goVersionRe.FindStringSubmatch(out)
	if m == nil {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return major, minor, true
}

// selectedGoVersionName reports the version of the Go binary GODASH_GO
// (or --go) selects, probing it with `go version`.
func selectedGoVersion() (binary string, major, minor int, ok bool) {
	binary = goBinaryFromEnv()
	out, err := exec.Command(binary, "version").Output()
	if err != nil {
		return binary, 0, 0, false
	}
	major, minor, ok = parseGoVersionOutput(string(out))
	return binary, major, minor, ok
}

// gowasmNeedsGo128 reports whether a GOWASM value uses a feature that only
// Go 1.28+ understands (currently stackswitch), so requesting it with an
// older toolchain can fail fast with an actionable message instead of the
// compiler's "invalid GOWASM" mid-build.
func gowasmNeedsGo128(v string) bool {
	for _, tok := range strings.Split(v, ",") {
		if strings.TrimSpace(tok) == "stackswitch" {
			return true
		}
	}
	return false
}

// gowasmEnvPrefix returns the "GOWASM='...' " assignment to prepend to the
// web worker build commands, or "" when GODASH_GOWASM is unset (the
// default build is then unchanged). Only the two wasm build commands get
// it, never the native builds.
func gowasmEnvPrefix() string {
	v := strings.TrimSpace(os.Getenv(godashGoWasmEnv))
	if v == "" {
		return ""
	}
	return "GOWASM=" + shellQuote(v) + " "
}

// checkGoWasmVersion gates a stackswitch request on the selected toolchain
// being Go 1.28+. It runs after loadProjectEnvAt, so a GODASH_GO mirrored
// from custom.mk is already in the environment.
func checkGoWasmVersion() error {
	v := strings.TrimSpace(os.Getenv(godashGoWasmEnv))
	if v == "" || !gowasmNeedsGo128(v) {
		return nil
	}
	binary, major, minor, ok := selectedGoVersion()
	if !ok {
		return fmt.Errorf("%s=%s requires Go 1.28 or newer, but the version of %q could not be determined; select a toolchain with --go or %s",
			godashGoWasmEnv, v, binary, goBinaryEnv)
	}
	if major < 1 || (major == 1 && minor < 28) {
		return fmt.Errorf("%s=%s requires Go 1.28 or newer, but %q is go%d.%d; select a Go 1.28+ toolchain with --go or %s",
			godashGoWasmEnv, v, binary, major, minor, goBinaryEnv)
	}
	return nil
}
