#!/bin/sh
set -e
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl disable --now SupsNetworkController.service >/dev/null 2>&1 || true
    systemctl daemon-reload || true
elif command -v rc-update >/dev/null 2>&1; then
    rc-service SupsNetworkController stop >/dev/null 2>&1 || true
    rc-update del SupsNetworkController default >/dev/null 2>&1 || true
fi
