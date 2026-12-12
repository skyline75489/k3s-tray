# k3s-tray

A lightweight Windows system tray wrapper for managing a local `k3s.exe` control-plane / embedded etcd node, built in pure Go (`CGO_ENABLED=0`) with [`egoist/mygo`](https://github.com/egoist/mygo).

## Features
- **Process lifecycle**: Starts `k3s.exe server --config C:\k3s\config.yaml` hidden (`CREATE_NO_WINDOW`), attaches a Windows Job Object (`KILL_ON_JOB_CLOSE`) to prevent orphaned processes, and auto-restarts on unexpected exit.
- **Native tray flyout**: Left-click the tray icon for live K3s process state, `/readyz`, control-plane endpoints, embedded etcd health/Raft role/DB size/proposals, and a live `k3s.log` tail.
- **Dynamic tray icon**: Green (Ready), Yellow (Starting/Degraded), Red (Stopped).
- **Run at Logon**: Toggle an elevated Windows Task Scheduler logon task (falls back to a Startup folder shortcut).

## Build

Requires Go 1.27.3+.

```powershell
$env:CGO_ENABLED = "0"
go build -ldflags="-H windowsgui -w -s" -o k3s-tray.exe .
```

## Flags

```
-k3s              Path to k3s.exe (default: C:\Users\skyline\Projects\k3s\bin\k3s.exe)
-config           Path to k3s config.yaml (default: C:\k3s\config.yaml)
-kubeconfig       Path to k3s kubeconfig (default: C:\k3s\k3s.yaml)
-log              Path to k3s log file (default: C:\k3s\k3s.log)
-api-url          Local K3s API URL (default: https://127.0.0.1:6443)
-etcd-metrics-url Local etcd metrics/health URL (default: http://127.0.0.1:2381)
-no-autostart     Do not start k3s.exe automatically on launch
```
