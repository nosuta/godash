package main

import (
	"fmt"
	"os"
	"strings"
)

// This file contains shell scripts that mirror the legacy Makefile targets.
// They are embedded as Go strings and executed via `/bin/sh -c` by the build
// subcommands. $GODASH_MODULE_DIR (the resolved godash source directory) is
// exported by godashModuleBootstrap() in this file.

// protoGoScript returns the shell commands that regenerate Go protobuf code.
// It mirrors the PROTO_GO macro from the Makefile.
//
// The godash tooling and the shared `godash/options.proto` are resolved from
// the project's own Go module graph ($GODASH_MODULE_DIR, set by
// godashModuleBootstrap), so no godash source checkout is required.
func protoGoScript() string {
	return `
GOPATH_BIN="$(go env GOPATH)/bin"

go build -C go -o "$GOPATH_BIN/protoc-gen-go-godash" github.com/nosuta/godash/v2/cmd/protoc-gen-go-godash

# 0. Clean
rm -rf go/pb/*
mkdir -p go/pb

# 1. Generate standard Go protobuf (for non-TinyGo)
protoc -I=proto -I="$GODASH_MODULE_DIR/proto" \
  --plugin protoc-gen-go="$GOPATH_BIN/protoc-gen-go" \
  --go_out=go --go_opt=module="$GO_MODULE" proto/*.proto

# 2. Add build tag to standard Go files
for f in go/pb/*.pb.go; do
  if ! grep -q "go:build" "$f"; then
    if [ "$(uname)" = "Darwin" ]; then
      sed -i '' '1s/^/\/\/go:build !js\n\n/' "$f"
    else
      sed -i '1s/^/\/\/go:build !js\n\n/' "$f"
    fi
  fi
done

# 3. Temporarily move standard files to avoid overwrite
mkdir -p go/pb/tmp_std
mv go/pb/*.pb.go go/pb/tmp_std/

# 4. Generate Lite Go protobuf (for TinyGo) and godash protobuf
protoc -I=proto -I="$GODASH_MODULE_DIR/proto" \
  --plugin protoc-gen-go-lite="$GOPATH_BIN/protoc-gen-go-lite" \
  --plugin protoc-gen-go-godash="$GOPATH_BIN/protoc-gen-go-godash" \
  --go-lite_out=go --go-lite_opt=module="$GO_MODULE",features=marshal+unmarshal+size+equal+clone \
  --go-godash_out=go --go-godash_opt=module="$GO_MODULE",core_pkg=github.com/nosuta/godash/v2/pb \
  proto/*.proto

# 5. Rename Lite files and add build tag
for f in go/pb/*.pb.go; do
  if [ "$(uname)" = "Darwin" ]; then
    sed -i '' '1s/^/\/\/go:build js\n\n/' "$f"
  else
    sed -i '1s/^/\/\/go:build js\n\n/' "$f"
  fi
  mv "$f" "${f%.go}_lite.go"
done

# 6. Restore standard files
mv go/pb/tmp_std/*.pb.go go/pb/
rmdir go/pb/tmp_std

# 7. Generate MarshalVT wrappers for standard Go
go run -C go github.com/nosuta/godash/v2/cmd/gen_marshal_std "$PWD/go/pb"
`
}

// protoDartScript returns the shell commands that regenerate Dart protobuf code.
func protoDartScript() string {
	return `
GOPATH_BIN="$(go env GOPATH)/bin"

rm -rf lib/pb/*
mkdir -p lib/pb
go build -C go -o "$GOPATH_BIN/protoc-gen-dart-godash" github.com/nosuta/godash/v2/cmd/protoc-gen-dart-godash

protoc -I=proto -I="$GODASH_MODULE_DIR/proto" \
  --plugin protoc-gen-dart-godash="$GOPATH_BIN/protoc-gen-dart-godash" \
  --dart_out=lib/pb \
  --dart-godash_out=lib/pb \
  proto/*.proto
`
}

// applyGoLicensesScript runs go-licenses and writes the Dart licenses file.
// The template path is read from $GODASH_LICENSES_TPL, which the Go
// handler exports after writing the embedded template to a temp file.
func applyGoLicensesScript() string {
	return `
mkdir -p lib/licenses
go tool -C go go-licenses report . --template "$GODASH_LICENSES_TPL" > lib/licenses/licenses.g.dart 2> /dev/null
`
}

// updateWebScript is a no-op kept for legacy callers. Web assets are now
// extracted by godash itself (assets.ExtractWeb) instead of being copied
// from a platform_templates/ directory in the project.
func updateWebScript() string {
	return ""
}

// prepareAndroidScript runs `flutter create` for Android and patches the
// AndroidManifest to add INTERNET permission.
func prepareAndroidScript() string {
	return `
flutter create -e --platforms=android .
perl -pi -e 's/(<manifest .*?>)/$1\n    <uses-permission android:name="android.permission.INTERNET" \/>/' android/app/src/main/AndroidManifest.xml
`
}

// prepareIOSScript runs `flutter create` for iOS and patches the entitlements.
func prepareIOSScript() string {
	return `
flutter create -e --platforms=ios .
perl -pi -e 's/(<\/dict>)/<key>com.apple.security.network.client<\/key>\n<true\/>\n$1/' ios/Runner/DebugProfile.entitlements
perl -pi -e 's/(<\/dict>)/<key>com.apple.security.network.client<\/key>\n<true\/>\n$1/' ios/Runner/Release.entitlements
`
}

// prepareMacosScript runs `flutter create` for macOS and patches entitlements.
func prepareMacosScript() string {
	return `
flutter create -e --platforms=macos .
perl -pi -e 's/(<\/dict>)/<key>com.apple.security.network.client<\/key>\n<true\/>\n$1/' macos/Runner/DebugProfile.entitlements
perl -pi -e 's/(<\/dict>)/<key>com.apple.security.network.client<\/key>\n<true\/>\n$1/' macos/Runner/Release.entitlements
`
}

// prepareWebScript runs `flutter create` for web. The godash web assets
// (index.html, worker.js, flutter_bootstrap.js, _headers, wasm_exec.js,
// scroll_worker.js) are extracted by the Go handler after flutter create
// overwrites the default files.
func prepareWebScript() string {
	return `
flutter create -e --platforms=web .
`
}

// webDevCrossOriginHeaders are the cross-origin isolation headers the web dev
// server must send so the SQLite (OPFS) path works: without them the page is not
// cross-origin isolated and go-wasmsqlite fails with "OPFS is not supported".
// Production hosting gets the same headers from web/_headers. Passed as
// --web-header (key=value) so no project file is required.
const webDevCrossOriginHeaders = `--web-header "Cross-Origin-Opener-Policy=same-origin" --web-header "Cross-Origin-Embedder-Policy=require-corp"`

// webRunCommand is the flutter dev-server invocation used by `godash web run`.
// forwarded is the pre-quoted Flutter argument string from the CLI (empty for
// none). Godash's own flags come last so a conflicting user flag cannot win.
//
// Flutter's dart2wasm dev server (`--wasm`) already sets COOP/COEP itself.
// Adding godash's headers as well produces a duplicated value such as
// "credentialless, require-corp"; the browser then rejects the worker script
// with net::ERR_BLOCKED_BY_RESPONSE (coep-frame-resource-needs-coep-header).
// Only the DDC dev server needs godash's cross-origin headers.
func webRunCommand(forwarded string) string {
	cmd := `flutter run` + forwarded + ` -d web-server`
	if forwardedHasFlag(forwarded, "--wasm") {
		return cmd
	}
	return cmd + ` ` + webDevCrossOriginHeaders
}

// forwardedHasFlag reports whether the pre-quoted forwarded argument string
// contains flag as a standalone token. forwardArgs shell-quotes every argument
// (for example `'--wasm'`), so strip the quotes before comparing.
func forwardedHasFlag(forwarded, flag string) bool {
	for _, f := range strings.Fields(forwarded) {
		if strings.Trim(f, "'") == flag {
			return true
		}
	}
	return false
}

// flutterWebBuild is the Flutter build command for `godash web build`.
// GODASH_WEB_NO_WASM=1 builds Dart2JS + CanvasKit instead of dart2wasm +
// Skwasm, which is useful for comparing the two renderers' memory profiles.
func flutterWebBuild(forwarded string) string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GODASH_WEB_NO_WASM"))) {
	case "1", "true", "yes", "on":
		return `flutter build web` + forwarded + ` --release`
	default:
		return `flutter build web` + forwarded + ` --wasm --release`
	}
}

// webBuildShell is the target-specific shell for `godash web build` (run after
// protobuf generation + wiring): ensure the sqlite web assets, build the
// worker, generate licenses, then build the Flutter bundle. forwarded is the
// pre-quoted Flutter argument string from the CLI (empty for none); godash's
// required build flags come last so they win over a conflicting user flag.
func webBuildShell(forwarded string) string {
	return ensureSqliteWebAssetsScript() + "\n" +
		wasmReleaseScript() + "\n" +
		applyGoLicensesScript() + "\n" +
		flutterWebBuild(forwarded)
}

// webRunShell is the target-specific shell for `godash web run` (run after
// protobuf generation + wiring): ensure the sqlite web assets, build the Go
// worker, then start the dev server with the cross-origin isolation headers.
// forwarded is passed to `flutter run` as for webBuildShell.
func webRunShell(forwarded string) string {
	return ensureSqliteWebAssetsScript() + "\n" +
		wasmFullScript() + "\n" +
		webRunCommand(forwarded)
}

// buildScriptWebBuild returns the shell for `godash web build`.
func buildScriptWebBuild(e *projectEnv) string {
	return goModBootstrap() + "\n" + updateWebScript() + "\n" +
		protoShellScript() + "\n" + webBuildShell("")
}

// buildScriptWebRun returns the shell for `godash web run` (dev mode).
func buildScriptWebRun(e *projectEnv) string {
	return goModBootstrap() + "\n" + updateWebScript() + "\n" +
		protoShellScript() + "\n" + webRunShell("")
}

// buildScriptAndroidLibArm64 builds arm64-v8a shared lib.
func buildScriptAndroidLibArm64(e *projectEnv) string {
	ndkToolchain := e.NDKPath + "/toolchains/llvm/prebuilt/darwin-x86_64/bin"
	return fmt.Sprintf(`
CGO_ENABLED=1 GOOS=android GOARCH=arm64 \
CC="%s/aarch64-linux-android21-clang" \
go build -C go -ldflags="-w -s -extldflags=-Wl,-soname=%s" -buildmode=c-shared -tags='android' \
-o build/android-arm64-v8a/%s.so .
mkdir -p %s/arm64-v8a
cp go/build/android-arm64-v8a/%s.so %s/arm64-v8a/
`, ndkToolchain, e.LibName, e.LibName, e.AndroidPluginDir, e.LibName, e.AndroidPluginDir)
}

// buildScriptAndroidLibX86_64 builds x86_64 shared lib.
func buildScriptAndroidLibX86_64(e *projectEnv) string {
	ndkToolchain := e.NDKPath + "/toolchains/llvm/prebuilt/darwin-x86_64/bin"
	return fmt.Sprintf(`
CGO_ENABLED=1 GOOS=android GOARCH=amd64 \
CC="%s/x86_64-linux-android21-clang" \
go build -C go -ldflags="-w -s -extldflags=-Wl,-soname=%s" -buildmode=c-shared -tags='android' \
-o build/android-x86_64/%s.so .
mkdir -p %s/x86_64
cp go/build/android-x86_64/%s.so %s/x86_64/
`, ndkToolchain, e.LibName, e.LibName, e.AndroidPluginDir, e.LibName, e.AndroidPluginDir)
}

// buildScriptIOSLib builds iOS .a and xcframework.
func buildScriptIOSLib(e *projectEnv) string {
	return fmt.Sprintf(`
mkdir -p go/build/ios-arm64 %s/Headers $(dirname %s)
CGO_ENABLED=1 GOOS=ios GOARCH=arm64 CGO_CFLAGS="-fembed-bitcode" DEPLOYMENT_TARGET=%s \
SDK=iphoneos PLATFORM=ios CC="$PWD/clangwrap.sh" \
go build -C go -buildmode=c-archive -trimpath -tags='ios' \
-o build/ios-arm64/%s.a .
cp go/build/ios-arm64/%s.h %s/Headers/
rm -rf %s
xcodebuild -create-xcframework \
  -library go/build/ios-arm64/%s.a -headers %s/Headers \
  -output %s
`, e.IOSPluginDir, e.IOSFrameworkDir, e.IOSDeployment,
		e.LibName, e.LibName, e.IOSPluginDir,
		e.IOSFrameworkDir, e.LibName, e.IOSPluginDir, e.IOSFrameworkDir)
}

// buildScriptMacosLib builds macOS .a and xcframework.
func buildScriptMacosLib(e *projectEnv) string {
	macosCC := "$(xcrun --sdk " + e.MacosSDK + " --find clang)"
	macosSDKPath := "$(xcrun --sdk " + e.MacosSDK + " --show-sdk-path)"
	return fmt.Sprintf(`
mkdir -p go/build/macos-arm64 %s/Headers $(dirname %s)
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 SDK=%s CC=%s \
CGO_CFLAGS="-isysroot %s -mmacosx-version-min=%s" \
CGO_LDFLAGS="-isysroot %s -mmacosx-version-min=%s" \
go build -C go -ldflags='-w -s' -buildmode=c-archive -trimpath -tags debug \
-o build/macos-arm64/%s.a .
cp go/build/macos-arm64/%s.h %s/Headers/
rm -rf %s
xcodebuild -create-xcframework \
  -library go/build/macos-arm64/%s.a -headers %s/Headers \
  -output %s
`, e.MacosPluginDir, e.MacosFrameworkDir, e.MacosSDK, macosCC,
		macosSDKPath, e.MacosDeployment, macosSDKPath, e.MacosDeployment,
		e.LibName, e.LibName, e.MacosPluginDir,
		e.MacosFrameworkDir, e.LibName, e.MacosPluginDir, e.MacosFrameworkDir)
}

// wasmExecScript copies the standard Go wasm_exec.js into web/. The grep guards
// against a stale TinyGo glue file: the standard worker imports
// gojs.runtime.scheduleTimeoutEvent, which TinyGo's wasm_exec.js lacks.
func wasmExecScript() string {
	return `cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/ && grep -q "runtime.scheduleTimeoutEvent" web/wasm_exec.js`
}

// wasmExecTinyGoScript copies the wasm_exec.js from the TinyGo toolchain that
// compiles the worker. TinyGo's runtime imports change between releases (0.45
// added gojs.runtime.walltime), so a vendored copy drifts and the worker fails
// to instantiate after a toolchain bump.
func wasmExecTinyGoScript() string {
	return `cp "$(tinygo env TINYGOROOT)/targets/wasm_exec.js" web/wasm_exec.js`
}

// wasmFullScript builds the WASM worker using the standard Go compiler. The
// `debug` tag selects the debug main variant (slog.LevelDebug), so `godash web
// run` keeps the verbose per-RPC logs while the TinyGo release build stays at
// INFO and the noisy ones (now Debug) are suppressed.
func wasmFullScript() string {
	return wasmExecScript() + "\n" + `go mod -C go download
GOOS=js GOARCH=wasm go build -C go -tags debug -ldflags='-w -s' -o ../web/worker.wasm
` + splitWasmScript() + updateGoBuildVersionScript()
}

// splitWasmScript splits the worker into chunks below Cloudflare Pages' 25 MiB
// per-file limit. worker.js fetches worker.wasm.parts and concatenates the
// numbered parts before instantiation.
//
// A build that fits in one part keeps the unsplit web/worker.wasm instead, so
// worker.js can serve it with instantiateStreaming (compile while downloading)
// and still sees a manifest (no 404 probe for the unsplit file).
func splitWasmScript() string {
	return `
rm -f web/worker.wasm.parts web/worker.wasm.part.*
split -b 20971520 -d -a 1 web/worker.wasm web/worker.wasm.part.
parts=$(ls web/worker.wasm.part.* | wc -l | tr -d ' ')
if [ "$parts" -eq 1 ]; then
  rm -f web/worker.wasm.part.*
  printf '1\n' > web/worker.wasm.parts
else
  printf '%s\n' "$parts" > web/worker.wasm.parts
  rm -f web/worker.wasm
fi
`
}

// wasmTinyGoScript builds the WASM worker using TinyGo. The precise GC matters
// on Web: TinyGo's default conservative collector can keep unreachable objects
// alive through stale stack words, and the wasm linear heap never shrinks. A
// long-lived worker could then double its heap to 1.5 GiB even though the live
// set was a few hundred MiB.
func wasmTinyGoScript() string {
	return wasmExecTinyGoScript() + "\n" + `go mod -C go download
GOOS=js GOARCH=wasm tinygo build -C go -no-debug -panic=trap -opt=2 -gc=precise -o ../web/worker.wasm
` + splitWasmScript() + updateGoBuildVersionScript()
}

// wasmStdScript builds the release worker with the standard Go toolchain. Its
// heap grows by the GC goal instead of TinyGo's fixed "keep half the wasm heap
// free, then double" policy, and runtime/debug.SetMemoryLimit is honoured. The
// binary is larger (~34 MB vs ~18 MB) but the heap is far more predictable.
func wasmStdScript() string {
	return wasmExecScript() + "\n" + `go mod -C go download
GOOS=js GOARCH=wasm go build -C go -ldflags='-w -s' -o ../web/worker.wasm
` + splitWasmScript() + updateGoBuildVersionScript()
}

// wasmReleaseScript selects the release worker compiler. Standard Go is the
// default; GODASH_WEB_TINYGO=1 keeps the smaller TinyGo worker.
func wasmReleaseScript() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GODASH_WEB_TINYGO"))) {
	case "1", "true", "yes", "on":
		return wasmTinyGoScript()
	default:
		return wasmStdScript()
	}
}

// updateGoBuildVersionScript regenerates lib/version/version.dart using
// the gen_go_build_version tool resolved from the project's Go module graph.
func updateGoBuildVersionScript() string {
	return `go run -C go github.com/nosuta/godash/v2/cmd/gen_go_build_version ../lib/version/version.dart`
}

// sqliteDownloadScript downloads the sqlite3 wasm distribution and copies the
// relevant files into web/.
func sqliteDownloadScript() string {
	return `
curl -L -o /tmp/sqlite-wasm.zip https://sqlite.org/2026/sqlite-wasm-3530300.zip
unzip -o /tmp/sqlite-wasm.zip -d /tmp/sqlite-wasm
cp /tmp/sqlite-wasm/sqlite-wasm-3530300/jswasm/sqlite3.js web/sqlite3.js
cp /tmp/sqlite-wasm/sqlite-wasm-3530300/jswasm/sqlite3.wasm web/sqlite3.wasm
cp /tmp/sqlite-wasm/sqlite-wasm-3530300/jswasm/sqlite3-opfs-async-proxy.js web/sqlite3-opfs-async-proxy.js
rm -rf /tmp/sqlite-wasm /tmp/sqlite-wasm.zip
`
}

// sqliteOpfsDeletePatchScript applies godash's OPFS quota workaround to the
// downloaded SQLite proxy. Chromium does not include writes through a
// FileSystemSyncAccessHandle in its persisted File System/.usage file, but
// removeEntry() subtracts the deleted file's size anyway. Repeatedly deleting
// SQLite rollback journals can therefore drive the saved usage negative;
// after a restart Chromium reads it back as roughly 2^32. Truncating each
// file to zero before removeEntry() makes removeEntry() subtract nothing.
// The marker makes the patch idempotent, while a missing upstream anchor is
// a deliberate build failure so a future SQLite update is reviewed instead
// of silently losing the workaround.
func sqliteOpfsDeletePatchScript() string {
	return `
# Apply the OPFS delete workaround to the SQLite async proxy.
if [ -f web/sqlite3-opfs-async-proxy.js ] && ! grep -q 'opfs-truncate-before-removeEntry' web/sqlite3-opfs-async-proxy.js; then
  perl -0pi -e '
    s/await fh\.dirHandle\.removeEntry\(fh\.filenamePart\)/await deleteEntry(fh.dirHandle, fh.filenamePart)/s;
    s/await hDir\.removeEntry\(filenamePart, \{recursive\}\)/await deleteEntry(hDir, filenamePart, recursive)/s;
    s/await hDir\.removeEntry\(filenamePart\);/await deleteEntry(hDir, filenamePart);/s;
    my $helper = q~
  // opfs-truncate-before-removeEntry
  // Chromium 401692415: writes through a FileSystemSyncAccessHandle do not
  // update the persisted File System/.usage file, but removeEntry() subtracts
  // the deleted file size anyway. Truncate the file to zero first so the
  // deletion subtracts nothing and the saved usage cannot underflow.
  const deleteEntry = async (hDir, filenamePart, recursive = false) => {
    let sah;
    try {
      const hFile = await hDir.getFileHandle(filenamePart);
      sah = await hFile.createSyncAccessHandle();
      sah.truncate(0);
      await sah.flush();
    } catch (e) {
      // Directories and locked files cannot be truncated; removeEntry() below
      // remains the delete operation and will report any real failure.
    } finally {
      try { sah?.close(); } catch (e) {}
    }
    return hDir.removeEntry(filenamePart, {recursive});
  };
~;
    my $anchor = "  const closeSyncHandleNoThrow = async (fh)=>{\n    try{await closeSyncHandle(fh)}\n    catch(e){\n      warn(\"closeSyncHandleNoThrow() ignoring:\",e,fh);\n    }\n  };";
    my $pos = index($_, $anchor);
    die "sqlite OPFS proxy patch anchor not found\n" if $pos < 0;
    substr($_, $pos + length($anchor), 0) = $helper;
  ' web/sqlite3-opfs-async-proxy.js
fi
`
}

// ensureSqliteWebAssetsScript downloads the sqlite3 wasm distribution into web/
// when it is missing. The web worker importScripts()es sqlite3.js at startup and
// go-wasmsqlite loads the adjacent sqlite3.wasm, so both must be served next to
// worker.wasm. Projects that never open a database still get them; the download
// is skipped once present. The OPFS delete patch is applied on every web
// build/run so an already-downloaded asset is repaired without forcing a
// clean.
func ensureSqliteWebAssetsScript() string {
	return `
# Ensure sqlite3.js exists; download if missing
if [ ! -f web/sqlite3.js ]; then
` + sqliteDownloadScript() + `
fi
` + sqliteOpfsDeletePatchScript()
}

// prepareWasmTestScript materialises the go_js_wasm_exec harness into
// .godash/go_js_wasm_exec and installs it. The harness is a nested Go module,
// so it only ships inside a path-replace checkout (a published module zip
// excludes nested modules): when it is unavailable the step is skipped with a
// notice so normal builds are unaffected.
func prepareWasmTestScript() string {
	return `
HARNESS_SRC="$GODASH_MODULE_DIR/cmd/go_js_wasm_exec"
if [ -d "$HARNESS_SRC" ]; then
  mkdir -p .godash/go_js_wasm_exec
  cp -R "$HARNESS_SRC/." .godash/go_js_wasm_exec/
  cp web/sqlite3.js .godash/go_js_wasm_exec/
  cp web/sqlite3.wasm .godash/go_js_wasm_exec/
  cp web/sqlite3-opfs-async-proxy.js .godash/go_js_wasm_exec/
  cp web/scroll_worker.js .godash/go_js_wasm_exec/
  go build -C .godash/go_js_wasm_exec -o "$(go env GOPATH)/bin/go_js_wasm_exec" .
else
  echo "note: go_js_wasm_exec source not present (versioned godash module); skipping wasm test runner setup" >&2
fi
`
}

// protoShellScript returns the protobuf regeneration shell (Go + Dart).
func protoShellScript() string {
	return protoGoScript() + "\n" + protoDartScript()
}

// flutterCreateBlocks returns the conditional `flutter create` shell that
// creates any platform directory that does not yet exist.
func flutterCreateBlocks(createMissingPlatforms bool) string {
	if !createMissingPlatforms {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
if [ ! -d web ]; then
`)
	b.WriteString(prepareWebScript())
	b.WriteString(`
fi
if [ ! -d android ]; then
`)
	b.WriteString(prepareAndroidScript())
	b.WriteString(`
fi
if [ ! -d ios ]; then
`)
	b.WriteString(prepareIOSScript())
	b.WriteString(`
fi
if [ ! -d macos ]; then
`)
	b.WriteString(prepareMacosScript())
	b.WriteString(`
fi
`)
	return b.String()
}

// goModBootstrap returns the standard `go mod` preparation shell (tidy,
// download, install tools, activate protoc plugin) followed by the godash
// module resolution/materialisation step.
func goModBootstrap() string {
	return `
dart pub global activate protoc_plugin
go mod -C go tidy
go -C go mod download
go -C go install tool
` + godashModuleBootstrap()
}

// godashModuleBootstrap resolves the godash source directory from the
// project's own Go module graph and materialises the native_internal Flutter
// plugin into the project-local plugin directory (unless the project already
// points native_internal straight at a path-replace checkout).
//
// GODASH_MODULE_DIR points at the module cache for a versioned dependency, or
// at the local checkout for a path replace. Because the cache is read-only and
// a published module zip excludes nested modules, everything the build needs
// must be copied into the project: native_internal lives at
// <module>/packages/native_internal (part of the module tree), while the
// go_js_wasm_exec harness (a nested module) only exists for path replaces.
func godashModuleBootstrap() string {
	return `
GODASH_MODULE_DIR="$(go -C go list -m -f '{{.Dir}}' github.com/nosuta/godash/v2)"
if [ -z "$GODASH_MODULE_DIR" ]; then
  echo "error: github.com/nosuta/godash/v2 is not in the Go module graph (run 'go mod tidy' in go/)" >&2
  exit 1
fi
export GODASH_MODULE_DIR
if [ "$GODASH_MATERIALIZE_NATIVE" = "1" ]; then
  mkdir -p "$GODASH_NATIVE_DIR"
  # Make any existing copy writable first (a previous run may have copied the
  # read-only module cache modes), then copy, then unlock again.
  chmod -R u+w "$GODASH_NATIVE_DIR" 2>/dev/null || true
  cp -R "$GODASH_MODULE_DIR/packages/native_internal/." "$GODASH_NATIVE_DIR/"
  # cp preserves the module cache's read-only directory modes; the native build
  # scripts must be able to mkdir/cp into the plugin afterwards.
  chmod -R u+w "$GODASH_NATIVE_DIR"
  rm -rf "$GODASH_NATIVE_DIR/.dart_tool" "$GODASH_NATIVE_DIR/pubspec.lock"
fi
`
}

// buildPrepareScript returns the full prepare pipeline (legacy combined
// shell). Prefer protoShellScript + writeWiringFiles + licensesShellScript
// + flutterCreateBlocks for new code paths.
func buildPrepareScript(e *projectEnv, createMissingPlatforms bool) string {
	return goModBootstrap() + "\n" +
		protoShellScript() + "\n" +
		applyGoLicensesScript() + "\n" +
		flutterCreateBlocks(createMissingPlatforms)
}

// buildPrepareWasmTestScript downloads sqlite3 wasm assets (if missing) and
// prepares the go_js_wasm_exec tool.
func buildPrepareWasmTestScript() string {
	var b strings.Builder
	b.WriteString(godashModuleBootstrap())
	b.WriteString(ensureSqliteWebAssetsScript())
	b.WriteString(prepareWasmTestScript())
	return b.String()
}

// buildCleanScript removes build artifacts and runs `flutter clean`.
func buildCleanScript(e *projectEnv) string {
	return fmt.Sprintf(`
rm -f web/wasm_exec.js
rm -f web/sqlite3.js
rm -f web/sqlite3-opfs-async-proxy.js
rm -f web/sqlite3.wasm
rm -rf go/build/
rm -rf go/pb/
rm -rf lib/pb/
rm -rf .godash/go_js_wasm_exec
rm -rf %s/Headers
rm -rf %s/Headers
rm -rf %s
rm -rf %s
rm -f %s/x86_64/%s.so
rm -f %s/arm64-v8a/%s.so
rm -f lib/version/version.dart
flutter clean
`, e.IOSPluginDir, e.MacosPluginDir, e.IOSFrameworkDir, e.MacosFrameworkDir,
		e.AndroidPluginDir, e.LibName, e.AndroidPluginDir, e.LibName)
}

// buildResetScript removes platform directories and runs clean.
func buildResetScript(e *projectEnv) string {
	return buildCleanScript(e) + `
rm -rf web
rm -rf android
rm -rf ios
rm -rf macos
`
}
