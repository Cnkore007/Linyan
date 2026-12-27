package api

import (
	"net/http"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/device"
	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/memory"
	"github.com/Cnkore007/Linyan/internal/policy"
	"github.com/Cnkore007/Linyan/internal/runtime"
)

func (s *Server) handleConsolidateMemory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scope             string `json:"scope"`
		ProposeProcedural bool   `json:"propose_procedural"`
	}
	_ = readJSON(r, &body)
	if body.Scope == "" {
		body.Scope = "project:qinghe"
	}
	rep, err := s.mem.Consolidate(r.Context(), body.Scope, memory.ConsolidateOptions{
		ProposeProcedural: body.ProposeProcedural,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.broadcast("update", `{"kind":"memory_consolidated"}`)
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleListMCPTools(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.mcpCat.ListSummaries())
}

func (s *Server) handleSelectMCPTools(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Scope          string   `json:"scope"`
		Query          string   `json:"query"`
		GrantedActions []string `json:"granted_actions"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Scope == "" {
		body.Scope = "project:qinghe"
	}
	pols, _ := s.store.ListPolicies(r.Context(), string(core.ScopePersonal), body.Scope)
	eff := policy.ResolveEffectivePolicy(pols)
	sel := s.mcpCat.SelectToolsForStep(body.Scope, body.Query, body.GrantedActions, eff)
	writeJSON(w, http.StatusOK, sel)
}

func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) {
	prof := device.ProfileLocalDevice(s.dataDir)
	benches, _ := s.store.ListDeviceBenchmarks(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"profile":    prof,
		"benchmarks": benches,
	})
}

func (s *Server) handleRunDeviceBench(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TaskKind string `json:"task_kind"`
	}
	_ = readJSON(r, &body)
	if body.TaskKind == "" {
		body.TaskKind = "weekly_report"
	}
	rec, err := device.RunSyntheticShortBench(r.Context(), s.store, body.TaskKind, runtime.NewLocalDeterministicAdapter("local-deterministic"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleListEvalCases(w http.ResponseWriter, r *http.Request) {
	cases, err := s.evalH.ListCases(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(cases) == 0 {
		_ = s.evalH.SeedDefaultCases(r.Context())
		cases, _ = s.evalH.ListCases(r.Context())
	}
	writeJSON(w, http.StatusOK, cases)
}

func (s *Server) handleRunEval(w http.ResponseWriter, r *http.Request) {
	var opts eval.SuiteOptions
	_ = readJSON(r, &opts)
	rep, err := s.evalH.RunSuite(r.Context(), opts)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
