#!/usr/bin/env bash
set -euo pipefail

repo_root="$(git rev-parse --show-toplevel)"
out_dir="${1:-/tmp/linyan-desktop-out}"
mkdir -p "$out_dir"

wails_bin="${WAILS_BIN:-$(command -v wails || true)}"
if [ -z "$wails_bin" ] && [ -x "$(go env GOPATH)/bin/wails" ]; then
  wails_bin="$(go env GOPATH)/bin/wails"
fi
if [ -z "$wails_bin" ]; then
  echo "error: wails CLI not found. Install via: go install github.com/wailsapp/wails/v2/cmd/wails@latest" >&2
  exit 1
fi

saved_index="$(mktemp)"
cp "$repo_root/desktop/app/assets/index.html" "$saved_index"
cleanup() {
  rm -rf "$repo_root/desktop/app/assets/assets"
  cp "$saved_index" "$repo_root/desktop/app/assets/index.html"
  rm -f "$saved_index"
  rm -rf "$repo_root/desktop/app/build"
}
trap cleanup EXIT

echo "[build-desktop] 1/4 Building frontend dist..."
(cd "$repo_root/desktop/frontend" && npm ci && npm run build)

echo "[build-desktop] 2/4 Copying frontend dist into desktop/app/assets..."
rm -rf "$repo_root/desktop/app/assets/assets"
cp -R "$repo_root/desktop/frontend/dist/." "$repo_root/desktop/app/assets/"

echo "[build-desktop] 3/4 Building linyan-daemon companion binary..."
daemon_ext=""
daemon_cgo=0
case "$(uname -s)" in
  Darwin) daemon_cgo=1 ;; # Enable native macOS Keychain access.
  MINGW*|MSYS*|CYGWIN*) daemon_ext=".exe" ;;
esac
(cd "$repo_root" && CGO_ENABLED="$daemon_cgo" go build -trimpath -ldflags="-s -w" -o "$out_dir/linyan-daemon${daemon_ext}" ./cmd/linyan-daemon)

echo "[build-desktop] 4/4 Packaging native app with Wails..."
(cd "$repo_root/desktop/app" && go mod tidy && "$wails_bin" build -tags wails -skipbindings -s -o linyan)

if [ -d "$repo_root/desktop/app/build/bin/linyan.app" ]; then
  rm -rf "$out_dir/linyan.app"
  cp -R "$repo_root/desktop/app/build/bin/linyan.app" "$out_dir/linyan.app"
  mkdir -p "$out_dir/linyan.app/Contents/Resources"
  cp "$out_dir/linyan-daemon" "$out_dir/linyan.app/Contents/Resources/linyan-daemon"
  app_contents="$out_dir/linyan.app/Contents"
  sherpa_module="$(cd "$repo_root/desktop/app" && go list -m -f '{{.Dir}}' github.com/k2-fsa/sherpa-onnx-go-macos)"
  case "$(go env GOARCH)" in
    arm64) sherpa_platform=aarch64-apple-darwin ;;
    amd64) sherpa_platform=x86_64-apple-darwin ;;
    *) printf '%s\n' 'Unsupported macOS speech architecture' >&2; exit 1 ;;
  esac
  sherpa_lib_dir="$sherpa_module/lib/$sherpa_platform"
  mkdir -p "$app_contents/Frameworks"
  for library in libsherpa-onnx-c-api.dylib libonnxruntime.dylib; do
    cp "$sherpa_lib_dir/$library" "$app_contents/Frameworks/$library"
    chmod u+w "$app_contents/Frameworks/$library"
    codesign --force --sign - "$app_contents/Frameworks/$library"
  done
  cp "$sherpa_module/LICENSE" "$app_contents/Resources/Sherpa-ONNX-LICENSE"
  cp "$repo_root/desktop/app/third_party/onnxruntime-"*.txt "$app_contents/Resources/"
  install_name_tool -delete_rpath "$sherpa_lib_dir" \
    -add_rpath '@executable_path/../Frameworks' "$app_contents/MacOS/linyan"
  /usr/libexec/PlistBuddy -c 'Add :NSMicrophoneUsageDescription string 灵衍仅在按住说话时使用麦克风，录音在本机内存中处理。' \
    "$app_contents/Info.plist"
  codesign --force --sign - "$out_dir/linyan.app/Contents/Resources/linyan-daemon"
  codesign --force --sign - "$out_dir/linyan.app"
  codesign --verify --deep --strict "$out_dir/linyan.app"
  echo "[build-desktop] Built macOS bundle: $out_dir/linyan.app"
elif [ -f "$repo_root/desktop/app/build/bin/linyan.exe" ]; then
  cp "$repo_root/desktop/app/build/bin/linyan.exe" "$out_dir/linyan.exe"
  echo "[build-desktop] Built Windows executable: $out_dir/linyan.exe"
elif [ -f "$repo_root/desktop/app/build/bin/linyan" ]; then
  cp "$repo_root/desktop/app/build/bin/linyan" "$out_dir/linyan"
  echo "[build-desktop] Built Linux executable: $out_dir/linyan"
else
  echo "error: expected Wails output not found under desktop/app/build/bin" >&2
  exit 1
fi
