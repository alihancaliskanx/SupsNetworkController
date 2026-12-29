#!/usr/bin/env bash
set -euo pipefail

if [ "${EUID:-$(id -u)}" -ne 0 ]; then
    echo "Please run as root: sudo ./uninstall.sh" >&2
    exit 1
fi

launchctl bootout system /Library/LaunchDaemons/com.sups.networkcontroller.plist 2>/dev/null || true
rm -f /Library/LaunchDaemons/com.sups.networkcontroller.plist /usr/local/bin/SupsNetworkController /usr/local/bin/sing-box
echo "Uninstalled SupsNetworkController"
