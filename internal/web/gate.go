package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// The security gate (FN9). A button marked gated is refused while the app's
// security summaries (FN5) say it is not safe to ship: none at all, a stale or
// refused one, or critical findings. An admin may override with a written
// reason, which goes to History together with the summaries it overrode.
//
// Everything is decided here on the server. The browser only shows the problems
// it is sent and offers the override field.

const (
	minOverrideReason = 10
	maxOverrideReason = 500
)

// gateProblems reads the summary of each tool and returns what is wrong, in
// words for a person, plus a short text that lists each tool's state (for
// History when an admin overrides). No problems means the press may go on.
//
//   - No tool has a summary: "no security summary". A tool without an artifact
//     is not a problem by itself, because an app does not run every scan (an
//     Android lint has no place in a server).
//   - A tool that has one is a problem when it is refused, stale (older than the
//     Security page's staleAfter) or has critical findings.
//   - GitHub failing is a problem too: the gate fails closed, because "could not
//     check" must never read as "all clear".
func (s *Server) gateProblems(app store.App) ([]string, string) {
	problems := []string{}
	lines := []string{}
	seen := false // some tool has an artifact, or failed to answer

	for _, tool := range github.SummaryTools {
		sum, found, err := s.gh.SecuritySummary(app.Owner, app.Owner, app.Repo, tool)

		var refused *github.Refused
		switch {
		case errors.As(err, &refused):
			seen = true
			problems = append(problems, tool+": the summary was refused ("+refused.Message+")")
			lines = append(lines, tool+": refused")
		case err != nil:
			seen = true
			problems = append(problems, tool+": could not read the security summary: "+errorText("read the "+tool+" summary of "+app.Owner+"/"+app.Repo, err))
			lines = append(lines, tool+": not readable")
		case !found:
			lines = append(lines, tool+": no summary")
		default:
			seen = true
			state := "ok"
			age := s.now().Sub(sum.ScannedAt)
			if age > staleAfter {
				state = "stale"
				problems = append(problems, fmt.Sprintf("%s: the summary is %d days old (the limit is %d)", tool, int(age.Hours()/24), int(staleAfter.Hours()/24)))
			}
			if sum.Critical > 0 {
				problems = append(problems, fmt.Sprintf("%s: %d critical findings", tool, sum.Critical))
			}
			lines = append(lines, fmt.Sprintf("%s: %s, critical %d, scanned_at %s, artifact %d",
				tool, state, sum.Critical, sum.ScannedAt.UTC().Format("2006-01-02T15:04:05Z"), sum.ArtifactID))
		}
	}
	if !seen {
		problems = append(problems, "no security summary")
	}
	return problems, strings.Join(lines, "; ")
}

// gatePress applies the gate to one press and reports whether it may go on. When
// it answers false, the answer has already been written.
//
//   - Not gated, or no problems: true, and an override_reason sent anyway is
//     ignored (nothing was overridden).
//   - Problems and no reason: 409 with the problems in "gate", and a
//     button.gate.refused line in History.
//   - Problems and a reason: only an admin may override (403 otherwise, also in
//     History), the reason must be valid (400 otherwise), and then
//     button.gate.override records who, why and the summaries overridden.
//
// refuse is the press's own refusal, used for the 400.
func (s *Server) gatePress(w http.ResponseWriter, r *http.Request, me store.User, b store.Button, app store.App, overrideReason string, refuse func(int, string)) bool {
	if !b.Gated {
		return true
	}
	problems, snapshot := s.gateProblems(app)
	if len(problems) == 0 {
		return true
	}
	target := buttonTarget(app, b.Label)
	list := strings.Join(problems, "; ")

	if overrideReason == "" {
		s.record(r, me, "button.gate.refused", target, store.ResultRefused, list)
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "The security gate refused this press: " + list + ".",
			"gate":  problems,
		})
		return false
	}

	// can() with the admin action, as the rest of the code asks who is an admin.
	if !can(me, ActionManageGitHub) {
		s.record(r, me, "button.gate.refused", target, store.ResultRefused, "an override needs an admin; problems: "+list)
		writeError(w, http.StatusForbidden, "Only an admin may override the security gate.")
		return false
	}
	reason, err := cleanOverrideReason(overrideReason)
	if err != nil {
		refuse(http.StatusBadRequest, err.Error())
		return false
	}
	s.record(r, me, "button.gate.override", target, store.ResultOK,
		"reason: "+reason+"; summary: "+snapshot+"; problems: "+list)
	return true
}

// cleanOverrideReason checks what an admin typed to override the gate: 10 to
// 500 characters once trimmed, with no control characters (line breaks
// included), so it is one plain line in History.
func cleanOverrideReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if n := len([]rune(reason)); n < minOverrideReason || n > maxOverrideReason {
		return "", fmt.Errorf("The reason for an override is %d to %d characters.", minOverrideReason, maxOverrideReason)
	}
	for _, c := range reason {
		if unicode.IsControl(c) {
			return "", errors.New("The reason for an override has no control characters or line breaks.")
		}
	}
	return reason, nil
}
