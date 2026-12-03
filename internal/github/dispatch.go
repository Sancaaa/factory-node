package github

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Dispatch starts a workflow: POST .../actions/workflows/{file}/dispatches.
// GitHub answers 204 and says nothing about the run it started; the caller finds
// it again by the request_id it put in inputs (DispatchRuns).
//
// inputs are sent as they are: GitHub wants every value as a string.
func (c *Client) Dispatch(account, owner, repo, workflow, ref string, inputs map[string]string) error {
	path := repoPath(owner, repo) + "/actions/workflows/" + url.PathEscape(workflow) + "/dispatches"
	body := struct {
		Ref    string            `json:"ref"`
		Inputs map[string]string `json:"inputs"`
	}{Ref: ref, Inputs: inputs}

	err := c.Post(account, path, body, http.StatusNoContent)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.RateLimited {
		return err
	}

	// The generic sentences of Get talk about reading a repository. Starting a
	// workflow fails for its own reasons, so say those.
	switch apiErr.Status {
	case http.StatusNotFound:
		return &Error{Status: apiErr.Status, Message: "GitHub did not find the workflow " + workflow + " in " + owner + "/" + repo +
			" (is the file name right, and is the repository selected in the token?)."}
	case http.StatusForbidden:
		return &Error{Status: apiErr.Status, Message: "GitHub refused to start the workflow: the token needs the permission Actions: Read and write on " + owner + "/" + repo + "."}
	case http.StatusUnprocessableEntity:
		msg := "GitHub refused to start the workflow. Usual causes: an input the workflow does not declare (request_id included), a ref that does not exist, or a workflow without workflow_dispatch."
		if apiErr.Detail != "" {
			msg += " GitHub says: " + apiErr.Detail
			if !strings.HasSuffix(msg, ".") {
				msg += "."
			}
		}
		return &Error{Status: apiErr.Status, Message: msg}
	}
	return err
}

// DispatchRuns lists the workflow_dispatch runs of one workflow file created
// since the given time, newest first. The caller looks for its request_id in
// their display_title. maxAge is as in GetFresh: the caller asks every 3 s.
func (c *Client) DispatchRuns(account, owner, repo, workflow string, since time.Time, maxAge time.Duration) ([]Run, error) {
	path := repoPath(owner, repo) + "/actions/workflows/" + url.PathEscape(workflow) + "/runs" +
		"?event=workflow_dispatch&per_page=30&created=" + url.QueryEscape(">="+since.UTC().Format(time.RFC3339))
	body, err := c.GetFresh(account, path, maxAge)
	if err != nil {
		return nil, err
	}
	return readRuns(body)
}

// WorkflowText reads a workflow file of the repository at a ref, through the
// Contents API (the file comes base64 encoded). It is only for the editor's
// warnings: the tool never reads a workflow's structure.
func (c *Client) WorkflowText(account, owner, repo, file, ref string) (string, error) {
	path := repoPath(owner, repo) + "/contents/.github/workflows/" + url.PathEscape(file) + "?ref=" + url.QueryEscape(ref)
	body, err := c.Get(account, path)
	if err != nil {
		return "", err
	}
	var answer struct {
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.Encoding != "base64" {
		return "", fmt.Errorf("read GitHub's answer about the workflow file")
	}
	// GitHub wraps the base64 text in newlines.
	text, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(answer.Content, "\n", ""))
	if err != nil {
		return "", fmt.Errorf("decode the workflow file: %w", err)
	}
	return string(text), nil
}
