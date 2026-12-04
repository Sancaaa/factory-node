package web

import (
	"log/slog"
	"net/http"
	"strings"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// Compliance (FN9): which workflows of the shared pipelines repository (OD-29)
// each app calls, and at which version. The tool finds the calls with a plain
// text match on each workflow file of the app, with no YAML parser (roadmap,
// "Code layout"). The format it looks for is in docs/conventions.md, "Calling
// pipelines". Reading is not a change, so nothing is written to History; the
// page is ActionView, and it is read when opened, with no timer.

const (
	pipelinesOwner, pipelinesRepo = "Sancaaa", "pipelines"
	// securityWorkflow is the standard scan every app is expected to call.
	securityWorkflow = "security.yml"
	// workflowsDir is where GitHub keeps workflow files.
	workflowsDir = ".github/workflows/"
	// maxCallTag cuts the comment after the pin: it is free text, for display.
	maxCallTag = 60
)

// pipelineCall is one `uses:` line that calls the pipelines repository.
type pipelineCall struct {
	File   string `json:"file"`   // the pipeline workflow, such as security.yml
	Ref    string `json:"ref"`    // what follows the @: a commit sha, or a tag or branch
	Tag    string `json:"tag"`    // the comment after the line, for display only
	Pinned bool   `json:"pinned"` // the ref is a full commit sha (a tag can be moved)

	// Filled in by the page, not by pipelineCalls.
	Workflow  string `json:"workflow"`   // the app's workflow file that has the line
	State     string `json:"state"`      // current, behind, not-pinned, or pinned (latest unknown)
	LatestTag string `json:"latest_tag"` // the newest release, when State is behind
}

// pipelineCalls reads a workflow file's text and returns the calls to the
// pipelines repository, in the order they appear. A line counts when, after
// trimming spaces and an optional "- ", it starts with `uses:` and the value
// (up to a " #" comment) is Sancaaa/pipelines/.github/workflows/<file>@<ref>.
// The owner and repository are compared without regard to case. Text from a
// workflow file is data: it is only compared and shown, never run.
func pipelineCalls(fileText string) []pipelineCall {
	prefix := pipelinesOwner + "/" + pipelinesRepo + "/" + workflowsDir
	calls := []pipelineCall{}
	for _, line := range strings.Split(fileText, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSpace(strings.TrimPrefix(line, "- "))
		value, ok := strings.CutPrefix(line, "uses:")
		if !ok {
			continue
		}
		value, comment, _ := strings.Cut(value, " #")
		value = strings.TrimSpace(value)
		// One pair of quotes around the value is allowed.
		if n := len(value); n >= 2 && (value[0] == '"' || value[0] == '\'') && value[n-1] == value[0] {
			value = value[1 : n-1]
		}
		if len(value) <= len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
			continue
		}
		file, ref, ok := strings.Cut(value[len(prefix):], "@")
		if !ok || ref == "" || len(ref) > 255 || strings.ContainsAny(ref, " \t") {
			continue
		}
		// A plain file name ending in .yml or .yaml, not a path.
		if cleaned, err := store.CleanWorkflowFile(file); err != nil || cleaned != file {
			continue
		}
		calls = append(calls, pipelineCall{
			File: file, Ref: ref, Tag: cutRunes(strings.TrimSpace(comment), maxCallTag), Pinned: goodSHA(ref),
		})
	}
	return calls
}

// cutRunes keeps the first n characters of text.
func cutRunes(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n])
	}
	return text
}

// latestPipelines is what one account's token reads of the newest release.
type latestPipelines struct {
	tag, sha string
	err      error
}

// readLatestPipelines asks for the newest pipelines release and the commit its
// tag points at. The repository is public, so any account's token can read it.
func (s *Server) readLatestPipelines(account string) latestPipelines {
	tag, err := s.gh.LatestReleaseTag(account, pipelinesOwner, pipelinesRepo)
	if err != nil {
		return latestPipelines{err: err}
	}
	sha, err := s.gh.CommitSHA(account, pipelinesOwner, pipelinesRepo, tag)
	if err != nil {
		return latestPipelines{err: err}
	}
	if !goodSHA(sha) {
		return latestPipelines{err: &github.Error{Message: "GitHub's answer about the commit of " + tag + " has no commit id."}}
	}
	return latestPipelines{tag: tag, sha: sha}
}

// complianceState judges one call. The sha decides, never the comment: a tag
// can be moved, and the comment is only what a person wrote.
func complianceState(call pipelineCall, latest latestPipelines) string {
	switch {
	case !call.Pinned:
		return "not-pinned"
	case latest.sha == "":
		return "pinned"
	case call.Ref == latest.sha:
		return "current"
	}
	return "behind"
}

// complianceRow is one app: the calls found in its workflows, and whether it is
// flagged. Error is why GitHub could not be read for this app ("" when it could).
type complianceRow struct {
	appInfo
	Calls   []pipelineCall `json:"calls"`
	Flagged bool           `json:"flagged"`
	Flag    string         `json:"flag"`
	Error   string         `json:"error"`
}

// errorText is a sentence for a page. A GitHub error already is one; anything
// else is ours, so it goes to the log and the page gets a short one.
func errorText(what string, err error) string {
	if isGitHubError(err) {
		return err.Error()
	}
	slog.Error(what, "err", err)
	return "GitHub's answer could not be read."
}

// complianceOf reads one app's workflow files from its default branch.
func (s *Server) complianceOf(app store.App, latest latestPipelines) complianceRow {
	row := complianceRow{appInfo: infoOf(app), Calls: []pipelineCall{}}
	what := " of " + app.Owner + "/" + app.Repo

	repo, err := s.gh.GetRepo(app.Owner, app.Owner, app.Repo)
	if err != nil {
		row.Error = errorText("read the repository"+what, err)
		return row
	}
	workflows, err := s.gh.Workflows(app.Owner, app.Owner, app.Repo)
	if err != nil {
		row.Error = errorText("list the workflows"+what, err)
		return row
	}
	for _, w := range workflows {
		file, ok := strings.CutPrefix(w.Path, workflowsDir)
		if !ok || file == "" || strings.Contains(file, "/") {
			continue
		}
		text, err := s.gh.WorkflowText(app.Owner, app.Owner, app.Repo, file, repo.DefaultBranch)
		if err != nil {
			row.Error = errorText("read the workflow "+file+what, err)
			row.Calls = []pipelineCall{}
			return row
		}
		for _, call := range pipelineCalls(text) {
			call.Workflow = workflowsDir + file
			call.State = complianceState(call, latest)
			if call.State == "behind" {
				call.LatestTag = latest.tag
			}
			row.Calls = append(row.Calls, call)
		}
	}

	row.Flagged = true
	row.Flag = "does not call the standard " + securityWorkflow
	for _, call := range row.Calls {
		if call.File == securityWorkflow {
			row.Flagged, row.Flag = false, ""
		}
	}
	return row
}

// compliance answers the Compliance page. One app's GitHub error is that app's
// row error, not the page's; an error reading the latest release is a message
// at the top, and the calls then show as pinned or not pinned only.
func (s *Server) compliance(w http.ResponseWriter, r *http.Request, me store.User) {
	apps, err := store.ListApps(s.db)
	if err != nil {
		serverError(w, "list apps", err)
		return
	}

	// The latest release is the same for everybody, but it is read with an app's
	// own account token, so it is asked once for each account.
	latestOf := map[string]latestPipelines{}
	var latestTag, latestError string

	rows := make([]complianceRow, 0, len(apps))
	for _, app := range apps {
		account := strings.ToLower(app.Owner)
		latest, seen := latestOf[account]
		if !seen {
			latest = s.readLatestPipelines(app.Owner)
			latestOf[account] = latest
			switch {
			case latest.err != nil && latestError == "":
				latestError = errorText("read the latest release of "+pipelinesOwner+"/"+pipelinesRepo, latest.err)
			case latest.err == nil && latestTag == "":
				latestTag = latest.tag
			}
		}
		rows = append(rows, s.complianceOf(app, latest))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pipelines":    pipelinesOwner + "/" + pipelinesRepo,
		"latest_tag":   latestTag,
		"latest_error": latestError,
		"apps":         rows,
	})
}
