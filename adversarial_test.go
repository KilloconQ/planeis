package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return newClient(Config{BaseURL: srv.URL, Workspace: "acme", APIKey: "k"})
}

func TestTypoNeverResolvesToAnotherProject(t *testing.T) {
	srv := fakePlaneServer(t)
	defer srv.Close()
	c := newClient(Config{BaseURL: srv.URL, Workspace: "acme", APIKey: "k"})
	for _, ref := range []string{"", "  ", "pro", "roj", "infr", "project"} {
		if p, err := c.resolveProject(ref); err == nil {
			t.Errorf("%q resolved to %s", ref, p.Identifier)
		}
	}
}

func TestRedirectToOtherHostKeepsKey(t *testing.T) {
	leaked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked = true }))
	defer other.Close()
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	})
	if _, err := c.listProjects(); err == nil || leaked {
		t.Fatalf("redirect followed: err=%v leaked=%v", err, leaked)
	}
}

func TestRateLimitRetriesWithBodyThenGivesUp(t *testing.T) {
	var calls int
	var lengths []int64
	limit := 1
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		lengths = append(lengths, r.ContentLength)
		if calls <= limit {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})
	c.sleep = func(time.Duration) {}
	if err := c.do("POST", "/x/", map[string]any{"a": 1}, nil); err != nil || calls != 2 || lengths[1] != lengths[0] {
		t.Fatalf("err=%v calls=%d lengths=%v", err, calls, lengths)
	}
	calls, limit = 0, 100
	if err := c.do("GET", "/x/", nil, nil); err == nil || calls != maxRetries+1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestEndlessPaginationFails(t *testing.T) {
	n := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		writeJSON(w, map[string]any{"results": []Project{}, "next_cursor": string(rune('a' + n)), "next_page_results": true})
	})
	if _, err := c.listProjects(); err == nil || n != maxPages {
		t.Fatalf("err=%v requests=%d", err, n)
	}
}

func TestConfigPermissionsAndCorruption(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	p, err := configPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{broken"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil {
		t.Fatal("corrupt config accepted")
	}
	if err := saveConfig(Config{APIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("mode %v err %v", info.Mode(), err)
	}
}

func TestLeftoverArgumentsRejected(t *testing.T) {
	for _, args := range [][]string{
		{"issues", "comment", "A-1", "--body", "hello", "world"},
		{"issues", "update", "A-1", "--status", "In", "Progress"},
		{"issues", "read", "A-1", "extra"},
		{"issues", "create", "T", "--project", "A", "extra"},
		{"labels", "list", "--project", "A", "extra"},
		{"projects", "list", "extra"},
		{"auth", "status", "extra"},
	} {
		if err := run(args); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}
