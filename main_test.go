package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseHumanID(t *testing.T) {
	proj, seq, err := parseHumanID("PROJ-42")
	if err != nil || proj != "PROJ" || seq != 42 {
		t.Fatalf("got (%q, %d, %v), want (PROJ, 42, nil)", proj, seq, err)
	}
	if _, _, err := parseHumanID("no-number-here"); err == nil {
		t.Fatal("expected error for non-numeric suffix")
	}
	if _, _, err := parseHumanID("noSeparator"); err == nil {
		t.Fatal("expected error for missing separator")
	}
}

func TestResolveProjectExactAndFuzzy(t *testing.T) {
	srv := fakePlaneServer(t)
	defer srv.Close()
	c := newClient(Config{BaseURL: srv.URL, Workspace: "acme", APIKey: "k"})

	p, err := c.resolveProject("PROJ")
	if err != nil || p.ID != "proj-1" {
		t.Fatalf("exact match failed: %+v %v", p, err)
	}
	p, err = c.resolveProject("infra team")
	if err != nil || p.ID != "proj-2" {
		t.Fatalf("name match failed: %+v %v", p, err)
	}
	if _, err := c.resolveProject("doesnotexist"); err == nil {
		t.Fatal("expected error for unknown project")
	}
}

func TestCreateIssueAndResolveIssue(t *testing.T) {
	srv := fakePlaneServer(t)
	defer srv.Close()
	c := newClient(Config{BaseURL: srv.URL, Workspace: "acme", APIKey: "k"})

	_, issue, err := c.createIssue(createIssueParams{Title: "Fix bug", ProjectRef: "PROJ", Priority: "high"})
	if err != nil {
		t.Fatalf("createIssue: %v", err)
	}
	if issue.Name != "Fix bug" || issue.Priority != "high" {
		t.Fatalf("unexpected issue: %+v", issue)
	}

	_, found, err := c.resolveIssue("PROJ-1")
	if err != nil {
		t.Fatalf("resolveIssue: %v", err)
	}
	if found.ID != "issue-1" {
		t.Fatalf("resolveIssue found wrong issue: %+v", found)
	}
}

func TestUpdateIssueStatus(t *testing.T) {
	srv := fakePlaneServer(t)
	defer srv.Close()
	c := newClient(Config{BaseURL: srv.URL, Workspace: "acme", APIKey: "k"})

	_, issue, err := c.updateIssueStatus("PROJ-1", "In Progress")
	if err != nil {
		t.Fatalf("updateIssueStatus: %v", err)
	}
	if issue.State == nil || issue.State.Name != "In Progress" {
		t.Fatalf("state not updated: %+v", issue.State)
	}
}

// fakePlaneServer mocks just enough of the Plane REST surface for tests above.
func fakePlaneServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	mux.HandleFunc("/api/v1/workspaces/acme/projects/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"results": []Project{
			{ID: "proj-1", Identifier: "PROJ", Name: "Project One"},
			{ID: "proj-2", Identifier: "INFRA", Name: "Infra Team"},
		}})
	})
	mux.HandleFunc("/api/v1/workspaces/acme/projects/proj-1/labels/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"results": []Label{}})
	})
	mux.HandleFunc("/api/v1/workspaces/acme/projects/proj-1/states/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"results": []State{{ID: "state-1", Name: "In Progress", Group: "started"}}})
	})
	mux.HandleFunc("/api/v1/workspaces/acme/projects/proj-1/work-items/", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			writeJSON(w, rawIssue)
		default:
			writeJSON(w, map[string]any{"results": []any{rawIssue}, "next_cursor": "1000:1:0", "next_page_results": false})
		}
	})
	mux.HandleFunc("/api/v1/workspaces/acme/projects/proj-1/work-items/issue-1/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, Issue{ID: "issue-1", SequenceID: 1, Name: "Fix bug", Priority: "high", State: &State{ID: "state-1", Name: "In Progress"}})
	})

	return httptest.NewServer(mux)
}

var rawIssue = map[string]any{"id": "issue-1", "sequence_id": 1, "name": "Fix bug", "priority": "high", "state": "state-1"}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
