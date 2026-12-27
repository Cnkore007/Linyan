package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

func TestCreateProjectScopesAreLocalAndIndependent(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := &Server{store: st}
	post := func(peer, origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:41930/api/projects", strings.NewReader(body))
		req.RemoteAddr = peer
		req.Header.Set("Origin", origin)
		response := httptest.NewRecorder()
		srv.handleCreateProject(response, req)
		return response
	}
	const local = "127.0.0.1:1234"
	for _, input := range []struct {
		peer, origin, body string
		status             int
	}{
		{"192.0.2.1:1234", "", `{"title":"青禾"}`, http.StatusForbidden},
		{local, "https://untrusted.example", `{"title":"青禾"}`, http.StatusForbidden},
		{local, "", `{"title":" "}`, http.StatusBadRequest},
	} {
		if response := post(input.peer, input.origin, input.body); response.Code != input.status {
			t.Fatalf("expected %d, got %d: %s", input.status, response.Code, response.Body)
		}
	}
	var projects []core.Project
	for range 2 {
		response := post(local, "", `{"title":" 青禾 "}`)
		var project core.Project
		if err := json.Unmarshal(response.Body.Bytes(), &project); err != nil || response.Code != http.StatusCreated {
			t.Fatalf("create project failed: %d %s (%v)", response.Code, response.Body, err)
		}
		if project.Title != "青禾" || project.Scope != "project:"+project.ID || project.ID == "" {
			t.Fatalf("unexpected project %#v", project)
		}
		projects = append(projects, project)
	}
	saved, err := st.ListProjects(t.Context())
	if err != nil || len(saved) != 2 || projects[0].Scope == projects[1].Scope {
		t.Fatalf("independent scopes were not persisted: %#v, %v", saved, err)
	}
}
