package github

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A GitHub token lives in <data>/secrets/github-<login>.token, mode 0600, in a
// folder 0700, and nowhere else: not in the database, a log, History or an API
// answer (roadmap, "The token"). It is write-only: the web side can set,
// replace and remove it, and only this package reads it, to send it to GitHub.

var loginRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
var repoRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// ValidLogin reports whether text looks like a GitHub user or organisation
// name. It also keeps path tricks ("../x") out of the token file's name.
func ValidLogin(login string) bool { return loginRe.MatchString(login) }

// ValidRepo reports whether text looks like a repository name. "." and ".."
// match the pattern but are not names.
func ValidRepo(repo string) bool {
	return repoRe.MatchString(repo) && repo != "." && repo != ".."
}

var (
	ErrNoToken      = errors.New("No token is set for that GitHub account.")
	ErrInvalidToken = errors.New("That does not look like a GitHub token: it has no spaces and is at most 500 characters.")
)

// CheckToken refuses text that cannot be a token. It is only a sanity check
// (GitHub is the one that says whether a token works): it catches a paste with
// a newline or a space in it, which would make every request fail later.
func CheckToken(token string) error {
	if token == "" || len(token) > 500 {
		return ErrInvalidToken
	}
	for _, c := range []byte(token) {
		if c <= 0x20 || c >= 0x7f {
			return ErrInvalidToken
		}
	}
	return nil
}

func (c *Client) tokenPath(account string) (string, error) {
	if !ValidLogin(account) {
		return "", fmt.Errorf("%q is not a GitHub login", account)
	}
	return filepath.Join(c.SecretsDir, "github-"+strings.ToLower(account)+".token"), nil
}

// SaveToken writes the token file, replacing an earlier one, and forgets what
// was cached with the old token (a different token may see different things).
//
// It is written to a temporary file in the same folder and renamed over the
// target, so a crash in the middle never leaves a half-written token.
func (c *Client) SaveToken(account, token string) error {
	token = strings.TrimSpace(token)
	if err := CheckToken(token); err != nil {
		return err
	}
	path, err := c.tokenPath(account)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.SecretsDir, 0o700); err != nil {
		return fmt.Errorf("create the secrets folder: %w", err)
	}

	// CreateTemp makes the file 0600, so there is no moment when it is readable
	// by others.
	tmp, err := os.CreateTemp(c.SecretsDir, ".token-*")
	if err != nil {
		return fmt.Errorf("create the token file: %w", err)
	}
	tmpName := tmp.Name()
	_, werr := tmp.WriteString(token + "\n")
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmpName)
		return fmt.Errorf("write the token file: %w", errors.Join(werr, cerr))
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("put the token file in place: %w", err)
	}
	c.ClearAccount(account)
	return nil
}

// RemoveToken deletes the token file (none is fine) and forgets the account's
// cache and expiry.
func (c *Client) RemoveToken(account string) error {
	path, err := c.tokenPath(account)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the token file: %w", err)
	}
	c.ClearAccount(account)
	return nil
}

// loadToken reads the token to send it to GitHub. Nothing else may call it.
func (c *Client) loadToken(account string) (string, error) {
	path, err := c.tokenPath(account)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", &Error{Message: ErrNoToken.Error()}
	}
	if err != nil {
		return "", fmt.Errorf("read the token file: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", &Error{Message: ErrNoToken.Error()}
	}
	return token, nil
}
