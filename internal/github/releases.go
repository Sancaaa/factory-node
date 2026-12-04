package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Releases (FN4): the list of a repository's releases, and the address a
// release file can be downloaded from. The files themselves never pass through
// this tool (OD-28).

const (
	// releasesShown is how many releases are read: the App page shows them all,
	// the Overview card only the newest.
	releasesShown = 10
	// maxNotes cuts a release's notes: they are free text from GitHub, and the
	// page only needs the start of them.
	maxNotes = 2000
	// maxShortText cuts names and tags, which are short in real life.
	maxShortText = 200
)

// Asset is one file of a release. SHA256 is the hex digest when GitHub gave
// one, and "" when it did not (older releases have none).
type Asset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Release is what the pages show of one GitHub release. Every text in it comes
// from GitHub and is untrusted: the page shows it as text. URL is kept only
// when it is on github.com.
type Release struct {
	Tag         string  `json:"tag"`
	Name        string  `json:"name"`
	PublishedAt string  `json:"published_at"`
	Prerelease  bool    `json:"prerelease"`
	URL         string  `json:"url"`
	Notes       string  `json:"notes"`
	Assets      []Asset `json:"assets"`
}

// The names below are GitHub's own, as it writes them.
type rawAsset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type rawRelease struct {
	TagName     string     `json:"tag_name"`
	Name        string     `json:"name"`
	Draft       bool       `json:"draft"`
	Prerelease  bool       `json:"prerelease"`
	PublishedAt string     `json:"published_at"`
	HTMLURL     string     `json:"html_url"`
	Body        string     `json:"body"`
	Assets      []rawAsset `json:"assets"`
}

// cutText keeps the first limit characters of text, and says it was cut.
func cutText(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}

// sha256Of reads GitHub's digest field, which looks like "sha256:<64 hex>".
// Anything else gives "": a digest of another kind, or no digest.
func sha256Of(digest string) string {
	hex, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hex) != 64 {
		return ""
	}
	for _, c := range hex {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return ""
		}
	}
	return strings.ToLower(hex)
}

func assetOf(a rawAsset) Asset {
	return Asset{ID: a.ID, Name: cutText(a.Name, maxShortText), Size: a.Size, SHA256: sha256Of(a.Digest)}
}

// readReleases parses a list of releases. Drafts are left out: they are not
// published yet, and a download of one would not be a release.
func readReleases(body []byte) ([]Release, error) {
	var raw []rawRelease
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("read GitHub's list of releases: %w", err)
	}
	releases := []Release{}
	for _, r := range raw {
		if r.Draft {
			continue
		}
		release := Release{
			Tag:         cutText(r.TagName, maxShortText),
			Name:        cutText(r.Name, maxShortText),
			PublishedAt: r.PublishedAt,
			Prerelease:  r.Prerelease,
			URL:         githubLink(r.HTMLURL),
			Notes:       cutText(strings.ReplaceAll(r.Body, "\r\n", "\n"), maxNotes),
			Assets:      []Asset{},
		}
		for _, a := range r.Assets {
			release.Assets = append(release.Assets, assetOf(a))
		}
		releases = append(releases, release)
	}
	return releases, nil
}

// Releases lists the newest published releases of a repository, newest first.
func (c *Client) Releases(account, owner, repo string) ([]Release, error) {
	body, err := c.Get(account, repoPath(owner, repo)+"/releases?per_page="+strconv.Itoa(releasesShown))
	if err != nil {
		return nil, err
	}
	return readReleases(body)
}

func assetPath(owner, repo string, id int64) string {
	return repoPath(owner, repo) + "/releases/assets/" + strconv.FormatInt(id, 10)
}

// AssetName asks GitHub about one asset of this repository, and returns its
// name. GitHub answers 404 for an asset of another repository, which is how
// the caller knows the id belongs here (the caller words that 404 itself).
func (c *Client) AssetName(account, owner, repo string, id int64) (string, error) {
	body, err := c.Get(account, assetPath(owner, repo, id))
	if err != nil {
		return "", err
	}
	var a rawAsset
	if err := json.Unmarshal(body, &a); err != nil {
		return "", fmt.Errorf("read GitHub's answer about the file: %w", err)
	}
	if a.ID != id {
		return "", &Error{Status: http.StatusNotFound, Message: "GitHub answered about another file."}
	}
	return cutText(a.Name, maxShortText), nil
}

// AssetLocation asks GitHub for a release file as application/octet-stream and
// returns the address GitHub redirects to, WITHOUT following it: the file must
// not cross this server (OD-28). The token goes to api.github.com only; the
// address that comes back is signed and short-lived, and only that goes to the
// browser.
//
// There is no cache: every download asks again, because the signed address
// expires within minutes.
//
// The address is a credential for as long as it lives, so it is never put in
// an error, and the caller must not write it to History or the log.
func (c *Client) AssetLocation(account, owner, repo string, id int64) (string, error) {
	account = strings.ToLower(account)
	token, err := c.loadToken(account)
	if err != nil {
		return "", err
	}
	path := assetPath(owner, repo, id)
	req, err := http.NewRequest(http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return "", fmt.Errorf("build the request: %w", err)
	}
	setHeaders(req, token)
	req.Header.Set("Accept", "application/octet-stream")

	// A copy of the client that stops at the first answer: the redirect is the
	// answer. Timeout and the rest stay as they are.
	noFollow := *c.HTTP
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := noFollow.Do(req)
	if err != nil {
		return "", &Error{Message: "GitHub could not be reached (a network error or a timeout)."}
	}
	defer resp.Body.Close() // not read: a file body is never read here

	c.noteHeaders(account, resp)

	switch resp.StatusCode {
	case http.StatusFound, http.StatusMovedPermanently, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location := resp.Header.Get("Location")
		if !safeDownloadURL(location) {
			// The Status says what GitHub answered: a redirect we do not accept.
			return "", &Error{Status: resp.StatusCode, Message: "GitHub redirected to an address this tool does not accept, so the file was not offered."}
		}
		return location, nil
	case http.StatusOK:
		return "", &Error{Status: resp.StatusCode, Message: "GitHub sent the file itself instead of an address to download it from. This tool never passes files through the server, so nothing was downloaded."}
	}
	return "", c.failure(resp, path)
}

// safeDownloadURL accepts only https addresses on GitHub's own hosts: github.com
// and what ends in .github.com or .githubusercontent.com. The browser is sent
// there, so nothing else may be reachable through this route.
func safeDownloadURL(location string) bool {
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "github.com" ||
		strings.HasSuffix(host, ".github.com") ||
		strings.HasSuffix(host, ".githubusercontent.com")
}

// LatestReleaseTag reads the tag of a repository's newest published release
// (GET /repos/{o}/{r}/releases/latest). It is for the Compliance page, which
// asks about the public pipelines repository with an app's account token.
// GitHub answers 404 when the repository has no release.
func (c *Client) LatestReleaseTag(account, owner, repo string) (string, error) {
	body, err := c.Get(account, repoPath(owner, repo)+"/releases/latest")
	if err != nil {
		return "", err
	}
	var answer struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("read GitHub's answer about the latest release: %w", err)
	}
	if answer.TagName == "" {
		return "", &Error{Message: "GitHub's answer about the latest release has no tag."}
	}
	return cutText(answer.TagName, maxShortText), nil
}

// CommitSHA reads the commit a tag (or branch) points at
// (GET /repos/{o}/{r}/commits/{ref}). GitHub resolves an annotated tag to its
// commit, which is what an app pins.
func (c *Client) CommitSHA(account, owner, repo, ref string) (string, error) {
	body, err := c.Get(account, repoPath(owner, repo)+"/commits/"+url.PathEscape(ref))
	if err != nil {
		return "", err
	}
	var answer struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("read GitHub's answer about the commit: %w", err)
	}
	return answer.SHA, nil
}
