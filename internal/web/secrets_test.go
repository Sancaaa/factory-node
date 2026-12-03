package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// secretsFake plays GitHub for the Secrets page: only the list of secrets. The
// repositories in forbidden answer 403, as a token without Secrets: read does.
// Every call is recorded, so a test can check that nothing but a GET is made.
type secretsFake struct {
	mu        sync.Mutex
	calls     []string // "METHOD path"
	forbidden map[string]bool
	body      map[string]string // repo -> the JSON answer
}

func (f *secretsFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	parts := strings.Split(r.URL.Path, "/") // "", repos, owner, repo, actions, secrets
	if len(parts) != 6 || parts[4] != "actions" || parts[5] != "secrets" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if f.forbidden[parts[3]] {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
		return
	}
	w.Write([]byte(f.body[parts[3]]))
}

// newSecretsEnv is a buttonEnv plus a second app (octo/api as "API"), then a
// GitHub that only knows secrets. "Now" is 14 December 2026, noon, UTC.
func newSecretsEnv(t *testing.T) (*buttonEnv, *secretsFake) {
	t.Helper()
	e := newButtonEnv(t)
	// The second app is checked against the ordinary fake, before it is swapped.
	want(t, e.a.do("POST", "/api/apps", e.admin, map[string]any{"repo": "octo/api", "name": "API"}), http.StatusCreated)

	f := &secretsFake{forbidden: map[string]bool{}, body: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	e.a.s.gh.BaseURL = srv.URL
	e.a.s.clock = func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }
	return e, f
}

type secretsAnswer struct {
	Apps []struct {
		Name    string `json:"name"`
		State   string `json:"state"`
		Message string `json:"message"`
		Total   int    `json:"total"`
		Secrets []struct {
			Name      string `json:"name"`
			UpdatedAt string `json:"updated_at"`
			Old       bool   `json:"old"`
		} `json:"secrets"`
	} `json:"apps"`
}

func TestSecretsIsForAdminsOnlyAndReadingWritesNothingToHistory(t *testing.T) {
	e, f := newSecretsEnv(t)
	f.body["shop"] = `{"total_count":0,"secrets":[]}`
	f.body["api"] = `{"total_count":0,"secrets":[]}`

	want(t, e.a.do("GET", "/api/secrets", nil, nil), http.StatusUnauthorized)
	want(t, e.a.do("GET", "/api/secrets", e.viewer, nil), http.StatusForbidden)
	want(t, e.a.do("GET", "/api/secrets", e.operator, nil), http.StatusForbidden)
	if len(f.calls) != 0 {
		t.Errorf("a refused person made GitHub calls: %v", f.calls)
	}

	before := len(e.a.events())
	rec := e.a.do("GET", "/api/secrets", e.admin, nil)
	want(t, rec, http.StatusOK)
	if after := len(e.a.events()); after != before {
		t.Errorf("reading the page wrote %d lines to History", after-before)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
}

func TestSecretsMarksOldOnesAndOneAppsFailureDoesNotFailTheOthers(t *testing.T) {
	e, f := newSecretsEnv(t)
	// "Now" is 2026-12-14 12:00 UTC: 181 days before is 2026-06-16, 179 days is 2026-06-18.
	f.body["shop"] = `{"total_count":120,"secrets":[
		{"name":"OLD_ONE","updated_at":"2026-06-16T12:00:00Z","value":"TOPSECRET"},
		{"name":"NEW_ONE","updated_at":"2026-06-18T12:00:00Z"}]}`
	f.forbidden["api"] = true

	rec := e.a.do("GET", "/api/secrets", e.admin, nil)
	want(t, rec, http.StatusOK)
	var out secretsAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("not JSON: %s (%v)", rec.Body.String(), err)
	}
	if len(out.Apps) != 2 || out.Apps[0].Name != "Shop" || out.Apps[1].Name != "API" {
		t.Fatalf("apps: %s", rec.Body.String())
	}

	shop, api := out.Apps[0], out.Apps[1]
	if shop.State != "ok" || shop.Total != 120 || len(shop.Secrets) != 2 {
		t.Fatalf("shop: %+v", shop)
	}
	if s := shop.Secrets[0]; s.Name != "OLD_ONE" || !s.Old || s.UpdatedAt != "2026-06-16T12:00:00Z" {
		t.Errorf("181 days old: %+v", s)
	}
	if s := shop.Secrets[1]; s.Name != "NEW_ONE" || s.Old {
		t.Errorf("179 days old: %+v", s)
	}
	if api.State != "error" || !strings.Contains(api.Message, "Secrets: read-only") || len(api.Secrets) != 0 {
		t.Errorf("api: %+v", api)
	}

	// No value, and no token, in the answer.
	for _, secret := range []string{"TOPSECRET", webFakeToken} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("the answer contains %q", secret)
		}
	}
	// Only the list is ever asked for, with GET.
	for _, call := range f.calls {
		if call != "GET /repos/octo/shop/actions/secrets" && call != "GET /repos/octo/api/actions/secrets" {
			t.Errorf("unexpected call to GitHub: %s", call)
		}
	}
	if len(f.calls) != 2 {
		t.Errorf("%d calls, want 2: %s", len(f.calls), fmt.Sprint(f.calls))
	}
}
