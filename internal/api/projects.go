package api

import (
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	if !requireHostLocalRequest(w, r) {
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "无法读取项目名称")
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" || utf8.RuneCountInString(title) > 80 || strings.ContainsFunc(title, unicode.IsControl) {
		writeErr(w, http.StatusBadRequest, "请填写 1 至 80 个字符的项目名称")
		return
	}
	id := store.NewID("project")
	project := core.Project{ID: id, Version: 1, Title: title, Scope: "project:" + id, CreatedAt: time.Now().UTC()}
	if err := s.store.UpsertProject(r.Context(), project); err != nil {
		writeErr(w, http.StatusInternalServerError, "无法创建项目")
		return
	}
	s.broadcast("update", `{"kind":"project_created"}`)
	writeJSON(w, http.StatusCreated, project)
}
