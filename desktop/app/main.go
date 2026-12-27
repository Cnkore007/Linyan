//go:build wails

package main

import (
	"context"
	"embed"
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

func makeAPIProxy(baseURL string) http.Handler {
	target, err := url.Parse(baseURL)
	if err != nil {
		log.Fatalf("invalid loopback URL %q: %v", baseURL, err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1 // Flush SSE /api/events frames immediately.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			proxy.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

func main() {
	cfg := wailshell.DefaultDaemonConfig()
	cfg.BinaryPath = resolveDaemonBinary()
	if envAddr := strings.TrimSpace(os.Getenv("LINYAN_DAEMON_ADDR")); envAddr != "" {
		cfg.LoopbackAddr = envAddr
	}
	if err := wailshell.ValidateLoopbackAddr(cfg.LoopbackAddr); err != nil {
		log.Fatalf("linyan desktop refused non-loopback address: %v", err)
	}

	shellApp, err := wailshell.NewApp(cfg, nil, nil, nil)
	if err != nil {
		log.Fatalf("linyan desktop init failed: %v", err)
	}

	webFS, err := fs.Sub(embeddedAssets, "assets")
	if err != nil {
		log.Fatalf("embed assets sub failed: %v", err)
	}

	err = wails.Run(&options.App{
		Title:            "灵衍 · Linyan",
		Width:            1220,
		Height:           820,
		MinWidth:         900,
		MinHeight:        620,
		BackgroundColour: &options.RGBA{R: 245, G: 246, B: 241, A: 255},
		AssetServer: &assetserver.Options{
			Assets:  webFS,
			Handler: makeAPIProxy(shellApp.DaemonURL()),
		},
		OnStartup: func(ctx context.Context) {
			if err := shellApp.Startup(ctx); err != nil {
				log.Printf("linyan desktop startup warning: %v", err)
			}
		},
		OnShutdown: func(ctx context.Context) {
			if err := shellApp.Shutdown(ctx); err != nil {
				log.Printf("linyan desktop shutdown warning: %v", err)
			}
		},
		Mac: &mac.Options{
			TitleBar: mac.TitleBarDefault(),
			About: &mac.AboutInfo{
				Title:   "灵衍 · Linyan",
				Message: "本地优先 · 永久免费 · 前台体验保护",
			},
		},
	})
	if err != nil {
		log.Fatalf("wails run error: %v", err)
	}
}
