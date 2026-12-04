package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// failureOverview is the part of the Overview these tests read.
type failureOverview struct {
	Apps []struct {
		Error string `json:"error"`
		Runs  []struct {
			ID      int `json:"id"`
			Failure *struct {
				Jobs []struct {
					Name       string `json:"name"`
					Conclusion string `json:"conclusion"`
					URL        string `json:"url"`
				} `json:"jobs"`
				FailedJob string `json:"failed_job"`
				Message   string `json:"message"`
				More      int    `json:"more"`
				Hint      string `json:"hint"`
				Error     string `json:"error"`
			} `json:"failure"`
		} `json:"runs"`
	} `json:"apps"`
}

func (e *buttonEnv) failureOverview() failureOverview {
	e.t.Helper()
	rec := e.a.do("GET", "/api/apps", e.viewer, nil)
	want(e.t, rec, http.StatusOK)
	var out failureOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Apps) != 1 {
		e.t.Fatalf("overview: %s (%v)", rec.Body.String(), err)
	}
	return out
}

func TestAFailedRunOnTheOverviewGetsItsJobsAndErrorLine(t *testing.T) {
	e := newButtonEnv(t)
	e.fake.mu.Lock()
	e.fake.failRun2 = true
	e.fake.mu.Unlock()

	card := e.failureOverview().Apps[0]
	if card.Error != "" || len(card.Runs) != 2 || card.Runs[0].ID != 3 || card.Runs[1].ID != 2 {
		t.Fatalf("card: %+v", card)
	}
	if card.Runs[0].Failure != nil {
		t.Errorf("a run in progress has a failure: %+v", card.Runs[0].Failure)
	}
	f := card.Runs[1].Failure
	if f == nil {
		t.Fatal("the failed run has no failure")
	}
	if len(f.Jobs) != 2 || f.Jobs[0].Name != "test" || f.Jobs[0].Conclusion != "success" ||
		f.Jobs[1].Name != "build" || f.Jobs[1].Conclusion != "failure" ||
		f.Jobs[1].URL != "https://github.com/octo/shop/actions/runs/2/job/102" {
		t.Errorf("jobs: %+v", f.Jobs)
	}
	if f.FailedJob != "build" || f.Message != "undefined: foo" || f.More != 1 || f.Hint != "" || f.Error != "" {
		t.Errorf("failure: %+v", f)
	}

	// Left open: the next refreshes make no new request for the failure.
	e.clock.Advance(time.Minute)
	e.failureOverview()
	if n := e.fake.count("/actions/runs/2/jobs"); n != 1 {
		t.Errorf("%d calls for the jobs, want 1", n)
	}
	if n := e.fake.count("/check-runs/102/annotations"); n != 1 {
		t.Errorf("%d calls for the annotations, want 1", n)
	}
	if e.fake.saw("/logs") {
		t.Error("logs were asked for")
	}
}

func TestASuccessfulRunMakesNoCallForJobsOrAnnotations(t *testing.T) {
	e := newButtonEnv(t)

	card := e.failureOverview().Apps[0]
	if len(card.Runs) != 2 {
		t.Fatalf("card: %+v", card)
	}
	for _, run := range card.Runs {
		if run.Failure != nil {
			t.Errorf("run %d has a failure: %+v", run.ID, run.Failure)
		}
	}
	if e.fake.saw("/jobs") || e.fake.saw("annotations") {
		t.Errorf("extra calls for runs that did not fail: %v", e.fake.requested)
	}
}

func TestAFailingJobsCallPutsTheErrorOnTheRunAndNotOnTheCard(t *testing.T) {
	e := newButtonEnv(t)
	e.fake.mu.Lock()
	e.fake.failRun2, e.fake.jobsStatus = true, http.StatusInternalServerError
	e.fake.mu.Unlock()

	// The card still answers 200 (failureOverview checks it), with its runs.
	card := e.failureOverview().Apps[0]
	if card.Error != "" || len(card.Runs) != 2 {
		t.Fatalf("card: %+v", card)
	}
	f := card.Runs[1].Failure
	if f == nil || !strings.Contains(f.Error, "HTTP 500") || len(f.Jobs) != 0 || f.Message != "" {
		t.Errorf("failure: %+v", f)
	}

	// The App page lists the same runs, and its failed one (run 1) has the same kind of answer.
	rec := e.a.do("GET", "/api/apps/1/runs", e.viewer, nil)
	want(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"failure":{"jobs":[]`) {
		t.Errorf("app page: %s", rec.Body.String())
	}
}

func TestAnAppPageRunThatFailedHasItsFailure(t *testing.T) {
	e := newButtonEnv(t)

	rec := e.a.do("GET", "/api/apps/1/runs", e.viewer, nil)
	want(t, rec, http.StatusOK)
	var page struct {
		Runs []struct {
			ID      int `json:"id"`
			Failure *struct {
				FailedJob string `json:"failed_job"`
				Message   string `json:"message"`
			} `json:"failure"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Runs) != 3 {
		t.Fatalf("app page: %s (%v)", rec.Body.String(), err)
	}
	for _, run := range page.Runs {
		failed := run.ID == 1 // the only one that ended in failure
		if failed != (run.Failure != nil) {
			t.Errorf("run %d: failure %+v", run.ID, run.Failure)
		}
		if failed && (run.Failure.FailedJob != "build" || run.Failure.Message != "undefined: foo") {
			t.Errorf("run 1: %+v", run.Failure)
		}
	}
}
