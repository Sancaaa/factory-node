package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Why a run failed (FN7): the jobs of the run, and the first error line of the
// job that failed. Both are asked only for a run that finished badly. The error
// line comes from the job's check-run annotations; logs are never fetched.

const (
	// maxErrorLine is how much of the error line is kept.
	maxErrorLine = 300
	// maxFailures is how many runs the memory cache holds before it starts again.
	maxFailures = 500
	// annotationsRead is how many annotations are read for the failed job.
	annotationsRead = 50
)

// Job is one job of a run, for a chip on the page. The json names are the ones
// the page reads. URL is "" unless it is on github.com.
type Job struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"url"`
}

// Failure is what is known of why a run failed. Hint is set when the jobs are
// known but the error line cannot be read for lack of a token permission.
type Failure struct {
	Jobs      []Job  `json:"jobs"`
	FailedJob string `json:"failed_job"` // the first job that failed; "" when none did
	Message   string `json:"message"`    // its first error line; "" when there is none
	More      int    `json:"more"`       // other error lines GitHub has for that job
	Hint      string `json:"hint"`
}

// RunFailure reads the jobs of a run and, for the first job that failed, its
// first error line.
//
// A finished run never changes, so the answer is kept in memory. The attempt is
// part of the key: re-running the failed jobs keeps the run's id and raises its
// attempt, and the new attempt has other jobs. Only a complete answer is kept:
// one with a Hint, or an error, is asked again, so adding the permission to the
// token works without a restart.
func (c *Client) RunFailure(account, owner, repo string, runID int64, attempt int) (Failure, error) {
	key := strings.ToLower(owner+"/"+repo) + " " + strconv.FormatInt(runID, 10) + " " + strconv.Itoa(attempt)
	c.mu.Lock()
	known, ok := c.failures[key]
	c.mu.Unlock()
	if ok {
		return known, nil
	}

	body, err := c.Get(account, repoPath(owner, repo)+"/actions/runs/"+strconv.FormatInt(runID, 10)+"/jobs?per_page=100")
	if err != nil {
		return Failure{}, err
	}
	var rawJobs struct {
		Jobs []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(body, &rawJobs); err != nil {
		return Failure{}, fmt.Errorf("read GitHub's list of jobs: %w", err)
	}

	f := Failure{Jobs: []Job{}}
	var failedID int64
	for _, j := range rawJobs.Jobs {
		f.Jobs = append(f.Jobs, Job{
			Name:       cutText(j.Name, maxShortText),
			Status:     j.Status,
			Conclusion: j.Conclusion,
			URL:        cutText(githubLink(j.HTMLURL), 500),
		})
		if failedID == 0 && (j.Conclusion == "failure" || j.Conclusion == "timed_out") {
			failedID = j.ID
			f.FailedJob = cutText(j.Name, maxShortText)
		}
	}

	if failedID != 0 {
		path := fmt.Sprintf("%s/check-runs/%d/annotations?per_page=%d", repoPath(owner, repo), failedID, annotationsRead)
		body, err := c.Get(account, path)
		if err != nil {
			// A token without "Checks: read" gets 403, which the general sentence
			// would word as "cannot reach the repository": wrong here, since the
			// jobs were just read. The rate limit keeps its own sentence.
			var ge *Error
			if errors.As(err, &ge) && ge.Status == http.StatusForbidden && !ge.RateLimited {
				f.Hint = "add Checks: read-only to the token of " + account + " to see the error line"
				return f, nil // not remembered
			}
			return Failure{}, err
		}
		var annotations []struct {
			Level   string `json:"annotation_level"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &annotations); err != nil {
			return Failure{}, fmt.Errorf("read GitHub's annotations of a job: %w", err)
		}
		messages := []string{}
		for _, a := range annotations {
			if a.Level == "failure" {
				messages = append(messages, a.Message)
			}
		}
		if len(messages) > 0 {
			// "Process completed with exit code 1." says nothing; a line before or
			// after it, written by the step, usually does.
			chosen := messages[0]
			for _, m := range messages {
				if !isExitCodeLine(m) {
					chosen = m
					break
				}
			}
			f.Message = cleanText(chosen, maxErrorLine)
			f.More = len(messages) - 1
		}
	}

	c.mu.Lock()
	// The simplest bound: a tool for a handful of apps never gets near it, and
	// starting again only costs a few calls.
	if len(c.failures) >= maxFailures || c.failures == nil {
		c.failures = map[string]Failure{}
	}
	c.failures[key] = f
	c.mu.Unlock()
	return f, nil
}

// isExitCodeLine matches GitHub's own line for a step that ended with a status,
// "Process completed with exit code N.", and nothing else.
func isExitCodeLine(message string) bool {
	rest, found := strings.CutPrefix(strings.TrimSpace(message), "Process completed with exit code ")
	if !found {
		return false
	}
	number, found := strings.CutSuffix(rest, ".")
	if !found || number == "" {
		return false
	}
	for _, r := range number {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
