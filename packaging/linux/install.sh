#!/usr/bin/env bash
set -euo pipefail

if [ "${EUID:-$(id -u)}" -ne 0 ]; then
    echo "Please run as root: sudo ./install.sh" >&2
    exit 1
fi

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
install -Dm755 "$DIR/SupsNetworkController" /usr/bin/SupsNetworkController
install -Dm755 "$DIR/sing-box" /usr/bin/sing-box
install -Dm644 "$DIR/SupsNetworkController.service" /etc/systemd/system/SupsNetworkController.service
mkdir -p /etc/SupsNetworkController /var/lib/SupsNetworkController

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl daemon-reload
    systemctl enable --now SupsNetworkController.service
    echo "Installed and started SupsNetworkController.service"
else
    echo "Installed binaries to /usr/bin (systemd not active)"
fi
