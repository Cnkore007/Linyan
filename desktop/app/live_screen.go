package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const liveScreenMaxText = 4096

var (
	liveScreenURL    = regexp.MustCompile(`^http://127\.0\.0\.1:([0-9]{1,5})/#([A-Za-z0-9_-]{32})$`)
	liveScreenClient = &http.Client{
		Transport: &http.Transport{},
		Timeout:   time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

type LiveScreenStatus struct {
	Supported bool   `json:"supported"`
	Installed bool   `json:"installed"`
	Message   string `json:"message"`
}

type LiveScreenDraft struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// DesktopLiveScreen owns the native session and the workbench draft.
type DesktopLiveScreen struct {
	ctx    context.Context
	notify func()

	mu              sync.Mutex
	session         *liveVoiceSession
	state           LiveScreenSessionState
	sessionNotify   func(LiveScreenSessionState)
	appActionNotify func(string)
	draft           LiveScreenDraft
}

func liveScreenDirectory() string {
	if dir := os.Getenv("LINYAN_LIVE_SCREEN_DIR"); filepath.IsAbs(dir) {
		return dir
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "Linyan", "LiveScreen")
}

func liveScreenInstalled(dir string) bool {
	if dir == "" {
		return false
	}
	for _, name := range []string{"support.py", "voice.py", ".venv/bin/python"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() ||
			(name == ".venv/bin/python" && info.Mode().Perm()&0111 == 0) {
			return false
		}
	}
	return true
}

func (*DesktopLiveScreen) GetLiveScreenStatus() LiveScreenStatus {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return LiveScreenStatus{Message: "实时语音需要 Apple 芯片版 macOS。"}
	}
	if !liveScreenInstalled(liveScreenDirectory()) {
		return LiveScreenStatus{Supported: true, Message: "请先安装实时语音模块至 ~/Library/Application Support/Linyan/LiveScreen。"}
	}
	return LiveScreenStatus{Supported: true, Installed: true}
}

func startLiveScreenService(ctx context.Context) (*url.URL, error) {
	dir := liveScreenDirectory()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, ".venv/bin/python"), "support.py", "--start-only")
	cmd.Dir = dir
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "HOME", "USER", "LOGNAME", "TMPDIR", "LANG":
			cmd.Env = append(cmd.Env, entry)
		default:
			if strings.HasPrefix(name, "LC_") {
				cmd.Env = append(cmd.Env, entry)
			}
		}
	}
	cmd.Env = append(cmd.Env, "PATH=/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin")
	if err := cmd.Run(); err != nil {
		return nil, errors.New("实时语音启动失败，请检查模块和本地语音模型。")
	}
	target, err := verifiedLiveScreenURL(ctx, filepath.Join(dir, "voice.url"))
	if err != nil {
		return nil, errors.New("未能验证实时语音服务，请重新启动模块。")
	}
	return target, nil
}

func verifiedLiveScreenURL(ctx context.Context, path string) (*url.URL, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 80 {
		return nil, errors.New("invalid live screen state file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	state, err := io.ReadAll(io.LimitReader(file, 81))
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(string(state))
	match := liveScreenURL.FindStringSubmatch(raw)
	if match == nil {
		return nil, errors.New("invalid live screen URL")
	}
	port, _ := strconv.Atoi(match[1])
	if port < 1 || port > 65535 {
		return nil, errors.New("invalid live screen port")
	}
	target, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+target.Host+"/health", nil)
	if err != nil {
		return nil, err
	}
	resp, err := liveScreenClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var health struct{ Instance string }
	fingerprint := sha256.Sum256([]byte(target.Fragment))
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&health) != nil ||
		subtle.ConstantTimeCompare([]byte(health.Instance), []byte(hex.EncodeToString(fingerprint[:]))) != 1 {
		return nil, errors.New("live screen readiness could not be verified")
	}
	return target, nil
}

func (d *DesktopLiveScreen) GetLiveScreenDraft() LiveScreenDraft {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.draft
}

func (d *DesktopLiveScreen) DismissLiveScreenDraft(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if id == "" || d.draft.ID != id {
		return false
	}
	d.draft = LiveScreenDraft{}
	return true
}

func (d *DesktopLiveScreen) setNotifier(notify func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notify = notify
}

func (d *DesktopLiveScreen) close() {
	d.mu.Lock()
	session := d.session
	d.sessionNotify = nil
	d.appActionNotify = nil
	d.draft = LiveScreenDraft{}
	d.notify = nil
	d.mu.Unlock()
	if session != nil {
		session.cancel()
	}
}
