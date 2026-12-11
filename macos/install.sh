#!/bin/sh
# Builds mwb and the MWB Status menu bar app, and starts both at login.
#
# Set MWB_CODESIGN_IDENTITY to a code signing identity in your keychain so the
# Accessibility permission survives rebuilds. Without it the binaries are
# ad-hoc signed and you must grant Accessibility again after each install.
set -eu

cd "$(dirname "$0")/.."
identity="${MWB_CODESIGN_IDENTITY:--}"
bin="$HOME/.local/bin/mwb"
app="$HOME/Applications/MWB Status.app"
agents="$HOME/Library/LaunchAgents"
domain="gui/$(id -u)"

mkdir -p "$HOME/.local/bin" "$app/Contents/MacOS" "$agents"

go build -o "$bin" ./cmd/mwb
codesign -s "$identity" -f -i com.mwb.agent "$bin"

swiftc -O -swift-version 5 -o "$app/Contents/MacOS/MWBStatus" macos/menubar/MWBStatus.swift
cat > "$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.mwb.status</string>
<key>CFBundleName</key><string>MWB Status</string>
<key>CFBundleExecutable</key><string>MWBStatus</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>1.0</string>
<key>LSUIElement</key><true/>
<key>LSMinimumSystemVersion</key><string>13.0</string>
</dict></plist>
PLIST
codesign -s "$identity" -f "$app"

cat > "$agents/com.mwb.agent.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.mwb.agent</string>
<key>ProgramArguments</key><array><string>$bin</string></array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
<key>StandardOutPath</key><string>/tmp/mwb.log</string>
<key>StandardErrorPath</key><string>/tmp/mwb.err.log</string>
</dict></plist>
PLIST

cat > "$agents/com.mwb.status.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.mwb.status</string>
<key>ProgramArguments</key><array><string>$app/Contents/MacOS/MWBStatus</string></array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
<key>LimitLoadToSessionType</key><string>Aqua</string>
</dict></plist>
PLIST

if [ ! -f "$HOME/.config/mwb/config.toml" ]; then
	echo "Create ~/.config/mwb/config.toml before mwb can connect. See README.md."
fi

for label in com.mwb.agent com.mwb.status; do
	launchctl bootout "$domain/$label" 2>/dev/null || true
	launchctl bootstrap "$domain" "$agents/$label.plist"
done

echo "Installed. Grant Accessibility to $bin in System Settings > Privacy & Security."
