package web

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// Security summary (FN5): one table, apps by tools. Each cell is read from the
// summary artifact of that tool's scan job (docs/conventions.md). Reading is not
// a change, so nothing is written to History; the page is ActionView, so a
// viewer sees it.

// staleAfter is how old a summary may be before the page marks it: the scan runs
// every night, so a week and a day without a new one means it did not run.
const staleAfter = 8 * 24 * time.Hour

// securityCell is what the page shows for one app and one tool.
//
// state is "ok" (a summary was read), "none" (no artifact yet), "refused" (an
// artifact that cannot be used, message says why) or "error" (GitHub could not
// be asked, message says why).
type securityCell struct {
	State             string `json:"state"`
	Critical          int    `json:"critical"`
	High              int    `json:"high"`
	Medium            int    `json:"medium"`
	Low               int    `json:"low"`
	Ignored           int    `json:"ignored"`
	IgnoredExpiring7d int    `json:"ignored_expiring_7d"`
	ScannedAt         string `json:"scanned_at"`
	Target            string `json:"target"`
	Commit            string `json:"commit"`
	Branch            string `json:"branch"`
	Stale             bool   `json:"stale"`
	Message           string `json:"message"`
}

// securityRow is one app, with its cell for each tool.
type securityRow struct {
	appInfo
	Cells map[string]securityCell `json:"cells"`
}

// securitySummary answers the Security page. The cells are read one after the
// other: there are a handful of apps, and the client's memory cache and the
// summary cache make most of them free. A cell GitHub cannot answer is that
// cell's error; it does not fail the page.
func (s *Server) securitySummary(w http.ResponseWriter, r *http.Request, me store.User) {
	apps, err := store.ListApps(s.db)
	if err != nil {
		serverError(w, "list apps", err)
		return
	}
	rows := make([]securityRow, 0, len(apps))
	for _, app := range apps {
		row := securityRow{appInfo: infoOf(app), Cells: map[string]securityCell{}}
		for _, tool := range github.SummaryTools {
			row.Cells[tool] = s.securityCellOf(app, tool)
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": github.SummaryTools, "apps": rows})
}

// securityCellOf reads one cell. A refused artifact is logged once by the
// client (it remembers the refusal), not here.
func (s *Server) securityCellOf(app store.App, tool string) securityCell {
	sum, found, err := s.gh.SecuritySummary(app.Owner, app.Owner, app.Repo, tool)

	var refused *github.Refused
	switch {
	case errors.As(err, &refused):
		return securityCell{State: "refused", Message: refused.Message}
	case isGitHubError(err):
		return securityCell{State: "error", Message: err.Error()}
	case err != nil:
		// Our own problem (an answer we could not read): the cell gets a short
		// sentence, the log gets the detail.
		slog.Error("read the "+tool+" summary of "+app.Owner+"/"+app.Repo, "err", err)
		return securityCell{State: "error", Message: "GitHub's answer could not be read."}
	case !found:
		return securityCell{State: "none"}
	}

	return securityCell{
		State:             "ok",
		Critical:          sum.Critical,
		High:              sum.High,
		Medium:            sum.Medium,
		Low:               sum.Low,
		Ignored:           sum.Ignored,
		IgnoredExpiring7d: sum.IgnoredExpiring7d,
		ScannedAt:         sum.ScannedAt.UTC().Format(time.RFC3339),
		Target:            sum.Target,
		Commit:            sum.Commit,
		Branch:            sum.Branch,
		Stale:             s.now().Sub(sum.ScannedAt) > staleAfter,
	}
}
