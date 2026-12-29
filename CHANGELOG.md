# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.2] - 2026-12-29

### Fixed
- Added Tor Exit and Tor Auto-Rotation controls to the Windows Startup Defaults tab.
- Reconciled `system` and `nodpi` together in `DefaultsApply` to avoid restarting `sing-box` twice on boot.

## [0.1.1] - 2026-12-29

### Changed
- Renamed macOS release artifacts from `darwin-*` to `macos-darwin-*`.

## [0.1.0] - 2026-12-29

### Added
- System-wide transparent proxy tunnel via `sing-box` TUN (`WinTun` on Windows, `/dev/net/tun` on Linux, `utun` on macOS) with automatic SOCKS5 UDP detection, HTTP CONNECT fallback, QUIC (`UDP/443`) blocking, and DNS over TLS (`1.1.1.1:853`).
- Embedded Go TLS-record-splitting NoDPI relay (`127.0.0.1:12346`) with Discord domain list, `ppy.sh` bypass, and automatic blocked-host learning (`AUTO_HOSTS`).
- Background daemon with local HTTP control API (`127.0.0.1:12349`), boot defaults (`defaults show|save|apply|set`), and 5-second watchdog with 3-failure hysteresis.
- Native service management for Windows (SCM), Linux (`systemd` / OpenRC), and macOS (`launchd`).
- Pure-Go Windows System Tray controller and native Win32 GDI+ dark control panel (fixed size, zero browser/WebView2 dependency).
- Tor daemon management (`tor exit|stop|newip|rotate`, `setup`, `browser`) with ControlPort cookie authentication and periodic identity rotation.
- GitHub SSH over port 443 (`ssh on|off|status`), shell environment exports (`env`), single-command runner (`run`), and interactive terminal menu.
- Automated multi-platform GitHub Release workflow for Windows (`x64`, `x86`, `arm64` Inno Setup installers and `.zip`), Linux (`.deb`, `.rpm`, `.pkg.tar.zst`, `.apk`, `.tar.gz` for `amd64`, `arm64`, `armv7`), and macOS (`.pkg`, `.tar.gz` for `arm64`, `amd64`).
