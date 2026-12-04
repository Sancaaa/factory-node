package web

import (
	"log/slog"
	"sync"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// Why a run failed, on the card, the App page and a button's last press (FN7).
// Every place that sends a run goes through runViewOf, so the rule "only a
// finished, failed run asks GitHub for more" lives here and nowhere else.

// runView is a run as the pages get it: GitHub's fields, and for a run that
// failed, the why.
type runView struct {
	github.Run
	Failure *failureView `json:"failure,omitempty"`
}

// failureView is a github.Failure plus, when GitHub could not be asked, why.
// It never fails the card or the page: the words go in Error.
type failureView struct {
	github.Failure
	Error string `json:"error"`
}

// runViewOf is the run, with its failure when it has one. Any other run (a
// success, a run in progress, a cancelled one) costs no call at all.
func (s *Server) runViewOf(app store.App, run github.Run) runView {
	view := runView{Run: run}
	if run.Status != "completed" || (run.Conclusion != "failure" && run.Conclusion != "timed_out") {
		return view
	}
	f, err := s.gh.RunFailure(app.Owner, app.Owner, app.Repo, run.ID, run.RunAttempt)
	failure := &failureView{Failure: f}
	if failure.Jobs == nil {
		failure.Jobs = []github.Job{}
	}
	if err != nil {
		if isGitHubError(err) {
			failure.Error = err.Error()
		} else {
			slog.Error("read why a run failed", "repo", app.Owner+"/"+app.Repo, "run", run.ID, "err", err)
			failure.Error = "GitHub's answer could not be read."
		}
	}
	view.Failure = failure
	return view
}

// runViews does runViewOf for a list. The failed runs are asked at the same
// time, so an App page with several of them waits for one answer, not several.
func (s *Server) runViews(app store.App, runs []github.Run) []runView {
	views := make([]runView, len(runs))
	var wg sync.WaitGroup
	for i, run := range runs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			views[i] = s.runViewOf(app, run)
		}()
	}
	wg.Wait()
	return views
}
