//go:build wails

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type continuousVoiceTestPlatform struct {
	voiceTestPlatform
	frames  chan float32
	playing atomic.Bool
}

func (*continuousVoiceTestPlatform) status() VoiceStatus {
	return VoiceStatus{Supported: true, Ready: true, FeedbackReady: true}
}

func (p *continuousVoiceTestPlatform) startContinuous(token, epoch uint64) error {
	return p.start(token, epoch)
}

func (p *continuousVoiceTestPlatform) readContinuous(_ uint64, dst []float32) (int, error) {
	select {
	case sample := <-p.frames:
		dst[0] = sample
		return len(dst), nil
	default:
		return 0, nil
	}
}

func (*continuousVoiceTestPlatform) newDetector() (voiceDetector, error) {
	return testVoiceDetector{}, nil
}

func (*continuousVoiceTestPlatform) decodeSpeech([]float32) (string, error) {
	return "请重新检查", nil
}

func (p *continuousVoiceTestPlatform) play(_, _ uint64, _ []float32, _ int) error {
	p.playing.Store(true)
	return nil
}

func (p *continuousVoiceTestPlatform) isPlaying(uint64) bool { return p.playing.Load() }

func (p *continuousVoiceTestPlatform) stopPlayback() {
	p.voiceTestPlatform.stopPlayback()
	p.playing.Store(false)
}

type testVoiceDetector struct{}

func (testVoiceDetector) frame(samples []float32) (bool, []float32) {
	if samples[0] == 1 {
		return true, nil
	}
	return false, []float32{samples[0]}
}

func (testVoiceDetector) close() {}

func TestContinuousVoiceStopsBeforeFreezingAndReleasesOnlyAfterPause(t *testing.T) {
	phase := make(chan struct{})
	pauseRequested := make(chan int, 1)
	platform := &continuousVoiceTestPlatform{frames: make(chan float32, 2)}
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Revision int `json:"task_revision"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil ||
			r.URL.Path != "/api/tasks/task/pause" || r.Header.Get("Authorization") != "Bearer fixture" || platform.playing.Load() {
			http.Error(w, "invalid request or did not stop", http.StatusBadRequest)
			pauseRequested <- 0
			return
		}
		pauseRequested <- request.Revision
		select {
		case <-r.Context().Done():
			return
		case <-phase:
		}
		_, _ = w.Write([]byte(`{"id":"task","revision":4,"status":"paused"}`))
	}))
	t.Cleanup(d.Close)
	voice := &DesktopVoice{platform: platform, daemon: newVoiceDaemon(d.URL, "fixture")}
	if err := voice.StartContinuousVoice("session", "task", 4); err == nil || voice.GetVoiceStatus().ContinuousReady {
		t.Fatal("continuous voice opened without the acceptance gate")
	}
	voice.continuousEnabled = true
	if err := voice.StartContinuousVoice("session", "task", 4); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = voice.CancelVoiceCapture("session") })
	platform.playing.Store(true)
	platform.frames <- 1
	select {
	case rev := <-pauseRequested:
		if rev != 4 {
			t.Fatalf("unexpected pause target %d", rev)
		}
	case <-time.After(time.Second):
		t.Fatal("speech onset did not request the pause")
	}
	if event := voice.NextContinuousVoiceEvent("session"); event.Kind != "speech_started" || event.Text != "" {
		t.Fatalf("unexpected onset event %+v", event)
	}
	if err := voice.SpeakVerifiedVoice("next-play", "task", 4, "art", 1, strings.Repeat("f", 64)); err == nil {
		t.Fatal("playback could restart before interruption was confirmed")
	}
	platform.frames <- 2
	returned := make(chan ContinuousVoiceEvent, 1)
	go func() { returned <- voice.NextContinuousVoiceEvent("session") }()
	select {
	case event := <-returned:
		t.Fatalf("reply preceded pause: %+v", event)
	case <-time.After(50 * time.Millisecond):
	}
	close(phase)
	select {
	case event := <-returned:
		if event.Kind != "segment" || event.Text != "请重新检查" {
			t.Fatalf("unexpected completed segment: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("confirmed pause did not release the transcript")
	}
}

func TestVerifiedVoiceRevalidatesBeforeAndDuringOutput(t *testing.T) {
	for _, staleDuringOutput := range []bool{false, true} {
		name := "during synthesis"
		if staleDuringOutput {
			name = "during output"
		}
		t.Run(name, func(t *testing.T) {
			p := &continuousVoiceTestPlatform{voiceTestPlatform: voiceTestPlatform{inference: make(chan struct{}), continueWork: make(chan struct{})}}
			var stale atomic.Bool
			daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if stale.Load() {
					http.Error(w, "unavailable", http.StatusConflict)
					return
				}
				_, _ = w.Write([]byte(`{"text":"已完成核对。"}`))
			}))
			t.Cleanup(daemon.Close)
			v := &DesktopVoice{platform: p, daemon: newVoiceDaemon(daemon.URL, "fixture")}
			digest := strings.Repeat("a", 64)
			if err := v.CancelVerifiedVoice("cancelled"); err != nil {
				t.Fatal(err)
			}
			if err := v.SpeakVerifiedVoice("cancelled", "task", 1, "art", 1, digest); err == nil {
				t.Fatal("recently cancelled request was accepted")
			}
			finished := make(chan error, 1)
			go func() { finished <- v.SpeakVerifiedVoice("fresh", "task", 1, "art", 1, digest) }()
			select {
			case <-p.inference:
			case <-time.After(time.Second):
				t.Fatal("verified text never reached the synthesizer")
			}
			if staleDuringOutput {
				close(p.continueWork)
				deadline := time.After(time.Second)
				ticker := time.NewTicker(time.Millisecond)
				defer ticker.Stop()
				for !p.playing.Load() {
					select {
					case <-ticker.C:
					case <-deadline:
						t.Fatal("verified sentence never started")
					}
				}
				stale.Store(true)
			} else {
				stale.Store(true)
				close(p.continueWork)
			}
			select {
			case err := <-finished:
				if err == nil || p.playing.Load() {
					t.Fatalf("stale playback remained available: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("stale playback failed to stop")
			}
		})
	}
}

func TestContinuousVoiceFreezeSurvivesCancellationAndEventBackpressure(t *testing.T) {
	received := make(chan struct{})
	resume := make(chan struct{})
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(received)
		select {
		case <-r.Context().Done():
			return
		case <-resume:
			_, _ = w.Write([]byte(`{"id":"task","revision":5,"status":"paused"}`))
		}
	}))
	t.Cleanup(daemon.Close)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	s := &continuousSession{
		voiceSession: voiceSession{id: "session", token: 1, epoch: 1},
		ctx:          ctx, cancel: cancel, events: make(chan ContinuousVoiceEvent, 1),
		taskID: "task", revision: 5,
	}
	s.events <- ContinuousVoiceEvent{Kind: "segment", Text: "未处理草稿"}
	v := &DesktopVoice{platform: &voiceTestPlatform{}, daemon: newVoiceDaemon(daemon.URL, "fixture"), continuous: s, capture: s.voiceSession}
	result, queued := v.voiceOnset(s)
	if queued || result == nil {
		t.Fatal("UI backpressure suppressed the native pause")
	}
	select {
	case <-received:
	case <-time.After(time.Second):
		t.Fatal("native pause did not reach the daemon")
	}
	if err := v.CancelVoiceCapture("session"); err != nil {
		t.Fatal(err)
	}
	close(resume)
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("capture cancellation aborted the accepted pause: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("native pause did not finish")
	}
	if event := v.NextContinuousVoiceEvent("session"); event.Kind != "ended" || event.Text != "" {
		t.Fatalf("late event escaped a cancelled capture: %+v", event)
	}
}
