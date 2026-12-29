# SupsNetworkController

System-wide transparent proxy tunnel for Windows backed by `sing-box` and WinTun.

## Build (cross-compile from Linux)

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/SupsNetworkController.exe ./cmd/SupsNetworkController
```

## Runtime Files

Place these in the same directory on Windows:

- `SupsNetworkController.exe`
- `sing-box.exe` (v1.12+)
- `wintun.dll` (amd64)

## Usage (Administrator PowerShell / Terminal)

```powershell
.\SupsNetworkController.exe addr 192.168.49.1:8000
.\SupsNetworkController.exe system proxy
.\SupsNetworkController.exe nodpi on
.\SupsNetworkController.exe status
.\SupsNetworkController.exe nodpi off
.\SupsNetworkController.exe system normal
```
