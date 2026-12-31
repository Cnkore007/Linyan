#!/usr/bin/env bash
set -euo pipefail

repo_root="$(git rev-parse --show-toplevel)"
out_dir="${1:-/tmp/linyan-desktop-out}"
build_mode="${2:-}"
wails_tags=wails
bundle_name=linyan.app
microphone_description='灵衍在你开启听写或实时语音时使用麦克风，录音在本机内存中处理。'
if [ "$build_mode" = '--voice-acceptance' ] && [ "$(uname -s)" = Darwin ]; then
  wails_tags=wails,voice_acceptance
  bundle_name=Linyan-Voice-Acceptance.app
  microphone_description='本地语音验收候选仅在主动开启采集时使用麦克风，录音在本机内存中处理。'
elif [ -n "$build_mode" ]; then
  printf '%s\n' 'Usage: scripts/build-desktop.sh [output-directory] [--voice-acceptance (macOS only)]' >&2
  exit 1
fi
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
(cd "$repo_root/desktop/app" && go mod tidy && "$wails_bin" build -tags "$wails_tags" -skipbindings -s -o linyan)

if [ -d "$repo_root/desktop/app/build/bin/linyan.app" ]; then
  bundle_path="$out_dir/$bundle_name"
  app_contents="$bundle_path/Contents"
  rm -rf "$bundle_path"
  cp -R "$repo_root/desktop/app/build/bin/linyan.app" "$bundle_path"
  mkdir -p "$app_contents/Resources"
  cp "$out_dir/linyan-daemon" "$app_contents/Resources/linyan-daemon"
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
  /usr/libexec/PlistBuddy -c "Add :NSMicrophoneUsageDescription string $microphone_description" "$app_contents/Info.plist"
  if [ "$build_mode" = '--voice-acceptance' ]; then
    /usr/libexec/PlistBuddy -c 'Set :CFBundleIdentifier com.wails.linyan.voice-acceptance' \
      -c 'Set :CFBundleName Linyan Voice Acceptance' \
      -c 'Add :CFBundleDisplayName string 灵衍 · 本地语音验收候选' "$app_contents/Info.plist"
  fi
  codesign --force --sign - "$app_contents/Resources/linyan-daemon"
  codesign --force --sign - "$bundle_path"
  codesign --verify --deep --strict "$bundle_path"
  echo "[build-desktop] Built macOS bundle: $bundle_path"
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
