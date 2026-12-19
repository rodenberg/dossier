#!/usr/bin/env bash
# Builds Dossier from source and installs it as /Applications/Dossier.app,
# replacing the copy there. A running copy from /Applications is asked to quit
# first and opened again afterwards.
#
# Usage: ./build.sh
set -euo pipefail

cd "$(dirname "$0")"
export PATH="$HOME/go/bin:$PATH"

APP_NAME="Dossier"
BUILT="bin/$APP_NAME.app"
TARGET="/Applications/$APP_NAME.app"
STAGING="/Applications/.$APP_NAME.app.new"
EXECUTABLE="$TARGET/Contents/MacOS/$APP_NAME"

for tool in go node npm wails3; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "error: $tool is not installed or not on the PATH." >&2
		[ "$tool" = wails3 ] && echo "Install it with: go install github.com/wailsapp/wails/v3/cmd/wails3@latest" >&2
		exit 1
	fi
done

if [ ! -w /Applications ]; then
	echo "error: /Applications is not writable for $(whoami). Run this from an administrator account." >&2
	exit 1
fi

echo "==> Building $APP_NAME (frontend, Go and the app bundle)"
wails3 task package
codesign --verify --deep --strict "$BUILT"

running() {
	pgrep -f "^$EXECUTABLE" >/dev/null 2>&1
}

was_running=false
if running; then
	was_running=true
	echo "==> Quitting the running $APP_NAME"
	osascript -e "tell application \"$TARGET\" to quit" >/dev/null 2>&1 || true
	for _ in $(seq 1 60); do
		running || break
		sleep 0.5
	done
	if running; then
		echo "error: $APP_NAME is still running." >&2
		echo "Quit it, then run ./build.sh again." >&2
		exit 1
	fi
fi

echo "==> Installing to $TARGET"
rm -rf "$STAGING"
ditto "$BUILT" "$STAGING"
rm -rf "$TARGET"
mv "$STAGING" "$TARGET"

# Lets Spotlight and the Dock see the new version right away.
LSREGISTER="/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
[ -x "$LSREGISTER" ] && "$LSREGISTER" -f "$TARGET" >/dev/null 2>&1 || true

version=$(/usr/libexec/PlistBuddy -c "Print :CFBundleShortVersionString" "$TARGET/Contents/Info.plist" 2>/dev/null || echo "unknown")
echo "==> Installed $APP_NAME $version"

# The copy in /Applications is the one to use; the build output goes.
echo "==> Removing $BUILT"
rm -rf "$BUILT"

if [ "$was_running" = true ]; then
	echo "==> Opening $APP_NAME again"
	open "$TARGET"
fi
