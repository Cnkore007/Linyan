#!/usr/bin/env bash
set -euo pipefail

if [[ "$(uname -s)" != Darwin ]]; then
  printf '%s\n' 'Local desktop speech currently requires macOS.' >&2
  exit 1
fi

model_dir="${LINYAN_VOICE_MODEL_DIR:-$HOME/Library/Application Support/Linyan/VoiceModels/v1}"
if [[ "$model_dir" != /* || -e "$model_dir" || -L "$model_dir" ]]; then
  printf '%s\n' 'Choose an absolute model destination that does not already exist.' >&2
  exit 1
fi

parent="$(dirname "$model_dir")"
mkdir -p "$parent"
lock="$model_dir.install-lock"
if ! mkdir "$lock"; then
  printf '%s\n' 'Another installer is using this destination.' >&2
  exit 1
fi
stage=''
cleanup() {
  if [[ -n "$stage" ]]; then
    rm -rf "$stage"
  fi
  rmdir "$lock"
}
trap cleanup EXIT
stage="$(mktemp -d "$parent/.linyan-voice.XXXXXXXX")"
mkdir "$stage/models" "$stage/archives"
base='https://github.com/k2-fsa/sherpa-onnx/releases/download'

fetch() {
  local group="$1" name="$2" checksum="$3" output="$4"
  curl --fail --location --silent --show-error --retry 2 --max-time 300 \
    --max-filesize 300000000 "$base/$group/$name" --output "$output"
  printf '%s  %s\n' "$checksum" "$output" | shasum -a 256 --check
}

sense='sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2025-09-09.tar.bz2'
matcha='matcha-icefall-zh-en.tar.bz2'
fetch asr-models silero_vad_v5.onnx 6b99cbfd39246b6706f98ec13c7c50c6b299181f2474fa05cbc8046acc274396 "$stage/models/silero_vad_v5.onnx" &
vad_pid=$!
fetch asr-models "$sense" 7305f7905bfcf77fa0b39388a313f3da35c68d971661a65475b56fb2162c8e63 "$stage/archives/$sense" &
sense_pid=$!
fetch tts-models "$matcha" 271b804af570400d3bcdcb53bf6e53cc9f75180ee763b9f13eb5eaf2b0d086ef "$stage/archives/$matcha" &
matcha_pid=$!
fetch vocoder-models vocos-16khz-univ.onnx b599142a1fb8ff03de3e84ac35ff537c619e56f4267a6fe894851a42844acf9e "$stage/models/vocos-16khz-univ.onnx" &
vocoder_pid=$!

failed=0
for pid in "$vad_pid" "$sense_pid" "$matcha_pid" "$vocoder_pid"; do
  wait "$pid" || failed=1
done
if (( failed )); then
  exit 1
fi

tar -xjf "$stage/archives/$sense" -C "$stage/models"
tar -xjf "$stage/archives/$matcha" -C "$stage/models"
# Publish the complete verified installation in one sibling-path move.
if [[ -e "$model_dir" || -L "$model_dir" ]]; then
  printf '%s\n' 'The model destination was created by another process.' >&2
  exit 1
fi
mv -n "$stage/models" "$model_dir"
printf 'Installed checked local speech models in %s\n' "$model_dir"
