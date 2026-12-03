package web

import (
	"log/slog"
	"net/http"
	"time"

	"factory-node/internal/store"
)

// Secret inventory (FN6): one row per app with the names of its Actions secrets
// and their age. Names describe the infrastructure and rotating is an admin's
// job, so the route is ActionManageGitHub (admin only). Reading is not a change,
// so nothing is written to History. Values are never read: see
// internal/github/secrets.go.

// rotateAfter is how old a secret may be before the page marks it old.
const rotateAfter = 180 * 24 * time.Hour

type secretView struct {
	Name      string `json:"name"`
	UpdatedAt string `json:"updated_at"`
	Old       bool   `json:"old"`
}

// secretsRow is one app. state is "ok" or "error" (message says why).
type secretsRow struct {
	appInfo
	State   string       `json:"state"`
	Message string       `json:"message"`
	Total   int          `json:"total"`
	Secrets []secretView `json:"secrets"`
}

// secretsInventory answers the Secrets page. A failure in one app is that row's
// error; it does not fail the page. Two apps on the same repository are both
// shown: nothing is merged.
func (s *Server) secretsInventory(w http.ResponseWriter, r *http.Request, me store.User) {
	apps, err := store.ListApps(s.db)
	if err != nil {
		serverError(w, "list apps", err)
		return
	}
	rows := make([]secretsRow, 0, len(apps))
	for _, app := range apps {
		row := secretsRow{appInfo: infoOf(app), State: "ok", Secrets: []secretView{}}
		secrets, total, err := s.gh.RepoSecrets(app.Owner, app.Owner, app.Repo)
		switch {
		case isGitHubError(err):
			row.State, row.Message = "error", err.Error()
		case err != nil:
			// Our own problem (an answer we could not read): a short sentence for
			// the page, the detail for the log.
			slog.Error("read the secrets of "+app.Owner+"/"+app.Repo, "err", err)
			row.State, row.Message = "error", "GitHub's answer could not be read."
		default:
			row.Total = total
			for _, sec := range secrets {
				row.Secrets = append(row.Secrets, secretView{
					Name:      sec.Name,
					UpdatedAt: sec.UpdatedAt.UTC().Format(time.RFC3339),
					Old:       s.now().Sub(sec.UpdatedAt) > rotateAfter,
				})
			}
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": rows})
}
