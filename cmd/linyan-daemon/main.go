package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Cnkore007/Linyan/internal/api"
	"github.com/Cnkore007/Linyan/internal/demo"
	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/mcp"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/routing"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/sect"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

type builtinToolLister struct{}

func (builtinToolLister) ListTools(_ context.Context) ([]mcp.ToolDefinition, error) {
	return []mcp.ToolDefinition{
		{
			ToolSummary: mcp.ToolSummary{
				Name:           "read_local_commits",
				Description:    "read local weekly git commits for report drafting",
				RequiredGrants: []string{"read_local"},
				ReadOnly:       true,
			},
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"since": map[string]any{"type": "string"},
					"scope": map[string]any{"type": "string"},
				},
			},
		},
		{
			ToolSummary: mcp.ToolSummary{
				Name:           "send_email",
				Description:    "send draft email externally (requires explicit send grant)",
				RequiredGrants: []string{"send_email"},
				ReadOnly:       false,
			},
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"to":      map[string]any{"type": "string"},
					"subject": map[string]any{"type": "string"},
					"body":    map[string]any{"type": "string"},
				},
			},
		},
	}, nil
}

func main() {
	defaultData := filepath.Join(os.Getenv("HOME"), ".linyan")
	addr := flag.String("addr", "127.0.0.1:41930", "HTTP listen address (default loopback only)")
	dataDir := flag.String("data-dir", defaultData, "Local persistent directory for SQLite and backups")
	skillsDir := flag.String("skills-dir", "", "Optional directory containing extra SKILL.md folders")
	staticDir := flag.String("static-dir", "", "Optional built frontend dist directory to serve")
	seedDemo := flag.Bool("seed-demo", false, "Idempotently seed synthetic demo scenarios on startup")
	allowRemote := flag.Bool("allow-remote", false, "Allow non-loopback bind (requires --pairing-code)")
	pairingCode := flag.String("pairing-code", "", "One-time pairing code required when --allow-remote is enabled")
	flag.Parse()

	// Refuse anonymous non-loopback exposure strictly.
	if !api.IsLoopbackAddr(*addr) && !*allowRemote {
		log.Fatalf("linyan-daemon: refusing to bind non-loopback address %s without --allow-remote and --pairing-code", *addr)
	}
	if *allowRemote && *pairingCode == "" {
		log.Fatalf("linyan-daemon: --pairing-code is required when --allow-remote is enabled")
	}

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		log.Fatalf("linyan-daemon: create data dir: %v", err)
	}
	dbPath := filepath.Join(*dataDir, "linyan.sqlite")
	st, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("linyan-daemon: open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	mem := memory.New(st)
	ranker := learning.New(st)
	sk := skills.NewRegistry(st, ranker)
	if err := sk.SeedBuiltins(ctx); err != nil {
		log.Fatalf("linyan-daemon: seed builtins: %v", err)
	}
	if *skillsDir != "" {
		if n, err := sk.LoadFromDir(ctx, *skillsDir); err != nil {
			log.Printf("linyan-daemon: load skills-dir warning: %v", err)
		} else {
			log.Printf("linyan-daemon: indexed %d local skill(s) from %s", n, *skillsDir)
		}
	}

	sec := sect.NewLedger(st)
	gov := governor.New(governor.DefaultConfig())
	router := routing.NewRouter(
		gov,
		ranker,
		runtime.NewLocalDeterministicAdapter("local-deterministic"),
		runtime.NewAltLocalAdapter(),
	)
	sched := scheduler.New(st, mem, sk, ranker, sec, gov, router)
	evalH := eval.NewHarness(st, sched)
	_ = evalH.SeedDefaultCases(ctx)

	mcpCat := mcp.NewCatalog()
	_ = mcpCat.RegisterServer(mcp.ServerConfig{
		ID:            "builtin-local",
		Name:          "本机只读与受控工具目录",
		Version:       "1.0.0",
		Transport:     "inmemory",
		Trusted:       true,
		AllowedScopes: []string{"personal", "project:qinghe"},
	})
	_, _ = mcpCat.DiscoverTools(ctx, "builtin-local", builtinToolLister{})

	if rec, err := sched.ReconcileOnStartup(ctx); err == nil && rec > 0 {
		log.Printf("linyan-daemon: startup reconciled %d interrupted/unknown item(s)", rec)
	}
	if *seedDemo {
		if err := demo.Seed(ctx, st, mem, sec, sched); err != nil {
			log.Fatalf("linyan-daemon: seed demo: %v", err)
		}
		log.Printf("linyan-daemon: demo dataset ready")
	}

	srv := api.NewServer(st, mem, sk, ranker, sec, gov, sched, *dataDir, *staticDir)
	srv.SetMCPCatalog(mcpCat)
	srv.SetAuthConfig(api.AuthConfig{
		AllowRemote: *allowRemote,
		PairingCode: *pairingCode,
	})

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Printf("linyan-daemon: shutting down cleanly...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutCtx)
		_ = httpSrv.Shutdown(shutCtx)
	}()

	log.Printf("linyan-daemon listening on http://%s (data=%s, remote=%t)", *addr, *dataDir, *allowRemote)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("linyan-daemon: server error: %v", err)
	}
}
