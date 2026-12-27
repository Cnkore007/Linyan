# 灵衍 · Linyan Desktop Shell (`desktop/wails/`)

Thin desktop shell skeleton built around Wails v2 conventions while keeping the core Go module (`go.mod`) free of GUI/CGO dependencies.

## Layout

| File | Build tag | Purpose |
| --- | --- | --- |
| `wails.json` | — | Wails v2 config pointing frontend assets to `../frontend`. |
| `shell_contract.go` | none (pure stdlib) | `TrayStatus`, `ShortcutBinding`, `GovernorSnapshot`, `ValidateLoopbackAddr`, and `BuildTrayMenu`. Always compiles cleanly with `go build ./...` and `CGO_ENABLED=0`. |
| `shell_contract_test.go` | none (pure stdlib) | Unit tests for tray states, pause reasons, JSON compatibility, shortcuts, and loopback validation. |
| `app.go` | `//go:build wails` | Lifecycle wrapper for starting `linyan-daemon` strictly on loopback, polling `/api/governor` for tray pause reasons, and registering global shortcuts via `ShortcutRegistrar`. |

## Safety Defaults

- **Loopback only**: `ValidateLoopbackAddr` rejects non-loopback hosts (`0.0.0.0`, LAN IPs, hostnames other than `localhost`).
- **Pause reason visibility**: Tray menus always expose the current foreground-yield/pause reason while keeping control actions (`open_main`, `mode_*`, `quit`) enabled.
- **Zero hidden dependencies**: Root `go.mod` is intentionally unchanged; `wails` CLI is optional and only required when packaging a native desktop binary.

## Running Tests (No Wails CLI Required)

```sh
go vet ./desktop/wails/...
go test -race ./desktop/wails/...
```

## Building with Wails CLI (When Available)

1. Install Go, Node.js, platform WebView prerequisites (WebKit on macOS/Linux, WebView2 on Windows), and the Wails v2 CLI (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`).
2. Build the daemon binary (`linyan-daemon`) and frontend assets:
   ```sh
   go build -o desktop/wails/linyan-daemon ./cmd/linyan-daemon
   cd desktop/frontend && npm ci && npm run build
   ```
3. In a dedicated packaging branch, add Wails runtime wiring (`main.go` calling `wails.Run` with `App.Startup`, `App.Shutdown`, a platform `TrayAdapter`, and a `ShortcutRegistrar`), then run:
   ```sh
   cd desktop/wails
   wails dev -tags wails
   wails build -tags wails
   ```
