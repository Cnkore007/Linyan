#!/bin/bash
set -euo pipefail
umask 077

if [[ $# -ne 1 ]]; then
  echo '用法：install-live-screen.sh <已准备好运行环境的实时语音模块目录>' >&2
  exit 2
fi
if [[ "$(uname -s)" != Darwin || "$(uname -m)" != arm64 ]]; then
  echo '实时语音需要 Apple 芯片版 macOS。' >&2
  exit 1
fi

module_dir="$(cd -- "$1" && pwd -P)"
for entry in support.py voice.py apps.json models/silero_vad_v5.onnx models/vocos-16khz-univ.onnx \
  duplexturn_nano_v21_eou_int8.onnx duplexturn_nano_v21_duplex_int8.onnx; do
  if [[ ! -f "$module_dir/$entry" ]]; then
    echo "实时语音模块缺少 $entry，请先准备运行环境。" >&2
    exit 1
  fi
done
for entry in .venv/bin/python; do
  if [[ ! -f "$module_dir/$entry" || ! -x "$module_dir/$entry" ]]; then
    echo "实时语音模块缺少可执行的 $entry，请先准备运行环境。" >&2
    exit 1
  fi
done
for entry in models/qasr models/english models/matcha-icefall-zh-en; do
  if [[ ! -d "$module_dir/$entry" ]]; then
    echo "实时语音模块缺少 $entry，请先准备本地语音模型。" >&2
    exit 1
  fi
done

registry="$HOME/Library/Application Support/Linyan"
registered_module="$registry/LiveScreen"
mkdir -p "$registry"
if [[ -L "$registered_module" && "$(readlink "$registered_module")" == "$module_dir" ]] ||
   [[ "$registered_module" -ef "$module_dir" ]]; then
  echo '实时语音模块已在灵衍工作台注册。'
  exit 0
fi
if [[ -e "$registered_module" || -L "$registered_module" ]]; then
  echo "已有实时语音模块：$registered_module" >&2
  exit 1
fi

# Keep the prepared virtual environment at its installation path.
ln -s -h "$module_dir" "$registered_module"
echo '实时语音模块已在灵衍工作台注册。请保留模块目录。'
