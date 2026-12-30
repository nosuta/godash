#!/bin/sh
# Compares the vendored Dart API headers against the installed Dart SDK.
#
# The Dart API DL layer tolerates minor version differences (checked at
# runtime by Dart_InitializeApiDL), but a major version bump is breaking:
# the vendored headers in this directory would no longer describe the VM
# they are built against. This script fails when the major versions differ
# so the bump is caught in CI instead of as an opaque init failure.
#
# Usage: check_sdk_major.sh [SDK_INCLUDE_DIR]
# SDK_INCLUDE_DIR defaults to $DART_SDK_INCLUDE, else the include/ directory
# next to the `dart` binary found on PATH.
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
vendored="$script_dir/dart_version.h"

include_dir=${1:-${DART_SDK_INCLUDE:-}}
if [ -z "$include_dir" ]; then
  # Try the usual SDK layouts: a standalone Dart SDK (bin/../include) and a
  # Flutter checkout (bin/cache/dart-sdk/include, also reached via the
  # flutter/dart shims in bin/). The first candidate that actually contains
  # dart_version.h wins.
  candidates=""
  if [ -n "${FLUTTER_ROOT:-}" ]; then
    candidates="$FLUTTER_ROOT/bin/cache/dart-sdk/include"
  fi
  for tool in dart flutter; do
    if command -v "$tool" >/dev/null 2>&1; then
      tool_dir=$(dirname "$(command -v "$tool")")
      candidates="$candidates $tool_dir/../include $tool_dir/cache/dart-sdk/include"
    fi
  done
  for candidate in $candidates; do
    if [ -f "$candidate/dart_version.h" ]; then
      include_dir=$candidate
      break
    fi
  done
fi
if [ -z "$include_dir" ] || [ ! -f "$include_dir/dart_version.h" ]; then
  echo "error: Dart SDK headers not found (looked in '${include_dir:-<unset>}'); pass the SDK include directory as an argument or set DART_SDK_INCLUDE" >&2
  exit 1
fi
sdk_header="$include_dir/dart_version.h"

version_of() {
  awk -v key="$2" '$1 == "#define" && $2 == key { print $3; exit }' "$1"
}

vendored_major=$(version_of "$vendored" DART_API_DL_MAJOR_VERSION)
vendored_minor=$(version_of "$vendored" DART_API_DL_MINOR_VERSION)
sdk_major=$(version_of "$sdk_header" DART_API_DL_MAJOR_VERSION)
sdk_minor=$(version_of "$sdk_header" DART_API_DL_MINOR_VERSION)

if [ -z "$vendored_major" ] || [ -z "$sdk_major" ]; then
  echo "error: could not read DART_API_DL_MAJOR_VERSION from vendored='$vendored_major' sdk='$sdk_major'" >&2
  exit 1
fi

if [ "$vendored_major" != "$sdk_major" ]; then
  echo "error: Dart API major version mismatch: vendored=$vendored_major.$vendored_minor sdk=$sdk_major.$sdk_minor" >&2
  echo "The Dart SDK bumped DART_API_DL_MAJOR_VERSION. Sync the vendored headers in dart_api/ from the SDK include directory before releasing." >&2
  exit 1
fi

if [ "$vendored_minor" != "$sdk_minor" ]; then
  echo "note: Dart API minor version differs (vendored=$vendored_major.$vendored_minor sdk=$sdk_major.$sdk_minor); tolerated at runtime, sync is optional"
else
  echo "ok: Dart API version matches ($vendored_major.$vendored_minor)"
fi
