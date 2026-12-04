package web

import (
	"cmp"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// Where each version is, and the trail of a commit (FN8). Both come from one
// read of the last 100 runs of the repository, so there is no new kind of call.
// The environment of a deploy is read from the run's title, which the app's
// deploy workflow fixes with `run-name:` (docs/conventions.md). The functions
// here take plain runs and releases and return the views; the handlers at the
// bottom only fetch and call them.

const (
	// versionRunsRead is how many runs are looked at. An environment whose last
	// successful deploy is older than that does not show.
	versionRunsRead = 100
	// trailCommits is how many commits the trail lists.
	trailCommits = 10
)

// parseDeploy reads a run's title (display_title). A deploy run starts with the
// word "deploy" in any case. It is known when the next two words are an
// environment ("staging") and a version ("v1.0.4"); whatever follows (the
// request_id) is not read. Anything else that starts with "deploy" is unknown:
// the environment is never guessed.
func parseDeploy(displayTitle string) (env, version string, isDeploy, known bool) {
	words := strings.Fields(displayTitle)
	if len(words) == 0 || !strings.EqualFold(words[0], "deploy") {
		return "", "", false, false
	}
	if len(words) < 3 || !goodEnvironment(words[1]) || !goodVersion(words[2]) {
		return "", "", true, false
	}
	return words[1], words[2], true, true
}

// goodEnvironment is ^[a-z0-9][a-z0-9-]{0,31}$.
func goodEnvironment(s string) bool {
	if len(s) < 1 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetterOrDigit := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !isLetterOrDigit && !(c == '-' && i > 0) {
			return false
		}
	}
	return true
}

// goodVersion is ^v?[0-9]+\.[0-9]+\.[0-9]+$.
func goodVersion(s string) bool {
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}

// goodSHA is a full commit id: 40 lower-case hex characters, as GitHub writes it.
func goodSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// environmentView is the last successful deploy of one environment. Commit is
// "" when the run's sha is not a full commit id. Behind is nil when the version
// is not among the releases that were read, rather than a guess.
type environmentView struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Short     string `json:"short"`
	CommitURL string `json:"commit_url"`
	RunURL    string `json:"run_url"`
	RanAt     string `json:"ran_at"`
	Behind    *int   `json:"behind,omitempty"`
}

// stepView is one run of a commit, as a step of its trail.
type stepView struct {
	Label      string `json:"label"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	RunURL     string `json:"run_url"`
}

// trailRow is one commit and the runs it went through, oldest first.
type trailRow struct {
	SHA   string     `json:"sha"`
	Short string     `json:"short"`
	URL   string     `json:"url"`
	Steps []stepView `json:"steps"`
}

// versionsView is the answer of /api/apps/{id}/versions. LatestRelease is ""
// when there is no release.
type versionsView struct {
	LatestRelease  string            `json:"latest_release"`
	Environments   []environmentView `json:"environments"`
	UnknownDeploys int               `json:"unknown_deploys"`
	Trail          []trailRow        `json:"trail"`
}

// newer says whether run a was created after run b. GitHub writes created_at as
// UTC ISO 8601, which sorts as text. At the same second the earlier one in
// GitHub's list (the newer, by its order) is not beaten.
func newer(a, b github.Run) bool {
	return a.CreatedAt > b.CreatedAt
}

// commitLink is the commit's page on GitHub. repoLink is repoURL(app), already
// escaped; the sha was checked as hex.
func commitLink(repoLink, sha string) string {
	return repoLink + "/commit/" + sha
}

// environmentsOf finds, for each known environment, its newest successful
// deploy among the runs, sorted by environment name. releases are newest first.
func environmentsOf(runs []github.Run, releases []github.Release, repoLink string) []environmentView {
	best := map[string]github.Run{}
	for _, run := range runs {
		env, _, isDeploy, known := parseDeploy(run.DisplayTitle)
		if !isDeploy || !known || run.Status != "completed" || run.Conclusion != "success" {
			continue
		}
		if old, seen := best[env]; seen && !newer(run, old) {
			continue
		}
		best[env] = run
	}

	views := []environmentView{}
	for env, run := range best {
		_, version, _, _ := parseDeploy(run.DisplayTitle)
		view := environmentView{Name: env, Version: version, RunURL: run.HTMLURL, RanAt: run.CreatedAt}
		if goodSHA(run.HeadSHA) {
			view.Commit, view.Short, view.CommitURL = run.HeadSHA, run.HeadSHA[:7], commitLink(repoLink, run.HeadSHA)
		}
		for i, release := range releases {
			if strings.TrimPrefix(release.Tag, "v") == strings.TrimPrefix(version, "v") {
				behind := i
				view.Behind = &behind
				break
			}
		}
		views = append(views, view)
	}
	slices.SortFunc(views, func(a, b environmentView) int { return cmp.Compare(a.Name, b.Name) })
	return views
}

// unknownDeploys counts the deploy runs whose environment could not be read.
func unknownDeploys(runs []github.Run) int {
	n := 0
	for _, run := range runs {
		if _, _, isDeploy, known := parseDeploy(run.DisplayTitle); isDeploy && !known {
			n++
		}
	}
	return n
}

// stepLabel names a run in the trail: a deploy by its environment, any other
// run by its workflow.
func stepLabel(run github.Run) string {
	env, _, isDeploy, known := parseDeploy(run.DisplayTitle)
	switch {
	case isDeploy && known:
		return "deploy " + env
	case isDeploy:
		return "deploy (unknown environment)"
	case run.Name != "":
		return run.Name
	}
	return "workflow"
}

// trailOf groups the runs of the default branch by commit, keeps the 10 commits
// whose newest run is newest (newest commit first), and lists the steps of each
// in pipeline order. A label that ran twice on a commit (a re-dispatch) shows
// only its newest run.
func trailOf(runs []github.Run, defaultBranch, repoLink string) []trailRow {
	byCommit := map[string][]github.Run{}
	order := []string{} // the commits in the order they were first seen
	for _, run := range runs {
		if defaultBranch == "" || run.HeadBranch != defaultBranch || !goodSHA(run.HeadSHA) {
			continue
		}
		if _, seen := byCommit[run.HeadSHA]; !seen {
			order = append(order, run.HeadSHA)
		}
		byCommit[run.HeadSHA] = append(byCommit[run.HeadSHA], run)
	}

	// Each group, newest run first (a stable sort keeps GitHub's order for runs
	// created in the same second).
	for _, group := range byCommit {
		slices.SortStableFunc(group, func(a, b github.Run) int { return cmp.Compare(b.CreatedAt, a.CreatedAt) })
	}
	// The commits, the one with the newest run first.
	slices.SortStableFunc(order, func(a, b string) int {
		return cmp.Compare(byCommit[b][0].CreatedAt, byCommit[a][0].CreatedAt)
	})
	if len(order) > trailCommits {
		order = order[:trailCommits]
	}

	rows := []trailRow{}
	for _, sha := range order {
		seen := map[string]bool{}
		steps := []stepView{}
		for _, run := range byCommit[sha] { // newest first: the first of a label is its newest
			label := stepLabel(run)
			if seen[label] {
				continue
			}
			seen[label] = true
			steps = append(steps, stepView{Label: label, Status: run.Status, Conclusion: run.Conclusion, RunURL: run.HTMLURL})
		}
		slices.Reverse(steps) // oldest first: the order of the pipeline
		rows = append(rows, trailRow{SHA: sha, Short: sha[:7], URL: commitLink(repoLink, sha), Steps: steps})
	}
	return rows
}

// versionsOf is the whole answer, from plain runs and releases.
func versionsOf(runs []github.Run, releases []github.Release, defaultBranch, repoLink string) versionsView {
	view := versionsView{
		Environments:   environmentsOf(runs, releases, repoLink),
		UnknownDeploys: unknownDeploys(runs),
		Trail:          trailOf(runs, defaultBranch, repoLink),
	}
	if len(releases) > 0 {
		view.LatestRelease = releases[0].Tag
	}
	return view
}

// appVersions is the "Where it runs" and "Commit trail" sections of the App page.
func (s *Server) appVersions(w http.ResponseWriter, r *http.Request, me store.User) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	repo, err := s.gh.GetRepo(app.Owner, app.Owner, app.Repo)
	if err != nil {
		githubFailure(w, "read the repository "+app.Owner+"/"+app.Repo, err)
		return
	}
	runs, err := s.gh.Runs(app.Owner, app.Owner, app.Repo, 0, "", versionRunsRead)
	if err != nil {
		githubFailure(w, "read the runs of "+app.Owner+"/"+app.Repo, err)
		return
	}
	// Releases that cannot be read do not fail the page (the Releases section
	// says why): the versions show without "N behind".
	releases, releasesError := s.releasesOf(app)

	view := versionsOf(runs, releases, repo.DefaultBranch, repoURL(app))
	writeJSON(w, http.StatusOK, map[string]any{
		"latest_release":  view.LatestRelease,
		"environments":    view.Environments,
		"unknown_deploys": view.UnknownDeploys,
		"trail":           view.Trail,
		"releases_error":  releasesError,
	})
}

// cardEnvironments is the environments line of a card. A run list that cannot
// be read gives no line and never fails the card.
func (s *Server) cardEnvironments(app store.App, releases []github.Release) []environmentView {
	runs, err := s.gh.Runs(app.Owner, app.Owner, app.Repo, 0, "", versionRunsRead)
	if err != nil {
		if !isGitHubError(err) {
			slog.Error("read the runs for the environments of "+app.Owner+"/"+app.Repo, "err", err)
		}
		return []environmentView{}
	}
	return environmentsOf(runs, releases, repoURL(app))
}
