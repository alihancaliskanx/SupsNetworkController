#!/usr/bin/env bash
set -euo pipefail

if [ "${EUID:-$(id -u)}" -ne 0 ]; then
    echo "Please run as root: sudo ./install.sh" >&2
    exit 1
fi

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
mkdir -p /usr/local/bin "/Library/Application Support/SupsNetworkController"
install -m 755 "$DIR/SupsNetworkController" /usr/local/bin/SupsNetworkController
install -m 755 "$DIR/sing-box" /usr/local/bin/sing-box
install -m 644 "$DIR/com.sups.networkcontroller.plist" /Library/LaunchDaemons/com.sups.networkcontroller.plist

launchctl bootout system /Library/LaunchDaemons/com.sups.networkcontroller.plist 2>/dev/null || true
launchctl bootstrap system /Library/LaunchDaemons/com.sups.networkcontroller.plist
echo "Installed and started com.sups.networkcontroller"
