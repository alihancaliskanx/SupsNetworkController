#!/bin/sh
set -e
mkdir -p /etc/SupsNetworkController /var/lib/SupsNetworkController
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl daemon-reload || true
    systemctl enable --now SupsNetworkController.service || true
elif command -v rc-update >/dev/null 2>&1; then
    rc-update add SupsNetworkController default || true
    rc-service SupsNetworkController restart || rc-service SupsNetworkController start || true
fi
