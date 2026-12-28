//go:build wails && darwin && cgo

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sherpa "github.com/k2-fsa/sherpa-onnx-go-macos"
)

func TestVoiceInstalledModels(t *testing.T) {
	dir := os.Getenv("LINYAN_VOICE_TEST_MODELS")
	if dir == "" {
		t.Skip("set LINYAN_VOICE_TEST_MODELS to an installed voice model directory")
	}
	platform := localVoice{models: dir}
	if !platform.asrReady() || !platform.ttsReady() {
		t.Fatal("model installation is incomplete")
	}
	if _, err := platform.transcribe(make([]float32, 16000)); err == nil {
		t.Fatal("transcription accepted silence")
	}
	wave := sherpa.ReadWave(filepath.Join(dir, senseVoiceDir, "test_wavs", "zh.wav"))
	if wave == nil || wave.SampleRate != speechSampleRate {
		t.Fatal("missing 16 kHz SenseVoice fixture")
	}
	defer clear(wave.Samples)
	text, err := platform.transcribe(wave.Samples)
	if err != nil || strings.TrimSpace(text) == "" {
		t.Fatalf("SenseVoice fixture did not transcribe: %v", err)
	}
	feedback, rate, err := platform.synthesize("已暂停后续操作。")
	defer clear(feedback)
	if err != nil || len(feedback) == 0 || rate != speechSampleRate {
		t.Fatalf("Matcha did not generate 16 kHz feedback: %v", err)
	}
}
