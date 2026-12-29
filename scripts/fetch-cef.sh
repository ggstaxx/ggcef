#!/usr/bin/env bash
# Fetches the CEF build pinned in third_party/cef.lock into third_party/cef/<platform>.
# usage: fetch-cef.sh [platform], this computer's by default
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
lock=$root/third_party/cef.lock
here() {
  local arch; arch=$(uname -m)
  case $(uname -s) in
    Darwin) [ "$arch" = arm64 ] && echo macosarm64 || echo macosx64 ;;
    Linux) [ "$arch" = aarch64 ] && echo linuxarm64 || echo linux64 ;;
    # A shell for x64 is x64 to itself on arm64 too.
    MINGW*|MSYS*) case "$(uname -s) ${PROCESSOR_IDENTIFIER:-}" in *ARM*) echo windowsarm64 ;; *) echo windows64 ;; esac ;;
    *) echo "no CEF for $(uname -s)" >&2; exit 1 ;;
  esac
}
platform=${1:-$(here)}
version=$(awk '$1=="version"{print $2}' "$lock")
sha=$(awk -v p="$platform" '$1==p{print $2}' "$lock")
[ -n "$sha" ] || { echo "no $platform build pinned in $lock" >&2; exit 1; }
dest=$root/third_party/cef/$platform
if [ "$(cat "$dest/.fetched" 2>/dev/null || true)" = "$sha" ]; then exit 0; fi

mkdir -p "$root/third_party/cef"
tmp=$(mktemp -d "$root/third_party/.fetch.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
name="cef_binary_${version}_${platform}_minimal.tar.xz"
curl -fL --retry 3 -o "$tmp/cef.tar.xz" "https://cef-builds.spotifycdn.com/${name//+/%2B}"
if command -v sha256sum >/dev/null; then sum=$(sha256sum "$tmp/cef.tar.xz"); else sum=$(shasum -a 256 "$tmp/cef.tar.xz"); fi
[ "${sum%% *}" = "$sha" ] || { echo "$name is not the build pinned: ${sum%% *}" >&2; exit 1; }
mkdir "$tmp/cef"
tar=tar
# That of Git for Windows needs an xz; Windows' own does not.
[[ $platform == windows* && -x ${SYSTEMROOT:-}/System32/tar.exe ]] && tar=$SYSTEMROOT/System32/tar.exe
(cd "$tmp" && "$tar" -xf cef.tar.xz -C cef --strip-components 1)
if [[ $platform == linux* ]]; then
  # Its symbols are nine tenths of its 2.5 GB.
  strip=${STRIP:-}
  if [ -z "$strip" ] && command -v llvm-strip >/dev/null; then strip=llvm-strip; fi
  if [ -z "$strip" ] && [ "$(uname -s)" = Linux ] && [ "$(here)" = "$platform" ]; then strip=strip; fi
  if [ -n "$strip" ]; then
    "$strip" "$tmp/cef/Release/libcef.so" "$tmp/cef/Release/libvk_swiftshader.so"
  else
    echo "warning: no strip for $platform (set STRIP); libcef.so keeps its symbols" >&2
  fi
fi
echo "$sha" > "$tmp/cef/.fetched"
rm -rf "$dest"
mv "$tmp/cef" "$dest"
