//go:build wails

package main

import (
	"errors"
	"testing"
)

type voiceTestPlatform struct {
	voicePlatform
	capturing    bool
	stopped      bool
	played       bool
	inference    chan struct{}
	continueWork chan struct{}
}

func (*voiceTestPlatform) status() VoiceStatus { return VoiceStatus{Supported: true, Ready: true} }
func (*voiceTestPlatform) epoch() uint64       { return 1 }
func (p *voiceTestPlatform) start(_, _ uint64) error {
	if !p.stopped {
		return errors.New("playback must stop before microphone capture")
	}
	p.capturing = true
	return nil
}
func (p *voiceTestPlatform) finish(_, _ uint64) ([]float32, error) {
	p.capturing = false
	return []float32{1}, nil
}
func (p *voiceTestPlatform) cancel(uint64) { p.capturing = false }
func (p *voiceTestPlatform) transcribe([]float32) (string, error) {
	close(p.inference)
	<-p.continueWork
	return "测试", nil
}
func (p *voiceTestPlatform) synthesize(string) ([]float32, int, error) {
	close(p.inference)
	<-p.continueWork
	return []float32{1}, 16000, nil
}
func (p *voiceTestPlatform) play(_, _ uint64, _ []float32, _ int) error {
	p.played = true
	return nil
}
func (p *voiceTestPlatform) stopPlayback() { p.stopped = true }

func TestVoiceIgnoresStartAfterCancellation(t *testing.T) {
	p := &voiceTestPlatform{}
	voice := &DesktopVoice{platform: p}
	if err := voice.CancelVoiceCapture("cancelled"); err != nil {
		t.Fatal(err)
	}
	if err := voice.StartVoiceCapture("cancelled"); !errors.Is(err, errVoiceCancelled) || p.capturing {
		t.Fatalf("cancelled hold opened the microphone: %v", err)
	}
	if err := voice.StartVoiceCapture("next"); err != nil || !p.capturing {
		t.Fatalf("fresh hold failed after cancellation: %v", err)
	}
	if err := voice.CancelVoiceCapture("cancelled"); err != nil || !p.capturing {
		t.Fatalf("late cancellation affected a later hold: %v", err)
	}
}

func TestVoiceDiscardsTranscriptAfterCancellation(t *testing.T) {
	p := &voiceTestPlatform{inference: make(chan struct{}), continueWork: make(chan struct{})}
	voice := &DesktopVoice{platform: p}
	if err := voice.StartVoiceCapture("old"); err != nil {
		t.Fatal(err)
	}
	type result struct {
		text string
		err  error
	}
	finished := make(chan result, 1)
	go func() {
		text, err := voice.FinishVoiceCapture("old")
		finished <- result{text, err}
	}()
	<-p.inference
	if p.capturing {
		t.Error("microphone remained open during inference")
	}
	if err := voice.CancelVoiceCapture("old"); err != nil {
		t.Error(err)
	}
	close(p.continueWork)
	got := <-finished
	if got.text != "" || !errors.Is(got.err, errVoiceCancelled) {
		t.Fatalf("superseded transcript returned: %q, %v", got.text, got.err)
	}
}

func TestVoiceStopPreventsLateSynthesisPlayback(t *testing.T) {
	p := &voiceTestPlatform{inference: make(chan struct{}), continueWork: make(chan struct{})}
	voice := &DesktopVoice{platform: p}
	if err := voice.SpeakVoiceFeedback("capture_stopped"); err != nil || p.played {
		t.Fatal("feedback must be tied to a completed recording")
	}
	voice.feedback = voiceSession{token: 1, epoch: p.epoch()}
	voice.serial = 1
	if err := voice.SpeakVoiceFeedback("arbitrary user text"); err == nil {
		t.Fatal("accepted arbitrary speech text")
	}
	finished := make(chan error, 1)
	go func() { finished <- voice.SpeakVoiceFeedback("capture_stopped") }()
	<-p.inference
	if err := voice.StopVoicePlayback(); err != nil {
		t.Error(err)
	}
	close(p.continueWork)
	if err := <-finished; err != nil || !p.stopped || p.played {
		t.Fatalf("superseded feedback reached playback: stopped=%v played=%v err=%v", p.stopped, p.played, err)
	}
}
