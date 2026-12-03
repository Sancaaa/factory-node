package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// secFake plays GitHub for the Security page: the list of artifacts and the
// zip redirects (an http API), and the storage they point at (https, which the
// tool insists on). Which repository and tool have an artifact is up to the
// test.
type secFake struct {
	mu          sync.Mutex
	lists       map[string]int64 // "shop gitleaks" -> artifact id; absent means no artifact
	zips        map[int64][]byte
	failing     map[string]bool // "shop gitleaks" -> the list answers 500
	downloads   map[int64]int   // zips served, by artifact id
	storageAuth int             // storage requests that carried an Authorization header
	storageURL  string
}

// api answers /repos/<owner>/<repo>/actions/artifacts (the list, for ?name=) and
// .../artifacts/<id>/zip (a redirect to the storage).
func (f *secFake) api(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/") // "", repos, owner, repo, actions, artifacts, <id>, zip
	if len(parts) < 6 || parts[4] != "actions" || parts[5] != "artifacts" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(parts) == 6 {
		key := parts[3] + " " + strings.TrimPrefix(r.URL.Query().Get("name"), "security-summary-")
		if f.failing[key] {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		id, ok := f.lists[key]
		if !ok {
			w.Write([]byte(`{"total_count":0,"artifacts":[]}`))
			return
		}
		fmt.Fprintf(w, `{"total_count":1,"artifacts":[{"id":%d,"name":"x","size_in_bytes":%d,"expired":false,`+
			`"created_at":"2026-12-13T02:00:00Z","workflow_run":{"head_branch":"main"}}]}`, id, len(f.zips[id]))
		return
	}
	if len(parts) != 8 || parts[7] != "zip" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Location", f.storageURL+"/"+parts[6])
	w.WriteHeader(http.StatusFound)
}

func (f *secFake) storage(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/"), 10, 64)
	f.mu.Lock()
	f.downloads[id]++
	if r.Header.Get("Authorization") != "" {
		f.storageAuth++
	}
	body := f.zips[id]
	f.mu.Unlock()
	w.Write(body)
}

// add gives repo (such as "shop") an artifact for tool, whose zip holds text as
// summary.json.
func (f *secFake) add(t *testing.T, repo, tool string, id int64, text string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("summary.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists[repo+" "+tool] = id
	f.zips[id] = buf.Bytes()
}

func (f *secFake) fail(repo, tool string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failing[repo+" "+tool] = true
}

func (f *secFake) downloadsOf(id int64) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.downloads[id]
}

// newSecEnv is a buttonEnv (octo/shop as "Shop", with an admin, an operator and
// a viewer) plus a second app, octo/api as "API", and a GitHub that has only
// artifacts. "Now" is 14 December 2026, noon, UTC.
func newSecEnv(t *testing.T) (*buttonEnv, *secFake) {
	t.Helper()
	e := newButtonEnv(t)
	// The second app is checked against the ordinary fake, before it is swapped.
	want(t, e.a.do("POST", "/api/apps", e.admin, map[string]any{"repo": "octo/api", "name": "API"}), http.StatusCreated)

	f := &secFake{lists: map[string]int64{}, zips: map[int64][]byte{}, failing: map[string]bool{}, downloads: map[int64]int{}}
	storage := httptest.NewTLSServer(http.HandlerFunc(f.storage))
	t.Cleanup(storage.Close)
	f.storageURL = storage.URL
	api := httptest.NewServer(http.HandlerFunc(f.api))
	t.Cleanup(api.Close)

	e.a.s.gh.BaseURL = api.URL
	e.a.s.gh.HTTP = storage.Client() // trusts the storage's certificate
	e.a.s.clock = func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }
	return e, f
}

func secSummary(tool, scannedAt string, high int) string {
	return fmt.Sprintf(`{"schema":1,"tool":%q,"target":"octo/shop","commit":"abc123","scanned_at":%q,`+
		`"counts":{"critical":1,"high":%d,"medium":3,"low":4},"ignored":2,"ignored_expiring_7d":1}`, tool, scannedAt, high)
}

// What the page reads of the answer, with the names the browser uses.
type secCell struct {
	State             string `json:"state"`
	Critical          int    `json:"critical"`
	High              int    `json:"high"`
	Medium            int    `json:"medium"`
	Low               int    `json:"low"`
	Ignored           int    `json:"ignored"`
	IgnoredExpiring7d int    `json:"ignored_expiring_7d"`
	ScannedAt         string `json:"scanned_at"`
	Branch            string `json:"branch"`
	Stale             bool   `json:"stale"`
	Message           string `json:"message"`
}

type secAnswer struct {
	Tools []string `json:"tools"`
	Apps  []struct {
		Name  string             `json:"name"`
		Cells map[string]secCell `json:"cells"`
	} `json:"apps"`
}

func TestSecurityNeedsALoginButAnyRoleMaySeeItAndNothingIsWrittenToHistory(t *testing.T) {
	e, _ := newSecEnv(t)
	want(t, e.a.do("GET", "/api/security", nil, nil), http.StatusUnauthorized)
	want(t, e.a.do("GET", "/api/security", &http.Cookie{Name: sessionCookie, Value: "forged"}, nil), http.StatusUnauthorized)

	before := len(e.a.events())
	for _, who := range []*http.Cookie{e.viewer, e.operator, e.admin} {
		rec := e.a.do("GET", "/api/security", who, nil)
		want(t, rec, http.StatusOK)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
		}
	}
	if after := len(e.a.events()); after != before {
		t.Errorf("reading the page wrote %d lines to History", after-before)
	}
}

func TestSecurityShowsEveryCellAndOneFailureDoesNotFailTheOthers(t *testing.T) {
	var logged bytes.Buffer
	saved := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(saved) })

	e, f := newSecEnv(t)
	f.add(t, "shop", "gitleaks", 1, secSummary("gitleaks", "2026-12-13T02:00:00Z", 2))   // a day old
	f.add(t, "shop", "trivy-fs", 2, secSummary("trivy-fs", "2026-12-05T12:00:00Z", 7))    // exactly 9 days old
	f.fail("shop", "android-lint")                                                        // GitHub fails for this cell only
	f.add(t, "api", "gitleaks", 3, strings.Replace(secSummary("gitleaks", "2026-12-13T02:00:00Z", 0), `"ignored":2`, `"ignored":2,"extra":1`, 1))
	f.add(t, "api", "trivy-fs", 4, secSummary("trivy-fs", "2026-12-13T02:00:00Z", 1))
	// shop's trivy-image and everything else of api has no artifact.

	get := func() (secAnswer, string) {
		t.Helper()
		rec := e.a.do("GET", "/api/security", e.viewer, nil)
		want(t, rec, http.StatusOK)
		var out secAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("not JSON: %s (%v)", rec.Body.String(), err)
		}
		return out, rec.Body.String()
	}
	out, raw := get()

	if strings.Join(out.Tools, ",") != "gitleaks,trivy-fs,trivy-image,android-lint" {
		t.Errorf("tools: %v", out.Tools)
	}
	if len(out.Apps) != 2 || out.Apps[0].Name != "Shop" || out.Apps[1].Name != "API" {
		t.Fatalf("apps: %s", raw)
	}
	shop, api := out.Apps[0].Cells, out.Apps[1].Cells
	for _, cells := range []map[string]secCell{shop, api} {
		if len(cells) != 4 {
			t.Fatalf("%d cells in a row, want 4: %s", len(cells), raw)
		}
	}

	g := shop["gitleaks"]
	if g.State != "ok" || g.Critical != 1 || g.High != 2 || g.Medium != 3 || g.Low != 4 || g.Ignored != 2 || g.IgnoredExpiring7d != 1 ||
		g.ScannedAt != "2026-12-13T02:00:00Z" || g.Branch != "main" || g.Stale || g.Message != "" {
		t.Errorf("shop gitleaks: %+v", g)
	}
	if c := shop["trivy-fs"]; c.State != "ok" || c.High != 7 || !c.Stale {
		t.Errorf("a summary 9 days old: %+v", c)
	}
	if c := shop["trivy-image"]; c.State != "none" {
		t.Errorf("no artifact: %+v", c)
	}
	if c := shop["android-lint"]; c.State != "error" || !strings.Contains(c.Message, "HTTP 500") {
		t.Errorf("a GitHub failure: %+v", c)
	}
	if c := api["gitleaks"]; c.State != "refused" || !strings.Contains(c.Message, `unknown field "extra"`) {
		t.Errorf("a refused summary: %+v", c)
	}
	if c := api["trivy-fs"]; c.State != "ok" || c.High != 1 || c.Stale {
		t.Errorf("api trivy-fs: %+v", c)
	}
	if c := api["android-lint"]; c.State != "none" {
		t.Errorf("api android-lint: %+v", c)
	}

	// A second look, after the list may be asked again: no artifact is
	// downloaded twice (the good ones, and the refused one, are remembered).
	e.clock.Advance(time.Minute)
	get()
	for _, id := range []int64{1, 2, 3, 4} {
		if n := f.downloadsOf(id); n != 1 {
			t.Errorf("artifact %d was downloaded %d times, want 1", id, n)
		}
	}
	f.mu.Lock()
	authenticated := f.storageAuth
	f.mu.Unlock()
	if authenticated != 0 {
		t.Errorf("%d requests to the storage carried an Authorization header", authenticated)
	}

	// The refusal is logged once, by repository, tool and artifact: not on each view.
	if n := strings.Count(logged.String(), "security summary refused"); n != 1 {
		t.Errorf("the refusal was logged %d times, want 1:\n%s", n, logged.String())
	}
	for _, part := range []string{"repo=octo/api", "tool=gitleaks", "artifact=3"} {
		if !strings.Contains(logged.String(), part) {
			t.Errorf("the log lacks %q:\n%s", part, logged.String())
		}
	}
	if strings.Contains(logged.String(), webFakeToken) || strings.Contains(raw, webFakeToken) {
		t.Error("the token reached the log or the answer")
	}
}
