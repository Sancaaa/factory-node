package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Secret inventory (FN6): the names of a repository's Actions secrets and when
// each was last changed. GitHub never returns a value, and this tool never asks:
// the only call here is a GET of the list. There is no call that sets, deletes
// or fetches a key for a secret, and Secret has no field a value could land in.

// secretsShown is how many names are read. There is no paging: a repository
// with more has its first 100 shown, and the total says how many there are.
const secretsShown = 100

// Secret is one name and the time it was last created or updated.
type Secret struct {
	Name      string
	UpdatedAt time.Time
}

// RepoSecrets lists the first 100 secrets of a repository, and how many there
// are in all (total). The answer goes through Get, so it is cached and
// ETag-checked like everything else.
func (c *Client) RepoSecrets(account, owner, repo string) (secrets []Secret, total int, err error) {
	body, err := c.Get(account, fmt.Sprintf("%s/actions/secrets?per_page=%d", repoPath(owner, repo), secretsShown))
	if err != nil {
		// A token without "Secrets: read" gets 403, which the general sentence
		// would word as "cannot reach the repository": wrong here, since the
		// repository is reachable. The rate limit keeps its own sentence.
		var ge *Error
		if errors.As(err, &ge) && ge.Status == http.StatusForbidden && !ge.RateLimited {
			return nil, 0, &Error{
				Status:  ge.Status,
				Message: "The token of " + account + " cannot read secret names: add Secrets: read-only to it on GitHub.",
			}
		}
		return nil, 0, err
	}

	// Only name and updated_at are declared: whatever else the answer holds
	// (a value would never be there, but still) is dropped by the decoder.
	var raw struct {
		TotalCount int `json:"total_count"`
		Secrets    []struct {
			Name      string `json:"name"`
			UpdatedAt string `json:"updated_at"`
		} `json:"secrets"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, 0, fmt.Errorf("read GitHub's list of secrets: %w", err)
	}
	secrets = make([]Secret, 0, len(raw.Secrets))
	for _, s := range raw.Secrets {
		updated, err := time.Parse(time.RFC3339, s.UpdatedAt)
		if err != nil {
			return nil, 0, fmt.Errorf("read the date of a secret: %w", err)
		}
		secrets = append(secrets, Secret{Name: cutText(s.Name, maxShortText), UpdatedAt: updated})
	}
	return secrets, raw.TotalCount, nil
}
