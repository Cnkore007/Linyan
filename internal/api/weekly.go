package api

import (
	"errors"
	"net/http"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/scheduler"
)

func (s *Server) weeklyTaskView(w http.ResponseWriter, r *http.Request, task core.Task) (core.Task, bool) {
	view, err := scheduler.WeeklyTaskView(r.Context(), s.store, task)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法读取任务展示内容")
		return core.Task{}, false
	}
	return view, true
}

func (s *Server) writeWeeklyTask(w http.ResponseWriter, r *http.Request, status int, task core.Task) {
	if view, ok := s.weeklyTaskView(w, r, task); ok {
		writeJSON(w, status, view)
	}
}

func (s *Server) weeklyTasksView(w http.ResponseWriter, r *http.Request, tasks []core.Task) bool {
	for i, task := range tasks {
		view, ok := s.weeklyTaskView(w, r, task)
		if !ok {
			return false
		}
		tasks[i] = view
	}
	return true
}

func (s *Server) weeklyWaitingView(w http.ResponseWriter, r *http.Request, items []core.WaitingItem) bool {
	for i, item := range items {
		view, err := scheduler.WeeklyWaitingView(r.Context(), s.store, item)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "无法读取待处理内容")
			return false
		}
		items[i] = view
	}
	return true
}

func (s *Server) writeWeeklyRun(w http.ResponseWriter, r *http.Request, status int, result scheduler.RunResult) {
	if err := scheduler.WeeklyRunView(r.Context(), s.store, &result); err != nil {
		if errors.Is(err, scheduler.ErrWeeklyRestrictedDraft) {
			writeErr(w, http.StatusConflict, "当前规则限制展示此结果")
		} else {
			writeErr(w, http.StatusInternalServerError, "无法读取任务结果")
		}
		return
	}
	writeJSON(w, status, result)
}
