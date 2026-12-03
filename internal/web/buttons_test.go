package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"factory-node/internal/store"
)

// testClock is the GitHub client's clock, moved by the test, so the short
// freshness of a run's status can be crossed without sleeping. It is atomic
// because the goroutine that finds a run reads it while the test moves it.
type testClock struct{ ns atomic.Int64 }

func newTestClock() *testClock {
	c := &testClock{}
	c.ns.Store(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC).UnixNano())
	return c
}
func (c *testClock) Now() time.Time          { return time.Unix(0, c.ns.Load()) }
func (c *testClock) Advance(d time.Duration) { c.ns.Add(int64(d)) }

// buttonEnv is one app (Shop, octo/shop, id 1) with an admin, an operator and a
// viewer, and a GitHub that finds runs within milliseconds.
type buttonEnv struct {
	t                       *testing.T
	a                       *testApp
	fake                    *fakeGH
	clock                   *testClock
	admin, operator, viewer *http.Cookie
}

func newButtonEnv(t *testing.T) *buttonEnv {
	t.Helper()
	a := newTestApp(t)
	e := &buttonEnv{t: t, a: a, fake: a.useFakeGitHub(), clock: newTestClock()}
	a.s.gh.Now = e.clock.Now
	// A run is looked for every 5 ms for 400 ms, not every 3 s for 2 minutes.
	a.s.pollEvery, a.s.findFor = 5*time.Millisecond, 400*time.Millisecond
	_, e.admin = a.user("ada", store.RoleAdmin)
	_, e.operator = a.user("otto", store.RoleOperator)
	_, e.viewer = a.user("vera", store.RoleViewer)

	want(t, a.do("POST", "/api/github/accounts", e.admin, map[string]string{"login": "octo"}), http.StatusCreated)
	want(t, a.do("POST", "/api/github/accounts/1/token", e.admin, map[string]string{"token": webFakeToken}), http.StatusNoContent)
	want(t, a.do("POST", "/api/apps", e.admin, map[string]any{"repo": "octo/shop", "name": "Shop"}), http.StatusCreated)
	return e
}

func stagingButton() map[string]any {
	return map[string]any{
		"label": "Deploy staging", "workflow": "deploy.yml", "ref": "main", "role": "operator",
		"inputs": []map[string]any{{"name": "environment", "value": "staging"}},
	}
}

func productionButton() map[string]any {
	return map[string]any{
		"label": "Deploy production", "workflow": "deploy.yml", "ref": "main", "role": "admin", "strong_confirm": true,
		"inputs": []map[string]any{{"name": "environment", "value": "production"}},
	}
}

func releaseButton() map[string]any {
	return map[string]any{
		"label": "Release", "workflow": "deploy.yml", "ref": "main", "role": "operator",
		"inputs": []map[string]any{{"name": "version", "ask": true, "label": "Version", "pattern": `v?[0-9]+\.[0-9]+\.[0-9]+`}},
	}
}

// button makes a button as the admin and returns its id.
func (e *buttonEnv) button(req map[string]any) int {
	e.t.Helper()
	rec := e.a.do("POST", "/api/apps/1/buttons", e.admin, req)
	want(e.t, rec, http.StatusCreated)
	var answer struct {
		Button struct {
			ID int `json:"id"`
		} `json:"button"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || answer.Button.ID == 0 {
		e.t.Fatalf("created button: %s (%v)", rec.Body.String(), err)
	}
	return answer.Button.ID
}

func (e *buttonEnv) press(buttonID int, who *http.Cookie, body any) int {
	rec := e.a.do("POST", "/api/buttons/"+itoa(buttonID)+"/run", who, body)
	return rec.Code
}

// last is the newest dispatch of the button.
func (e *buttonEnv) last(buttonID int) (store.Dispatch, bool) {
	e.t.Helper()
	all, err := store.LastDispatches(e.a.db, 1)
	if err != nil {
		e.t.Fatal(err)
	}
	d, ok := all[int64(buttonID)]
	return d, ok
}

// waitFor ends the test with a message if the condition does not hold within 3 s.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("gave up waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitState waits until the button's newest dispatch is in the state, and its
// History line is written (the finder writes it just after the state).
func (e *buttonEnv) waitState(buttonID int, state string) store.Dispatch {
	e.t.Helper()
	var d store.Dispatch
	waitFor(e.t, "the dispatch to be "+state, func() bool {
		var ok bool
		d, ok = e.last(buttonID)
		return ok && d.State == state
	})
	waitFor(e.t, "the History line of the run", func() bool {
		for _, ev := range e.a.events() {
			if ev.Action == "button.run" && strings.Contains(ev.Detail, d.RequestID) {
				return true
			}
		}
		return false
	})
	return d
}

// sentBody is what GitHub received in the n-th dispatch (from 0).
func (e *buttonEnv) sentBody(n int) (ref string, inputs map[string]string) {
	e.t.Helper()
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	var sent struct {
		Ref    string            `json:"ref"`
		Inputs map[string]string `json:"inputs"`
	}
	if n >= len(e.fake.dispatches) {
		e.t.Fatalf("GitHub received %d dispatches, not %d", len(e.fake.dispatches), n+1)
	}
	if err := json.Unmarshal([]byte(e.fake.dispatches[n]), &sent); err != nil {
		e.t.Fatal(err)
	}
	return sent.Ref, sent.Inputs
}

// event finds the newest History line with this action and result.
func (e *buttonEnv) event(action, result string) (store.Event, bool) {
	for _, ev := range e.a.events() {
		if ev.Action == action && ev.Result == result {
			return ev, true
		}
	}
	return store.Event{}, false
}

// overview reads the Overview as somebody, and returns the first card.
func (e *buttonEnv) overview(who *http.Cookie) (card struct {
	Buttons []struct {
		Label    string `json:"label"`
		CanPress bool   `json:"can_press"`
		Last     *struct {
			State    string `json:"state"`
			Username string `json:"username"`
			RunID    int    `json:"run_id"`
			RunURL   string `json:"run_url"`
			Error    string `json:"error"`
			Run      *struct {
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"run"`
		} `json:"last"`
	} `json:"buttons"`
}, refresh int) {
	e.t.Helper()
	rec := e.a.do("GET", "/api/apps", who, nil)
	want(e.t, rec, http.StatusOK)
	var answer struct {
		Apps    []json.RawMessage `json:"apps"`
		Refresh int               `json:"refresh_seconds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || len(answer.Apps) != 1 {
		e.t.Fatalf("overview: %s (%v)", rec.Body.String(), err)
	}
	if err := json.Unmarshal(answer.Apps[0], &card); err != nil {
		e.t.Fatal(err)
	}
	return card, answer.Refresh
}

func (e *buttonEnv) setRunStatus(status string) {
	e.fake.mu.Lock()
	e.fake.runStatus = status
	e.fake.mu.Unlock()
}

var requestIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// "Deploy staging pressed by an operator starts the run, the card shows it
// running and then a tick, and History links that press to that run."
func TestAnOperatorPressesAnOperatorButtonAndTheRunIsFound(t *testing.T) {
	e := newButtonEnv(t)
	staging := e.button(stagingButton())
	e.setRunStatus("queued")

	if got := e.press(staging, e.operator, map[string]any{}); got != http.StatusAccepted {
		t.Fatalf("press: status %d", got)
	}

	// GitHub got the button's ref and fixed input, and the tool's request_id.
	ref, inputs := e.sentBody(0)
	if ref != "main" || inputs["environment"] != "staging" || len(inputs) != 2 || !requestIDPattern.MatchString(inputs["request_id"]) {
		t.Errorf("GitHub received ref %q, inputs %v", ref, inputs)
	}
	if !e.fake.saw("/repos/octo/shop/actions/workflows/deploy.yml/dispatches") {
		t.Errorf("the dispatch went elsewhere: %v", e.fake.requested)
	}

	// The run is found by the id in its title: run 77, not the older run 76.
	d := e.waitState(staging, store.DispatchFound)
	if d.RunID != 77 || d.RunURL != "https://github.com/octo/shop/actions/runs/77" || d.Username != "otto" {
		t.Errorf("dispatch: %+v", d)
	}
	if d.RequestID != inputs["request_id"] || d.Ref != "main" || d.Inputs["environment"] != "staging" || len(d.Inputs) != 1 {
		t.Errorf("the dispatch row does not match what was sent: %+v", d)
	}
	if !e.fake.saw("event=workflow_dispatch") || !e.fake.saw("created=%3E%3D") {
		t.Errorf("the runs were not asked for as the roadmap says: %v", e.fake.requested)
	}

	// History: the press with its inputs and id, and the run it led to, linked.
	press, ok := e.event("button.press", store.ResultOK)
	if !ok || press.Username != "otto" || !strings.Contains(press.Detail, `"environment":"staging"`) || !strings.Contains(press.Detail, inputs["request_id"]) {
		t.Errorf("the press line: %+v", press)
	}
	run, ok := e.event("button.run", store.ResultOK)
	if !ok || !strings.Contains(run.Detail, "https://github.com/octo/shop/actions/runs/77") || run.Username != "otto" || !strings.Contains(run.Target, "Deploy staging") {
		t.Errorf("the run line: %+v", run)
	}

	// The card, for a viewer and for the operator: the run is queued, so the page
	// is told to ask again in 3 s.
	card, refresh := e.overview(e.viewer)
	if len(card.Buttons) != 1 || card.Buttons[0].CanPress || card.Buttons[0].Last == nil || card.Buttons[0].Last.State != "found" ||
		card.Buttons[0].Last.Run == nil || card.Buttons[0].Last.Run.Status != "queued" {
		t.Fatalf("card for a viewer: %+v", card)
	}
	if refresh != 3 {
		t.Errorf("refresh = %d while a run is queued, want 3", refresh)
	}
	if card, _ := e.overview(e.operator); !card.Buttons[0].CanPress {
		t.Error("an operator cannot press an operator button")
	}

	// It runs, and then it ends: each change shows within one refresh (3 s later).
	e.setRunStatus("in_progress")
	e.clock.Advance(3 * time.Second)
	if card, refresh := e.overview(e.viewer); card.Buttons[0].Last.Run.Status != "in_progress" || refresh != 3 {
		t.Errorf("in progress: %+v, refresh %d", card.Buttons[0].Last.Run, refresh)
	}
	e.setRunStatus("")
	e.clock.Advance(3 * time.Second)
	card, refresh = e.overview(e.viewer)
	if r := card.Buttons[0].Last.Run; r.Status != "completed" || r.Conclusion != "success" {
		t.Errorf("finished: %+v", r)
	}
	if refresh != 10 {
		t.Errorf("refresh = %d after the run ended, want 10", refresh)
	}

	// The App page has the same buttons.
	rec := e.a.do("GET", "/api/apps/1/runs", e.viewer, nil)
	want(t, rec, http.StatusOK)
	if buttons := decode(t, rec)["buttons"].([]any); len(buttons) != 1 {
		t.Errorf("app page buttons: %s", rec.Body.String())
	}
}

// "An operator cannot press Deploy production (403, in History)."
func TestAnOperatorCannotPressAnAdminButton(t *testing.T) {
	e := newButtonEnv(t)
	production := e.button(productionButton())

	body := map[string]any{"confirm": "Shop"} // even with the right name typed
	if got := e.press(production, e.operator, body); got != http.StatusForbidden {
		t.Errorf("operator on an admin button: status %d, want 403", got)
	}
	if got := e.press(production, e.viewer, body); got != http.StatusForbidden {
		t.Errorf("viewer: status %d, want 403", got)
	}
	if e.fake.dispatchCount() != 0 {
		t.Error("a refused press reached GitHub")
	}
	found := false
	for _, ev := range e.a.events() {
		if ev.Action == string(ActionPress) && ev.Result == store.ResultRefused && ev.Username == "otto" && strings.Contains(ev.Target, "Deploy production") {
			found = true
		}
	}
	if !found {
		t.Error("the operator's refused press is not in History under their name")
	}
	if _, pressed := e.last(production); pressed {
		t.Error("a refused press left a dispatch")
	}

	// The admin can (with the name typed).
	if got := e.press(production, e.admin, body); got != http.StatusAccepted {
		t.Errorf("admin: status %d", got)
	}
	e.waitState(production, store.DispatchFound)
}

// "Pressing twice quickly starts one run."
func TestPressingTwiceQuicklySendsOneDispatch(t *testing.T) {
	e := newButtonEnv(t)
	e.fake.noRunName = true // so the first press stays "dispatched" until the finder gives up
	staging := e.button(stagingButton())

	if got := e.press(staging, e.operator, map[string]any{}); got != http.StatusAccepted {
		t.Fatalf("first press: %d", got)
	}
	if got := e.press(staging, e.operator, map[string]any{}); got != http.StatusConflict {
		t.Errorf("second press: %d, want 409", got)
	}
	if e.fake.dispatchCount() != 1 {
		t.Errorf("GitHub received %d dispatches, want 1", e.fake.dispatchCount())
	}
	if _, ok := e.event("button.press", store.ResultRefused); !ok {
		t.Error("the refused second press is not in History")
	}
	e.waitState(staging, store.DispatchNotFound) // let the finder end before the test does
}

// "A workflow whose run-name lacks the id ends as run not found with the hint."
func TestARunNameWithoutTheIdEndsAsNotFound(t *testing.T) {
	e := newButtonEnv(t)
	e.fake.noRunName = true
	staging := e.button(stagingButton())

	if got := e.press(staging, e.operator, map[string]any{}); got != http.StatusAccepted {
		t.Fatalf("press: %d", got)
	}
	d := e.waitState(staging, store.DispatchNotFound)
	if d.RunID != 0 || !strings.Contains(d.Error, "run-name") || !strings.Contains(d.Error, "inputs.request_id") {
		t.Errorf("dispatch: %+v", d)
	}
	ev, ok := e.event("button.run", store.ResultFailed)
	if !ok || !strings.Contains(ev.Detail, "inputs.request_id") {
		t.Errorf("History: %+v", ev)
	}
	if _, ok := e.event("button.run", store.ResultOK); ok {
		t.Error("a run was recorded as found")
	}

	// The card says so, and no longer asks for a fast refresh.
	card, refresh := e.overview(e.viewer)
	if l := card.Buttons[0].Last; l == nil || l.State != "not_found" || !strings.Contains(l.Error, "run-name") {
		t.Errorf("card: %+v", card.Buttons[0].Last)
	}
	if refresh != 10 {
		t.Errorf("refresh = %d, want 10", refresh)
	}

	// Not blocked any more: the next press goes out.
	if got := e.press(staging, e.operator, map[string]any{}); got != http.StatusAccepted {
		t.Errorf("press after not_found: %d", got)
	}
	e.waitTwoEnded(staging)
}

// waitTwoEnded waits until two dispatches of the button have ended (the second
// press of a test that presses twice).
func (e *buttonEnv) waitTwoEnded(buttonID int) {
	e.t.Helper()
	waitFor(e.t, "the second dispatch to end", func() bool {
		var n int
		err := e.a.db.QueryRow(`SELECT COUNT(*) FROM history WHERE action = 'button.run'`).Scan(&n)
		return err == nil && n >= 2
	})
}

func TestAskedInputsAndStrongConfirmAreCheckedOnTheServer(t *testing.T) {
	e := newButtonEnv(t)
	release := e.button(releaseButton())
	production := e.button(productionButton())

	// An asked value that does not match, is missing, is too long, or is not
	// asked for at all: 400, and nothing is sent.
	for why, values := range map[string]map[string]string{
		"missing":          {},
		"too short":        {"version": "1.2"},
		"text before":      {"version": "x1.2.3"},
		"text after":       {"version": "1.2.3 "},
		"a command":        {"version": "1.2.3; rm -rf /"},
		"too long":         {"version": strings.Repeat("1", 201)},
		"an input of one's own": {"version": "1.2.3", "extra": "x"},
	} {
		if got := e.press(release, e.operator, map[string]any{"values": values}); got != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", why, got)
		}
	}
	// Strong confirm: nothing typed, a wrong name, or the right name in another case.
	for _, typed := range []string{"", "shop", "Shop 2", "Store"} {
		if got := e.press(production, e.admin, map[string]any{"confirm": typed}); got != http.StatusBadRequest {
			t.Errorf("confirm %q: status %d, want 400", typed, got)
		}
	}
	if n := e.fake.dispatchCount(); n != 0 {
		t.Fatalf("%d refused presses reached GitHub", n)
	}
	if _, ok := e.event("button.press", store.ResultRefused); !ok {
		t.Error("the refusals are not in History")
	}
	if _, pressed := e.last(release); pressed {
		t.Error("a refused press left a dispatch")
	}

	// The right values go through, and the asked one is sent with the tool's id.
	if got := e.press(release, e.operator, map[string]any{"values": map[string]string{"version": "v1.2.3"}}); got != http.StatusAccepted {
		t.Fatalf("a good version: status %d", got)
	}
	if _, inputs := e.sentBody(0); inputs["version"] != "v1.2.3" || !requestIDPattern.MatchString(inputs["request_id"]) || len(inputs) != 2 {
		t.Errorf("sent %v", inputs)
	}
	e.waitState(release, store.DispatchFound)

	// The fake's clock is frozen, so the list of runs the first finder read would
	// be served again from memory: move it, as time would.
	e.clock.Advance(10 * time.Second)
	if got := e.press(production, e.admin, map[string]any{"confirm": " Shop "}); got != http.StatusAccepted {
		t.Fatalf("the right name: status %d", got)
	}
	if _, inputs := e.sentBody(1); inputs["environment"] != "production" {
		t.Errorf("sent %v", inputs)
	}
	e.waitState(production, store.DispatchFound)
}

func TestGitHubRefusingTheDispatchIsRecordedAsFailed(t *testing.T) {
	e := newButtonEnv(t)
	staging := e.button(stagingButton())
	e.fake.mu.Lock()
	e.fake.dispatchStatus = http.StatusUnprocessableEntity
	e.fake.mu.Unlock()

	rec := e.a.do("POST", "/api/buttons/"+itoa(staging)+"/run", e.operator, map[string]any{})
	want(t, rec, http.StatusBadGateway) // never 401: the page takes that to mean "your session ended"
	sentence, _ := decode(t, rec)["error"].(string)
	if !strings.Contains(sentence, "GitHub refused to start the workflow") || !strings.Contains(sentence, "Unexpected inputs provided") {
		t.Errorf("the answer: %q", sentence)
	}

	d, ok := e.last(staging)
	if !ok || d.State != store.DispatchFailed || d.Error != sentence || d.RunID != 0 {
		t.Errorf("dispatch: %+v", d)
	}
	ev, ok := e.event("button.press", store.ResultFailed)
	if !ok || !strings.Contains(ev.Detail, "GitHub refused to start the workflow") {
		t.Errorf("History: %+v", ev)
	}
	if e.fake.saw("event=workflow_dispatch") {
		t.Error("the tool looked for a run that was never started")
	}
	card, refresh := e.overview(e.viewer)
	if l := card.Buttons[0].Last; l == nil || l.State != "failed" || l.Error != sentence {
		t.Errorf("card: %+v", card.Buttons[0].Last)
	}
	if refresh != 10 {
		t.Errorf("refresh = %d, want 10", refresh)
	}

	// A failed press does not block the button: when GitHub is well, it goes out.
	e.fake.mu.Lock()
	e.fake.dispatchStatus = 0
	e.fake.mu.Unlock()
	if got := e.press(staging, e.operator, map[string]any{}); got != http.StatusAccepted {
		t.Fatalf("press after the failure: %d", got)
	}
	e.waitState(staging, store.DispatchFound)
}

func TestButtonEditorValidatesAndWarns(t *testing.T) {
	e := newButtonEnv(t)
	tooMany := []map[string]any{}
	for i := 0; i < 10; i++ {
		tooMany = append(tooMany, map[string]any{"name": "n" + itoa(i), "value": "x"})
	}

	with := func(key string, value any) map[string]any {
		req := stagingButton()
		req[key] = value
		return req
	}
	input := func(in ...map[string]any) []map[string]any { return in }
	bad := map[string]map[string]any{
		"request_id is reserved":  with("inputs", input(map[string]any{"name": "request_id", "value": "x"})),
		"a bad input name":        with("inputs", input(map[string]any{"name": "a b", "value": "x"})),
		"a name twice":            with("inputs", input(map[string]any{"name": "a", "value": "x"}, map[string]any{"name": "a", "value": "y"})),
		"a bad pattern":           with("inputs", input(map[string]any{"name": "v", "ask": true, "pattern": "(["})),
		"an asked one, no pattern": with("inputs", input(map[string]any{"name": "v", "ask": true})),
		"ten inputs":              with("inputs", tooMany),
		"a ref with ..":           with("ref", "main..x"),
		"a ref with a space":      with("ref", "my branch"),
		"a workflow path":         with("workflow", "../deploy.yml"),
		"a workflow that is not yaml": with("workflow", "deploy.sh"),
		"a role nobody has":       with("role", "root"),
		"a role that cannot press": with("role", "viewer"),
		"an empty label":          with("label", "  "),
		"a position too big":      with("position", 10000),
	}
	for why, req := range bad {
		rec := e.a.do("POST", "/api/apps/1/buttons", e.admin, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", why, rec.Code, strings.TrimSpace(rec.Body.String()))
		}
	}
	if all, _ := store.ListButtons(e.a.db, 1); len(all) != 0 {
		t.Errorf("%d buttons were stored from bad requests", len(all))
	}
	if _, ok := e.event("button.add", store.ResultFailed); !ok {
		t.Error("the refused buttons are not in History")
	}
	want(t, e.a.do("POST", "/api/apps/999/buttons", e.admin, stagingButton()), http.StatusNotFound)

	warnings := func(rec interface{ Bytes() []byte }) []any {
		var answer struct {
			Warnings []any `json:"warnings"`
		}
		if err := json.Unmarshal(rec.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		return answer.Warnings
	}

	// A workflow with neither workflow_dispatch nor request_id: a warning for each,
	// and the button is saved all the same.
	e.fake.mu.Lock()
	e.fake.workflowText = "on: push\n"
	e.fake.mu.Unlock()
	rec := e.a.do("POST", "/api/apps/1/buttons", e.admin, stagingButton())
	want(t, rec, http.StatusCreated)
	if w := warnings(rec.Body); len(w) != 2 || !strings.Contains(w[0].(string), "workflow_dispatch") || !strings.Contains(w[1].(string), "request_id") {
		t.Errorf("warnings: %s", rec.Body.String())
	}
	id := idOfButton(t, rec.Body.Bytes())

	// Only request_id missing.
	e.fake.mu.Lock()
	e.fake.workflowText = "on: workflow_dispatch\n"
	e.fake.mu.Unlock()
	edit := stagingButton()
	edit["label"], edit["role"], edit["position"] = "Deploy to staging", "admin", 7
	rec = e.a.do("POST", "/api/buttons/"+itoa(id), e.admin, edit)
	want(t, rec, http.StatusOK)
	if w := warnings(rec.Body); len(w) != 1 || !strings.Contains(w[0].(string), "request_id") {
		t.Errorf("warnings after the edit: %s", rec.Body.String())
	}
	got, err := store.GetButton(e.a.db, int64(id))
	if err != nil || got.Label != "Deploy to staging" || got.Role != "admin" || got.Position != 7 {
		t.Errorf("after the edit: %+v, %v", got, err)
	}
	// An edit that does not say the position keeps it.
	edit = stagingButton()
	delete(edit, "position")
	want(t, e.a.do("POST", "/api/buttons/"+itoa(id), e.admin, edit), http.StatusOK)
	if got, _ := store.GetButton(e.a.db, int64(id)); got.Position != 7 {
		t.Errorf("the position changed to %d", got.Position)
	}
	want(t, e.a.do("POST", "/api/buttons/"+itoa(id), e.admin, with("ref", "a b")), http.StatusBadRequest)

	// A file GitHub cannot show is a warning too, not an error.
	e.fake.mu.Lock()
	e.fake.workflowText = ""
	e.fake.mu.Unlock()
	rec = e.a.do("POST", "/api/apps/1/buttons", e.admin, productionButton())
	want(t, rec, http.StatusCreated)
	if w := warnings(rec.Body); len(w) != 1 || !strings.Contains(w[0].(string), "could not be read") {
		t.Errorf("warnings for a missing file: %s", rec.Body.String())
	}
	// A new button without a position goes last.
	if got, _ := store.GetButton(e.a.db, int64(idOfButton(t, rec.Body.Bytes()))); got.Position != 8 {
		t.Errorf("a new button's position = %d, want 8", got.Position)
	}

	// A good workflow: no warnings.
	e.fake.mu.Lock()
	e.fake.workflowText = goodWorkflow
	e.fake.mu.Unlock()
	rec = e.a.do("POST", "/api/apps/1/buttons", e.admin, releaseButton())
	want(t, rec, http.StatusCreated)
	if w := warnings(rec.Body); len(w) != 0 {
		t.Errorf("warnings for a good workflow: %s", rec.Body.String())
	}

	// Removing: gone, and a press of it is a 404.
	want(t, e.a.do("POST", "/api/buttons/"+itoa(id)+"/delete", e.admin, nil), http.StatusNoContent)
	want(t, e.a.do("POST", "/api/buttons/"+itoa(id)+"/delete", e.admin, nil), http.StatusNotFound)
	want(t, e.a.do("POST", "/api/buttons/"+itoa(id)+"/run", e.operator, map[string]any{}), http.StatusNotFound)
	for _, action := range []string{"button.add", "button.change", "button.remove"} {
		if _, ok := e.event(action, store.ResultOK); !ok {
			t.Errorf("History has no ok line for %s", action)
		}
	}

	// Removing the app removes its buttons.
	want(t, e.a.do("POST", "/api/apps/1/delete", e.admin, nil), http.StatusNoContent)
	if all, _ := store.ListButtons(e.a.db, 1); len(all) != 0 {
		t.Errorf("%d buttons outlived their app", len(all))
	}
}

func idOfButton(t *testing.T, body []byte) int {
	t.Helper()
	var answer struct {
		Button struct {
			ID int `json:"id"`
		} `json:"button"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.Button.ID == 0 {
		t.Fatalf("no button in %s (%v)", body, err)
	}
	return answer.Button.ID
}

// The routes of FN3 against the roles, on top of the walk over the whole route
// table in server_test.go.
func TestButtonRoutesAndTheirRoles(t *testing.T) {
	e := newButtonEnv(t)
	id := e.button(stagingButton())

	for _, line := range []string{"POST /api/apps/1/buttons", "POST /api/buttons/" + itoa(id), "POST /api/buttons/" + itoa(id) + "/delete"} {
		method, path, _ := strings.Cut(line, " ")
		for _, who := range []*http.Cookie{e.viewer, e.operator} {
			want(t, e.a.do(method, path, who, stagingButton()), http.StatusForbidden)
		}
		want(t, e.a.do(method, path, nil, stagingButton()), http.StatusUnauthorized)
	}
	want(t, e.a.do("POST", "/api/buttons/"+itoa(id)+"/run", e.viewer, map[string]any{}), http.StatusForbidden)
	want(t, e.a.do("POST", "/api/buttons/"+itoa(id)+"/run", nil, map[string]any{}), http.StatusUnauthorized)
	want(t, e.a.do("POST", "/api/buttons/999/run", e.operator, map[string]any{}), http.StatusNotFound)
	want(t, e.a.do("POST", "/api/buttons/abc/run", e.operator, map[string]any{}), http.StatusNotFound)
	if e.fake.dispatchCount() != 0 {
		t.Error("a refused press reached GitHub")
	}

	// A request from another site is refused before any of this (Secure), for a press too.
	req := httptest.NewRequest("POST", "/api/buttons/"+itoa(id)+"/run", bytes.NewReader([]byte("{}")))
	req.AddCookie(e.operator)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	Secure(e.a.mux).ServeHTTP(rec, req)
	want(t, rec, http.StatusForbidden)
	if e.fake.dispatchCount() != 0 {
		t.Error("a cross-site press reached GitHub")
	}
}

func TestCanPress(t *testing.T) {
	user := func(role string, disabled bool) store.User { return store.User{Role: role, Disabled: disabled} }
	button := func(role string) store.Button { return store.Button{Role: role} }
	cases := []struct {
		who  store.User
		on   store.Button
		want bool
	}{
		{user(store.RoleViewer, false), button(store.ButtonOperator), false},
		{user(store.RoleOperator, false), button(store.ButtonOperator), true},
		{user(store.RoleOperator, false), button(store.ButtonAdmin), false},
		{user(store.RoleAdmin, false), button(store.ButtonOperator), true},
		{user(store.RoleAdmin, false), button(store.ButtonAdmin), true},
		{user(store.RoleAdmin, true), button(store.ButtonOperator), false}, // disabled
		{user(store.RoleAdmin, false), button("viewer"), false},            // a role nobody may press as
		{user(store.RoleAdmin, false), button(""), false},
	}
	for _, c := range cases {
		if got := canPress(c.who, c.on); got != c.want {
			t.Errorf("canPress(%s, button for %q) = %v, want %v", c.who.Role, c.on.Role, got, c.want)
		}
	}
	if !can(user(store.RoleOperator, false), ActionPress) || can(user(store.RoleViewer, false), ActionPress) {
		t.Error("ActionPress is for operators and up")
	}
}

// "At server start, leftover dispatched rows become not_found": what was
// following them died with the old process.
func TestDispatchesLeftOverFromAnEarlierRunAreExpiredAtStart(t *testing.T) {
	a := newTestApp(t)
	d, err := store.CreateDispatchUnlessBusy(a.db, store.Dispatch{
		ButtonID: 1, AppID: 1, UserID: 1, Username: "otto", RequestID: "0123456789abcdef", Ref: "main",
		Inputs: map[string]string{}, CreatedAt: time.Now().Unix() - 300,
	}, 0)
	if err != nil {
		t.Fatal(err)
	}

	NewServer(a.db, a.dir) // a new process starts

	last, err := store.LastDispatches(a.db, 1)
	if err != nil || last[1].ID != d.ID || last[1].State != store.DispatchNotFound || !strings.Contains(last[1].Error, "restarted") {
		t.Errorf("after the start: %+v, %v", last, err)
	}
}
