package github

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Repo is the little of a repository this tool needs.
type Repo struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
}

// Workflow is one workflow of a repository, for the filter on the App page and
// the button editor. Path is ".github/workflows/deploy.yml": a button keeps
// only the file name.
type Workflow struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// Run is one workflow run. The json names are GitHub's, and they are also the
// names of the answer the page reads. Conclusion is "" while the run has not
// finished.
type Run struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"` // the workflow's name
	DisplayTitle string `json:"display_title"`
	WorkflowID   int64  `json:"workflow_id"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	RunAttempt   int    `json:"run_attempt"` // a re-run keeps the id and raises this
	HeadBranch   string `json:"head_branch"`
	HeadSHA      string `json:"head_sha"`
	Event        string `json:"event"`
	HTMLURL      string `json:"html_url"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// repoPath is "/repos/<owner>/<repo>" with both parts escaped: input is never
// pasted into an address as it is.
func repoPath(owner, repo string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

// githubLink keeps only addresses on github.com: the page makes them links,
// and a link taken from an answer must not lead anywhere else.
func githubLink(u string) string {
	if strings.HasPrefix(u, "https://github.com/") {
		return u
	}
	return ""
}

// GetRepo reads the repository, to learn it is reachable and which branch is
// the default.
func (c *Client) GetRepo(account, owner, repo string) (Repo, error) {
	body, err := c.Get(account, repoPath(owner, repo))
	if err != nil {
		return Repo{}, err
	}
	var r Repo
	if err := json.Unmarshal(body, &r); err != nil {
		return Repo{}, fmt.Errorf("read GitHub's answer about the repository: %w", err)
	}
	return r, nil
}

// Workflows lists the repository's workflows.
func (c *Client) Workflows(account, owner, repo string) ([]Workflow, error) {
	body, err := c.Get(account, repoPath(owner, repo)+"/actions/workflows?per_page=100")
	if err != nil {
		return nil, err
	}
	var answer struct {
		Workflows []Workflow `json:"workflows"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("read GitHub's list of workflows: %w", err)
	}
	return answer.Workflows, nil
}

// readRuns parses a list of runs and drops links that do not point at github.com.
func readRuns(body []byte) ([]Run, error) {
	var answer struct {
		WorkflowRuns []Run `json:"workflow_runs"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("read GitHub's list of runs: %w", err)
	}
	for i := range answer.WorkflowRuns {
		answer.WorkflowRuns[i].HTMLURL = githubLink(answer.WorkflowRuns[i].HTMLURL)
	}
	return answer.WorkflowRuns, nil
}

// GetRun reads one run, for the live status of a button's last press. maxAge is
// how old an answer from memory may be (see GetFresh): the card asks every 3 s
// while the run is not finished.
func (c *Client) GetRun(account, owner, repo string, id int64, maxAge time.Duration) (Run, error) {
	body, err := c.GetFresh(account, repoPath(owner, repo)+"/actions/runs/"+strconv.FormatInt(id, 10), maxAge)
	if err != nil {
		return Run{}, err
	}
	var run Run
	if err := json.Unmarshal(body, &run); err != nil {
		return Run{}, fmt.Errorf("read GitHub's answer about the run: %w", err)
	}
	run.HTMLURL = githubLink(run.HTMLURL)
	return run, nil
}

// LatestPerWorkflow returns the newest run of each workflow on one branch
// (normally the default branch), newest workflow first. It reads the last 30
// runs of the branch and keeps the first one seen per workflow: GitHub lists
// the newest first.
func (c *Client) LatestPerWorkflow(account, owner, repo, branch string) ([]Run, error) {
	body, err := c.Get(account, repoPath(owner, repo)+"/actions/runs?per_page=30&branch="+url.QueryEscape(branch))
	if err != nil {
		return nil, err
	}
	runs, err := readRuns(body)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	latest := []Run{}
	for _, r := range runs {
		if seen[r.WorkflowID] {
			continue
		}
		seen[r.WorkflowID] = true
		latest = append(latest, r)
	}
	return latest, nil
}

// Runs returns the last n runs of a repository, optionally of one workflow
// (workflowID 0 means all) and one branch ("" means all).
func (c *Client) Runs(account, owner, repo string, workflowID int64, branch string, n int) ([]Run, error) {
	path := repoPath(owner, repo) + "/actions/runs"
	if workflowID != 0 {
		path = repoPath(owner, repo) + "/actions/workflows/" + strconv.FormatInt(workflowID, 10) + "/runs"
	}
	path += "?per_page=" + strconv.Itoa(n)
	if branch != "" {
		path += "&branch=" + url.QueryEscape(branch)
	}
	body, err := c.Get(account, path)
	if err != nil {
		return nil, err
	}
	return readRuns(body)
}
