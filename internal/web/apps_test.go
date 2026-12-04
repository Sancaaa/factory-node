package web

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"factory-node/internal/store"
)

const webFakeToken = "github_pat_WEBFAKE0123456789abc"

// fakeGH plays GitHub for the web tests: two repositories the token can reach
// (octo/shop and octo/api), one it cannot (octo/secret), and a token that
// expires on 8 December 2026.
type fakeGH struct {
	mu        sync.Mutex
	requested []string // each request's address, with its query
	remaining string   // what X-RateLimit-Remaining says
	status    int      // when not 0, every call is answered with it

	// FN3: octo/shop also has a workflow deploy.yml that can be dispatched.
	dispatches     []string // the JSON body of each dispatch it received
	dispatchStatus int      // when not 0, the answer to a dispatch (else 204)
	noRunName      bool     // the run it "starts" has a title without the request_id
	runStatus      string   // status of run 77; "" means completed with success
	workflowText   string   // the text of deploy.yml; "" means the file is not there

	// FN4: octo/shop has releases and one downloadable file, asset 5.
	releases  string       // the JSON list of releases; "" means the list is not there
	location  string       // where GitHub redirects a download to; "" means it answers 200 with a body
	downloads []assetCall  // each request for the file itself (Accept: application/octet-stream)

	// FN7: why a run failed.
	failRun2   bool // run 2 of octo/shop ends in failure (it is a success otherwise)
	jobsStatus int  // when not 0, the answer to the jobs call of a run

	// FN8: the run list of octo/shop, and the read of its last 100 runs.
	runsJSON       string // when not "", the answer to every run list of octo/shop
	wideRunsStatus int    // when not 0, the answer to the list of 100 runs (per_page=100)
}

// webJobs and webAnnotations are what the fake says about a failed run: the
// test job passed, the build job failed, and its check run (102) has a line.
const webJobs = `{"jobs":[
	{"id":101,"name":"test","status":"completed","conclusion":"success","html_url":"https://github.com/octo/shop/actions/runs/2/job/101"},
	{"id":102,"name":"build","status":"completed","conclusion":"failure","html_url":"https://github.com/octo/shop/actions/runs/2/job/102"}]}`

const webAnnotations = `[
	{"annotation_level":"failure","message":"Process completed with exit code 1."},
	{"annotation_level":"failure","message":"undefined: foo"}]`

// count is how many requests had part in their address.
func (f *fakeGH) count(part string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requested {
		if strings.Contains(r, part) {
			n++
		}
	}
	return n
}

// assetCall is what GitHub saw of a request for a release file.
type assetCall struct{ path, accept, auth string }

// signedLocation is what GitHub answers a download with: a short-lived, signed
// address on a GitHub host. Its query string is a credential, so the tests
// check it never reaches History or the log.
const signedLocation = "https://objects.githubusercontent.com/github-production-release-asset/5?X-Amz-Signature=SIGNEDSECRET123&X-Amz-Expires=300"

// goodReleases: a draft that must not show, a prerelease-free v1.0.1 with an
// APK (and its digest), and an older release without files.
const goodReleases = `[
	{"tag_name":"v1.1.0","name":"draft","draft":true,"assets":[]},
	{"tag_name":"v1.0.1","name":"Version 1.0.1","draft":false,"prerelease":false,"published_at":"2026-12-03T09:00:00Z",
	 "html_url":"https://github.com/octo/shop/releases/tag/v1.0.1","body":"Fixes things.",
	 "assets":[{"id":5,"name":"shop-1.0.1.apk","size":4096,"digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}]},
	{"tag_name":"v1.0.0","name":"","draft":false,"published_at":"2026-12-01T09:00:00Z","html_url":"https://github.com/octo/shop/releases/tag/v1.0.0","body":"","assets":[]}]`

// goodWorkflow has what docs/conventions.md asks for, as far as the tool looks.
const goodWorkflow = "on:\n  workflow_dispatch:\n    inputs:\n      request_id:\n        default: \"\"\nrun-name: Deploy ${{ inputs.request_id }}\n"

// lastRequestID is the request_id of the newest dispatch received. The caller
// holds f.mu.
func (f *fakeGH) lastRequestID() string {
	if len(f.dispatches) == 0 {
		return ""
	}
	var sent struct {
		Inputs map[string]string `json:"inputs"`
	}
	json.Unmarshal([]byte(f.dispatches[len(f.dispatches)-1]), &sent)
	return sent.Inputs["request_id"]
}

func (f *fakeGH) dispatchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.dispatches)
}

func (f *fakeGH) saw(part string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requested {
		if strings.Contains(r, part) {
			return true
		}
	}
	return false
}

func (f *fakeGH) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body []byte
	if r.Method == http.MethodPost {
		body, _ = io.ReadAll(r.Body)
	}

	f.mu.Lock()
	// GitHub ignores the case of owner and repository names; the fake sees them
	// in lower case, so one switch below serves "Octo/shop" and "octo/shop".
	path := strings.ToLower(r.URL.Path)
	f.requested = append(f.requested, path+"?"+r.URL.RawQuery)
	if r.Method == http.MethodPost && strings.HasSuffix(path, "/dispatches") {
		f.dispatches = append(f.dispatches, string(body))
	}
	status, remaining := f.status, f.remaining
	dispatchStatus, noRunName, runStatus, workflowText := f.dispatchStatus, f.noRunName, f.runStatus, f.workflowText
	requestID := f.lastRequestID()
	releases, location := f.releases, f.location
	run2 := "success"
	if f.failRun2 {
		run2 = "failure"
	}
	jobsStatus := f.jobsStatus
	runsJSON, wideRunsStatus := f.runsJSON, f.wideRunsStatus
	f.mu.Unlock()

	w.Header().Set("GitHub-Authentication-Token-Expiration", "2026-12-08 00:00:00 UTC")
	w.Header().Set("X-RateLimit-Limit", "5000")
	w.Header().Set("X-RateLimit-Remaining", remaining)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	switch path {
	case "/repos/octo/shop", "/repos/octo/api":
		w.Write([]byte(`{"full_name":"octo/x","default_branch":"main"}`))
	case "/repos/octo/shop/actions/runs":
		if wideRunsStatus != 0 && strings.Contains(r.URL.RawQuery, "per_page=100") {
			w.WriteHeader(wideRunsStatus)
			return
		}
		if runsJSON != "" {
			w.Write([]byte(runsJSON))
			return
		}
		w.Write([]byte(`{"workflow_runs":[
			{"id":3,"name":"Test","workflow_id":10,"status":"in_progress","conclusion":null,"head_branch":"main","html_url":"https://github.com/octo/shop/actions/runs/3","created_at":"2026-12-03T10:00:00Z"},
			{"id":2,"name":"Deploy","workflow_id":20,"status":"completed","conclusion":"` + run2 + `","head_branch":"main","html_url":"https://github.com/octo/shop/actions/runs/2","created_at":"2026-12-03T09:00:00Z"},
			{"id":1,"name":"Test","workflow_id":10,"status":"completed","conclusion":"failure","head_branch":"main","html_url":"https://github.com/octo/shop/actions/runs/1","created_at":"2026-12-03T08:00:00Z"}]}`))
	case "/repos/octo/api/actions/runs":
		w.Write([]byte(`{"workflow_runs":[{"id":9,"name":"Build","workflow_id":30,"status":"completed","conclusion":"success","head_branch":"main","html_url":"https://github.com/octo/api/actions/runs/9","created_at":"2026-12-03T10:00:00Z"}]}`))
	case "/repos/octo/shop/actions/workflows/10/runs":
		w.Write([]byte(`{"workflow_runs":[{"id":3,"name":"Test","workflow_id":10,"status":"in_progress","head_branch":"main","html_url":"https://github.com/octo/shop/actions/runs/3"}]}`))
	case "/repos/octo/shop/actions/runs/1/jobs", "/repos/octo/shop/actions/runs/2/jobs":
		if jobsStatus != 0 {
			w.WriteHeader(jobsStatus)
			return
		}
		w.Write([]byte(webJobs))
	case "/repos/octo/shop/check-runs/102/annotations":
		w.Write([]byte(webAnnotations))
	case "/repos/octo/shop/actions/workflows":
		w.Write([]byte(`{"workflows":[{"id":10,"name":"Test","path":".github/workflows/test.yml"},{"id":20,"name":"Deploy","path":".github/workflows/deploy.yml"}]}`))
	case "/repos/octo/shop/actions/workflows/deploy.yml/dispatches":
		if dispatchStatus != 0 {
			w.WriteHeader(dispatchStatus)
			w.Write([]byte(`{"message":"Unexpected inputs provided"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "/repos/octo/shop/actions/workflows/deploy.yml/runs":
		// An older run with another id comes first: the right one is found by its
		// id in the title, not by being first or last.
		title := "Deploy " + requestID
		if noRunName {
			title = "Deploy"
		}
		w.Write([]byte(`{"workflow_runs":[
			{"id":76,"name":"Deploy","display_title":"Deploy 0000000000000000","workflow_id":20,"status":"completed","conclusion":"success","html_url":"https://github.com/octo/shop/actions/runs/76"},
			{"id":77,"name":"Deploy","display_title":"` + title + `","workflow_id":20,"status":"queued","html_url":"https://github.com/octo/shop/actions/runs/77"}]}`))
	case "/repos/octo/shop/actions/runs/77":
		state, conclusion := runStatus, "null"
		if state == "" {
			state, conclusion = "completed", `"success"`
		}
		w.Write([]byte(`{"id":77,"name":"Deploy","workflow_id":20,"status":"` + state + `","conclusion":` + conclusion + `,"html_url":"https://github.com/octo/shop/actions/runs/77"}`))
	case "/repos/octo/shop/contents/.github/workflows/deploy.yml":
		if workflowText == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// GitHub wraps the base64 text in newlines.
		encoded := base64.StdEncoding.EncodeToString([]byte(workflowText))
		w.Write([]byte(`{"encoding":"base64","content":"` + encoded[:4] + `\n` + encoded[4:] + `\n"}`))
	default: // octo/secret, and anything else: the token cannot see it
		w.WriteHeader(http.StatusNotFound)
	}
}

// useFakeGitHub points the server's GitHub client at a fake.
func (a *testApp) useFakeGitHub() *fakeGH {
	a.t.Helper()
	fake := &fakeGH{remaining: "4990", workflowText: goodWorkflow, releases: goodReleases, location: signedLocation}
	srv := httptest.NewServer(fake)
	a.t.Cleanup(srv.Close)
	a.s.gh.BaseURL = srv.URL
	return fake
}

func itoa(n int) string { return strconv.Itoa(n) }

// decode reads a JSON answer into a generic map.
func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("not JSON: %s (%v)", rec.Body.String(), err)
	}
	return out
}

func idOf(t *testing.T, rec *httptest.ResponseRecorder) int {
	t.Helper()
	id, ok := decode(t, rec)["id"].(float64)
	if !ok {
		t.Fatalf("no id in %s", rec.Body.String())
	}
	return int(id)
}

// "Account and app routes need admin": the walk over the whole route table is
// in server_test.go; this one names the new routes, so removing one from the
// table, or giving it a lower role, fails here.
func TestGitHubRoutesNeedAnAdminButAnyoneMayRead(t *testing.T) {
	a := newTestApp(t)
	_, viewer := a.user("vera", store.RoleViewer)
	_, operator := a.user("otto", store.RoleOperator)
	_, admin := a.user("ada", store.RoleAdmin)
	a.useFakeGitHub()

	adminOnly := []string{
		"GET /api/settings/github", "GET /api/github/alerts",
		"POST /api/github/accounts", "POST /api/github/accounts/1/token",
		"POST /api/github/accounts/1/test", "POST /api/github/accounts/1/delete",
		"POST /api/apps", "POST /api/apps/1", "POST /api/apps/1/delete",
	}
	for _, line := range adminOnly {
		method, path, _ := strings.Cut(line, " ")
		for _, cookie := range []*http.Cookie{viewer, operator} {
			want(t, a.do(method, path, cookie, map[string]string{}), http.StatusForbidden)
		}
	}
	if !a.has(string(ActionManageGitHub), store.ResultRefused) {
		t.Error("the refusals are not in History")
	}

	// Everybody who is logged in reads the Overview.
	for _, cookie := range []*http.Cookie{viewer, operator, admin} {
		want(t, a.do("GET", "/api/apps", cookie, nil), http.StatusOK)
	}
	// And only the admin gets to Settings.
	want(t, a.do("GET", "/api/settings/github", admin, nil), http.StatusOK)
}

func TestAccountsAppsAndTheOverview(t *testing.T) {
	a := newTestApp(t)
	fake := a.useFakeGitHub()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	a.s.clock = func() time.Time { return now }
	_, admin := a.user("ada", store.RoleAdmin)
	_, viewer := a.user("vera", store.RoleViewer)

	// An invalid login is refused before anything is stored.
	for _, bad := range []string{"", "-octo", "oc to", "../x", strings.Repeat("a", 40)} {
		want(t, a.do("POST", "/api/github/accounts", admin, map[string]string{"login": bad}), http.StatusBadRequest)
	}

	// An app for an owner that has no account is refused with the next step.
	rec := a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo/shop"})
	want(t, rec, http.StatusConflict)
	if msg := decode(t, rec)["error"].(string); msg != "Add the GitHub account octo first." {
		t.Errorf("unknown owner: %q", msg)
	}
	if !a.has("app.add", store.ResultRefused) {
		t.Error("the refused app is not in History")
	}

	rec = a.do("POST", "/api/github/accounts", admin, map[string]string{"login": "Octo"})
	want(t, rec, http.StatusCreated)
	accountID := idOf(t, rec)
	want(t, a.do("POST", "/api/github/accounts", admin, map[string]string{"login": "octo"}), http.StatusConflict) // same, ignoring case

	// Without a token the app cannot be checked, and says why.
	rec = a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo/shop"})
	want(t, rec, http.StatusConflict)
	if msg := decode(t, rec)["error"].(string); !strings.Contains(msg, "No token") {
		t.Errorf("no token: %q", msg)
	}

	tokenPath := "/api/github/accounts/" + itoa(accountID) + "/token"
	want(t, a.do("POST", tokenPath, admin, map[string]string{"token": "two words"}), http.StatusBadRequest)
	want(t, a.do("POST", tokenPath, admin, map[string]string{"token": webFakeToken}), http.StatusNoContent)
	if _, err := os.Stat(filepath.Join(a.dir, "secrets", "github-octo.token")); err != nil {
		t.Errorf("the token file: %v", err)
	}

	// Two apps; a repository the token cannot reach is refused with GitHub's reason in words.
	rec = a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo/secret"})
	want(t, rec, http.StatusConflict)
	if msg := decode(t, rec)["error"].(string); !strings.Contains(strings.ToLower(msg), "cannot reach octo/secret") {
		t.Errorf("unreachable repository: %q", msg)
	}
	want(t, a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo/a/b"}), http.StatusBadRequest)
	want(t, a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo"}), http.StatusBadRequest)
	want(t, a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo/shop", "position": -1}), http.StatusBadRequest)

	rec = a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo/shop", "name": "Shop", "position": 2})
	want(t, rec, http.StatusCreated)
	shopID := idOf(t, rec)
	rec = a.do("POST", "/api/apps", admin, map[string]any{"repo": "OCTO/api", "position": 1}) // the name defaults to the repo
	want(t, rec, http.StatusCreated)
	apiID := idOf(t, rec)

	// The Overview, for a viewer: ordered by position, the newest run of each
	// workflow on the default branch.
	rec = a.do("GET", "/api/apps", viewer, nil)
	want(t, rec, http.StatusOK)
	var overview struct {
		Apps []struct {
			ID            int    `json:"id"`
			Name          string `json:"name"`
			DefaultBranch string `json:"default_branch"`
			Error         string `json:"error"`
			Runs          []struct {
				ID         int    `json:"id"`
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				HTMLURL    string `json:"html_url"`
			} `json:"runs"`
		} `json:"apps"`
		Refresh int `json:"refresh_seconds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if len(overview.Apps) != 2 || overview.Apps[0].ID != apiID || overview.Apps[1].ID != shopID {
		t.Fatalf("overview order: %s", rec.Body.String())
	}
	if overview.Apps[0].Name != "api" || overview.Apps[1].Name != "Shop" {
		t.Errorf("names: %q, %q", overview.Apps[0].Name, overview.Apps[1].Name)
	}
	shop := overview.Apps[1]
	if shop.DefaultBranch != "main" || shop.Error != "" || len(shop.Runs) != 2 || shop.Runs[0].ID != 3 || shop.Runs[1].ID != 2 {
		t.Errorf("shop card: %+v", shop)
	}
	if shop.Runs[0].Status != "in_progress" || shop.Runs[0].Conclusion != "" || shop.Runs[1].Conclusion != "success" {
		t.Errorf("shop statuses: %+v", shop.Runs)
	}
	if !strings.HasPrefix(shop.Runs[0].HTMLURL, "https://github.com/") {
		t.Errorf("run link: %q", shop.Runs[0].HTMLURL)
	}
	if overview.Refresh != 10 {
		t.Errorf("refresh = %d, want 10", overview.Refresh)
	}
	if !fake.saw("/repos/octo/shop/actions/runs?per_page=30&branch=main") {
		t.Errorf("the default branch was not used: %v", fake.requested)
	}

	// The App page: the filter reaches GitHub as the API's own parameters.
	rec = a.do("GET", "/api/apps/"+itoa(shopID)+"/runs", viewer, nil)
	want(t, rec, http.StatusOK)
	page := decode(t, rec)
	if len(page["workflows"].([]any)) != 2 || len(page["runs"].([]any)) != 3 {
		t.Errorf("app page: %s", rec.Body.String())
	}
	want(t, a.do("GET", "/api/apps/"+itoa(shopID)+"/runs?workflow=10&branch=feature%2Fx", viewer, nil), http.StatusOK)
	if !fake.saw("/repos/octo/shop/actions/workflows/10/runs?per_page=20&branch=feature%2Fx") {
		t.Errorf("the filter did not reach GitHub: %v", fake.requested)
	}
	want(t, a.do("GET", "/api/apps/"+itoa(shopID)+"/runs?workflow=abc", viewer, nil), http.StatusBadRequest)
	want(t, a.do("GET", "/api/apps/999/runs", viewer, nil), http.StatusNotFound)

	// Test token: both apps of the account are reachable. The apps of another
	// account would not be listed.
	rec = a.do("POST", "/api/github/accounts/"+itoa(accountID)+"/test", admin, nil)
	want(t, rec, http.StatusOK)
	if checks := decode(t, rec)["checks"].([]any); len(checks) != 2 {
		t.Errorf("checks: %s", rec.Body.String())
	}
	if !a.has("github.token.test", store.ResultOK) {
		t.Error("Test token is not in History")
	}

	// The expiry GitHub sent (8 December) is 5 days away: the banner has it.
	rec = a.do("GET", "/api/github/alerts", admin, nil)
	alerts := decode(t, rec)["alerts"].([]any)
	if len(alerts) != 1 || alerts[0].(map[string]any)["login"] != "Octo" || alerts[0].(map[string]any)["expired"] != false {
		t.Errorf("alerts: %s", rec.Body.String())
	}
	// Settings shows it too, with the counters.
	rec = a.do("GET", "/api/settings/github", admin, nil)
	settings := decode(t, rec)
	account := settings["accounts"].([]any)[0].(map[string]any)
	if account["token_set"] != true || account["expires"] != "2026-12-08 00:00:00 UTC" || account["stats"].(map[string]any)["requests"].(float64) < 1 {
		t.Errorf("settings account: %s", rec.Body.String())
	}
	if len(settings["apps"].([]any)) != 2 {
		t.Errorf("settings apps: %s", rec.Body.String())
	}
	// A week later it is past.
	now = now.Add(6 * 24 * time.Hour)
	rec = a.do("GET", "/api/github/alerts", admin, nil)
	if alerts := decode(t, rec)["alerts"].([]any); len(alerts) != 1 || alerts[0].(map[string]any)["expired"] != true {
		t.Errorf("alerts after the expiry: %s", rec.Body.String())
	}
	now = now.Add(-6 * 24 * time.Hour)

	// Rename and move an app; the repository cannot change.
	want(t, a.do("POST", "/api/apps/"+itoa(shopID), admin, map[string]any{"name": "Storefront", "position": 0}), http.StatusNoContent)
	want(t, a.do("POST", "/api/apps/"+itoa(shopID), admin, map[string]any{"name": strings.Repeat("x", 61)}), http.StatusBadRequest)
	rec = a.do("GET", "/api/apps", viewer, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil || overview.Apps[0].Name != "Storefront" {
		t.Errorf("after the change: %s", rec.Body.String())
	}

	// An account in use cannot be removed; once its apps are gone it can.
	want(t, a.do("POST", "/api/github/accounts/"+itoa(accountID)+"/delete", admin, nil), http.StatusConflict)
	if !a.has("github.account.remove", store.ResultRefused) {
		t.Error("the refused removal is not in History")
	}
	want(t, a.do("POST", "/api/apps/"+itoa(shopID)+"/delete", admin, nil), http.StatusNoContent)
	want(t, a.do("POST", "/api/apps/"+itoa(apiID)+"/delete", admin, nil), http.StatusNoContent)
	want(t, a.do("POST", "/api/github/accounts/"+itoa(accountID)+"/delete", admin, nil), http.StatusNoContent)
	if _, err := os.Stat(filepath.Join(a.dir, "secrets", "github-octo.token")); !os.IsNotExist(err) {
		t.Errorf("the token file was not removed: %v", err)
	}
	for _, action := range []string{"github.account.add", "github.token.set", "app.add", "app.change", "app.remove", "github.account.remove"} {
		if !a.has(action, store.ResultOK) {
			t.Errorf("History has no ok line for %s", action)
		}
	}
}

func TestSlowRefreshWhenTheRateLimitIsLow(t *testing.T) {
	a := newTestApp(t)
	fake := a.useFakeGitHub()
	fake.remaining = "400" // of 5000: under 10 %
	_, admin := a.user("ada", store.RoleAdmin)

	want(t, a.do("POST", "/api/github/accounts", admin, map[string]string{"login": "octo"}), http.StatusCreated)
	want(t, a.do("POST", "/api/github/accounts/1/token", admin, map[string]string{"token": webFakeToken}), http.StatusNoContent)
	want(t, a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo/shop"}), http.StatusCreated)

	rec := a.do("GET", "/api/apps", admin, nil)
	if got := decode(t, rec)["refresh_seconds"]; got != float64(60) {
		t.Errorf("refresh_seconds = %v, want 60", got)
	}
}

// GitHub saying 401 must not look like our own session ending: the page signs
// the person out on a 401.
func TestGitHubFailuresAreNeverA401ForTheBrowser(t *testing.T) {
	a := newTestApp(t)
	fake := a.useFakeGitHub()
	_, admin := a.user("ada", store.RoleAdmin)
	want(t, a.do("POST", "/api/github/accounts", admin, map[string]string{"login": "octo"}), http.StatusCreated)
	want(t, a.do("POST", "/api/github/accounts/1/token", admin, map[string]string{"token": webFakeToken}), http.StatusNoContent)
	want(t, a.do("POST", "/api/apps", admin, map[string]any{"repo": "octo/shop"}), http.StatusCreated)

	fake.mu.Lock()
	fake.status = http.StatusUnauthorized
	fake.mu.Unlock()
	a.s.gh.ClearAccount("octo") // forget the answers that were fresh

	rec := a.do("GET", "/api/apps", admin, nil)
	want(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "not valid or has expired") {
		t.Errorf("the card does not say why: %s", rec.Body.String())
	}
	rec = a.do("GET", "/api/apps/1/runs", admin, nil)
	want(t, rec, http.StatusBadGateway)

	rec = a.do("POST", "/api/github/accounts/1/test", admin, nil)
	want(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"reachable":false`) || !a.has("github.token.test", store.ResultFailed) {
		t.Errorf("Test token with a bad token: %s", rec.Body.String())
	}
}

// "The token never appears in an API answer, a log or History": a whole life of
// an account, with the database file, the log, History and every answer
// searched for the token afterwards. The token file is the one place it is.
func TestTheGitHubTokenIsNeverStoredOrShownAnywhereButItsFile(t *testing.T) {
	var logged bytes.Buffer
	saved := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(saved) })

	a := newTestApp(t)
	fake := a.useFakeGitHub()
	_, admin := a.user("ada", store.RoleAdmin)
	_, viewer := a.user("vera", store.RoleViewer)

	var answers []string
	call := func(method, path string, cookie *http.Cookie, body any) *httptest.ResponseRecorder {
		rec := a.do(method, path, cookie, body)
		answers = append(answers, rec.Body.String())
		for name, values := range rec.Header() {
			answers = append(answers, name+strings.Join(values, ","))
		}
		return rec
	}

	call("POST", "/api/github/accounts", admin, map[string]string{"login": "octo"})
	call("POST", "/api/github/accounts/1/token", admin, map[string]string{"token": webFakeToken})
	call("POST", "/api/github/accounts/1/token", admin, map[string]string{"token": webFakeToken + " with a space"}) // refused
	call("POST", "/api/apps", admin, map[string]any{"repo": "octo/shop"})
	call("POST", "/api/apps", admin, map[string]any{"repo": "octo/secret"})
	call("POST", "/api/github/accounts/1/test", admin, nil)
	call("GET", "/api/apps", viewer, nil)
	call("GET", "/api/apps/1/runs", viewer, nil)
	call("GET", "/api/settings/github", admin, nil)
	call("GET", "/api/github/alerts", admin, nil)
	call("GET", "/api/history", admin, nil)
	call("POST", "/api/github/accounts/1/token", admin, map[string]string{"token": webFakeToken + "2"}) // replaced
	// GitHub failing, so the error paths are in the log and the answers too.
	fake.mu.Lock()
	fake.status = http.StatusForbidden
	fake.mu.Unlock()
	a.s.gh.ClearAccount("octo")
	call("GET", "/api/apps", viewer, nil)
	call("POST", "/api/github/accounts/1/test", admin, nil)
	call("GET", "/api/history", admin, nil)

	// The token reached GitHub (so the test is looking at a working path) ...
	if _, err := os.Stat(filepath.Join(a.dir, "secrets", "github-octo.token")); err != nil {
		t.Fatalf("the token file: %v", err)
	}
	// ... and is nowhere else. The database is in WAL mode: fold the log into
	// the file, then read both.
	if _, err := a.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	dbBytes, err := os.ReadFile(filepath.Join(a.dir, store.DBFile))
	if err != nil || len(dbBytes) == 0 {
		t.Fatalf("read the database file: %d bytes, %v", len(dbBytes), err)
	}
	if wal, err := os.ReadFile(filepath.Join(a.dir, store.DBFile+"-wal")); err == nil {
		dbBytes = append(dbBytes, wal...)
	}

	var history strings.Builder
	for _, e := range a.events() {
		history.WriteString(e.Username + e.Action + e.Target + e.Detail + e.IP + "\n")
	}
	if !strings.Contains(history.String(), "github.token.set") {
		t.Fatal("History has no token line: the test is not looking at History")
	}

	for _, secret := range []string{webFakeToken, webFakeToken + "2", "WEBFAKE0123456789abc"} {
		if bytes.Contains(dbBytes, []byte(secret)) {
			t.Errorf("the database file holds %q", secret)
		}
		if strings.Contains(history.String(), secret) {
			t.Errorf("History holds %q", secret)
		}
		if strings.Contains(logged.String(), secret) {
			t.Errorf("the log holds %q", secret)
		}
		for _, answer := range answers {
			if strings.Contains(answer, secret) {
				t.Errorf("an answer holds %q: %s", secret, answer)
			}
		}
	}
}
