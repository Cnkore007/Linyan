//go:build wails

package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"io/fs"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	wailshell "github.com/Cnkore007/Linyan/desktop/wails"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:assets
var embeddedAssets embed.FS

func resolveDaemonBinary() string {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		candidates := []string{
			filepath.Join(dir, "linyan-daemon"),
			filepath.Join(dir, "linyan-daemon.exe"),
			filepath.Join(dir, "..", "Resources", "linyan-daemon"),
		}
		for _, c := range candidates {
			if info, statErr := os.Stat(c); statErr == nil && !info.IsDir() {
				return c
			}
		}
	}
	return "linyan-daemon"
}

func makeAPIProxy(baseURL, token string) http.Handler {
	target, err := url.Parse(baseURL)
	if err != nil {
		log.Fatalf("invalid loopback URL %q: %v", baseURL, err)
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Header.Set("Authorization", "Bearer "+token)
		},
		FlushInterval: -1, // Flush SSE /api/events frames immediately.
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("X-Linyan-Desktop-Authenticated")
			return nil
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("Origin") {
		case "", "wails://wails", "http://wails.localhost":
		default:
			http.Error(w, "invalid desktop origin", http.StatusForbidden)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "invalid desktop origin", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func main() {
	cfg := wailshell.DefaultDaemonConfig()
	cfg.BinaryPath = resolveDaemonBinary()
	title, about := "灵衍 · Linyan", "灵衍桌面工作台"
	if voiceAcceptanceBuild {
		configDir, err := os.UserConfigDir()
		if err != nil {
			log.Fatalf("locate voice acceptance data directory: %v", err)
		}
		cfg.DataDir = filepath.Join(configDir, "Linyan", "VoiceAcceptance")
		cfg.LoopbackAddr = "127.0.0.1:41932"
		title, about = "灵衍 · 本地语音验收候选", "连续对话本地验收候选"
	}
	if envAddr := strings.TrimSpace(os.Getenv("LINYAN_DAEMON_ADDR")); envAddr != "" {
		cfg.LoopbackAddr = envAddr
	}
	if err := wailshell.ValidateLoopbackAddr(cfg.LoopbackAddr); err != nil {
		log.Fatalf("linyan desktop refused non-loopback address: %v", err)
	}

	if dataDir := strings.TrimSpace(os.Getenv("LINYAN_DAEMON_DATA_DIR")); dataDir != "" {
		cfg.DataDir = dataDir
	}
	cfg.DesktopToken = strings.TrimSpace(os.Getenv(wailshell.DesktopTokenEnv))
	if cfg.DesktopToken == "" {
		var token [32]byte
		if _, err := rand.Read(token[:]); err != nil {
			log.Fatalf("generate desktop credential: %v", err)
		}
		cfg.DesktopToken = hex.EncodeToString(token[:])
	}

	menu := newStatusMenu()
	var tray wailshell.TrayAdapter
	if menu != nil {
		tray = menu
	}
	shellApp, err := wailshell.NewApp(cfg, tray, nil, nil)
	if err != nil {
		log.Fatalf("linyan desktop init failed: %v", err)
	}

	webFS, err := fs.Sub(embeddedAssets, "assets")
	if err != nil {
		log.Fatalf("embed assets sub failed: %v", err)
	}

	dialogs := &DesktopDialogs{}
	voice := newDesktopVoice()
	voice.daemon = newVoiceDaemon(shellApp.DaemonURL(), cfg.DesktopToken)
	menuContext, stopMenuActions := context.WithCancel(context.Background())
	voice.lifetime = menuContext
	liveScreen := &DesktopLiveScreen{ctx: menuContext}
	daemonStarted := make(chan struct{})
	apiProxy := makeAPIProxy(shellApp.DaemonURL(), cfg.DesktopToken)
	defer stopMenuActions()
	err = wails.Run(&options.App{
		Title:             title,
		Width:             1452,
		Height:            900,
		MinWidth:          302,
		MinHeight:         302,
		Frameless:         true,
		HideWindowOnClose: menu != nil,
		Bind:              []interface{}{dialogs, voice, liveScreen},
		BackgroundColour:  &options.RGBA{},
		AssetServer: &assetserver.Options{
			Assets: webFS,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/api/") {
					select {
					case <-daemonStarted:
					case <-r.Context().Done():
						return
					}
				}
				apiProxy.ServeHTTP(w, r)
			}),
		},
		OnDomReady: configureSurface,
		OnStartup: func(ctx context.Context) {
			dialogs.setContext(ctx)
			liveScreen.setNotifier(func() { wailsruntime.EventsEmit(ctx, "linyan:live-screen-draft") })
			liveScreen.sessionNotify = func(state LiveScreenSessionState) { wailsruntime.EventsEmit(ctx, "linyan:live-session", state) }
			liveScreen.appActionNotify = func(action string) { wailsruntime.EventsEmit(ctx, "linyan:live-app-action", action) }
			go voice.watchLifecycle(menuContext, func() { wailsruntime.EventsEmit(ctx, "linyan:voice-inactive") })
			if menu != nil {
				menu.start(func(action string) {
					if menuContext.Err() == nil {
						handleStatusMenuAction(ctx, menuContext, shellApp, action)
					}
				})
			}
			if err := shellApp.Startup(menuContext); err != nil {
				log.Printf("linyan desktop startup warning: %v", err)
			}
			close(daemonStarted)
			if voiceAcceptanceBuild {
				status := voice.GetVoiceStatus()
				log.Printf("linyan voice acceptance: microphone=%s continuous_ready=%t", status.MicrophoneState, status.ContinuousReady)
			}
		},
		OnShutdown: func(ctx context.Context) {
			stopMenuActions()
			liveScreen.close()
			dialogs.setContext(nil)
			if menu != nil {
				menu.close()
			}
			if err := shellApp.Shutdown(ctx); err != nil {
				log.Printf("linyan desktop shutdown warning: %v", err)
			}
		},
		Mac: &mac.Options{
			WebviewIsTransparent: true,

			About: &mac.AboutInfo{
				Title:   title,
				Message: about,
			},
		},
	})
	if err != nil {
		log.Fatalf("wails run error: %v", err)
	}
}

func handleStatusMenuAction(wailsCtx, requestCtx context.Context, app *wailshell.App, action string) {
	var err error
	switch action {
	case "open_main":
		wailsruntime.Show(wailsCtx)
		wailsruntime.WindowUnminimise(wailsCtx)
		wailsruntime.WindowShow(wailsCtx)
	case "quit":
		wailsruntime.Quit(wailsCtx)
	case "retry_connect":
		err = app.RefreshTray(requestCtx)
	case "mode_none", "mode_foreground_first", "mode_pause_30m", "mode_away":
		err = app.SetGovernorMode(requestCtx, strings.TrimPrefix(action, "mode_"))
	}
	if err != nil && requestCtx.Err() == nil {
		log.Printf("linyan status menu %s: %v", action, err)
	}
}
