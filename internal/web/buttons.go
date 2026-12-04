package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"factory-node/internal/store"
)

// Buttons. Making, changing and removing them is for admins
// (ActionManageGitHub); pressing one is ActionPress plus the button's own role
// (canPress, permissions.go). The browser's confirm dialog is a courtesy: every
// rule that matters (the role, the typed app name, the asked values) is checked
// again here.

const (
	// A button with its inputs, and a press with its values, are bigger than the
	// 4 KB of an ordinary request.
	maxButtonBody = 16 << 10

	// pressBusyFor is how long a dispatch that is still "dispatched" refuses a
	// second press of the same button (a double click). It is also the age at
	// which a leftover one stops mattering: the finder gives up after 2 minutes.
	pressBusyFor = 2 * time.Minute
)

// buttonRequest is what the editor sends.
type buttonRequest struct {
	Label         string        `json:"label"`
	Workflow      string        `json:"workflow"`
	Ref           string        `json:"ref"`
	Inputs        []store.Input `json:"inputs"`
	Role          string        `json:"role"`
	StrongConfirm bool          `json:"strong_confirm"`
	Gated         bool          `json:"gated"`
	Position      *int          `json:"position"`
}

// buttonTarget is how History names a button: the app and the label.
func buttonTarget(app store.App, label string) string {
	return "button " + app.Name + " / " + label
}

// loadButton finds the button a route is about, from its {id}.
func (s *Server) loadButton(w http.ResponseWriter, r *http.Request) (store.Button, store.App, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "There is no such button.")
		return store.Button{}, store.App{}, false
	}
	button, err := store.GetButton(s.db, id)
	if err == nil {
		var app store.App
		if app, err = store.GetApp(s.db, button.AppID); err == nil {
			return button, app, true
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "There is no such button.")
		return store.Button{}, store.App{}, false
	}
	serverError(w, "read the button", err)
	return store.Button{}, store.App{}, false
}

// failButton answers a button change that did not happen, and writes it to
// History.
func (s *Server) failButton(w http.ResponseWriter, r *http.Request, me store.User, action, target string, status int, message string) {
	s.record(r, me, action, target, store.ResultFailed, message)
	writeError(w, status, message)
}

// buttonDetail is the line History keeps about a button's settings.
func buttonDetail(b store.Button) string {
	detail := fmt.Sprintf("workflow %s @ %s, for %ss, %d inputs", b.Workflow, b.Ref, b.Role, len(b.Inputs))
	if b.StrongConfirm {
		detail += ", strong confirm"
	}
	if b.Gated {
		detail += ", gated"
	}
	return detail
}

// workflowWarnings fetches the workflow file the button points at and says what
// it lacks. They are warnings, not errors: the tool does not parse YAML, it only
// looks for two words (roadmap, "Code layout"), and an admin may be about to
// add them to the file.
func (s *Server) workflowWarnings(b store.Button, app store.App) []string {
	text, err := s.gh.WorkflowText(app.Owner, app.Owner, app.Repo, b.Workflow, b.Ref)
	if err != nil {
		reason := "GitHub's answer could not be read"
		if isGitHubError(err) {
			reason = err.Error()
		} else {
			slog.Error("read the workflow file of "+app.Owner+"/"+app.Repo, "err", err)
		}
		return []string{"The file .github/workflows/" + b.Workflow + " could not be read at " + b.Ref + ", so it was not checked: " + reason}
	}
	warnings := []string{}
	if !strings.Contains(text, "workflow_dispatch") {
		warnings = append(warnings, "The workflow does not mention workflow_dispatch. Without it GitHub refuses to start it from a button (docs/conventions.md).")
	}
	if !strings.Contains(text, "request_id") {
		warnings = append(warnings, "The workflow does not mention request_id. It needs an input of that name, used in run-name:, or the tool cannot find the run it started (docs/conventions.md).")
	}
	return warnings
}

// button builds a store.Button out of the editor's request. The caller decides
// the position when the request has none (last for a new button, unchanged for
// an edit).
func (req buttonRequest) button(appID int64) store.Button {
	b := store.Button{
		AppID: appID, Label: req.Label, Workflow: req.Workflow, Ref: req.Ref,
		Inputs: req.Inputs, Role: req.Role, StrongConfirm: req.StrongConfirm,
		Gated: req.Gated,
	}
	if req.Position != nil {
		b.Position = *req.Position
	}
	return b
}

func (s *Server) createButton(w http.ResponseWriter, r *http.Request, me store.User) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	var req buttonRequest
	if !readJSONMax(w, r, &req, maxButtonBody) {
		return
	}
	target := buttonTarget(app, strings.TrimSpace(req.Label))
	b := req.button(app.ID)
	if req.Position == nil {
		position, err := store.NextButtonPosition(s.db, app.ID)
		if err != nil {
			serverError(w, "find the next button position", err)
			return
		}
		b.Position = position
	}

	b, err := store.CreateButton(s.db, b)
	var bad *store.InvalidError
	if errors.As(err, &bad) {
		s.failButton(w, r, me, "button.add", target, http.StatusBadRequest, bad.Message)
		return
	}
	if err != nil {
		s.record(r, me, "button.add", target, store.ResultFailed, "an internal error")
		serverError(w, "add the button", err)
		return
	}
	s.record(r, me, "button.add", buttonTarget(app, b.Label), store.ResultOK, buttonDetail(b))
	writeJSON(w, http.StatusCreated, map[string]any{"button": b, "warnings": s.workflowWarnings(b, app)})
}

func (s *Server) updateButton(w http.ResponseWriter, r *http.Request, me store.User) {
	old, app, ok := s.loadButton(w, r)
	if !ok {
		return
	}
	var req buttonRequest
	if !readJSONMax(w, r, &req, maxButtonBody) {
		return
	}
	target := buttonTarget(app, old.Label)
	b := req.button(app.ID)
	b.ID = old.ID
	if req.Position == nil {
		b.Position = old.Position
	}

	err := store.UpdateButton(s.db, b)
	var bad *store.InvalidError
	if errors.As(err, &bad) {
		s.failButton(w, r, me, "button.change", target, http.StatusBadRequest, bad.Message)
		return
	}
	if err != nil {
		s.record(r, me, "button.change", target, store.ResultFailed, "an internal error")
		serverError(w, "change the button", err)
		return
	}
	// UpdateButton cleaned its own copy; read the tidy one back to answer with.
	b, err = store.GetButton(s.db, old.ID)
	if err != nil {
		serverError(w, "read the button", err)
		return
	}
	s.record(r, me, "button.change", buttonTarget(app, b.Label), store.ResultOK,
		"was: "+buttonDetail(old)+"; now: "+buttonDetail(b))
	writeJSON(w, http.StatusOK, map[string]any{"button": b, "warnings": s.workflowWarnings(b, app)})
}

func (s *Server) deleteButton(w http.ResponseWriter, r *http.Request, me store.User) {
	b, app, ok := s.loadButton(w, r)
	if !ok {
		return
	}
	target := buttonTarget(app, b.Label)
	if err := store.DeleteButton(s.db, b.ID); err != nil {
		s.record(r, me, "button.remove", target, store.ResultFailed, "an internal error")
		serverError(w, "remove the button", err)
		return
	}
	// Its earlier presses stay in History and in the dispatches table.
	s.record(r, me, "button.remove", target, store.ResultOK, buttonDetail(b))
	w.WriteHeader(http.StatusNoContent)
}

// ------------------------------------------------------------------- press

// pressRequest is what the confirm dialog sends: the app's name typed (for a
// button with strong confirm), the values of the asked inputs, and, for an
// admin overriding the security gate (gate.go), the reason.
type pressRequest struct {
	Confirm        string            `json:"confirm"`
	Values         map[string]string `json:"values"`
	OverrideReason string            `json:"override_reason"`
}

// newRequestID is 16 hex characters from crypto/rand: unguessable, and
// distinctive enough to find in a run's title.
func newRequestID() (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("make a request id: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// pressDetail is the line of History for a press: what was sent, and the id
// that finds the run again. The values are not secret (they are version
// numbers and environment names); a token is never among them.
func pressDetail(b store.Button, inputs map[string]string, requestID string) string {
	sent, _ := json.Marshal(inputs) // a map of strings cannot fail to encode
	return fmt.Sprintf("workflow %s @ %s, inputs %s, request_id %s", b.Workflow, b.Ref, sent, requestID)
}

// pressButton starts the button's workflow (roadmap, "Starting a run and
// finding it again"). Everything is checked before anything is sent: the role,
// the typed name, the asked values, the double press. Only then does the
// dispatch go to GitHub, and a goroutine looks for the run it started.
func (s *Server) pressButton(w http.ResponseWriter, r *http.Request, me store.User) {
	b, app, ok := s.loadButton(w, r)
	if !ok {
		return
	}
	target := buttonTarget(app, b.Label)

	refuse := func(status int, message string) {
		s.record(r, me, string(ActionPress), target, store.ResultRefused, message)
		writeError(w, status, message)
	}

	// The route let in every operator; the button may ask for more.
	if !canPress(me, b) {
		refuse(http.StatusForbidden, "That button is for "+b.Role+"s.")
		return
	}
	var req pressRequest
	if !readJSONMax(w, r, &req, maxButtonBody) {
		return
	}

	// A production button: the app's name must be typed. Checked here, not only
	// in the dialog.
	if b.StrongConfirm && strings.TrimSpace(req.Confirm) != app.Name {
		refuse(http.StatusBadRequest, "Type the app's name to confirm this button.")
		return
	}

	// Fixed inputs come from the button; asked ones from the person, checked
	// against the admin's pattern. A value the button does not ask for is
	// refused, so a person cannot add inputs of their own.
	asked := map[string]bool{}
	for _, in := range b.Inputs {
		if in.Ask {
			asked[in.Name] = true
		}
	}
	for name := range req.Values {
		if !asked[name] {
			refuse(http.StatusBadRequest, "The request has a value this button does not ask for.")
			return
		}
	}
	inputs := map[string]string{}
	for _, in := range b.Inputs {
		if !in.Ask {
			inputs[in.Name] = in.Value
			continue
		}
		if err := in.Check(req.Values[in.Name]); err != nil {
			refuse(http.StatusBadRequest, err.Error())
			return
		}
		inputs[in.Name] = req.Values[in.Name]
	}

	// The security gate comes after the checks of what was typed, so a malformed
	// press is not answered with the gate, and before the double-press check and
	// the dispatch, so a refused press leaves no trace but History.
	if !s.gatePress(w, r, me, b, app, req.OverrideReason, refuse) {
		return
	}

	requestID, err := newRequestID()
	if err != nil {
		serverError(w, "press a button", err)
		return
	}
	now := s.now().Unix()
	d, err := store.CreateDispatchUnlessBusy(s.db, store.Dispatch{
		ButtonID: b.ID, AppID: app.ID, UserID: me.ID, Username: me.Username,
		RequestID: requestID, Ref: b.Ref, Inputs: inputs, CreatedAt: now,
	}, now-int64(pressBusyFor/time.Second))
	if errors.Is(err, store.ErrButtonBusy) {
		refuse(http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.record(r, me, string(ActionPress), target, store.ResultFailed, "an internal error")
		serverError(w, "store the dispatch", err)
		return
	}

	// The request_id is the tool's, added last so no input can replace it.
	sent := make(map[string]string, len(inputs)+1)
	for name, value := range inputs {
		sent[name] = value
	}
	sent[store.RequestIDInput] = requestID

	detail := pressDetail(b, inputs, requestID)
	if err := s.gh.Dispatch(app.Owner, app.Owner, app.Repo, b.Workflow, b.Ref, sent); err != nil {
		message := "The request could not be sent."
		if isGitHubError(err) {
			message = err.Error()
		}
		if ferr := store.FinishDispatch(s.db, d.ID, store.DispatchFailed, 0, "", message); ferr != nil {
			slog.Error("record a failed dispatch", "err", ferr)
		}
		s.record(r, me, string(ActionPress), target, store.ResultFailed, detail+": "+message)
		if isGitHubError(err) {
			writeError(w, http.StatusBadGateway, message)
			return
		}
		serverError(w, "start the workflow", err)
		return
	}

	s.record(r, me, string(ActionPress), target, store.ResultOK, detail)
	go s.findRun(app, b.Workflow, target, d, clientIP(r))
	writeJSON(w, http.StatusAccepted, map[string]any{"dispatch": d})
}
