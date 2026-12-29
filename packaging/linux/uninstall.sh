#!/usr/bin/env bash
set -euo pipefail

if [ "${EUID:-$(id -u)}" -ne 0 ]; then
    echo "Please run as root: sudo ./uninstall.sh" >&2
    exit 1
fi

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl disable --now SupsNetworkController.service 2>/dev/null || true
    systemctl daemon-reload || true
fi

rm -f /etc/systemd/system/SupsNetworkController.service /usr/bin/SupsNetworkController /usr/bin/sing-box
echo "Uninstalled SupsNetworkController"
