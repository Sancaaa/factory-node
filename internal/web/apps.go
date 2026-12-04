package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// Apps: adding, renaming and removing them is for admins (ActionManageGitHub);
// looking at them and their runs is for everybody (ActionView). Nothing about
// a repository is kept in the database: runs, workflows and the default branch
// are read through the GitHub client every time, and its memory cache keeps the
// calls few.

const (
	// refreshNormal is how often the page asks again while somebody looks.
	refreshNormal = 10
	// refreshSlow is used when an account has under a tenth of its rate limit left.
	refreshSlow = 60
	// appRunsShown is how many runs the App page lists.
	appRunsShown = 20
	// maxPosition keeps the display position a sane number.
	maxPosition = 9999
)

// refreshSeconds is the interval the page is told to use.
func (s *Server) refreshSeconds() int {
	if s.gh.LowRate() {
		return refreshSlow
	}
	return refreshNormal
}

// repoURL is the repository's page on GitHub, built from names that were
// checked when the app was added (and are escaped anyway).
func repoURL(app store.App) string {
	return "https://github.com/" + url.PathEscape(app.Owner) + "/" + url.PathEscape(app.Repo)
}

// appInfo is the part of an app every page needs.
type appInfo struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
	URL   string `json:"url"`
}

func infoOf(app store.App) appInfo {
	return appInfo{ID: app.ID, Name: app.Name, Owner: app.Owner, Repo: app.Repo, URL: repoURL(app)}
}

// appCard is one app on the Overview.
type appCard struct {
	appInfo
	DefaultBranch string       `json:"default_branch"`
	Runs          []runView    `json:"runs"`
	Buttons       []buttonView `json:"buttons"`
	Error         string       `json:"error"` // why GitHub could not be read; "" when it could
	// The newest published release (FN4), without its notes: the card has no room
	// for them. nil when there is none or it could not be read.
	Release      *github.Release `json:"release"`
	ReleaseError string          `json:"release_error"`
	// Where each version runs (FN8), for the card's one line. Empty when there
	// is no successful deploy among the last 100 runs, or they could not be read.
	Environments []environmentView `json:"environments"`
}

// listApps is the Overview: for each app, the latest run of each workflow on
// the default branch. The apps are read from GitHub at the same time, so a
// slow repository does not make the others wait for it. A repository that
// cannot be read shows its error on its own card and does not fail the page.
func (s *Server) listApps(w http.ResponseWriter, r *http.Request, me store.User) {
	apps, err := store.ListApps(s.db)
	if err != nil {
		serverError(w, "list apps", err)
		return
	}

	cards := make([]appCard, len(apps))
	var wg sync.WaitGroup
	for i, app := range apps {
		cards[i] = appCard{appInfo: infoOf(app), Runs: []runView{}, Buttons: []buttonView{}, Environments: []environmentView{}}
		wg.Add(1)
		go func() {
			defer wg.Done()
			// The buttons come first and apart from the rest: a repository GitHub
			// cannot read still shows its buttons and the last presses.
			cards[i].Buttons = s.buttonViews(me, app)
			releases, releaseError := s.releasesOf(app)
			if len(releases) > 0 {
				latest := releases[0]
				latest.Notes = ""
				cards[i].Release = &latest
			}
			cards[i].ReleaseError = releaseError
			cards[i].Environments = s.cardEnvironments(app, releases)
			repo, err := s.gh.GetRepo(app.Owner, app.Owner, app.Repo)
			if err == nil {
				cards[i].DefaultBranch = repo.DefaultBranch
				var runs []github.Run
				runs, err = s.gh.LatestPerWorkflow(app.Owner, app.Owner, app.Repo, repo.DefaultBranch)
				if err == nil {
					// A failed run also carries why (failures.go); that never fails the card.
					cards[i].Runs = s.runViews(app, runs)
				}
			}
			if err == nil {
				return
			}
			if isGitHubError(err) {
				cards[i].Error = err.Error()
				return
			}
			// Our own problem (an answer we could not read): the card gets a
			// short sentence, the log gets the detail.
			slog.Error("read the runs of "+app.Owner+"/"+app.Repo, "err", err)
			cards[i].Error = "GitHub's answer could not be read."
		}()
	}
	wg.Wait()

	active := false
	for _, card := range cards {
		active = active || anyActive(card.Buttons)
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": cards, "refresh_seconds": s.refreshWhile(active)})
}

// loadApp finds the app a route is about, from its {id}.
func (s *Server) loadApp(w http.ResponseWriter, r *http.Request) (store.App, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "There is no such app.")
		return store.App{}, false
	}
	app, err := store.GetApp(s.db, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "There is no such app.")
		return store.App{}, false
	}
	if err != nil {
		serverError(w, "read the app", err)
		return store.App{}, false
	}
	return app, true
}

// goodBranch accepts what could be a branch name: not empty is checked by the
// caller. The text goes into an address escaped, so this is only to refuse
// nonsense early.
func goodBranch(branch string) bool {
	if len(branch) > 255 {
		return false
	}
	for _, c := range branch {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

// appRuns is the App page: the last 20 runs of the repository, narrowed by
// ?workflow=<id> and ?branch=<name> (both optional), and the list of workflows
// for the filter.
func (s *Server) appRuns(w http.ResponseWriter, r *http.Request, me store.User) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}

	var workflow int64
	if text := r.URL.Query().Get("workflow"); text != "" {
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil || id < 1 {
			writeError(w, http.StatusBadRequest, "The workflow must be a number.")
			return
		}
		workflow = id
	}
	branch := strings.TrimSpace(r.URL.Query().Get("branch"))
	if !goodBranch(branch) {
		writeError(w, http.StatusBadRequest, "That is not a branch name.")
		return
	}

	runs, err := s.gh.Runs(app.Owner, app.Owner, app.Repo, workflow, branch, appRunsShown)
	if err != nil {
		githubFailure(w, "read the runs of "+app.Owner+"/"+app.Repo, err)
		return
	}
	workflows, err := s.gh.Workflows(app.Owner, app.Owner, app.Repo)
	if err != nil {
		githubFailure(w, "read the workflows of "+app.Owner+"/"+app.Repo, err)
		return
	}
	if runs == nil {
		runs = []github.Run{}
	}
	if workflows == nil {
		workflows = []github.Workflow{}
	}
	buttons := s.buttonViews(me, app)
	releases, releaseError := s.releasesOf(app)
	writeJSON(w, http.StatusOK, map[string]any{
		"app":             infoOf(app),
		"workflows":       workflows,
		"runs":            s.runViews(app, runs),
		"buttons":         buttons,
		"releases":        releases,
		"releases_error":  releaseError,
		"refresh_seconds": s.refreshWhile(anyActive(buttons)),
	})
}

// failAppChange answers an app change that did not happen, and writes it to
// History.
func (s *Server) failAppChange(w http.ResponseWriter, r *http.Request, me store.User, action, target, result string, status int, message string) {
	s.record(r, me, action, target, result, message)
	writeError(w, status, message)
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request, me store.User) {
	var req struct {
		Repo     string `json:"repo"`
		Name     string `json:"name"`
		Position *int   `json:"position"`
	}
	if !readJSON(w, r, &req) {
		return
	}

	// "owner/repo", each part checked, so nothing odd reaches a GitHub address.
	owner, repo, found := strings.Cut(strings.TrimSpace(req.Repo), "/")
	if !found || !github.ValidLogin(owner) || !github.ValidRepo(repo) {
		s.failAppChange(w, r, me, "app.add", "app", store.ResultFailed, http.StatusBadRequest,
			"Write the repository as owner/repo, for example octocat/hello-world.")
		return
	}
	target := "app " + owner + "/" + repo

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = repo
	}
	name, err := store.CleanAppName(name)
	if err != nil {
		s.failAppChange(w, r, me, "app.add", target, store.ResultFailed, http.StatusBadRequest, err.Error())
		return
	}
	if req.Position != nil && (*req.Position < 0 || *req.Position > maxPosition) {
		s.failAppChange(w, r, me, "app.add", target, store.ResultFailed, http.StatusBadRequest,
			fmt.Sprintf("The position is a number from 0 to %d.", maxPosition))
		return
	}

	// The owner picks the token (OD-28): no account with that login, no app.
	account, err := store.GetAccountByLogin(s.db, owner)
	if errors.Is(err, store.ErrNotFound) {
		s.failAppChange(w, r, me, "app.add", target, store.ResultRefused, http.StatusConflict,
			"Add the GitHub account "+owner+" first.")
		return
	}
	if err != nil {
		serverError(w, "look up the account", err)
		return
	}

	// Ask GitHub now, so a typo or a token that cannot see the repository is
	// said here, not on a card later.
	if _, err := s.gh.GetRepo(account.Login, account.Login, repo); err != nil {
		if !isGitHubError(err) {
			s.record(r, me, "app.add", target, store.ResultFailed, "an internal error")
			serverError(w, "check the repository", err)
			return
		}
		s.failAppChange(w, r, me, "app.add", target, store.ResultRefused, http.StatusConflict,
			"The repository "+account.Login+"/"+repo+" cannot be used: "+err.Error())
		return
	}

	position := 0
	if req.Position != nil {
		position = *req.Position
	} else if position, err = store.NextAppPosition(s.db); err != nil {
		serverError(w, "find the next position", err)
		return
	}
	app, err := store.CreateApp(s.db, name, account.Login, repo, position)
	if err != nil {
		s.record(r, me, "app.add", target, store.ResultFailed, "an internal error")
		serverError(w, "add the app", err)
		return
	}
	s.record(r, me, "app.add", target, store.ResultOK, "named "+app.Name)
	writeJSON(w, http.StatusCreated, app)
}

// updateApp changes an app's name and position, and nothing else.
func (s *Server) updateApp(w http.ResponseWriter, r *http.Request, me store.User) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	var req struct {
		Name     string `json:"name"`
		Position *int   `json:"position"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	target := "app " + app.Owner + "/" + app.Repo

	name := app.Name
	if strings.TrimSpace(req.Name) != "" {
		name = req.Name
	}
	position := app.Position
	if req.Position != nil {
		position = *req.Position
	}
	if position < 0 || position > maxPosition {
		s.failAppChange(w, r, me, "app.change", target, store.ResultFailed, http.StatusBadRequest,
			fmt.Sprintf("The position is a number from 0 to %d.", maxPosition))
		return
	}

	if err := store.UpdateApp(s.db, app.ID, name, position); err != nil {
		if errors.Is(err, store.ErrInvalidAppName) {
			s.failAppChange(w, r, me, "app.change", target, store.ResultFailed, http.StatusBadRequest, err.Error())
			return
		}
		s.record(r, me, "app.change", target, store.ResultFailed, "an internal error")
		serverError(w, "change the app", err)
		return
	}
	s.record(r, me, "app.change", target, store.ResultOK,
		fmt.Sprintf("name %q → %q, position %d → %d", app.Name, strings.TrimSpace(name), app.Position, position))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request, me store.User) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	target := "app " + app.Owner + "/" + app.Repo
	if err := store.DeleteApp(s.db, app.ID); err != nil {
		s.record(r, me, "app.remove", target, store.ResultFailed, "an internal error")
		serverError(w, "remove the app", err)
		return
	}
	s.record(r, me, "app.remove", target, store.ResultOK, "named "+app.Name)
	w.WriteHeader(http.StatusNoContent)
}
