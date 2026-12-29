#!/bin/sh
set -e
mkdir -p "/Library/Application Support/SupsNetworkController"
launchctl bootout system /Library/LaunchDaemons/com.sups.networkcontroller.plist 2>/dev/null || true
launchctl bootstrap system /Library/LaunchDaemons/com.sups.networkcontroller.plist || true
