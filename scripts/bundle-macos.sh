#!/usr/bin/env bash
# Lays the helper out as the app bundle Chromium expects on macOS: the framework
# and one helper app per process type under Contents/Frameworks.
# usage: bundle-macos.sh <browser-exe> <subprocess-exe> <cef-dir> <companion-dir> <out.app>
set -euo pipefail
browser=$1 subprocess=$2 cef=$3 companion=$4 app=$5
id=dev.ggstaxx.ggcef
version=$(awk '/#define CEF_VERSION /{gsub(/"/,"",$3); split($3,v,"+"); print v[1]}' "$cef/include/cef_version.h")

plist() { # <path> <executable> <bundle id>
  cat > "$1" <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>$2</string>
<key>CFBundleIdentifier</key><string>$3</string>
<key>CFBundleName</key><string>$2</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>CFBundleVersion</key><string>$version</string>
<key>LSMinimumSystemVersion</key><string>12.0</string>
<key>LSUIElement</key><true/>
<key>NSSupportsAutomaticGraphicsSwitching</key><true/>
<key>NSCameraUsageDescription</key><string>A web page wants to use the camera.</string>
<key>NSMicrophoneUsageDescription</key><string>A web page wants to use the microphone.</string>
<key>NSLocationUsageDescription</key><string>A web page wants to know where you are.</string>
</dict></plist>
P
}

rm -rf "$app"
fw=$app/Contents/Frameworks
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/companion" "$fw"
cp "$companion"/* "$app/Contents/Resources/companion/"
cp "$browser" "$app/Contents/MacOS/ggcef"
plist "$app/Contents/Info.plist" ggcef "$id"
# -c clones on APFS, so a rebuild does not copy the 300 MB framework.
cp -cR "$cef/Release/Chromium Embedded Framework.framework" "$fw/" 2>/dev/null ||
  cp -R "$cef/Release/Chromium Embedded Framework.framework" "$fw/"
for kind in "" Alerts GPU Plugin Renderer; do
  name="ggcef Helper${kind:+ ($kind)}"
  lower=$(printf %s "$kind" | tr '[:upper:]' '[:lower:]')
  h=$fw/$name.app
  mkdir -p "$h/Contents/MacOS" "$h/Contents/Resources" # the sandbox names Resources
  cp "$subprocess" "$h/Contents/MacOS/$name"
  plist "$h/Contents/Info.plist" "$name" "$id.helper${lower:+.$lower}"
done
# Ad hoc, inside out. A release signs with a real identity instead.
sign=${GGCEF_SIGN_IDENTITY:--}
codesign --force -s "$sign" "$fw/Chromium Embedded Framework.framework" 2>/dev/null
for h in "$fw"/*.app "$app"; do codesign --force -s "$sign" "$h" 2>/dev/null; done
