package web

import (
	"log/slog"
	"strconv"
	"strings"
	"time"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// Following the runs that buttons start: finding the run a press led to (a
// goroutine per press), and the live status of a button's last run for the
// cards and the App page.

const (
	// The roadmap's numbers: look every 3 s, for up to 2 minutes.
	defaultPollEvery = 3 * time.Second
	defaultFindFor   = 2 * time.Minute

	// shortFresh is how old an answer from memory may be when following a run:
	// less than the 3 s between two looks, so each look reaches GitHub (as a
	// cheap 304 when nothing changed). The rest of the tool keeps 10 s.
	shortFresh = 2 * time.Second

	// refreshRunning is how often the browser asks again while a button's run is
	// not finished (roadmap: 3 s).
	refreshRunning = 3
)

// dispatchView is a button's last press, with the live status of its run once
// the run is found.
type dispatchView struct {
	store.Dispatch
	Run      *runView `json:"run"`       // nil until found, and when GitHub could not be read
	RunError string   `json:"run_error"` // why Run is nil, when it was tried
}

// buttonView is a button as the cards and the App page show it. CanPress only
// tells the browser what to offer: the server decides again when it is pressed.
type buttonView struct {
	store.Button
	CanPress bool          `json:"can_press"`
	Last     *dispatchView `json:"last"` // nil when it was never pressed
}

// buttonViews lists an app's buttons with their last press. The run's status is
// read from GitHub for a press whose run was found.
func (s *Server) buttonViews(me store.User, app store.App) []buttonView {
	buttons, err := store.ListButtons(s.db, app.ID)
	if err != nil {
		slog.Error("list the buttons of "+app.Owner+"/"+app.Repo, "err", err)
		return []buttonView{}
	}
	last, err := store.LastDispatches(s.db, app.ID)
	if err != nil {
		slog.Error("read the last presses of "+app.Owner+"/"+app.Repo, "err", err)
		last = map[int64]store.Dispatch{}
	}

	views := make([]buttonView, 0, len(buttons))
	for _, b := range buttons {
		view := buttonView{Button: b, CanPress: canPress(me, b)}
		if d, ok := last[b.ID]; ok {
			dv := &dispatchView{Dispatch: d}
			if d.State == store.DispatchFound && d.RunID != 0 {
				run, err := s.gh.GetRun(app.Owner, app.Owner, app.Repo, d.RunID, shortFresh)
				switch {
				case err == nil:
					rv := s.runViewOf(app, run)
					dv.Run = &rv
				case isGitHubError(err):
					dv.RunError = err.Error()
				default:
					slog.Error("read the run of a button", "err", err)
					dv.RunError = "GitHub's answer could not be read."
				}
			}
			view.Last = dv
		}
		views = append(views, view)
	}
	return views
}

// anyActive reports whether a press is still being followed, or its run has not
// finished: then the page asks again every few seconds.
func anyActive(views []buttonView) bool {
	for _, v := range views {
		if v.Last == nil {
			continue
		}
		if v.Last.State == store.DispatchSent {
			return true
		}
		if v.Last.Run != nil && v.Last.Run.Status != "completed" {
			return true
		}
	}
	return false
}

// refreshWhile is the interval the page is told to use. A run in progress makes
// it 3 s, but a nearly used-up rate limit (60 s) wins: that protection matters
// more than a faster picture.
func (s *Server) refreshWhile(active bool) int {
	seconds := s.refreshSeconds()
	if active && seconds == refreshNormal {
		return refreshRunning
	}
	return seconds
}

// findRun looks for the run a press started: every pollEvery for up to findFor,
// at the runs of the workflow started by workflow_dispatch since a minute
// before the press, and keeps the one whose title holds the request_id (the
// workflow's run-name: uses inputs.request_id, docs/conventions.md). One
// goroutine per press, no queue, nothing shared but the database.
func (s *Server) findRun(app store.App, workflow, target string, d store.Dispatch, ip string) {
	who := store.User{ID: d.UserID, Username: d.Username}
	// A minute of slack: GitHub's clock and ours do not agree to the second.
	since := time.Unix(d.CreatedAt, 0).Add(-time.Minute)
	deadline := time.Now().Add(s.findFor)

	var lastErr error
	for {
		runs, err := s.gh.DispatchRuns(app.Owner, app.Owner, app.Repo, workflow, since, shortFresh)
		lastErr = err
		for _, run := range runs {
			if strings.Contains(run.DisplayTitle, d.RequestID) {
				s.runFound(d, run, target, who, ip)
				return
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(s.pollEvery)
	}

	message := "The run was not found: does the workflow's run-name use inputs.request_id?"
	if lastErr != nil {
		if isGitHubError(lastErr) {
			message += " The last answer from GitHub was: " + lastErr.Error()
		} else {
			slog.Error("look for the run of a button", "err", lastErr)
		}
	}
	if err := store.FinishDispatch(s.db, d.ID, store.DispatchNotFound, 0, "", message); err != nil {
		slog.Error("record that a run was not found", "err", err)
		return
	}
	s.recordFrom(ip, who, "button.run", target, store.ResultFailed, "request_id "+d.RequestID+": "+message)
}

// runFound records the run a press led to, in the dispatch and in History.
func (s *Server) runFound(d store.Dispatch, run github.Run, target string, who store.User, ip string) {
	if err := store.FinishDispatch(s.db, d.ID, store.DispatchFound, run.ID, run.HTMLURL, ""); err != nil {
		slog.Error("record the run of a button", "err", err)
		return
	}
	detail := "request_id " + d.RequestID + " is run " + strconv.FormatInt(run.ID, 10)
	if run.HTMLURL != "" { // only a github.com link is kept (readRuns)
		detail += " " + run.HTMLURL
	}
	s.recordFrom(ip, who, "button.run", target, store.ResultOK, detail)
}

// expireLeftoverDispatches runs when the server starts. A dispatch still marked
// "dispatched" had a goroutine following it, and that goroutine died with the
// old process: nobody is looking for its run any more, so it must not stay
// "dispatched" for ever (it would show as running, and block the button).
func (s *Server) expireLeftoverDispatches() {
	n, err := store.ExpireDispatches(s.db, s.now().Unix()+1,
		"The tool was restarted before the run was found. Look at the app's runs on GitHub.")
	if err != nil {
		slog.Error("expire old dispatches", "err", err)
		return
	}
	if n > 0 {
		slog.Info("dispatches whose run was not found before the restart", "count", n)
	}
}
