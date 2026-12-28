package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/governor"
	"github.com/Cnkore007/Linyan/internal/learning"
	"github.com/Cnkore007/Linyan/internal/legacy"
	"github.com/Cnkore007/Linyan/internal/localsource"
	"github.com/Cnkore007/Linyan/internal/mcp"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/runtime"
	"github.com/Cnkore007/Linyan/internal/scheduler"
	"github.com/Cnkore007/Linyan/internal/skills"
	"github.com/Cnkore007/Linyan/internal/store"
)

// Server exposes Linyan daemon's loopback REST + SSE API and optional static workbench assets.
type Server struct {
	store     *store.Store
	mem       *memory.Service
	skills    *skills.Registry
	ranker    *learning.Ranker
	gov       *governor.Governor
	sched     *scheduler.Scheduler
	mcpCat    *mcp.Catalog
	evalH     *eval.Harness
	authCfg   AuthConfig
	staticDir string
	dataDir   string

	backupSchedulerOnce sync.Once
	mu                  sync.Mutex
	clients             map[chan string]struct{}
	mux                 *http.ServeMux
}

func NewServer(
	st *store.Store,
	mem *memory.Service,
	sk *skills.Registry,
	ranker *learning.Ranker,
	gov *governor.Governor,
	sched *scheduler.Scheduler,
	dataDir, staticDir string,
) *Server {
	s := &Server{
		store:     st,
		mem:       mem,
		skills:    sk,
		ranker:    ranker,
		gov:       gov,
		sched:     sched,
		mcpCat:    mcp.NewCatalog(),
		evalH:     eval.NewHarness(st),
		dataDir:   dataDir,
		staticDir: staticDir,
		clients:   make(map[chan string]struct{}),
		mux:       http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) SetMCPCatalog(cat *mcp.Catalog) {
	if cat != nil {
		s.mcpCat = cat
	}
}

// SetClusterHandler mounts authenticated multi-node lease endpoints when explicitly enabled.
func (s *Server) SetClusterHandler(h *scheduler.ClusterLeaseHandler) {
	if h == nil {
		return
	}
	s.mux.Handle("POST /cluster/leases/acquire", h)
	s.mux.Handle("POST /cluster/leases/heartbeat", h)
	s.mux.Handle("POST /cluster/leases/complete", h)
	s.mux.Handle("POST /cluster/leases/reconcile", h)
}

func (s *Server) Handler() http.Handler {
	return s.corsAndLog(s.authMiddleware(s.mux))
}

func (s *Server) corsAndLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		parsed, _ := url.Parse(origin)
		if parsed != nil && parsed.Scheme == "http" && parsed.User == nil && parsed.Path == "" &&
			parsed.RawQuery == "" && parsed.Fragment == "" && IsLoopbackAddr(parsed.Host) {
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) broadcast(event, data string) {
	payload := fmt.Sprintf("event: %s\ndata: %s\n\n", event, data)
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.clients {
		select {
		case ch <- payload:
		default:
		}
	}
}

func (s *Server) registerRoutes() {
	s.registerRecoveryRoutes()
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/events", s.handleSSE)
	s.mux.HandleFunc("GET /api/overview", s.handleOverview)
	s.mux.HandleFunc("POST /api/projects", s.handleCreateProject)

	s.mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/tasks", s.handleCreateAndRunTask)
	s.mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/run", s.handleRunTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/pause", s.handlePauseTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/resume", s.handleResumeTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/cancel", s.handleCancelTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/revise", s.handleReviseTask)
	s.mux.HandleFunc("POST /api/tasks/{id}/correction", s.handleTaskCorrection)
	s.mux.HandleFunc("POST /api/tasks/{id}/artifacts/{artifact_id}/adopt", s.handleAdoptArtifact)

	s.mux.HandleFunc("GET /api/waiting", s.handleListWaiting)
	s.mux.HandleFunc("POST /api/waiting/{id}/resolve", s.handleResolveWaiting)

	s.mux.HandleFunc("GET /api/memory", s.handleListMemory)
	s.mux.HandleFunc("POST /api/memory", s.handleAddMemory)
	s.mux.HandleFunc("POST /api/memory/search", s.handleSearchMemory)
	s.mux.HandleFunc("DELETE /api/memory/{id}", s.handleForgetMemory)

	s.mux.HandleFunc("GET /api/skills", s.handleListSkills)
	s.mux.HandleFunc("POST /api/skills/select", s.handleSelectSkill)
	s.mux.HandleFunc("POST /api/skills/{id}/toggle", s.handleToggleSkill)

	s.mux.HandleFunc("GET /api/governor", s.handleGetGovernor)
	s.mux.HandleFunc("POST /api/governor/activity", s.handleSetGovernorActivity)
	s.mux.HandleFunc("POST /api/governor/manual", s.handleSetGovernorManual)

	s.mux.HandleFunc("GET /api/learning", s.handleGetLearning)
	s.mux.HandleFunc("POST /api/learning/reset", s.handleResetLearning)

	s.mux.HandleFunc("POST /api/legacy/export", s.handleLegacyExport)
	s.mux.HandleFunc("POST /api/legacy/inspect", s.handleLegacyInspect)
	s.mux.HandleFunc("POST /api/legacy/restore", s.handleLegacyRestore)
	s.registerBackupRoutes()

	s.mux.HandleFunc("POST /api/memory/consolidate", s.handleConsolidateMemory)
	s.mux.HandleFunc("GET /api/mcp/tools", s.handleListMCPTools)
	s.mux.HandleFunc("POST /api/mcp/select", s.handleSelectMCPTools)
	s.mux.HandleFunc("GET /api/device", s.handleGetDevice)
	s.mux.HandleFunc("POST /api/device/bench", s.handleRunDeviceBench)
	s.mux.HandleFunc("GET /api/eval/cases", s.handleListEvalCases)
	s.mux.HandleFunc("POST /api/eval/run", s.handleRunEval)
	s.mux.HandleFunc("POST /api/devices/pair", s.handlePairDevice)
	s.mux.HandleFunc("GET /api/devices", s.handleListDevices)
	s.mux.HandleFunc("DELETE /api/devices/{id}", s.handleRevokeDevice)

	s.mux.HandleFunc("POST /api/policy", s.handleUpsertPolicy)
	s.mux.HandleFunc("GET /api/policy/history", s.handlePolicyHistory)
	s.mux.HandleFunc("POST /api/policy/rollback", s.handlePolicyRollback)
	s.mux.HandleFunc("POST /api/mcp/sync", s.handleMCPSync)
	s.mux.HandleFunc("GET /api/mcp/servers", s.handleListMCPServers)
	s.mux.HandleFunc("DELETE /api/mcp/servers/{id}", s.handleRevokeMCPServer)
	s.mux.HandleFunc("GET /api/governor/native", s.handleGovernorNative)
	s.mux.HandleFunc("GET /api/device/baseline", s.handleDeviceBaseline)
	s.mux.HandleFunc("GET /api/device/fluency", s.handleListDeviceFluency)
	s.mux.HandleFunc("POST /api/device/fluency", s.handleRecordDeviceFluency)
	s.mux.HandleFunc("POST /api/device/local-llm/probe", s.handleProbeLocalLLM)

	if s.staticDir != "" {
		s.mux.HandleFunc("GET /", s.handleStatic)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// jsonArray keeps empty list responses compatible with clients expecting arrays.
func jsonArray[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(dst)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": "linyan-daemon",
		"time":    time.Now().UTC(),
	})
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan string, 16)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, ch)
		s.mu.Unlock()
	}()

	_, _ = fmt.Fprintf(w, "event: ready\ndata: {\"ok\":true}\n\n")
	flusher.Flush()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-ch:
			_, _ = w.Write([]byte(msg))
			flusher.Flush()
		}
	}
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	persona, _ := s.store.GetDefaultPersona(ctx)
	projects, _ := s.store.ListProjects(ctx)
	tasks, _ := s.store.ListTasks(ctx)
	waiting, _ := s.store.ListWaitingItems(ctx, true)
	if !hostLocalRequest(w, r) {
		tasks = visibleTasks(tasks)
		waiting = s.visibleWaiting(ctx, waiting)
	}
	nodes, _ := s.store.ListMemoryNodes(ctx, "")
	sks, _ := s.skills.ListSummaries(ctx, "")
	stats, _ := s.ranker.GetStats(ctx)

	writeJSON(w, http.StatusOK, map[string]any{
		"persona":      persona,
		"projects":     jsonArray(projects),
		"tasks":        jsonArray(tasks),
		"waiting":      jsonArray(waiting),
		"memory_count": len(nodes),
		"skill_count":  len(sks),
		"governor":     s.gov.Status(),
		"learning":     stats,
	})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	tasks, err := s.store.ListTasks(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !hostLocalRequest(w, r) {
		tasks = visibleTasks(tasks)
	}
	writeJSON(w, http.StatusOK, jsonArray(tasks))
}

func (s *Server) handleCreateAndRunTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title          string                  `json:"title"`
		Goal           string                  `json:"goal"`
		Kind           core.TaskKind           `json:"kind"`
		Scope          string                  `json:"scope"`
		LocalOnly      bool                    `json:"local_only"`
		BudgetCapCents int64                   `json:"budget_cap_cents"`
		AutoRun        bool                    `json:"auto_run"`
		RawCommits     []string                `json:"raw_commits"`
		ReleaseProofs  []string                `json:"release_receipts"`
		HasTemplate    bool                    `json:"has_template"`
		ExpenseItems   []scheduler.ExpenseItem `json:"expense_items"`
		LocalSources   []localsource.Selection `json:"local_sources"`
		CloudStages    bool                    `json:"cloud_stages"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Goal) == "" && strings.TrimSpace(body.Title) == "" {
		writeErr(w, http.StatusBadRequest, "请填写任务目标或标题")
		return
	}
	if body.Title == "" {
		body.Title = body.Goal
	}
	if body.Scope == "" {
		body.Scope = "personal"
	}
	if body.Kind == "" {
		body.Kind = inferTaskKind(body.Title + " " + body.Goal)
	}
	if len(body.LocalSources) > 0 && !requireHostLocalRequest(w, r) {
		return
	}
	if err := localsource.CheckDirectories(body.LocalSources); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.AutoRun && body.Kind == core.TaskKindExpenseAudit && len(body.ExpenseItems) == 0 {
		writeErr(w, http.StatusBadRequest, "核算需要实际费用明细。请通过任务接口提供 expense_items。")
		return
	}
	if body.CloudStages && !requireHostLocalRequest(w, r) {
		return
	}
	newTask := core.Task{
		Title:          body.Title,
		Goal:           body.Goal,
		Kind:           body.Kind,
		Scope:          body.Scope,
		LocalOnly:      body.LocalOnly,
		BudgetCapCents: body.BudgetCapCents,
	}
	var task core.Task
	var err error
	if body.CloudStages {
		task, err = s.sched.CreateCloudWeeklyTask(r.Context(), newTask, body.LocalSources)
	} else {
		task, err = s.sched.CreateTaskWithSources(r.Context(), newTask, body.LocalSources)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if body.AutoRun {
		res, err := s.sched.RunTask(r.Context(), task.ID, scheduler.RunOptions{
			RawCommits:      body.RawCommits,
			ReleaseReceipts: body.ReleaseProofs,
			HasTemplate:     body.HasTemplate,
			ExpenseItems:    body.ExpenseItems,
			BudgetCapCents:  body.BudgetCapCents,
		})
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.broadcast("update", `{"kind":"task_ran"}`)
		writeJSON(w, http.StatusCreated, res)
		return
	}
	s.broadcast("update", `{"kind":"task_created"}`)
	writeJSON(w, http.StatusCreated, task)
}

func inferTaskKind(text string) core.TaskKind {
	switch {
	case strings.Contains(text, "周报") || strings.Contains(text, "report"):
		return core.TaskKindWeeklyReport
	case strings.Contains(text, "报销") || strings.Contains(text, "核算") || strings.Contains(text, "发票"):
		return core.TaskKindExpenseAudit
	case strings.Contains(text, "短片") || strings.Contains(text, "视频") || strings.Contains(text, "分镜"):
		return core.TaskKindShortVideo
	default:
		return core.TaskKindGeneral
	}
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	if !s.allowTaskAccess(w, r, r.PathValue("id")) {
		return
	}
	det, err := s.sched.GetTaskDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if det == nil {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	det.Runs = jsonArray(det.Runs)
	det.Artifacts = jsonArray(det.Artifacts)
	det.Evidences = jsonArray(det.Evidences)
	det.Actions = jsonArray(det.Actions)
	det.Grants = jsonArray(det.Grants)
	det.Waiting = jsonArray(det.Waiting)
	det.Adoptions = jsonArray(det.Adoptions)
	writeJSON(w, http.StatusOK, det)
}

func (s *Server) handleRunTask(w http.ResponseWriter, r *http.Request) {
	if !s.allowTaskAccess(w, r, r.PathValue("id")) {
		return
	}
	var opts scheduler.RunOptions
	if err := readJSON(r, &opts); err != nil && err != io.EOF {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if opts.PreferredEngineID == runtime.ConfiguredExternalID && !requireHostLocalRequest(w, r) {
		return
	}
	res, err := s.sched.RunTask(r.Context(), r.PathValue("id"), opts)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if opts.PreferredEngineID == runtime.ConfiguredExternalID {
		w.Header().Set("Cache-Control", "no-store")
	}
	s.broadcast("update", `{"kind":"task_ran"}`)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePauseTask(w http.ResponseWriter, r *http.Request) {
	if !s.allowTaskAccess(w, r, r.PathValue("id")) {
		return
	}
	t, err := s.sched.PauseTask(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"task_paused"}`)
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleResumeTask(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if !s.allowTaskAccess(w, r, taskID) {
		return
	}
	var input struct {
		TaskRevision int `json:"task_revision"`
	}
	if !readRecoveryJSON(w, r, &input) {
		return
	}
	task, err := s.sched.ResumeTask(r.Context(), taskID, input.TaskRevision)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"task_resumed"}`)
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	if !s.allowTaskAccess(w, r, r.PathValue("id")) {
		return
	}
	t, inv, err := s.sched.CancelTask(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"task_cancelled"}`)
	writeJSON(w, http.StatusOK, map[string]any{"task": t, "invalidated_actions": inv})
}

func (s *Server) handleReviseTask(w http.ResponseWriter, r *http.Request) {
	if !s.allowTaskAccess(w, r, r.PathValue("id")) {
		return
	}
	var body struct {
		Goal             string   `json:"goal"`
		LocalOnly        bool     `json:"local_only"`
		ForbiddenActions []string `json:"forbidden_actions"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	t, inv, err := s.sched.ReviseTask(r.Context(), r.PathValue("id"), body.Goal, body.LocalOnly, body.ForbiddenActions)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"task_revised"}`)
	writeJSON(w, http.StatusOK, map[string]any{"task": t, "invalidated_actions": inv})
}

func (s *Server) handleTaskCorrection(w http.ResponseWriter, r *http.Request) {
	if !s.allowTaskAccess(w, r, r.PathValue("id")) {
		return
	}
	taskID := r.PathValue("id")
	tk, err := s.store.GetTask(r.Context(), taskID)
	if err != nil || tk == nil {
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	var body struct {
		EpisodeText   string `json:"episode_text"`
		RuleText      string `json:"rule_text"`
		PromoteToRule bool   `json:"promote_to_rule"`
		NoRecord      bool   `json:"no_record"`
		ArtifactID    string `json:"artifact_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.NoRecord {
		writeJSON(w, http.StatusOK, map[string]any{"recorded": false, "message": "已按「这次不记」处理"})
		return
	}
	if strings.TrimSpace(body.EpisodeText) == "" {
		writeErr(w, http.StatusBadRequest, "修正内容不能为空")
		return
	}
	ep, rule, wait, err := s.mem.RecordUserCorrection(
		r.Context(), taskID, tk.Scope, body.EpisodeText, body.ArtifactID, "task:"+taskID, body.PromoteToRule, body.RuleText,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"correction_recorded"}`)
	writeJSON(w, http.StatusOK, map[string]any{"episode": ep, "promoted_rule": rule, "waiting_item": wait})
}

func (s *Server) handleListWaiting(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListWaitingItems(r.Context(), r.URL.Query().Get("all") != "true")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !hostLocalRequest(w, r) {
		items = s.visibleWaiting(r.Context(), items)
	}
	writeJSON(w, http.StatusOK, jsonArray(items))
}

func (s *Server) handleResolveWaiting(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Resolution string `json:"resolution"`
		Promote    bool   `json:"promote"`
	}
	if err := readJSON(r, &body); err != nil && err != io.EOF {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.store.GetWaitingItem(r.Context(), id)
	if err != nil || item == nil {
		writeErr(w, http.StatusNotFound, "待处理项不存在")
		return
	}
	if !s.allowTaskAccess(w, r, item.TaskID) {
		return
	}
	if item.Kind == "reconcile_receipt" && strings.HasPrefix(item.ID, "review:") {
		writeErr(w, http.StatusConflict, "请在任务的操作记录中核对外部回执")
		return
	}
	item, err = s.mem.ResolveWaiting(r.Context(), id, body.Resolution, body.Promote)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"waiting_resolved"}`)
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleListMemory(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	nodes, err := s.store.ListMemoryNodes(r.Context(), scope)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	edges, _ := s.store.ListMemoryEdges(r.Context())
	tombs, _ := s.store.ListTombstones(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":      jsonArray(nodes),
		"edges":      jsonArray(edges),
		"tombstones": jsonArray(tombs),
	})
}

func (s *Server) handleAddMemory(w http.ResponseWriter, r *http.Request) {
	var n core.MemoryNode
	if err := readJSON(r, &n); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	saved, err := s.mem.AddNode(r.Context(), n)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"memory_added"}`)
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleSearchMemory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scope           string `json:"scope"`
		Query           string `json:"query"`
		IncludePersonal bool   `json:"include_personal"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Scope == "" {
		body.Scope = "personal"
	}
	res, err := s.mem.Recall(r.Context(), memory.RecallQuery{
		Scope:           body.Scope,
		Query:           body.Query,
		IncludePersonal: body.IncludePersonal,
		Limit:           30,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleForgetMemory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.mem.Forget(r.Context(), id, "user_requested"); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"memory_forgotten"}`)
	writeJSON(w, http.StatusOK, map[string]any{"forgotten": id})
}

func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	all, err := s.skills.ListAll(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, jsonArray(all))
}

func (s *Server) handleSelectSkill(w http.ResponseWriter, r *http.Request) {
	var req skills.SelectRequest
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.AllowNoSkill = true
	res, err := s.skills.Select(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleToggleSkill(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.skills.SetEnabled(r.Context(), r.PathValue("id"), body.Enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"skill_toggled"}`)
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": body.Enabled})
}

func (s *Server) handleGetGovernor(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.gov.Status())
}

func (s *Server) handleSetGovernorActivity(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Activities     []governor.Activity   `json:"activities"`
		FreeMemMiB     int                   `json:"free_mem_mib"`
		OnACPower      *bool                 `json:"on_ac_power"`
		Thermal        governor.ThermalState `json:"thermal"`
		MemoryPressure bool                  `json:"memory_pressure"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cur := s.gov.Status()
	free := body.FreeMemMiB
	if free <= 0 {
		free = cur.FreeMemMiB
	}
	ac := cur.OnACPower
	if body.OnACPower != nil {
		ac = *body.OnACPower
	}
	th := body.Thermal
	if th == "" {
		th = cur.Thermal
	}
	now := time.Now().UTC()
	idleSince := now
	if len(body.Activities) == 1 && body.Activities[0] == governor.ActivityIdleStable {
		idleSince = now.Add(-2 * time.Minute)
	}
	s.gov.UpdateSignals(governor.Signals{
		Activities:     body.Activities,
		FreeMemMiB:     free,
		OnACPower:      ac,
		Thermal:        th,
		MemoryPressure: body.MemoryPressure,
		NoInputSince:   idleSince,
		StableSince:    idleSince,
		ObservedAt:     now,
	})
	st := s.gov.Status()
	s.broadcast("governor", `{"effective_activity":"`+string(st.EffectiveActivity)+`"}`)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSetGovernorManual(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode governor.ManualMode `json:"mode"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.gov.SetManualMode(body.Mode)
	st := s.gov.Status()
	s.broadcast("governor", `{"manual_mode":"`+string(st.ManualMode)+`"}`)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleGetLearning(w http.ResponseWriter, r *http.Request) {
	stats, err := s.ranker.GetStats(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleResetLearning(w http.ResponseWriter, r *http.Request) {
	if err := s.ranker.ResetAll(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLegacyExport(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	var body struct {
		OutputPath         string   `json:"output_path"`
		Passphrase         string   `json:"passphrase"`
		Scopes             []string `json:"scopes"`
		ExcludeAttachments bool     `json:"exclude_attachments"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Passphrase == "" {
		writeErr(w, http.StatusBadRequest, "备份需要加密口令")
		return
	}
	outPath := body.OutputPath
	if outPath == "" {
		outPath = filepath.Join(s.dataDir, "backups", fmt.Sprintf("linyan-%d.linyan", time.Now().UTC().Unix()))
	}
	res, err := legacy.Export(r.Context(), s.store, legacy.ExportOptions{
		OutputPath:         outPath,
		Passphrase:         body.Passphrase,
		Scopes:             body.Scopes,
		ExcludeAttachments: body.ExcludeAttachments,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLegacyInspect(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	var body struct {
		ArchivePath string `json:"archive_path"`
		Passphrase  string `json:"passphrase"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rep, err := legacy.Inspect(r.Context(), body.ArchivePath, body.Passphrase, s.store)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleLegacyRestore(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	var body struct {
		ArchivePath             string `json:"archive_path"`
		Passphrase              string `json:"passphrase"`
		PreserveConflicts       bool   `json:"preserve_conflicts"`
		AllowResurrectForgotten bool   `json:"allow_resurrect_forgotten"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := legacy.Restore(r.Context(), s.store, body.ArchivePath, legacy.RestoreOptions{
		Passphrase:              body.Passphrase,
		PreserveConflicts:       body.PreserveConflicts,
		AllowResurrectForgotten: body.AllowResurrectForgotten,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"legacy_restored"}`)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	clean := filepath.Clean(r.URL.Path)
	if strings.HasPrefix(clean, "/api/") {
		http.NotFound(w, r)
		return
	}
	target := filepath.Join(s.staticDir, clean)
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		http.ServeFile(w, r, target)
		return
	}
	index := filepath.Join(s.staticDir, "index.html")
	if _, err := os.Stat(index); err == nil {
		http.ServeFile(w, r, index)
		return
	}
	http.NotFound(w, r)
}

// Helper for Go tests / callers using context cancellation.
func (s *Server) Shutdown(_ context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.clients {
		close(ch)
		delete(s.clients, ch)
	}
}
