package github

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDispatchPostsTheRefAndInputsAndIsNeverCached(t *testing.T) {
	var bodies []string
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(data))
		w.WriteHeader(http.StatusNoContent)
	})
	c, _ := newTestClient(t, f)

	inputs := map[string]string{"environment": "staging", "request_id": "0123456789abcdef"}
	for i := 0; i < 2; i++ { // twice, within the freshness window: both must go out
		if err := c.Dispatch("octo", "octo", "shop", "deploy.yml", "main", inputs); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.requests) != 2 {
		t.Fatalf("%d calls reached GitHub, want 2 (a POST is not cached)", len(f.requests))
	}
	r := f.requests[0]
	if r.Method != http.MethodPost || r.URL.Path != "/repos/octo/shop/actions/workflows/deploy.yml/dispatches" {
		t.Errorf("%s %s", r.Method, r.URL.Path)
	}
	for header, want := range map[string]string{
		"Authorization":        "Bearer " + fakeToken,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
		"User-Agent":           "factory-node",
		"Content-Type":         "application/json",
	} {
		if got := r.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	var sent struct {
		Ref    string            `json:"ref"`
		Inputs map[string]string `json:"inputs"`
	}
	if err := json.Unmarshal([]byte(bodies[0]), &sent); err != nil || sent.Ref != "main" || sent.Inputs["environment"] != "staging" || sent.Inputs["request_id"] != "0123456789abcdef" {
		t.Errorf("body %s (%v)", bodies[0], err)
	}
	if s := c.StatsOf("octo"); s.Requests != 2 {
		t.Errorf("stats %+v", s)
	}
}

func TestDispatchFailuresAreSaidInPlainWords(t *testing.T) {
	status := http.StatusUnprocessableEntity
	message := `Unexpected inputs provided: ["request_id"]`
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusTooManyRequests {
			w.Header().Set("X-RateLimit-Remaining", "0")
		}
		w.WriteHeader(status)
		answer, _ := json.Marshal(map[string]string{"message": message})
		w.Write(answer)
	})
	c, _ := newTestClient(t, f)

	cases := []struct {
		status int
		want   string
	}{
		{422, "Unexpected inputs provided"},
		{422, "an input the workflow does not declare"},
		{404, "did not find the workflow deploy.yml in octo/shop"},
		{403, "Actions: Read and write"},
		{429, "rate limit"},
		{500, "HTTP 500"},
	}
	for _, tc := range cases {
		status = tc.status
		err := c.Dispatch("octo", "octo", "shop", "deploy.yml", "main", map[string]string{})
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != tc.status || !strings.Contains(apiErr.Message, tc.want) {
			t.Errorf("status %d: %v, want a sentence with %q", tc.status, err, tc.want)
		}
	}

	// GitHub's words are cut and cleaned before they are shown.
	status = http.StatusUnprocessableEntity
	message = strings.Repeat("x", 300)
	err := c.Dispatch("octo", "octo", "shop", "deploy.yml", "main", nil)
	if err == nil || strings.Contains(err.Error(), strings.Repeat("x", 250)) {
		t.Errorf("a long message from GitHub was repeated whole: %v", err)
	}

	// No token, no call.
	if err := c.RemoveToken("octo"); err != nil {
		t.Fatal(err)
	}
	before := len(f.requests)
	if err := c.Dispatch("octo", "octo", "shop", "deploy.yml", "main", nil); err == nil || !strings.Contains(err.Error(), "No token") {
		t.Errorf("without a token: %v", err)
	}
	if len(f.requests) != before {
		t.Error("a call went out without a token")
	}
}

func TestGetFreshAsksAgainSoonerThanGetDoes(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	c, now := newTestClient(t, f)

	c.GetFresh("octo", "/repos/octo/shop/actions/runs/7", 2*time.Second)
	*now = now.Add(time.Second)
	c.GetFresh("octo", "/repos/octo/shop/actions/runs/7", 2*time.Second)
	if len(f.requests) != 1 {
		t.Errorf("a 1 s old answer with a 2 s freshness was asked for again (%d calls)", len(f.requests))
	}
	*now = now.Add(2 * time.Second)
	c.GetFresh("octo", "/repos/octo/shop/actions/runs/7", 2*time.Second)
	if len(f.requests) != 2 {
		t.Errorf("a 3 s old answer with a 2 s freshness was not asked for again (%d calls)", len(f.requests))
	}
	// Get keeps its 10 s: a 3 s old answer is still fresh for it.
	c.Get("octo", "/repos/octo/shop/actions/runs/7")
	if len(f.requests) != 2 {
		t.Errorf("Get asked again after 0 s (%d calls)", len(f.requests))
	}
}

func TestDispatchRunsAndGetRunAndWorkflowText(t *testing.T) {
	yaml := "on:\n  workflow_dispatch:\n    inputs:\n      request_id:\n        required: false\n"
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/deploy.yml/runs"):
			w.Write([]byte(`{"workflow_runs":[{"id":77,"display_title":"Deploy abc","status":"queued","html_url":"https://github.com/octo/shop/actions/runs/77"}]}`))
		case strings.HasSuffix(r.URL.Path, "/runs/77"):
			w.Write([]byte(`{"id":77,"status":"completed","conclusion":"success","html_url":"https://evil.example/x"}`))
		case strings.HasSuffix(r.URL.Path, "/contents/.github/workflows/deploy.yml"):
			// GitHub wraps the base64 in newlines.
			enc := base64.StdEncoding.EncodeToString([]byte(yaml))
			w.Write([]byte(`{"encoding":"base64","content":"` + enc[:10] + `\n` + enc[10:] + `\n"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c, _ := newTestClient(t, f)

	since := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	runs, err := c.DispatchRuns("octo", "octo", "shop", "deploy.yml", since, time.Second)
	if err != nil || len(runs) != 1 || runs[0].DisplayTitle != "Deploy abc" || runs[0].ID != 77 {
		t.Fatalf("runs: %+v, %v", runs, err)
	}
	q := f.requests[0].URL.Query()
	if q.Get("event") != "workflow_dispatch" || q.Get("created") != ">=2026-12-03T10:00:00Z" {
		t.Errorf("address %s", f.requests[0].URL)
	}

	run, err := c.GetRun("octo", "octo", "shop", 77, time.Second)
	if err != nil || run.Status != "completed" || run.Conclusion != "success" {
		t.Errorf("run: %+v, %v", run, err)
	}
	if run.HTMLURL != "" {
		t.Errorf("a link off github.com was kept: %q", run.HTMLURL)
	}

	text, err := c.WorkflowText("octo", "octo", "shop", "deploy.yml", "feature/a b")
	if err != nil || text != yaml {
		t.Errorf("workflow text: %q, %v", text, err)
	}
	if got := f.requests[len(f.requests)-1].URL.Query().Get("ref"); got != "feature/a b" {
		t.Errorf("ref = %q", got)
	}
}
