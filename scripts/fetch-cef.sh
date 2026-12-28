#!/usr/bin/env bash
# Fetches the CEF build pinned in third_party/cef.lock into third_party/cef.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
lock=$root/third_party/cef.lock
platform=${1:-macosarm64}
version=$(awk '$1=="version"{print $2}' "$lock")
sha=$(awk -v p="$platform" '$1==p{print $2}' "$lock")
[ -n "$sha" ] || { echo "no $platform build pinned in $lock" >&2; exit 1; }
dest=$root/third_party/cef
stamp=$dest/.fetched
if [ "$(cat "$stamp" 2>/dev/null || true)" = "$sha" ]; then exit 0; fi

tmp=$(mktemp -d "$root/third_party/.fetch.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
name="cef_binary_${version}_${platform}_minimal.tar.xz"
curl -fL --retry 3 -o "$tmp/cef.tar.xz" "https://cef-builds.spotifycdn.com/${name//+/%2B}"
echo "$sha  $tmp/cef.tar.xz" | shasum -a 256 -c - >/dev/null
mkdir "$tmp/cef"
tar xf "$tmp/cef.tar.xz" -C "$tmp/cef" --strip-components 1
echo "$sha" > "$tmp/cef/.fetched"
rm -rf "$dest"
mv "$tmp/cef" "$dest"
