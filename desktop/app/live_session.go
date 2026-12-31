package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const liveFrameSamples = 640

var nextLiveAudioToken atomic.Uint64

type LiveScreenSessionState struct {
	Active   bool   `json:"active"`
	Ready    bool   `json:"ready"`
	Status   string `json:"status"`
	HasDraft bool   `json:"hasDraft"`
}

type liveVoiceSession struct {
	cancel context.CancelFunc
	// Guarded by the owning DesktopLiveScreen mutex.
	lastWords string
}

type liveVoiceMessage struct {
	Kind  string `json:"kind"`
	Gen   int    `json:"gen"`
	Part  int    `json:"part"`
	Text  string `json:"text"`
	Cloud bool   `json:"cloud"`
}

type liveVoicePacket struct {
	message liveVoiceMessage
	pcm     []float32
	err     error
}

func (d *DesktopLiveScreen) GetLiveScreenSession() LiveScreenSessionState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

func (d *DesktopLiveScreen) OpenLiveScreen(cloud, screen, observe bool) error {
	if screen || observe {
		return errors.New("屏幕和其他应用的操作已暂停。")
	}
	if status := d.GetLiveScreenStatus(); !status.Installed {
		return errors.New(status.Message)
	}
	d.mu.Lock()
	if d.session != nil || d.ctx.Err() != nil {
		d.mu.Unlock()
		return errors.New("已有实时语音会话，或工作台正在关闭。")
	}
	ctx, cancel := context.WithCancel(d.ctx)
	session := &liveVoiceSession{cancel: cancel}
	d.session = session
	d.state = LiveScreenSessionState{Active: true, Status: "正在启动实时语音…"}
	d.publishSession()
	d.mu.Unlock()

	go func() {
		err := d.runLiveVoice(ctx, session, cloud)
		cancel()
		d.mu.Lock()
		defer d.mu.Unlock()
		d.session = nil
		d.state = LiveScreenSessionState{Status: "实时语音已结束"}
		if err != nil && !errors.Is(err, context.Canceled) {
			d.state.Status = err.Error()
		}
		d.publishSession()
	}()
	return nil
}

// Called with the session mutex held to publish state in transition order.
func (d *DesktopLiveScreen) publishSession() {
	if d.sessionNotify != nil {
		d.sessionNotify(d.state)
	}
}

func (d *DesktopLiveScreen) StopLiveScreen() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session != nil {
		d.session.cancel()
	}
}

func (d *DesktopLiveScreen) StageLiveScreenDraft() error {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return errors.New("未能创建实时语音草稿。")
	}
	d.mu.Lock()
	if d.session == nil || d.session.lastWords == "" || d.draft.ID != "" {
		d.mu.Unlock()
		return errors.New("没有可采用的语音文字，或已有一份待确认草稿。")
	}
	d.draft = LiveScreenDraft{ID: hex.EncodeToString(id[:]), Text: d.session.lastWords}
	notify := d.notify
	d.mu.Unlock()
	if notify != nil {
		notify()
	}
	return nil
}

func liveVoiceConnection(ctx context.Context, target *url.URL, cloud bool) (*websocket.Conn, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+target.Host+"/health", nil)
	if err != nil {
		return nil, err
	}
	resp, err := liveScreenClient.Do(req)
	if err != nil {
		return nil, errors.New("无法连接本机实时语音模块。")
	}
	defer resp.Body.Close()
	var health struct {
		NativeAppControl bool `json:"native_app_control"`
		NativeDialogue   bool `json:"native_dialogue"`
		Busy             bool `json:"busy"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&health) != nil || !health.NativeAppControl || !health.NativeDialogue {
		return nil, errors.New("请更新实时语音模块，并关闭旧版实时语音会话后重试。")
	}
	if health.Busy {
		return nil, errors.New("已有实时语音会话，请结束后重试。")
	}
	dialer := websocket.Dialer{HandshakeTimeout: 4 * time.Second}
	conn, response, err := dialer.DialContext(ctx, "ws://"+target.Host+"/native-live", http.Header{"Origin": {"linyan://desktop"}})
	if err != nil {
		if response != nil {
			_ = response.Body.Close()
		}
		return nil, errors.New("未能建立客户端内的实时语音连接。")
	}
	conn.SetReadLimit(4 << 20)
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	if err := conn.WriteJSON(map[string]any{"token": target.Fragment, "cloud": cloud}); err != nil {
		conn.Close()
		return nil, errors.New("未能启动实时语音会话。")
	}
	return conn, nil
}

func readLiveVoice(ctx context.Context, conn *websocket.Conn, packets chan<- liveVoicePacket) {
	for {
		kind, data, err := conn.ReadMessage()
		packet := liveVoicePacket{err: err}
		switch {
		case err != nil:
		case kind == websocket.TextMessage:
			packet.err = json.Unmarshal(data, &packet.message)
		case kind == websocket.BinaryMessage && len(data)%4 == 0 && len(data) <= 30*16000*4:
			packet.pcm = make([]float32, len(data)/4)
			for i := range packet.pcm {
				packet.pcm[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[4*i:]))
			}
		default:
			packet.err = errors.New("invalid voice packet")
		}
		select {
		case <-ctx.Done():
			return
		case packets <- packet:
		}
		if packet.err != nil {
			return
		}
	}
}

func (d *DesktopLiveScreen) runLiveVoice(ctx context.Context, session *liveVoiceSession, cloud bool) error {
	startup, cancelStartup := context.WithTimeout(ctx, 70*time.Second)
	defer cancelStartup()
	target, err := startLiveScreenService(startup)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	conn, err := liveVoiceConnection(startup, target, cloud)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	defer conn.Close()
	cancelStartup()

	token := nextLiveAudioToken.Add(1) | 1<<63
	packets := make(chan liveVoicePacket, 16)
	readerCtx, stopReader := context.WithCancel(ctx)
	defer stopReader()
	go readLiveVoice(readerCtx, conn, packets)
	timer := time.NewTicker(10 * time.Millisecond)
	defer timer.Stop()
	var capture, reference [liveFrameSamples]float32
	var frame [2 * liveFrameSamples * 4]byte
	var filled int
	var started, done bool
	var pending *liveVoiceMessage
	var playing *liveVoiceMessage
	var queue []liveVoicePacket
	readyBy := time.Now().Add(5 * time.Second)
	listening := "本地指令 · 在听"
	if cloud {
		listening = "Magpie 对话 · 在听"
	}
	update := func(status string) {
		d.mu.Lock()
		d.state.Status = status
		d.publishSession()
		d.mu.Unlock()
	}
	clearPlayback := func() {
		silenceLiveAudio(token)
		clear(queue)
		queue, pending, playing = nil, nil, nil
		done = false
	}
	send := func(kind int, data []byte) error {
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		if conn.WriteMessage(kind, data) != nil {
			return errors.New("语音连接已中断，麦克风已关闭。")
		}
		return nil
	}
	defer closeLiveAudio(token)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case packet := <-packets:
			if packet.err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if websocket.IsCloseError(packet.err, 4001) {
					return errors.New("系统已限制当前会话，麦克风已关闭。")
				}
				return errors.New("语音连接已中断，麦克风已关闭。")
			}
			if packet.pcm != nil {
				if pending != nil {
					if len(queue) >= 32 {
						return errors.New("实时语音播放积压，请重新开始。")
					}
					packet.message = *pending
					queue = append(queue, packet)
				}
				pending = nil
				continue
			}
			message := packet.message
			switch message.Kind {
			case "ready":
				if started {
					continue
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if message.Cloud != cloud {
					return errors.New("实时语音模式与所选模式不一致。")
				}
				if err := startLiveAudio(token); err != nil {
					return err
				}
				started = true
				d.mu.Lock()
				d.state.Ready = true
				d.state.Status = listening
				d.publishSession()
				d.mu.Unlock()
			case "busy":
				return errors.New("已有实时语音会话，请结束后重试。")
			case "end":
				return nil
			case "onset", "resetview":
				clearPlayback()
				update(listening)
			case "decode":
				update("正在识别")
			case "user":
				text := strings.TrimSpace(message.Text)
				if text != "" && len(text) <= liveScreenMaxText && !strings.ContainsRune(text, 0) {
					d.mu.Lock()
					session.lastWords = text
					if !d.state.HasDraft {
						d.state.HasDraft = true
						d.publishSession()
					}
					d.mu.Unlock()
				}
			case "app_action":
				if !started || ctx.Err() != nil {
					continue
				}
				if message.Text == "draft" {
					if err := d.StageLiveScreenDraft(); err != nil {
						update(err.Error())
						continue
					}
				}
				switch message.Text {
				case "expand", "collapse", "home", "memory", "skills", "system", "draft":
					update(listening)
					d.mu.Lock()
					if d.appActionNotify != nil {
						d.appActionNotify(message.Text)
					}
					d.mu.Unlock()
				}
			case "voice":
				pending = &message
			case "done":
				done = true
			case "waiting":
				update("等待 Magpie 回复…")
			case "local":
				listening = "本地指令 · 在听"
				update(listening)
			case "listen":
				update(listening)
			case "notice":
				update(message.Text)

			}
		case <-timer.C:
			if !started {
				if time.Now().After(readyBy) {
					return errors.New("实时语音服务响应超时。")
				}
				continue
			}
			for {
				n, err := readLiveAudio(token, capture[filled:], reference[filled:])
				if err != nil {
					return err
				}
				filled += n
				if filled < liveFrameSamples {
					break
				}
				for i := range capture {
					binary.LittleEndian.PutUint32(frame[4*i:], math.Float32bits(capture[i]))
					binary.LittleEndian.PutUint32(frame[4*(liveFrameSamples+i):], math.Float32bits(reference[i]))
				}
				if err := send(websocket.BinaryMessage, frame[:]); err != nil {
					return err
				}
				filled = 0
			}
			if playing != nil && !liveAudioPlaying(token) {
				if err := send(websocket.TextMessage, []byte("played:"+strconv.Itoa(playing.Gen)+":"+strconv.Itoa(playing.Part))); err != nil {
					return err
				}
				playing = nil
			}
			if playing == nil && len(queue) > 0 {
				item := queue[0]
				if err := playLiveAudio(token, item.pcm); err != nil {
					return err
				}
				queue[0] = liveVoicePacket{}
				queue = queue[1:]
				playing = &item.message
				update("正在说话")
			}
			if done && playing == nil && len(queue) == 0 && pending == nil {
				update(listening)
				done = false
			}
		}
	}
}
