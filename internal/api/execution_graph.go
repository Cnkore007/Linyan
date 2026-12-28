package api

import "net/http"

func (s *Server) registerExecutionGraphRoutes() {
	s.mux.HandleFunc("GET /api/tasks/{id}/execution-graph", s.handleExecutionGraph)
}

func (s *Server) handleExecutionGraph(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.allowTaskAccess(w, r, id) {
		return
	}
	graph, err := s.sched.ExecutionGraphStatus(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusConflict, "无法读取当前修订的执行步骤")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, graph)
}
