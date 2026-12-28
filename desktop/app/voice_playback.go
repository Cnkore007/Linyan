//go:build wails

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var errVoicePlaybackUnavailable = errors.New("当前内容无法安全朗读，请查看屏幕上的稿件和核验结果。")

const voiceValidationDeadline = 250 * time.Millisecond

type voiceDaemon struct {
	base   string
	token  string
	client *http.Client
}

func newVoiceDaemon(base, token string) voiceDaemon {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || token == "" {
		return voiceDaemon{}
	}
	ip := net.ParseIP(u.Hostname())
	if (ip == nil || !ip.IsLoopback()) && !strings.EqualFold(u.Hostname(), "localhost") || u.Port() == "" {
		return voiceDaemon{}
	}
	dialer := &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		ip := net.ParseIP(host)
		if err != nil || ip == nil || !ip.IsLoopback() {
			return errVoicePlaybackUnavailable
		}
		return nil
	}}
	return voiceDaemon{
		base: base, token: token,
		client: &http.Client{
			Transport:     &http.Transport{DialContext: dialer.DialContext},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (d voiceDaemon) request(ctx context.Context, method, path, body string, output any) error {
	if d.client == nil {
		return errVoicePlaybackUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, method, d.base+path, strings.NewReader(body))
	if err != nil {
		return errVoicePlaybackUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := d.client.Do(req)
	if err != nil {
		return errVoicePlaybackUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(output) != nil {
		return errVoicePlaybackUnavailable
	}
	return nil
}

func validVoiceTaskID(id string) bool {
	return validVoiceSession(id) && strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") == ""
}

func (d voiceDaemon) pause(ctx context.Context, id string, revision int) error {
	if id == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var task struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
		Status   string `json:"status"`
	}
	err := d.request(ctx, http.MethodPost, "/api/tasks/"+url.PathEscape(id)+"/pause", fmt.Sprintf(`{"task_revision":%d}`, revision), &task)
	if err != nil || task.ID != id || task.Revision != revision || task.Status != "paused" {
		return errors.New("无法确认当前任务已冻结，请检查任务状态后重试。")
	}
	return nil
}

type voicePlaybackTarget struct {
	taskID     string
	revision   int
	artifactID string
	version    int
	digest     string
}

type voiceSentence struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

func (d voiceDaemon) sentence(ctx context.Context, target voicePlaybackTarget, index int) (voiceSentence, error) {
	ctx, cancel := context.WithTimeout(ctx, voiceValidationDeadline)
	defer cancel()
	query := url.Values{
		"task_revision": {strconv.Itoa(target.revision)}, "artifact_id": {target.artifactID},
		"artifact_version": {strconv.Itoa(target.version)}, "content_sha256": {target.digest},
		"sentence": {strconv.Itoa(index)},
	}
	var reply voiceSentence
	path := "/api/tasks/" + url.PathEscape(target.taskID) + "/voice-playback?" + query.Encode()
	err := d.request(ctx, http.MethodGet, path, "", &reply)
	if err != nil || (!reply.Done && (reply.Text == "" || len(reply.Text) > 384)) || (reply.Done && reply.Text != "") {
		return voiceSentence{}, errVoicePlaybackUnavailable
	}
	return reply, nil
}

func (v *DesktopVoice) CancelVerifiedVoice(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.retire(id)
	if id != "" && v.playbackID == id {
		v.stopPlayback()
	}
	return nil
}

func (v *DesktopVoice) SpeakVerifiedVoice(id, taskID string, revision int, artifactID string, version int, digest string) error {
	if !validVoiceSession(id) || !validVoiceTaskID(taskID) || !validVoiceTaskID(artifactID) || revision < 1 || version < 1 ||
		len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
		return errVoicePlaybackUnavailable
	}
	v.mu.Lock()
	if v.platform == nil || !v.platform.status().FeedbackReady || v.daemon.client == nil ||
		slices.Contains(v.retired[:], id) || v.capture.id == id || v.playbackID == id ||
		(v.capture.token != 0 && (v.continuous == nil || v.continuous.pending != 0)) {
		v.mu.Unlock()
		return errVoicePlaybackUnavailable
	}
	v.stopPlayback()
	v.serial++
	token, epoch := v.serial, v.platform.epoch()
	ctx, cancel := context.WithTimeout(v.lifetimeContext(), 5*time.Minute)
	v.playback, v.playbackEpoch, v.playbackID, v.playbackCancel = token, epoch, id, cancel
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.playback == token {
			v.stopPlayback()
		}
	}()
	target := voicePlaybackTarget{taskID: taskID, revision: revision, artifactID: artifactID, version: version, digest: digest}
	for index := 0; ctx.Err() == nil; index++ {
		sentence, err := v.daemon.sentence(ctx, target, index)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if sentence.Done {
			return nil
		}
		if err := v.speakSentence(ctx, token, epoch, target, index, sentence); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
	return nil
}

type cancelableVoiceSynthesis interface {
	synthesizeContext(context.Context, string) ([]float32, int, error)
}

func (v *DesktopVoice) speakSentence(ctx context.Context, token, epoch uint64, target voicePlaybackTarget, index int, sentence voiceSentence) error {
	v.inference.Lock()
	if ctx.Err() != nil || v.platform.epoch() != epoch {
		v.inference.Unlock()
		return errVoicePlaybackUnavailable
	}
	var samples []float32
	var rate int
	var err error
	if platform, ok := v.platform.(cancelableVoiceSynthesis); ok {
		samples, rate, err = platform.synthesizeContext(ctx, sentence.Text)
	} else {
		samples, rate, err = v.platform.synthesize(sentence.Text)
	}
	v.inference.Unlock()
	defer clear(samples)
	if err != nil {
		return err
	}
	check := func() bool {
		current, err := v.daemon.sentence(ctx, target, index)
		return err == nil && current == sentence
	}
	if !check() {
		return errVoicePlaybackUnavailable
	}
	v.mu.Lock()
	if v.playback != token || v.platform.epoch() != epoch || ctx.Err() != nil {
		v.mu.Unlock()
		return errVoicePlaybackUnavailable
	}
	err = v.platform.play(token, epoch, samples, rate)
	v.mu.Unlock()
	clear(samples)
	if err != nil {
		return err
	}

	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if !v.platform.isPlaying(token) {
				return nil
			}
			if !check() {
				return errVoicePlaybackUnavailable
			}
		}
	}
}
