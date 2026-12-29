# SupsNetworkController

System-wide transparent proxy tunnel (TCP, SOCKS5 UDP, DNS over TLS) and TLS-split NoDPI controller for Windows and Linux, backed by `sing-box`.

## Release Packages

Tagged releases (`v*`) publish ready-to-install packages for:

- **Windows (`x64`, `x86`, `arm64`):** Inno Setup installers (`*-windows-x64-setup.exe`, `*-windows-x86-setup.exe`, `*-windows-arm64-setup.exe`) and portable `.zip` archives. Includes the Windows Service, CLI, System Tray icon, and native Win32 dark control panel.
- **macOS (`arm64` Apple Silicon, `amd64` Intel):** `.pkg` installers and `.tar.gz` archives with `launchd` daemon (`CLI`).
- **Ubuntu / Debian / Mint (`amd64`, `arm64`, `armv7`):** `.deb` packages with `systemd` service.
- **Fedora / RHEL / Rocky / Alma / openSUSE (`amd64`, `arm64`, `armv7`):** `.rpm` packages with `systemd` service.
- **Arch / CachyOS / Manjaro (`amd64`, `arm64`, `armv7`):** `.pkg.tar.zst` packages with `systemd` service.
- **Alpine Linux (`amd64`, `arm64`, `armv7`):** `.apk` packages with `OpenRC` service.
- **Generic Linux (`amd64`, `arm64`, `armv7`):** `.tar.gz` archives with `install.sh` / `uninstall.sh`.

## Usage

```bash
SupsNetworkController addr 192.168.49.1:8000
SupsNetworkController system proxy
SupsNetworkController nodpi on
SupsNetworkController defaults save
SupsNetworkController status
```

## Build from Source

```bash
# Linux (CLI + systemd service)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/SupsNetworkController ./cmd/SupsNetworkController

# Windows x64 (CLI/service + System Tray/GUI)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/SupsNetworkController.exe ./cmd/SupsNetworkController
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-H=windowsgui -s -w" -o dist/SupsNetworkController-tray.exe ./cmd/SupsNetworkController-tray

# Windows x86 (32-bit)
CGO_ENABLED=0 GOOS=windows GOARCH=386 go build -trimpath -ldflags="-s -w" -o dist/SupsNetworkController-x86.exe ./cmd/SupsNetworkController
CGO_ENABLED=0 GOOS=windows GOARCH=386 go build -trimpath -ldflags="-H=windowsgui -s -w" -o dist/SupsNetworkController-tray-x86.exe ./cmd/SupsNetworkController-tray
```
