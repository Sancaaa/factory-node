package github

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Workflow artifacts (FN5): the newest "security-summary-<tool>" artifact of a
// repository, and its zip. What is inside the zip is read by summary.go.

const (
	// maxSummaryZip is the biggest artifact this tool downloads. A summary is a
	// few hundred bytes; anything near this size is not one.
	maxSummaryZip = 1 << 20
	// artifactPrefix is how the scan workflows name their artifact
	// (docs/conventions.md).
	artifactPrefix = "security-summary-"
)

// Artifact is what the list of artifacts says about one of them. ID is what the
// download asks for; Size is checked before anything is downloaded.
type Artifact struct {
	ID        int64
	Size      int64
	CreatedAt string
	Branch    string // the branch of the workflow run that made it
}

// Refused is a summary this tool declined to read: too big, not a zip, not the
// documented format. It is the artifact's fault, not GitHub's, so it is
// remembered for that artifact (SecuritySummary) instead of being tried again.
// The text is for a person; it may hold a few untrusted characters of the
// artifact (a field name), which the page shows as text.
type Refused struct {
	Message string
}

func (e *Refused) Error() string { return e.Message }

// LatestArtifact asks for the newest artifact with exactly this name. It returns
// nil when there is none, or when the newest one has expired (GitHub keeps the
// row but no longer the file). Older ones are expired too, so nothing else is
// worth looking at.
func (c *Client) LatestArtifact(account, owner, repo, name string) (*Artifact, error) {
	path := repoPath(owner, repo) + "/actions/artifacts?name=" + url.QueryEscape(name) + "&per_page=1"
	body, err := c.Get(account, path)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Artifacts []struct {
			ID          int64  `json:"id"`
			SizeInBytes int64  `json:"size_in_bytes"`
			Expired     bool   `json:"expired"`
			CreatedAt   string `json:"created_at"`
			WorkflowRun struct {
				HeadBranch string `json:"head_branch"`
			} `json:"workflow_run"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("read GitHub's list of artifacts: %w", err)
	}
	if len(raw.Artifacts) == 0 || raw.Artifacts[0].Expired {
		return nil, nil
	}
	a := raw.Artifacts[0]
	if a.ID < 1 {
		return nil, fmt.Errorf("read GitHub's list of artifacts: the artifact has no id")
	}
	return &Artifact{
		ID:        a.ID,
		Size:      a.SizeInBytes,
		CreatedAt: a.CreatedAt,
		Branch:    cutText(a.WorkflowRun.HeadBranch, maxShortText),
	}, nil
}

// artifactZip downloads the zip of an artifact, in two requests:
//
//  1. to api.github.com, WITH the token, which answers with a redirect to the
//     storage where the file is. The redirect is not followed;
//  2. to that address, WITHOUT the token. It is a different host, and it is
//     signed: it needs no token and must not get one.
//
// The size is checked from the list before this is called, and again here while
// reading, because the list is only what GitHub says.
func (c *Client) artifactZip(account, owner, repo string, id int64) ([]byte, error) {
	location, err := c.artifactLocation(account, owner, repo, id)
	if err != nil {
		return nil, err
	}
	return c.fetchStorage(location)
}

// artifactLocation asks GitHub where the zip is, without following the answer
// (as AssetLocation does for a release file). The address is a credential while
// it lives: it is never put in an error or a log.
func (c *Client) artifactLocation(account, owner, repo string, id int64) (string, error) {
	account = strings.ToLower(account)
	token, err := c.loadToken(account)
	if err != nil {
		return "", err
	}
	path := repoPath(owner, repo) + "/actions/artifacts/" + strconv.FormatInt(id, 10) + "/zip"
	req, err := http.NewRequest(http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return "", fmt.Errorf("build the request: %w", err)
	}
	setHeaders(req, token)

	noFollow := *c.HTTP
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := noFollow.Do(req)
	if err != nil {
		return "", &Error{Message: "GitHub could not be reached (a network error or a timeout)."}
	}
	defer resp.Body.Close()

	c.noteHeaders(account, resp)

	switch resp.StatusCode {
	case http.StatusFound, http.StatusMovedPermanently, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location := resp.Header.Get("Location")
		if !httpsWithoutUser(location) {
			return "", &Error{Status: resp.StatusCode, Message: "GitHub redirected to an address this tool does not accept, so the summary was not read."}
		}
		return location, nil
	case http.StatusOK:
		return "", &Error{Status: resp.StatusCode, Message: "GitHub sent the artifact itself instead of an address to download it from, so the summary was not read."}
	}
	return "", c.failure(resp, path)
}

// httpsWithoutUser accepts an address that is https and has no user name or
// password in it. There is no list of hosts: GitHub's artifact storage hosts
// change, and nothing secret is sent to them.
func httpsWithoutUser(location string) bool {
	u, err := url.Parse(location)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Hostname() != ""
}

// fetchStorage reads the zip from the storage address. The request is built
// here from nothing, so it cannot carry the Authorization header of the call
// that found the address: it is not copied from it, and not cleaned either.
func (c *Client) fetchStorage(location string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, location, nil)
	if err != nil {
		return nil, &Error{Message: "GitHub redirected to an address this tool cannot use, so the summary was not read."}
	}
	req.Header.Set("User-Agent", "factory-node")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		// The text of err holds the address, so it is left out.
		return nil, &Error{Message: "GitHub's artifact storage could not be reached (a network error or a timeout)."}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &Error{Status: resp.StatusCode, Message: fmt.Sprintf("GitHub's artifact storage answered with an error (HTTP %d).", resp.StatusCode)}
	}

	// One byte more than allowed: that is how a body that is too long is told
	// from one that is exactly at the limit, whatever the list said.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSummaryZip+1))
	if err != nil {
		return nil, &Error{Message: "GitHub's artifact storage cut the answer off."}
	}
	if len(body) > maxSummaryZip {
		return nil, &Refused{Message: "summary is larger than 1 MB"}
	}
	return body, nil
}
