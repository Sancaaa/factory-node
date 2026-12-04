package github

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Four jobs: the first two end well or badly, the third is skipped (and its
// link is not on github.com), the fourth timed out. The failed job is the first
// that failed, build (id 102), not the one that timed out.
const failureJobs = `{"total_count":4,"jobs":[
	{"id":101,"name":"test","status":"completed","conclusion":"success","html_url":"https://github.com/octo/shop/actions/runs/9/job/101"},
	{"id":102,"name":"build","status":"completed","conclusion":"failure","html_url":"https://github.com/octo/shop/actions/runs/9/job/102"},
	{"id":103,"name":"deploy","status":"completed","conclusion":"skipped","html_url":"https://evil.example/job/103"},
	{"id":104,"name":"lint","status":"completed","conclusion":"timed_out","html_url":"https://github.com/octo/shop/actions/runs/9/job/104"}]}`

// failureFake answers the two calls FN7 makes, and nothing else.
func failureFake(t *testing.T, jobs, annotations string) *fakeGitHub {
	t.Helper()
	return newFake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/octo/shop/actions/runs/9/jobs":
			w.Write([]byte(jobs))
		case "/repos/octo/shop/check-runs/102/annotations":
			w.Write([]byte(annotations))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// onlyJobsAndAnnotations checks that no call was made for logs, or for anything
// but the two addresses of FN7.
func onlyJobsAndAnnotations(t *testing.T, f *fakeGitHub) {
	t.Helper()
	for _, r := range f.requests {
		p := r.URL.Path
		if strings.Contains(p, "/logs") {
			t.Errorf("a call for logs: %s", p)
		}
		if !strings.HasSuffix(p, "/jobs") && !strings.HasSuffix(p, "/annotations") {
			t.Errorf("an unexpected call: %s", p)
		}
	}
}

func TestRunFailureGivesChipsAndTheFirstRealErrorLine(t *testing.T) {
	f := failureFake(t, failureJobs, `[
		{"annotation_level":"failure","message":"Process completed with exit code 1."},
		{"annotation_level":"notice","message":"a notice"},
		{"annotation_level":"warning","message":"a warning"},
		{"annotation_level":"failure","message":"undefined: foo"},
		{"annotation_level":"failure","message":"another error"}]`)
	c, _ := newTestClient(t, f)

	got, err := c.RunFailure("octo", "octo", "shop", 9, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Jobs) != 4 || got.Jobs[0].Name != "test" || got.Jobs[0].Conclusion != "success" ||
		got.Jobs[1].Name != "build" || got.Jobs[1].Conclusion != "failure" || got.Jobs[3].Conclusion != "timed_out" {
		t.Fatalf("jobs: %+v", got.Jobs)
	}
	if got.Jobs[1].URL != "https://github.com/octo/shop/actions/runs/9/job/102" || got.Jobs[2].URL != "" {
		t.Errorf("links: %q and %q", got.Jobs[1].URL, got.Jobs[2].URL)
	}
	if got.FailedJob != "build" {
		t.Errorf("failed job = %q, want build", got.FailedJob)
	}
	// The generic line is skipped, the notice and the warning are ignored, and
	// "more" counts the failure lines other than the one shown (the generic one,
	// and "another error").
	if got.Message != "undefined: foo" || got.More != 2 || got.Hint != "" {
		t.Errorf("message %q, more %d, hint %q", got.Message, got.More, got.Hint)
	}

	// The calls are the two addresses of the roadmap, with their page sizes.
	if len(f.requests) != 2 ||
		f.requests[0].URL.String() != "/repos/octo/shop/actions/runs/9/jobs?per_page=100" ||
		f.requests[1].URL.String() != "/repos/octo/shop/check-runs/102/annotations?per_page=50" {
		t.Errorf("calls: %v", f.requests)
	}
	onlyJobsAndAnnotations(t, f)
}

func TestRunFailureUsesTheGenericLineWhenItIsTheOnlyOne(t *testing.T) {
	f := failureFake(t, failureJobs, `[
		{"annotation_level":"failure","message":"Process completed with exit code 1."},
		{"annotation_level":"warning","message":"Node 16 is old"}]`)
	c, _ := newTestClient(t, f)

	got, err := c.RunFailure("octo", "octo", "shop", 9, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Message != "Process completed with exit code 1." || got.More != 0 {
		t.Errorf("message %q, more %d", got.Message, got.More)
	}
}

func TestRunFailureWithNoFailureAnnotationHasNoMessage(t *testing.T) {
	f := failureFake(t, failureJobs, `[{"annotation_level":"notice","message":"hello"}]`)
	c, _ := newTestClient(t, f)

	got, err := c.RunFailure("octo", "octo", "shop", 9, 1)
	if err != nil || got.Message != "" || got.More != 0 || got.Hint != "" || got.FailedJob != "build" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestRunFailureCutsTheMessageTo300Characters(t *testing.T) {
	long, _ := json.Marshal(strings.Repeat("é", 400) + "\nsecond line")
	f := failureFake(t, failureJobs, `[{"annotation_level":"failure","message":`+string(long)+`}]`)
	c, _ := newTestClient(t, f)

	got, err := c.RunFailure("octo", "octo", "shop", 9, 1)
	if err != nil {
		t.Fatal(err)
	}
	runes := []rune(got.Message)
	if len(runes) != 301 || runes[300] != '…' || strings.ContainsRune(got.Message, '\n') {
		t.Errorf("message of %d characters: %q", len(runes), got.Message)
	}
}

func TestRunFailureWithNoFailedJobAsksForNoAnnotations(t *testing.T) {
	f := failureFake(t, `{"jobs":[{"id":1,"name":"test","status":"completed","conclusion":"cancelled","html_url":""}]}`, `[]`)
	c, _ := newTestClient(t, f)

	got, err := c.RunFailure("octo", "octo", "shop", 9, 1)
	if err != nil || len(got.Jobs) != 1 || got.FailedJob != "" || got.Message != "" {
		t.Errorf("got %+v, %v", got, err)
	}
	if len(f.requests) != 1 {
		t.Errorf("%d requests, want only the jobs", len(f.requests))
	}
}

func TestRunFailureIsRememberedPerRunAndAttempt(t *testing.T) {
	f := failureFake(t, failureJobs, `[{"annotation_level":"failure","message":"boom"}]`)
	c, now := newTestClient(t, f)

	if _, err := c.RunFailure("octo", "octo", "shop", 9, 1); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 2 {
		t.Fatalf("%d requests, want 2", len(f.requests))
	}

	// Past the 10 s the client would ask GitHub again: only memory can answer now.
	*now = now.Add(FreshFor + time.Second)
	got, err := c.RunFailure("OCTO", "octo", "Shop", 9, 1)
	if err != nil || got.Message != "boom" {
		t.Fatalf("second call: %+v, %v", got, err)
	}
	if len(f.requests) != 2 {
		t.Errorf("the same run and attempt made %d new requests", len(f.requests)-2)
	}

	// A re-run of the failed jobs is attempt 2 of the same run: asked again.
	*now = now.Add(FreshFor + time.Second)
	if _, err := c.RunFailure("octo", "octo", "shop", 9, 2); err != nil {
		t.Fatal(err)
	}
	if len(f.requests) != 4 {
		t.Errorf("a new attempt made %d requests, want 2", len(f.requests)-2)
	}
	onlyJobsAndAnnotations(t, f)
}

func TestRunFailureStartsAgainWhenTheMemoryIsFull(t *testing.T) {
	f := failureFake(t, failureJobs, `[]`)
	c, _ := newTestClient(t, f)
	for i := 0; i < maxFailures; i++ {
		c.failures[strings.Repeat("x", i+1)] = Failure{}
	}

	if _, err := c.RunFailure("octo", "octo", "shop", 9, 1); err != nil {
		t.Fatal(err)
	}
	if len(c.failures) != 1 {
		t.Errorf("%d entries after the memory was full, want 1", len(c.failures))
	}
}

func TestRunFailureTurnsA403OnAnnotationsIntoAHintAndDoesNotRememberIt(t *testing.T) {
	allowed := false
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/octo/shop/actions/runs/9/jobs":
			w.Write([]byte(failureJobs))
		case "/repos/octo/shop/check-runs/102/annotations":
			if !allowed {
				w.WriteHeader(http.StatusForbidden)
				w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
				return
			}
			w.Write([]byte(`[{"annotation_level":"failure","message":"boom"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c, now := newTestClient(t, f)

	got, err := c.RunFailure("octo", "octo", "shop", 9, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Jobs) != 4 || got.Message != "" ||
		got.Hint != "add Checks: read-only to the token of octo to see the error line" {
		t.Errorf("a 403: %+v", got)
	}

	// Not remembered: with the permission added, the next call shows the line.
	allowed = true
	*now = now.Add(FreshFor + time.Second)
	got, err = c.RunFailure("octo", "octo", "shop", 9, 1)
	if err != nil || got.Message != "boom" || got.Hint != "" {
		t.Fatalf("after the permission: %+v, %v", got, err)
	}

	// And now it is remembered.
	before := len(f.requests)
	*now = now.Add(FreshFor + time.Second)
	if _, err := c.RunFailure("octo", "octo", "shop", 9, 1); err != nil || len(f.requests) != before {
		t.Errorf("a complete answer was asked for again: %d new requests, %v", len(f.requests)-before, err)
	}
	onlyJobsAndAnnotations(t, f)
}

func TestRunFailureKeepsTheRateLimitAnErrorAndOtherFailures(t *testing.T) {
	status, remaining := http.StatusForbidden, "0"
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/jobs") {
			w.Write([]byte(failureJobs))
			return
		}
		w.Header().Set("X-RateLimit-Remaining", remaining)
		w.WriteHeader(status)
	})
	c, _ := newTestClient(t, f)

	_, err := c.RunFailure("octo", "octo", "shop", 9, 1)
	var ge *Error
	if !errors.As(err, &ge) || !ge.RateLimited {
		t.Fatalf("the rate limit: %v", err)
	}

	status, remaining = http.StatusInternalServerError, "100"
	_, err = c.RunFailure("octo", "octo", "shop", 9, 1)
	if !errors.As(err, &ge) || ge.Status != http.StatusInternalServerError {
		t.Errorf("a 500: %v", err)
	}
}

func TestRunFailureReturnsTheErrorOfTheJobsCall(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })
	c, _ := newTestClient(t, f)

	_, err := c.RunFailure("octo", "octo", "shop", 9, 1)
	var ge *Error
	if !errors.As(err, &ge) || ge.Status != http.StatusNotFound {
		t.Errorf("error: %v", err)
	}
}

func TestIsExitCodeLine(t *testing.T) {
	for text, want := range map[string]bool{
		"Process completed with exit code 1.":   true,
		"Process completed with exit code 127.": true,
		"Process completed with exit code 1":    false,
		"Process completed with exit code .":    false,
		"Process completed with exit code 1.x":  false,
		"The operation was canceled.":           false,
		"":                                      false,
	} {
		if got := isExitCodeLine(text); got != want {
			t.Errorf("isExitCodeLine(%q) = %v, want %v", text, got, want)
		}
	}
}
