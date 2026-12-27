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

## Building with Wails CLI

The runnable Wails v2 packaging module lives under `desktop/app/` (with an isolated `go.mod` so the root module remains pure Go and zero-CGO).

1. Install Wails v2 CLI (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.4`).
2. Run the cross-platform packaging script:
   ```sh
   bash scripts/build-desktop.sh /tmp/linyan-desktop-out
   ```
   On macOS Apple Silicon this produces a self-signed `linyan.app` (`Mach-O 64-bit executable arm64`) bundling `linyan-daemon` inside `Contents/Resources/`. Temporary copied assets and `desktop/app/build/` are automatically cleaned on exit.
3. Cloud packaging for `macos-15` and `windows-latest` is available via `.github/workflows/desktop-package.yml` (`workflow_dispatch`).
