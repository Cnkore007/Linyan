package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Cnkore007/Linyan/internal/legacy"
	"github.com/Cnkore007/Linyan/internal/store"
)

func main() {
	global := flag.NewFlagSet("linyan", flag.ExitOnError)
	addr := global.String("addr", "http://127.0.0.1:41930", "Linyan daemon base URL")
	dataDir := global.String("data-dir", filepath.Join(os.Getenv("HOME"), ".linyan"), "Local data directory for offline legacy commands")
	_ = global.Parse(os.Args[1:])
	args := global.Args()
	if len(args) == 0 {
		printUsage()
		os.Exit(1)
	}

	cmd := args[0]
	sub := args[1:]

	switch cmd {
	case "status":
		mustPrintJSON(httpGet(*addr + "/api/overview"))
	case "seed":
		mustPrintJSON(httpPost(*addr+"/api/demo/seed", map[string]any{}))
	case "task":
		handleTask(*addr, sub)
	case "memory":
		handleMemory(*addr, sub)
	case "skill":
		handleSkill(*addr, sub)
	case "policy":
		handlePolicy(*addr, sub)
	case "sect":
		handleSect(*addr, sub)
	case "governor":
		handleGovernor(*addr, sub)
	case "device":
		handleDevice(*addr, sub)
	case "mcp":
		handleMCP(*addr, sub)
	case "eval":
		handleEval(*addr, sub)
	case "legacy":
		handleLegacy(*dataDir, sub)
	default:
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`灵衍 · Linyan CLI

Usage:
  linyan [--addr URL] [--data-dir DIR] <command> [subcommand]

Commands:
  status                    Show daemon overview and governor status
  seed                      Seed synthetic demo scenarios
  task list|create|show|pause|cancel|revise
  memory list|search|add|forget|consolidate
  skill list|select
  mcp list|sync --id <id> --url <URL> --trusted
  policy history|rollback
  sect list|evaluate|expiring|sync --url <URL> [--name <name>] --authorized
  governor status|set <none|foreground_first|pause_30m|away>
  device [baseline|probe-local|fluency list|fluency record]
  eval run
  legacy export|inspect|restore   (works fully offline without daemon)`)
}

func handleTask(base string, args []string) {
	if len(args) == 0 {
		fatal("missing task subcommand: list|create|show|pause|cancel|revise")
	}
	switch args[0] {
	case "list":
		mustPrintJSON(httpGet(base + "/api/tasks"))
	case "create":
		fs := flag.NewFlagSet("task create", flag.ExitOnError)
		title := fs.String("title", "", "Task title")
		goal := fs.String("goal", "", "Task goal")
		scope := fs.String("scope", "project:qinghe", "Isolation scope")
		kind := fs.String("kind", "", "weekly_report|expense_audit|short_video|general")
		_ = fs.Parse(args[1:])
		mustPrintJSON(httpPost(base+"/api/tasks", map[string]any{
			"title": *title, "goal": *goal, "scope": *scope, "kind": *kind, "local_only": true, "auto_run": true, "has_template": true,
		}))
	case "show":
		if len(args) < 2 {
			fatal("usage: linyan task show <id>")
		}
		mustPrintJSON(httpGet(base + "/api/tasks/" + args[1]))
	case "pause":
		if len(args) < 2 {
			fatal("usage: linyan task pause <id>")
		}
		mustPrintJSON(httpPost(base+"/api/tasks/"+args[1]+"/pause", map[string]any{}))
	case "cancel":
		if len(args) < 2 {
			fatal("usage: linyan task cancel <id>")
		}
		mustPrintJSON(httpPost(base+"/api/tasks/"+args[1]+"/cancel", map[string]any{}))
	case "revise":
		if len(args) < 3 {
			fatal("usage: linyan task revise <id> <goal>")
		}
		mustPrintJSON(httpPost(base+"/api/tasks/"+args[1]+"/revise", map[string]any{
			"goal": strings.Join(args[2:], " "), "local_only": true, "forbidden_actions": []string{"send_email", "publish"},
		}))
	default:
		fatal("unknown task subcommand: " + args[0])
	}
}

func handleMemory(base string, args []string) {
	if len(args) == 0 {
		fatal("missing memory subcommand: list|search|add|forget")
	}
	switch args[0] {
	case "list":
		mustPrintJSON(httpGet(base + "/api/memory"))
	case "search":
		fs := flag.NewFlagSet("memory search", flag.ExitOnError)
		scope := fs.String("scope", "project:qinghe", "Scope filter")
		q := fs.String("q", "", "Query string")
		_ = fs.Parse(args[1:])
		mustPrintJSON(httpPost(base+"/api/memory/search", map[string]any{"scope": *scope, "query": *q, "include_personal": true}))
	case "add":
		fs := flag.NewFlagSet("memory add", flag.ExitOnError)
		scope := fs.String("scope", "project:qinghe", "Scope")
		kind := fs.String("kind", "semantic", "semantic|episodic|procedural")
		text := fs.String("text", "", "Memory content")
		_ = fs.Parse(args[1:])
		mustPrintJSON(httpPost(base+"/api/memory", map[string]any{"scope": *scope, "kind": *kind, "text": *text, "confirmed": true}))
	case "forget":
		if len(args) < 2 {
			fatal("usage: linyan memory forget <id>")
		}
		mustPrintJSON(httpDo(http.MethodDelete, base+"/api/memory/"+args[1], nil))
	case "consolidate":
		fs := flag.NewFlagSet("memory consolidate", flag.ExitOnError)
		scope := fs.String("scope", "project:qinghe", "Scope to consolidate")
		propose := fs.Bool("propose", true, "Queue candidate procedural rule for confirmation")
		_ = fs.Parse(args[1:])
		mustPrintJSON(httpPost(base+"/api/memory/consolidate", map[string]any{"scope": *scope, "propose_procedural": *propose}))
	default:
		fatal("unknown memory subcommand: " + args[0])
	}
}

func handleSkill(base string, args []string) {
	if len(args) == 0 {
		fatal("missing skill subcommand: list|select")
	}
	switch args[0] {
	case "list":
		mustPrintJSON(httpGet(base + "/api/skills"))
	case "select":
		q := strings.Join(args[1:], " ")
		mustPrintJSON(httpPost(base+"/api/skills/select", map[string]any{"scope": "project:qinghe", "query": q}))
	default:
		fatal("unknown skill subcommand: " + args[0])
	}
}

func handleMCP(base string, args []string) {
	if len(args) == 0 || args[0] == "list" {
		mustPrintJSON(httpGet(base + "/api/mcp/tools"))
		return
	}
	if args[0] == "sync" {
		fs := flag.NewFlagSet("mcp sync", flag.ExitOnError)
		id := fs.String("id", "", "Server ID")
		name := fs.String("name", "", "Display name")
		endpoint := fs.String("url", "", "Streamable HTTP/HTTPS endpoint URL")
		trusted := fs.Bool("trusted", false, "Explicitly mark MCP source as trusted")
		_ = fs.Parse(args[1:])
		if *id == "" || *endpoint == "" {
			fatal("mcp sync requires --id <id> and --url <URL>")
		}
		mustPrintJSON(httpPost(base+"/api/mcp/sync", map[string]any{
			"server_id": *id,
			"name":      *name,
			"endpoint":  *endpoint,
			"trusted":   *trusted,
		}))
		return
	}
	fatal("usage: linyan mcp list|sync --id <id> --url <URL> --trusted")
}

func handleEval(base string, args []string) {
	if len(args) == 0 || args[0] == "run" {
		mustPrintJSON(httpPost(base+"/api/eval/run", map[string]any{"baseline_pass_rate": 1.0}))
		return
	}
	fatal("usage: linyan eval run")
}

func handlePolicy(base string, args []string) {
	if len(args) == 0 {
		fatal("missing policy subcommand: history|rollback")
	}
	switch args[0] {
	case "history":
		fs := flag.NewFlagSet("policy history", flag.ExitOnError)
		scope := fs.String("scope", "project:qinghe", "Isolation scope")
		_ = fs.Parse(args[1:])
		mustPrintJSON(httpGet(base + "/api/policy/history?scope=" + url.QueryEscape(*scope)))
	case "rollback":
		fs := flag.NewFlagSet("policy rollback", flag.ExitOnError)
		scope := fs.String("scope", "project:qinghe", "Isolation scope")
		toVer := fs.Int("to-version", 0, "Target policy version to restore")
		reason := fs.String("reason", "", "Reason for rollback")
		_ = fs.Parse(args[1:])
		if *toVer <= 0 {
			fatal("policy rollback requires --to-version N (N > 0)")
		}
		mustPrintJSON(httpPost(base+"/api/policy/rollback", map[string]any{
			"scope":          *scope,
			"target_version": *toVer,
			"reason":         *reason,
		}))
	default:
		fatal("unknown policy subcommand: " + args[0])
	}
}

func handleSect(base string, args []string) {
	if len(args) == 0 {
		fatal("missing sect subcommand: list|evaluate|expiring")
	}
	switch args[0] {
	case "list":
		mustPrintJSON(httpGet(base + "/api/sect"))
	case "evaluate":
		mustPrintJSON(httpPost(base+"/api/sect/evaluate", map[string]any{
			"billing_entity": "personal", "allow_upload": false, "budget_cap_cents": 0, "require_zero_spend": true,
		}))
	case "expiring":
		fs := flag.NewFlagSet("sect expiring", flag.ExitOnError)
		within := fs.Int("within-hours", 168, "Window in hours to check expiring quotas")
		_ = fs.Parse(args[1:])
		mustPrintJSON(httpGet(fmt.Sprintf("%s/api/sect/expiring?within_hours=%d", base, *within)))
	case "sync":
		fs := flag.NewFlagSet("sect sync", flag.ExitOnError)
		srcURL := fs.String("url", "", "Official read-only HTTPS endpoint URL")
		name := fs.String("name", "", "Optional display name for source")
		authorized := fs.Bool("authorized", false, "Explicit user authorization for read-only fetch")
		_ = fs.Parse(args[1:])
		if *srcURL == "" {
			fatal("sect sync requires --url <URL>")
		}
		mustPrintJSON(httpPost(base+"/api/sect/sync", map[string]any{
			"explicitly_authorized": *authorized,
			"source_url":            *srcURL,
			"source_name":           *name,
		}))
	default:
		fatal("unknown sect subcommand: " + args[0])
	}
}

func handleDevice(base string, args []string) {
	if len(args) == 0 {
		mustPrintJSON(httpGet(base + "/api/device"))
		return
	}
	switch args[0] {
	case "baseline":
		mustPrintJSON(httpGet(base + "/api/device/baseline"))
	case "fluency":
		if len(args) < 2 || args[1] == "list" {
			mustPrintJSON(httpGet(base + "/api/device/fluency"))
			return
		}
		if args[1] == "record" {
			fs := flag.NewFlagSet("device fluency record", flag.ExitOnError)
			file := fs.String("file", "", "JSON file containing DeviceFluencyRun")
			_ = fs.Parse(args[2:])
			if *file == "" {
				fatal("device fluency record requires --file <path.json>")
			}
			raw, err := os.ReadFile(*file)
			if err != nil {
				fatal(err.Error())
			}
			mustPrintJSON(httpDo(http.MethodPost, base+"/api/device/fluency", raw))
			return
		}
		fatal("usage: linyan device fluency [list|record --file <path.json>]")
	case "probe-local":
		fs := flag.NewFlagSet("device probe-local", flag.ExitOnError)
		rt := fs.String("runtime", "ollama", "Local runtime: ollama|llama.cpp|mlx")
		endpoint := fs.String("endpoint", "http://127.0.0.1:11434", "Explicit loopback runtime endpoint")
		model := fs.String("model", "", "Optional model name to verify")
		_ = fs.Parse(args[1:])
		mustPrintJSON(httpPost(base+"/api/device/local-llm/probe", map[string]any{
			"runtime":  *rt,
			"endpoint": *endpoint,
			"model":    *model,
		}))
	default:
		fatal("unknown device subcommand: " + args[0])
	}
}

func handleGovernor(base string, args []string) {
	if len(args) == 0 || args[0] == "status" {
		mustPrintJSON(httpGet(base + "/api/governor"))
		return
	}
	if args[0] == "set" && len(args) >= 2 {
		mustPrintJSON(httpPost(base+"/api/governor/manual", map[string]any{"mode": args[1]}))
		return
	}
	fatal("usage: linyan governor status|set <mode>")
}

// handleLegacy runs completely offline against --data-dir (no daemon required).
func handleLegacy(dataDir string, args []string) {
	if len(args) == 0 {
		fatal("missing legacy subcommand: export|inspect|restore")
	}
	ctx := context.Background()
	switch args[0] {
	case "export":
		fs := flag.NewFlagSet("legacy export", flag.ExitOnError)
		out := fs.String("out", "", "Output .linyan archive path")
		pass := fs.String("passphrase", "", "Optional AEAD encryption passphrase")
		_ = fs.Parse(args[1:])
		if *out == "" {
			fatal("legacy export requires --out <path.linyan>")
		}
		st, err := store.Open(filepath.Join(dataDir, "linyan.sqlite"))
		if err != nil {
			fatal(err.Error())
		}
		defer st.Close()
		res, err := legacy.Export(ctx, st, legacy.ExportOptions{OutputPath: *out, Passphrase: *pass})
		if err != nil {
			fatal(err.Error())
		}
		mustPrintValue(res)
	case "inspect":
		fs := flag.NewFlagSet("legacy inspect", flag.ExitOnError)
		file := fs.String("file", "", "Archive .linyan path")
		pass := fs.String("passphrase", "", "Decryption passphrase if encrypted")
		_ = fs.Parse(args[1:])
		if *file == "" {
			fatal("legacy inspect requires --file <path.linyan>")
		}
		rep, err := legacy.Inspect(ctx, *file, *pass, nil)
		if err != nil {
			fatal(err.Error())
		}
		mustPrintValue(rep)
	case "restore":
		fs := flag.NewFlagSet("legacy restore", flag.ExitOnError)
		file := fs.String("file", "", "Archive .linyan path")
		pass := fs.String("passphrase", "", "Decryption passphrase if encrypted")
		_ = fs.Parse(args[1:])
		if *file == "" {
			fatal("legacy restore requires --file <path.linyan>")
		}
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			fatal(err.Error())
		}
		st, err := store.Open(filepath.Join(dataDir, "linyan.sqlite"))
		if err != nil {
			fatal(err.Error())
		}
		defer st.Close()
		res, err := legacy.Restore(ctx, st, *file, legacy.RestoreOptions{Passphrase: *pass, PreserveConflicts: true})
		if err != nil {
			fatal(err.Error())
		}
		mustPrintValue(res)
	default:
		fatal("unknown legacy subcommand: " + args[0])
	}
}

func httpGet(url string) []byte { return httpDo(http.MethodGet, url, nil) }
func httpPost(url string, body any) []byte {
	b, _ := json.Marshal(body)
	return httpDo(http.MethodPost, url, b)
}

func httpDo(method, url string, payload []byte) []byte {
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		fatal(err.Error())
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fatal(err.Error())
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fatal(fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data))))
	}
	return data
}

func mustPrintJSON(raw []byte) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		fmt.Println(string(raw))
		return
	}
	mustPrintValue(v)
}

func mustPrintValue(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "error:", msg)
	os.Exit(1)
}
