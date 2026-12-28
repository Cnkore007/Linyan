//go:build wails && darwin && cgo

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Cnkore007/Linyan/desktop/app/voiceaudio"
	sherpa "github.com/k2-fsa/sherpa-onnx-go-macos"
)

const (
	speechSampleRate = 16000
	speechFrameSize  = 512
	senseVoiceDir    = "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2025-09-09"
	matchaVoiceDir   = "matcha-icefall-zh-en"
)

type localVoice struct {
	models string
}

func newDesktopVoice() *DesktopVoice {
	models := os.Getenv("LINYAN_VOICE_MODEL_DIR")
	if models == "" {
		if configDir, err := os.UserConfigDir(); err == nil {
			models = filepath.Join(configDir, "Linyan", "VoiceModels", "v1")
		}
	}
	if !filepath.IsAbs(models) {
		models = ""
	}
	return &DesktopVoice{platform: localVoice{models: models}, continuousEnabled: voiceAcceptanceBuild}
}

func (p localVoice) asrReady() bool {
	return p.modelsExist("silero_vad_v5.onnx", filepath.Join(senseVoiceDir, "model.int8.onnx"), filepath.Join(senseVoiceDir, "tokens.txt"))
}

func (p localVoice) ttsReady() bool {
	if !p.modelsExist("vocos-16khz-univ.onnx", filepath.Join(matchaVoiceDir, "model-steps-3.onnx"),
		filepath.Join(matchaVoiceDir, "lexicon.txt"), filepath.Join(matchaVoiceDir, "tokens.txt"),
		filepath.Join(matchaVoiceDir, "date-zh.fst"), filepath.Join(matchaVoiceDir, "number-zh.fst"), filepath.Join(matchaVoiceDir, "phone-zh.fst")) {
		return false
	}
	info, err := os.Stat(filepath.Join(p.models, matchaVoiceDir, "espeak-ng-data"))
	return err == nil && info.IsDir()
}

func (p localVoice) modelsExist(files ...string) bool {
	if p.models == "" {
		return false
	}
	for _, name := range files {
		info, err := os.Stat(filepath.Join(p.models, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
	}
	return true
}

func (p localVoice) status() VoiceStatus {
	status := VoiceStatus{Supported: true, Ready: p.asrReady(), FeedbackReady: p.ttsReady(), State: "idle", MicrophoneState: voiceaudio.MicrophoneState()}
	if !status.Ready {
		status.State = "unavailable"
		status.Message = "请先安装本机语音模型。"
	}
	return status
}

func (localVoice) microphoneAvailable() bool { return voiceaudio.MicrophoneState() == "available" }

func (localVoice) epoch() uint64                   { return voiceaudio.Epoch() }
func (localVoice) start(token, epoch uint64) error { return voiceaudio.Start(token, epoch) }
func (localVoice) finish(token, epoch uint64) ([]float32, error) {
	return voiceaudio.Finish(token, epoch)
}
func (localVoice) cancel(token uint64)           { voiceaudio.Cancel(token) }
func (localVoice) isCapturing(token uint64) bool { return voiceaudio.IsCapturing(token) }
func (localVoice) play(token, epoch uint64, samples []float32, rate int) error {
	return voiceaudio.Play(token, epoch, samples, rate)
}
func (localVoice) isPlaying(token uint64) bool { return voiceaudio.IsPlaying(token) }
func (localVoice) stopPlayback()               { voiceaudio.StopPlayback() }

func (localVoice) startContinuous(token, epoch uint64) error {
	return voiceaudio.StartContinuous(token, epoch)
}
func (localVoice) readContinuous(token uint64, dst []float32) (int, error) {
	return voiceaudio.ReadContinuous(token, dst)
}

func (p localVoice) silero(maximum float32) *sherpa.VoiceActivityDetector {
	return sherpa.NewVoiceActivityDetector(&sherpa.VadModelConfig{
		SileroVad: sherpa.SileroVadModelConfig{
			Model: filepath.Join(p.models, "silero_vad_v5.onnx"), Threshold: 0.5,
			MinSilenceDuration: 0.55, MinSpeechDuration: 0.10, WindowSize: speechFrameSize, MaxSpeechDuration: maximum,
		},
		SampleRate: speechSampleRate, NumThreads: 1, Provider: "cpu",
	}, 32)
}

type localVoiceDetector struct{ vad *sherpa.VoiceActivityDetector }

func (p localVoice) newDetector() (voiceDetector, error) {
	vad := p.silero(15)
	if vad == nil {
		return nil, errors.New("无法加载本机语音检测模型。")
	}
	return localVoiceDetector{vad: vad}, nil
}

func (d localVoiceDetector) frame(samples []float32) (bool, []float32) {
	d.vad.AcceptWaveform(samples)
	speaking := d.vad.IsSpeech()
	if d.vad.IsEmpty() {
		return speaking, nil
	}
	segment := d.vad.Front()
	d.vad.Pop()
	return speaking, segment.Samples
}

func (d localVoiceDetector) close() { sherpa.DeleteVoiceActivityDetector(d.vad) }

func (p localVoice) transcribe(samples []float32) (string, error) {
	if len(samples) < speechFrameSize {
		return "", errors.New("录音过短，请重新按住说话。")
	}
	if !p.asrReady() {
		return "", errors.New("本机转写模型不可用，请检查模型安装。")
	}
	vad := p.silero(30)
	if vad == nil {
		return "", errors.New("无法加载本机语音检测模型。")
	}
	defer sherpa.DeleteVoiceActivityDetector(vad)
	for start := 0; start < len(samples); start += speechFrameSize {
		end := min(start+speechFrameSize, len(samples))
		if end-start == speechFrameSize {
			vad.AcceptWaveform(samples[start:end])
		} else {
			var tail [speechFrameSize]float32
			copy(tail[:], samples[start:end])
			vad.AcceptWaveform(tail[:])
			clear(tail[:])
		}
	}
	vad.Flush()
	if vad.IsEmpty() {
		return "", errors.New("未检测到清晰的人声，请重试。")
	}

	return p.decodeSpeech(samples)
}

func (p localVoice) decodeSpeech(samples []float32) (string, error) {
	path := filepath.Join(p.models, senseVoiceDir)
	recognizer := sherpa.NewOfflineRecognizer(&sherpa.OfflineRecognizerConfig{
		FeatConfig: sherpa.FeatureConfig{SampleRate: speechSampleRate, FeatureDim: 80},
		ModelConfig: sherpa.OfflineModelConfig{
			SenseVoice: sherpa.OfflineSenseVoiceModelConfig{
				Model: filepath.Join(path, "model.int8.onnx"), Language: "auto", UseInverseTextNormalization: 1,
			},
			Tokens: filepath.Join(path, "tokens.txt"), NumThreads: 2, Provider: "cpu", ModelType: "sense_voice",
		},
		DecodingMethod: "greedy_search",
	})
	if recognizer == nil {
		return "", errors.New("无法加载本机转写模型。")
	}
	defer sherpa.DeleteOfflineRecognizer(recognizer)
	stream := sherpa.NewOfflineStream(recognizer)
	defer sherpa.DeleteOfflineStream(stream)
	// Silero gates empty captures. SenseVoice receives the full held utterance
	// so words split by a pause still belong to one editable transcript.
	stream.AcceptWaveform(speechSampleRate, samples)
	recognizer.Decode(stream)
	result := stream.GetResult()
	if result == nil || strings.TrimSpace(result.Text) == "" {
		return "", errors.New("未能转写这段语音，请重试。")
	}
	return result.Text, nil
}

func (p localVoice) synthesize(text string) ([]float32, int, error) {
	return p.synthesizeContext(context.Background(), text)
}

func (p localVoice) synthesizeContext(ctx context.Context, text string) ([]float32, int, error) {
	if !p.ttsReady() {
		return nil, 0, errors.New("本机朗读模型不可用，请检查模型安装。")
	}
	path := filepath.Join(p.models, matchaVoiceDir)
	tts := sherpa.NewOfflineTts(&sherpa.OfflineTtsConfig{
		Model: sherpa.OfflineTtsModelConfig{
			Matcha: sherpa.OfflineTtsMatchaModelConfig{
				AcousticModel: filepath.Join(path, "model-steps-3.onnx"), Vocoder: filepath.Join(p.models, "vocos-16khz-univ.onnx"),
				Lexicon: filepath.Join(path, "lexicon.txt"), Tokens: filepath.Join(path, "tokens.txt"),
				DataDir: filepath.Join(path, "espeak-ng-data"), LengthScale: 1,
			},
			NumThreads: 2, Provider: "cpu",
		},
		RuleFsts:        strings.Join([]string{filepath.Join(path, "date-zh.fst"), filepath.Join(path, "number-zh.fst"), filepath.Join(path, "phone-zh.fst")}, ","),
		MaxNumSentences: 1,
	})
	if tts == nil {
		return nil, 0, errors.New("无法加载本机朗读模型。")
	}
	defer sherpa.DeleteOfflineTts(tts)
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	generated := tts.GenerateWithCallback(text, 0, 1, func([]float32) bool { return ctx.Err() == nil })
	if ctx.Err() != nil {
		if generated != nil {
			clear(generated.Samples)
		}
		return nil, 0, ctx.Err()
	}
	if generated == nil || len(generated.Samples) == 0 {
		return nil, 0, errors.New("暂时无法生成语音反馈。")
	}
	return generated.Samples, generated.SampleRate, nil
}
