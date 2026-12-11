#!/bin/sh
# Stops mwb and the menu bar app and removes what install.sh added.
# Leaves ~/.config/mwb and ~/Downloads/MWB in place.
set -u

domain="gui/$(id -u)"
for label in com.mwb.status com.mwb.agent; do
	launchctl bootout "$domain/$label" 2>/dev/null
	rm -f "$HOME/Library/LaunchAgents/$label.plist"
done
rm -rf "$HOME/Applications/MWB Status.app" "$HOME/.local/state/mwb" "$HOME/.local/bin/mwb"
echo "Uninstalled."
