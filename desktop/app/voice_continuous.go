//go:build wails

package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

type ContinuousVoiceEvent struct {
	Kind    string `json:"kind"`
	Text    string `json:"text,omitempty"`
	Message string `json:"message,omitempty"`
}

type voiceDetector interface {
	frame([]float32) (speaking bool, samples []float32)
	close()
}

type continuousPlatform interface {
	startContinuous(token, epoch uint64) error
	readContinuous(token uint64, dst []float32) (int, error)
	newDetector() (voiceDetector, error)
	decodeSpeech([]float32) (string, error)
}

type continuousSession struct {
	voiceSession
	ctx      context.Context
	cancel   context.CancelFunc
	events   chan ContinuousVoiceEvent
	taskID   string
	revision int
	pending  int
}

func (v *DesktopVoice) StartContinuousVoice(id, taskID string, revision int) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	platform, supported := v.platform.(continuousPlatform)
	if !supported || !v.continuousEnabled {
		return errors.New("连续语音需通过真机验证。")
	}
	if !validVoiceSession(id) || slices.Contains(v.retired[:], id) || v.capture.id == id || v.playbackID == id ||
		(taskID == "" && revision != 0) || (taskID != "" && (!validVoiceTaskID(taskID) || revision < 1)) {
		return errVoiceCancelled
	}
	v.stopPlayback()
	v.cancelCapture()
	status := v.platform.status()
	if !status.Ready || !status.FeedbackReady {
		v.retire(id)
		return errors.New("请先安装本机语音模型。")
	}
	v.serial++
	ctx, cancel := context.WithTimeout(v.lifetimeContext(), 10*time.Minute)
	session := &continuousSession{
		voiceSession: voiceSession{id: id, token: v.serial, epoch: v.platform.epoch()},
		ctx:          ctx, cancel: cancel, events: make(chan ContinuousVoiceEvent, 4),
		taskID: taskID, revision: revision,
	}
	if err := platform.startContinuous(session.token, session.epoch); err != nil {
		cancel()
		v.retire(id)
		return err
	}
	v.capture = session.voiceSession
	v.continuous = session
	go v.runContinuous(session, platform)
	return nil
}

func (v *DesktopVoice) NextContinuousVoiceEvent(id string) ContinuousVoiceEvent {
	ended := ContinuousVoiceEvent{Kind: "ended", Message: "连续收音已结束。"}
	v.mu.Lock()
	session := v.continuous
	v.mu.Unlock()
	if session == nil || session.id != id {
		return ended
	}
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	select {
	case event := <-session.events:
		if event.Kind == "ended" || v.continuousCurrent(session) {
			return event
		}
	case <-session.ctx.Done():
		select {
		case event := <-session.events:
			if event.Kind == "ended" {
				return event
			}
		default:
		}
	case <-timeout.C:
		if v.continuousCurrent(session) {
			return ContinuousVoiceEvent{Kind: "idle"}
		}
	}
	return ended
}

func (v *DesktopVoice) continuousCurrent(s *continuousSession) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.continuous == s && s.ctx.Err() == nil && v.platform.epoch() == s.epoch
}

func (v *DesktopVoice) endContinuous(s *continuousSession, message string, freeze bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.continuous != s {
		return
	}
	for len(s.events) > 0 {
		select {
		case <-s.events:
		default:
		}
	}
	s.events <- ContinuousVoiceEvent{Kind: "ended", Message: message}
	v.stopPlayback()
	v.cancelCapture()
	if freeze && s.taskID != "" {
		go func() { _ = v.daemon.pause(v.lifetimeContext(), s.taskID, s.revision) }()
	}
}

// Native focus/device/lock loss closes the microphone first. Retain the exact
// scope for one independent pause request even after cancelling transcription.
func (v *DesktopVoice) invalidateContinuous(s *continuousSession) {
	v.endContinuous(s, "连续收音已结束，请重新开启。", true)
}

func (v *DesktopVoice) voiceOnset(s *continuousSession) (<-chan error, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.continuous != s || s.ctx.Err() != nil || v.platform.epoch() != s.epoch {
		return nil, false
	}
	v.stopPlayback()
	s.pending++
	result := make(chan error, 1)
	go func() {
		// Once onset has stopped output, losing the recording or its UI
		// consumer must not cancel the bounded revision-specific freeze.
		err := v.daemon.pause(context.Background(), s.taskID, s.revision)
		result <- err
		if err != nil {
			v.endContinuous(s, err.Error(), false)
		}
	}()
	select {
	case s.events <- ContinuousVoiceEvent{Kind: "speech_started"}:
		return result, true
	default:
		return result, false
	}
}

func (v *DesktopVoice) runContinuous(s *continuousSession, platform continuousPlatform) {
	defer v.endContinuous(s, "连续收音已结束，请重新开启。", false)
	detector, err := platform.newDetector()
	if err != nil {
		v.endContinuous(s, "无法加载本机语音检测模型。", false)
		return
	}
	defer detector.close()
	ticker := time.NewTicker(16 * time.Millisecond)
	defer ticker.Stop()
	var frame [512]float32
	defer clear(frame[:])
	var filled int
	var freeze <-chan error
	var decoding <-chan error
	for {
		select {
		case <-s.ctx.Done():
			return
		case err := <-decoding:
			decoding = nil
			if err != nil {
				v.endContinuous(s, err.Error(), false)
				return
			}
		case <-ticker.C:
			for s.ctx.Err() == nil {
				count, err := platform.readContinuous(s.token, frame[filled:])
				if err != nil {
					v.invalidateContinuous(s)
					return
				}
				filled += count
				if filled < len(frame) {
					break
				}
				speaking, samples := detector.frame(frame[:])
				clear(frame[:])
				filled = 0
				if freeze == nil && (speaking || len(samples) != 0) {
					var current bool
					freeze, current = v.voiceOnset(s)
					if !current {
						clear(samples)
						if freeze == nil && s.ctx.Err() == nil {
							v.invalidateContinuous(s)
						}
						return
					}
				}
				if len(samples) == 0 {
					continue
				}
				if decoding != nil {
					clear(samples)
					v.endContinuous(s, "转写未完成，请分段说话后重试。", false)
					return
				}
				done := make(chan error, 1)
				go func(pcm []float32, result <-chan error) { done <- v.decodeContinuous(s, platform, pcm, result) }(samples, freeze)
				decoding = done
				freeze = nil
				break
			}
		}
	}
}

func (v *DesktopVoice) decodeContinuous(s *continuousSession, platform continuousPlatform, samples []float32, freeze <-chan error) error {
	defer clear(samples)
	select {
	case <-s.ctx.Done():
		return nil
	case err := <-freeze:
		if err != nil {
			return err
		}
	}
	v.inference.Lock()
	if !v.continuousCurrent(s) {
		v.inference.Unlock()
		return nil
	}
	text, err := platform.decodeSpeech(samples)
	v.inference.Unlock()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.continuous != s || s.ctx.Err() != nil || v.platform.epoch() != s.epoch {
		return nil
	}
	if err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	select {
	case s.events <- ContinuousVoiceEvent{Kind: "segment", Text: text}:
		s.pending--
		return nil
	default:
		return errors.New("转写待确认，请结束本次收音后重试。")
	}
}

func (v *DesktopVoice) watchLifecycle(ctx context.Context, notify func()) {
	if v.platform == nil {
		return
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			v.mu.Lock()
			if v.capture.token == 0 && v.playback == 0 {
				v.mu.Unlock()
				continue
			}
			epoch := v.platform.epoch()
			invalid := (v.capture.token != 0 && (v.capture.epoch != epoch || !v.microphoneAvailable() ||
				(!v.transcribing && !v.platform.isCapturing(v.capture.token)))) ||
				(v.playback != 0 && v.playbackEpoch != epoch)
			continuous := v.continuous
			if invalid && continuous == nil {
				v.stopPlayback()
				v.cancelCapture()
			}
			v.mu.Unlock()
			if invalid && continuous != nil {
				v.invalidateContinuous(continuous)
			}
			if invalid && ctx.Err() == nil {
				notify()
			}
		}
	}
}
