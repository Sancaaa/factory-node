package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// Settings → GitHub accounts. Every handler here is behind ActionManageGitHub,
// so only an admin gets this far. The token is write-only: it arrives in
// setAccountToken, goes straight into a 0600 file (internal/github/token.go),
// and nothing this package answers or writes to History or the log holds it.

// expiryWarning is how long before a token's expiry the banner starts.
const expiryWarning = 14 * 24 * time.Hour

// accountView is an account as the Settings page sees it. TokenSet says only
// that a token exists (and since when, through TokenSetAt); its value is not
// readable by anybody.
type accountView struct {
	store.Account
	TokenSet  bool         `json:"token_set"`
	Expires   string       `json:"expires"`    // GitHub's text, as it came; "" when GitHub sent none
	ExpiresAt int64        `json:"expires_at"` // the same as a unix time; 0 when Expires is empty or not understood
	Stats     github.Stats `json:"stats"`
}

// expiryOf is what is known about when the account's token expires. The text
// is remembered from the last answer GitHub gave (client.go); a text that does
// not parse is still returned, so the page can show it.
func (s *Server) expiryOf(login string) (raw string, at int64) {
	raw = s.gh.ExpiryOf(login)
	if t, ok := github.ParseExpiry(raw); ok {
		at = t.Unix()
	}
	return raw, at
}

func (s *Server) viewAccount(a store.Account) accountView {
	raw, at := s.expiryOf(a.Login)
	return accountView{
		Account:   a,
		TokenSet:  a.TokenSetAt > 0,
		Expires:   raw,
		ExpiresAt: at,
		Stats:     s.gh.StatsOf(a.Login),
	}
}

// githubSettings is everything the Settings page needs: the accounts with
// their counters, and the apps (listed here from the database only, with no
// call to GitHub).
func (s *Server) githubSettings(w http.ResponseWriter, r *http.Request, me store.User) {
	accounts, err := store.ListAccounts(s.db)
	if err != nil {
		serverError(w, "list accounts", err)
		return
	}
	apps, err := store.ListApps(s.db)
	if err != nil {
		serverError(w, "list apps", err)
		return
	}
	views := make([]accountView, 0, len(accounts))
	for _, a := range accounts {
		views = append(views, s.viewAccount(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": views, "apps": apps})
}

// githubAlerts lists the tokens that expire within 14 days, or already have,
// for the banner every admin sees. A token whose expiry GitHub never sent, or
// whose text we cannot read, is not in it: there is nothing to count down.
func (s *Server) githubAlerts(w http.ResponseWriter, r *http.Request, me store.User) {
	accounts, err := store.ListAccounts(s.db)
	if err != nil {
		serverError(w, "list accounts", err)
		return
	}
	type alert struct {
		Login     string `json:"login"`
		Expires   string `json:"expires"`
		ExpiresAt int64  `json:"expires_at"`
		Expired   bool   `json:"expired"`
	}
	now := s.now()
	alerts := []alert{}
	for _, a := range accounts {
		raw, at := s.expiryOf(a.Login)
		if at == 0 {
			continue
		}
		expires := time.Unix(at, 0)
		if expires.Before(now.Add(expiryWarning)) {
			alerts = append(alerts, alert{Login: a.Login, Expires: raw, ExpiresAt: at, Expired: expires.Before(now)})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": alerts})
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request, me store.User) {
	var req struct {
		Login string `json:"login"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	login := strings.TrimSpace(req.Login)
	target := "account " + login
	if !github.ValidLogin(login) {
		// The typed text is not written to History: it may be anything.
		s.record(r, me, "github.account.add", "account", store.ResultFailed, "not a valid GitHub login")
		writeError(w, http.StatusBadRequest, "A GitHub login is 1 to 39 letters, digits or dashes, and does not start with a dash.")
		return
	}

	a, err := store.CreateAccount(s.db, login)
	if errors.Is(err, store.ErrAccountTaken) {
		s.record(r, me, "github.account.add", target, store.ResultFailed, err.Error())
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.record(r, me, "github.account.add", target, store.ResultFailed, "an internal error")
		serverError(w, "add the account", err)
		return
	}
	s.record(r, me, "github.account.add", target, store.ResultOK, "")
	writeJSON(w, http.StatusCreated, s.viewAccount(a))
}

// loadAccount finds the account a route is about, from its {id}.
func (s *Server) loadAccount(w http.ResponseWriter, r *http.Request) (store.Account, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "There is no such GitHub account.")
		return store.Account{}, false
	}
	a, err := store.GetAccount(s.db, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "There is no such GitHub account.")
		return store.Account{}, false
	}
	if err != nil {
		serverError(w, "read the account", err)
		return store.Account{}, false
	}
	return a, true
}

// setAccountToken sets or replaces the token. The value is read, written to
// the file, and forgotten; History says only that it was set.
func (s *Server) setAccountToken(w http.ResponseWriter, r *http.Request, me store.User) {
	a, ok := s.loadAccount(w, r)
	if !ok {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	target := "account " + a.Login

	if err := s.gh.SaveToken(a.Login, req.Token); err != nil {
		if errors.Is(err, github.ErrInvalidToken) {
			s.record(r, me, "github.token.set", target, store.ResultFailed, "the text is not a usable token")
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.record(r, me, "github.token.set", target, store.ResultFailed, "an internal error")
		serverError(w, "save the token", err)
		return
	}
	if err := store.SetTokenSetAt(s.db, a.ID, s.now().Unix()); err != nil {
		serverError(w, "record the token time", err)
		return
	}
	detail := "set"
	if a.TokenSetAt > 0 {
		detail = "replaced"
	}
	s.record(r, me, "github.token.set", target, store.ResultOK, detail)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request, me store.User) {
	a, ok := s.loadAccount(w, r)
	if !ok {
		return
	}
	target := "account " + a.Login

	err := store.DeleteAccount(s.db, a.ID)
	if errors.Is(err, store.ErrAccountInUse) {
		s.record(r, me, "github.account.remove", target, store.ResultRefused, err.Error())
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.record(r, me, "github.account.remove", target, store.ResultFailed, "an internal error")
		serverError(w, "remove the account", err)
		return
	}
	if err := s.gh.RemoveToken(a.Login); err != nil {
		// The account is gone; only the file is left. Say so loudly.
		s.record(r, me, "github.account.remove", target, store.ResultFailed, "the account was removed but its token file could not be")
		serverError(w, "remove the token file", err)
		return
	}
	s.record(r, me, "github.account.remove", target, store.ResultOK, "")
	w.WriteHeader(http.StatusNoContent)
}

// repoCheck is the result of Test token for one app.
type repoCheck struct {
	AppID     int64  `json:"app_id"`
	Name      string `json:"name"`
	Repo      string `json:"repo"`
	Reachable bool   `json:"reachable"`
	Message   string `json:"message"`
}

// testToken asks GitHub, as the account, for each of its apps' repository, and
// says which ones it can reach. With the answers it also learns the expiry and
// the rate limit, which the account view then shows.
func (s *Server) testToken(w http.ResponseWriter, r *http.Request, me store.User) {
	a, ok := s.loadAccount(w, r)
	if !ok {
		return
	}
	apps, err := store.ListApps(s.db)
	if err != nil {
		serverError(w, "list apps", err)
		return
	}

	checks := []repoCheck{}
	reachable := 0
	for _, app := range apps {
		if !strings.EqualFold(app.Owner, a.Login) {
			continue
		}
		check := repoCheck{AppID: app.ID, Name: app.Name, Repo: app.Owner + "/" + app.Repo}
		_, err := s.gh.GetRepo(a.Login, app.Owner, app.Repo)
		switch {
		case err == nil:
			check.Reachable, check.Message = true, "Reachable."
			reachable++
		case isGitHubError(err):
			check.Message = err.Error()
		default:
			serverError(w, "test the token", err)
			return
		}
		checks = append(checks, check)
	}

	result := store.ResultOK
	if reachable < len(checks) {
		result = store.ResultFailed
	}
	s.record(r, me, "github.token.test", "account "+a.Login, result,
		fmt.Sprintf("%d of %d repositories reachable", reachable, len(checks)))
	writeJSON(w, http.StatusOK, map[string]any{"checks": checks, "account": s.viewAccount(a)})
}

// isGitHubError tells a failure GitHub (or the network, or a missing token)
// caused, which has a sentence to show, from one of our own bugs.
func isGitHubError(err error) bool {
	var ge *github.Error
	return errors.As(err, &ge)
}

// githubFailure answers a request that could not be served because of GitHub:
// 502, never 401, because the page takes a 401 to mean "your session ended".
func githubFailure(w http.ResponseWriter, what string, err error) {
	if isGitHubError(err) {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	serverError(w, what, err)
}
