package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/eval"
	"github.com/Cnkore007/Linyan/internal/scheduler"
)

// hostLocalRequest checks the daemon connection, proxy peer and browser origin.
func hostLocalRequest(w http.ResponseWriter, r *http.Request) bool {
	if !IsLoopbackAddr(r.RemoteAddr) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	for _, forwarded := range r.Header.Values("X-Forwarded-For") {
		for addr := range strings.SplitSeq(forwarded, ",") {
			if !IsLoopbackAddr(strings.TrimSpace(addr)) {
				return false
			}
		}
	}
	desktop := w.Header().Get("X-Linyan-Desktop-Authenticated") == "1"
	if !IsLoopbackAddr(r.Host) && !(desktop && (r.Host == "wails" || r.Host == "wails.localhost")) {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" || (desktop && (origin == "null" || origin == "wails://wails" || origin == "http://wails.localhost")) {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !IsLoopbackAddr(u.Host) {
		return false
	}
	return strings.EqualFold(u.Host, r.Host) || u.Port() == "5173" || u.Port() == "34115"
}

func requireHostLocalRequest(w http.ResponseWriter, r *http.Request) bool {
	if hostLocalRequest(w, r) {
		return true
	}
	writeErr(w, http.StatusForbidden, "此操作仅可由本机客户端请求")
	return false
}

// Pairing does not grant access to the daemon's locally selected evidence.
func (s *Server) allowTaskAccess(w http.ResponseWriter, r *http.Request, taskID string) bool {
	if hostLocalRequest(w, r) || taskID == "" {
		return true
	}
	task, err := s.store.GetTask(r.Context(), taskID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法检查任务访问权限")
		return false
	}
	if task != nil && scheduler.HasLocalSources(*task) {
		return requireHostLocalRequest(w, r)
	}
	return true
}

func visibleTasks(tasks []core.Task) []core.Task {
	visible := make([]core.Task, 0, len(tasks))
	for _, task := range tasks {
		if !scheduler.HasLocalSources(task) {
			visible = append(visible, task)
		}
	}
	return visible
}

func (s *Server) visibleWaiting(ctx context.Context, items []core.WaitingItem) []core.WaitingItem {
	visible := make([]core.WaitingItem, 0, len(items))
	for _, item := range items {
		if item.Kind == eval.ReplayWaitingKind {
			continue
		}
		task, err := s.store.GetTask(ctx, item.TaskID)
		if err == nil && (task == nil || !scheduler.HasLocalSources(*task)) {
			visible = append(visible, item)
		}
	}
	return visible
}
