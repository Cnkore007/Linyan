//go:build wails

package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
)

var errVoiceUnavailable = errors.New("此设备暂不支持本地语音。")
var errVoiceCancelled = errors.New("本次录音已结束，请重新按住说话。")

type VoiceStatus struct {
	Supported         bool   `json:"supported"`
	Ready             bool   `json:"ready"`
	FeedbackReady     bool   `json:"feedbackReady"`
	ContinuousReady   bool   `json:"continuousReady"`
	ContinuousMessage string `json:"continuousMessage"`
	MicrophoneState   string `json:"microphoneState,omitempty"`
	State             string `json:"state"`
	Message           string `json:"message"`
}

type voiceSession struct {
	id    string
	token uint64
	epoch uint64
}

type voicePlatform interface {
	status() VoiceStatus
	epoch() uint64
	start(token, epoch uint64) error
	finish(token, epoch uint64) ([]float32, error)
	cancel(token uint64)
	isCapturing(token uint64) bool
	transcribe([]float32) (string, error)
	synthesize(string) ([]float32, int, error)
	play(token, epoch uint64, samples []float32, rate int) error
	isPlaying(token uint64) bool
	stopPlayback()
}

// DesktopVoice is a local Wails binding. Only final text and safe status cross
// the webview boundary. Audio never enters the loopback daemon or webview.
type DesktopVoice struct {
	platform          voicePlatform
	lifetime          context.Context
	daemon            voiceDaemon
	continuousEnabled bool
	continuous        *continuousSession
	playbackID        string
	playbackEpoch     uint64
	playbackCancel    context.CancelFunc

	mu            sync.Mutex
	inference     sync.Mutex
	serial        uint64
	capture       voiceSession
	feedback      voiceSession
	transcribing  bool
	playback      uint64
	retired       [128]string
	retiredCursor int
}

func (v *DesktopVoice) GetVoiceStatus() VoiceStatus {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.platform == nil {
		return VoiceStatus{State: "unavailable", Message: errVoiceUnavailable.Error()}
	}
	status := v.platform.status()
	switch {
	case !v.continuousEnabled:
		status.ContinuousMessage = "连续语音需通过真机扬声器、回声和打断验证。"
	case status.MicrophoneState == "device_missing":
		status.ContinuousMessage = "本地语音验收候选未找到麦克风。"
	case status.MicrophoneState == "permission_denied":
		status.ContinuousMessage = "本地语音验收候选需要麦克风访问权限。"
	case !status.Ready || !status.FeedbackReady:
		status.ContinuousMessage = "请先安装本地语音验收所需模型。"
	default:
		status.ContinuousReady = true
	}
	switch {
	case v.transcribing:
		status.State = "transcribing"
	case v.capture.token != 0 && v.platform.isCapturing(v.capture.token):
		status.State = "recording"
	case v.playback != 0:
		status.State = "speaking"
	}
	return status
}

func (v *DesktopVoice) lifetimeContext() context.Context {
	if v.lifetime != nil {
		return v.lifetime
	}
	return context.Background()
}

func (v *DesktopVoice) microphoneAvailable() bool {
	if p, ok := v.platform.(interface{ microphoneAvailable() bool }); ok {
		return p.microphoneAvailable()
	}
	return true
}

func validVoiceSession(id string) bool {
	return id != "" && len(id) <= 128
}

func (v *DesktopVoice) retire(id string) {
	if validVoiceSession(id) && !slices.Contains(v.retired[:], id) {
		v.retired[v.retiredCursor] = id
		v.retiredCursor = (v.retiredCursor + 1) % len(v.retired)
	}
}

func (v *DesktopVoice) cancelCapture() {
	if v.continuous != nil {
		v.continuous.cancel()
		v.continuous = nil
	}
	if v.capture.token != 0 {
		v.platform.cancel(v.capture.token)
		v.retire(v.capture.id)
		v.capture = voiceSession{}
		v.transcribing = false
	}
}

func (v *DesktopVoice) StartVoiceCapture(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.platform == nil {
		return errVoiceUnavailable
	}
	if !validVoiceSession(id) || slices.Contains(v.retired[:], id) || v.capture.id == id {
		return errVoiceCancelled
	}
	v.stopPlayback()
	v.cancelCapture()
	status := v.platform.status()
	if !status.Ready {
		v.retire(id)
		return errors.New(status.Message)
	}
	v.serial++
	session := voiceSession{id: id, token: v.serial, epoch: v.platform.epoch()}
	if err := v.platform.start(session.token, session.epoch); err != nil {
		v.retire(id)
		return err
	}
	v.capture = session
	return nil
}

func (v *DesktopVoice) FinishVoiceCapture(id string) (string, error) {
	v.mu.Lock()
	if v.platform == nil {
		v.mu.Unlock()
		return "", errVoiceUnavailable
	}
	if v.capture.token == 0 || v.capture.id != id || v.transcribing || v.continuous != nil {
		v.retire(id)
		v.mu.Unlock()
		return "", errVoiceCancelled
	}
	session := v.capture
	samples, err := v.platform.finish(session.token, session.epoch)
	if err != nil {
		v.cancelCapture()
		v.mu.Unlock()
		return "", err
	}
	v.transcribing = true
	v.mu.Unlock()
	defer clear(samples)

	v.inference.Lock()
	v.mu.Lock()
	current := v.capture == session && v.platform.epoch() == session.epoch && v.microphoneAvailable()
	v.mu.Unlock()
	var text string
	if current {
		text, err = v.platform.transcribe(samples)
	}
	v.inference.Unlock()

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.capture != session {
		return "", errVoiceCancelled
	}
	v.cancelCapture()
	if !current || v.platform.epoch() != session.epoch || !v.microphoneAvailable() {
		return "", errVoiceCancelled
	}
	text = strings.TrimSpace(text)
	if err == nil && text != "" {
		v.feedback = session
	}
	return text, err
}

func (v *DesktopVoice) CancelVoiceCapture(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.retire(id)
	if id == v.feedback.id {
		v.feedback = voiceSession{}
	}
	if id == v.capture.id && v.capture.token != 0 {
		v.cancelCapture()
	}
	return nil
}

func (v *DesktopVoice) stopPlayback() {
	v.feedback = voiceSession{}
	v.playback = 0
	v.playbackEpoch = 0
	v.retire(v.playbackID)
	v.playbackID = ""
	if v.playbackCancel != nil {
		v.playbackCancel()
		v.playbackCancel = nil
	}
	if v.platform != nil {
		v.platform.stopPlayback()
	}
}

func (v *DesktopVoice) StopVoicePlayback() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.stopPlayback()
	return nil
}

func (v *DesktopVoice) SpeakVoiceFeedback(code string) error {
	if code != "capture_stopped" {
		return errors.New("无法朗读此状态。")
	}

	v.mu.Lock()
	if v.platform == nil {
		v.mu.Unlock()
		return errVoiceUnavailable
	}
	epoch := v.platform.epoch()
	if v.capture.token != 0 || v.feedback.token == 0 || v.feedback.epoch != epoch {
		v.mu.Unlock()
		return nil
	}
	v.stopPlayback()
	v.serial++
	token := v.serial
	v.playback = token
	v.playbackEpoch = epoch
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.playback == token {
			v.stopPlayback()
		}
	}()

	v.inference.Lock()
	v.mu.Lock()
	current := v.playback == token && v.platform.epoch() == epoch
	v.mu.Unlock()
	if !current {
		v.inference.Unlock()
		return nil
	}
	samples, rate, err := v.platform.synthesize("已结束录音。")
	v.inference.Unlock()
	defer clear(samples)

	v.mu.Lock()
	if v.playback != token || v.platform.epoch() != epoch {
		v.mu.Unlock()
		return nil
	}
	if err == nil {
		err = v.platform.play(token, epoch, samples, rate)
	}
	v.mu.Unlock()
	if err != nil {
		return err
	}

	// Native stop interrupts the output immediately. This ticker only waits for
	// completion so the frontend can clear its speaking indicator.
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(16 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ticker.C:
			if !v.platform.isPlaying(token) {
				return nil
			}
		case <-timeout.C:
			return errors.New("语音反馈播放超时。")
		}
	}
}
