package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"factory-node/internal/store"
)

const (
	freshScan = "2026-12-13T02:00:00Z" // a day before "now" (14 December 2026, noon)
	staleScan = "2026-12-05T12:00:00Z" // exactly 9 days before
	goodWhy   = "Hotfix for the checkout outage, the scan is queued"
)

// newGateEnv is a buttonEnv whose GitHub also holds security summaries: dispatches
// and runs go to the ordinary fake, artifact calls to a secFake. The counter says
// how many artifact calls were made, so a test can show a press made none.
func newGateEnv(t *testing.T) (*buttonEnv, *secFake, *atomic.Int32) {
	t.Helper()
	e := newButtonEnv(t)

	f := &secFake{lists: map[string]int64{}, zips: map[int64][]byte{}, failing: map[string]bool{}, downloads: map[int64]int{}}
	storage := httptest.NewTLSServer(http.HandlerFunc(f.storage))
	t.Cleanup(storage.Close)
	f.storageURL = storage.URL

	reads := &atomic.Int32{}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/actions/artifacts") {
			reads.Add(1)
			f.api(w, r)
			return
		}
		e.fake.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)

	e.a.s.gh.BaseURL = front.URL
	e.a.s.gh.HTTP = storage.Client() // trusts the storage's certificate
	e.a.s.clock = func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }
	return e, f, reads
}

// cleanSummary is a summary of tool with no critical finding.
func cleanSummary(tool, scannedAt string) string {
	return strings.Replace(secSummary(tool, scannedAt, 0), `"critical":1`, `"critical":0`, 1)
}

func gatedProduction() map[string]any {
	b := productionButton()
	b["gated"] = true
	return b
}

func gatedStaging() map[string]any {
	b := stagingButton()
	b["gated"] = true
	return b
}

// gateOf reads the problems out of a 409.
func gateOf(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	want(t, rec, http.StatusConflict)
	var answer struct {
		Error string   `json:"error"`
		Gate  []string `json:"gate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || answer.Error == "" || len(answer.Gate) == 0 {
		t.Fatalf("a gate refusal is {error, gate}: %s (%v)", rec.Body.String(), err)
	}
	return answer.Gate
}

func (e *buttonEnv) pressRec(buttonID int, who *http.Cookie, body any) *httptest.ResponseRecorder {
	return e.a.do("POST", "/api/buttons/"+itoa(buttonID)+"/run", who, body)
}

// noTrace checks that a refused press reached nothing: not GitHub, not the dispatches.
func (e *buttonEnv) noTrace(buttonID int) {
	e.t.Helper()
	if e.fake.dispatchCount() != 0 {
		e.t.Error("a refused press reached GitHub")
	}
	if _, pressed := e.last(buttonID); pressed {
		e.t.Error("a refused press left a dispatch")
	}
}

// "A gated Deploy production is refused while the summary is 9 days old."
func TestAGatedPressIsRefusedWhenTheSummaryIsStale(t *testing.T) {
	e, f, _ := newGateEnv(t)
	f.add(t, "shop", "gitleaks", 1, cleanSummary("gitleaks", staleScan))
	production := e.button(gatedProduction())

	gate := gateOf(t, e.pressRec(production, e.admin, map[string]any{"confirm": "Shop"}))
	if len(gate) != 1 || !strings.Contains(gate[0], "gitleaks") || !strings.Contains(gate[0], "9 days old") {
		t.Errorf("problems: %v", gate)
	}
	e.noTrace(production)

	ev, ok := e.event("button.gate.refused", store.ResultRefused)
	if !ok || ev.Username != "ada" || !strings.Contains(ev.Target, "Deploy production") || !strings.Contains(ev.Detail, "9 days old") {
		t.Errorf("the refusal in History: %+v (found %v)", ev, ok)
	}
}

func TestAGatedPressIsRefusedOnCriticalFindings(t *testing.T) {
	e, f, _ := newGateEnv(t)
	f.add(t, "shop", "trivy-fs", 1, strings.Replace(cleanSummary("trivy-fs", freshScan), `"critical":0`, `"critical":2`, 1))
	production := e.button(gatedProduction())

	gate := gateOf(t, e.pressRec(production, e.admin, map[string]any{"confirm": "Shop"}))
	if len(gate) != 1 || gate[0] != "trivy-fs: 2 critical findings" {
		t.Errorf("problems: %v", gate)
	}
	e.noTrace(production)
}

func TestAGatedPressIsRefusedWhenThereIsNoSummary(t *testing.T) {
	e, _, _ := newGateEnv(t)
	production := e.button(gatedProduction())

	gate := gateOf(t, e.pressRec(production, e.admin, map[string]any{"confirm": "Shop"}))
	if len(gate) != 1 || gate[0] != "no security summary" {
		t.Errorf("problems: %v", gate)
	}
	e.noTrace(production)
}

// A tool without an artifact is not a problem by itself: only "no summary at all" is.
// A fresh clean summary of one tool is enough, and the press goes through.
func TestACleanFreshSummaryLetsAGatedPressThrough(t *testing.T) {
	e, f, _ := newGateEnv(t)
	f.add(t, "shop", "gitleaks", 1, cleanSummary("gitleaks", freshScan))
	production := e.button(gatedProduction())

	want(t, e.pressRec(production, e.admin, map[string]any{"confirm": "Shop"}), http.StatusAccepted)
	e.waitState(production, store.DispatchFound)
	if e.fake.dispatchCount() != 1 {
		t.Errorf("dispatches: %d, want 1", e.fake.dispatchCount())
	}
	for _, action := range []string{"button.gate.refused", "button.gate.override"} {
		for _, result := range []string{store.ResultRefused, store.ResultOK} {
			if _, found := e.event(action, result); found {
				t.Errorf("a clean press wrote %s", action)
			}
		}
	}
}

// Fail closed: when GitHub cannot be asked, the answer is "no", not "all clear".
func TestAGatedPressIsRefusedWhenTheSummaryCannotBeRead(t *testing.T) {
	e, f, _ := newGateEnv(t)
	f.fail("shop", "gitleaks")
	production := e.button(gatedProduction())

	gate := gateOf(t, e.pressRec(production, e.admin, map[string]any{"confirm": "Shop"}))
	if len(gate) != 1 || !strings.Contains(gate[0], "could not read the security summary") {
		t.Errorf("problems: %v", gate)
	}
	e.noTrace(production)
}

// "An admin's override with a reason goes through, and History shows who, why and
// the summary it overrode."
func TestAnAdminOverridesTheGateWithAReason(t *testing.T) {
	e, f, _ := newGateEnv(t)
	f.add(t, "shop", "gitleaks", 7, cleanSummary("gitleaks", staleScan))
	production := e.button(gatedProduction())

	body := map[string]any{"confirm": "Shop", "override_reason": "  " + goodWhy + "  "}
	want(t, e.pressRec(production, e.admin, body), http.StatusAccepted)
	e.waitState(production, store.DispatchFound)
	if e.fake.dispatchCount() != 1 {
		t.Errorf("dispatches: %d, want 1", e.fake.dispatchCount())
	}

	ev, ok := e.event("button.gate.override", store.ResultOK)
	if !ok || ev.Username != "ada" || !strings.Contains(ev.Target, "Deploy production") {
		t.Fatalf("the override in History: %+v (found %v)", ev, ok)
	}
	for _, part := range []string{"reason: " + goodWhy + ";", "gitleaks: stale", "critical 0", "scanned_at 2026-12-05T12:00:00Z", "artifact 7", "9 days old"} {
		if !strings.Contains(ev.Detail, part) {
			t.Errorf("the override line lacks %q: %s", part, ev.Detail)
		}
	}
	// The press itself is in History as usual.
	if _, ok := e.event("button.press", store.ResultOK); !ok {
		t.Error("the press is not in History")
	}
}

// The reason is the admin's alone: an operator sending one is refused, not let through.
func TestAnOperatorCannotOverrideTheGate(t *testing.T) {
	e, f, _ := newGateEnv(t)
	f.add(t, "shop", "gitleaks", 1, cleanSummary("gitleaks", staleScan))
	staging := e.button(gatedStaging())

	want(t, e.pressRec(staging, e.operator, map[string]any{"override_reason": goodWhy}), http.StatusForbidden)
	e.noTrace(staging)
	ev, ok := e.event("button.gate.refused", store.ResultRefused)
	if !ok || ev.Username != "otto" || !strings.Contains(ev.Detail, "needs an admin") {
		t.Errorf("the refusal in History: %+v (found %v)", ev, ok)
	}
	if _, found := e.event("button.gate.override", store.ResultOK); found {
		t.Error("an operator's override reached History as granted")
	}

	// Without a reason the operator gets the ordinary gate answer.
	gateOf(t, e.pressRec(staging, e.operator, map[string]any{}))
}

func TestAnOverrideReasonMustBeValid(t *testing.T) {
	e, f, _ := newGateEnv(t)
	f.add(t, "shop", "gitleaks", 1, cleanSummary("gitleaks", staleScan))
	production := e.button(gatedProduction())

	bad := map[string]string{
		"five characters":       "short",
		"spaces only":           "            ",
		"a line break":          "a reason that\nhas two lines",
		"a control character":   "a reason with a \x07 bell",
		"more than 500 letters": strings.Repeat("x", 501),
	}
	for why, reason := range bad {
		rec := e.pressRec(production, e.admin, map[string]any{"confirm": "Shop", "override_reason": reason})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", why, rec.Code, rec.Body.String())
		}
	}
	e.noTrace(production)
	if _, found := e.event("button.gate.override", store.ResultOK); found {
		t.Error("a bad reason was recorded as an override")
	}
}

// Not gated: the gate is not asked at all (no summary read), whatever the summary says.
// A reason sent anyway is ignored.
func TestAnUngatedPressDoesNotLookAtTheSummary(t *testing.T) {
	e, f, reads := newGateEnv(t)
	f.add(t, "shop", "gitleaks", 1, cleanSummary("gitleaks", staleScan))
	staging := e.button(stagingButton())

	want(t, e.pressRec(staging, e.operator, map[string]any{"override_reason": goodWhy}), http.StatusAccepted)
	e.waitState(staging, store.DispatchFound)
	if n := reads.Load(); n != 0 {
		t.Errorf("an ungated press made %d summary reads, want 0", n)
	}
	if _, found := e.event("button.gate.override", store.ResultOK); found {
		t.Error("an override was recorded for a button that is not gated")
	}
}

// A gated button with nothing wrong ignores a reason too: nothing was overridden.
func TestAReasonIsIgnoredWhenThereIsNothingToOverride(t *testing.T) {
	e, f, _ := newGateEnv(t)
	f.add(t, "shop", "gitleaks", 1, cleanSummary("gitleaks", freshScan))
	production := e.button(gatedProduction())

	want(t, e.pressRec(production, e.admin, map[string]any{"confirm": "Shop", "override_reason": "x"}), http.StatusAccepted)
	e.waitState(production, store.DispatchFound)
	if _, found := e.event("button.gate.override", store.ResultOK); found {
		t.Error("an override was recorded when the gate had no problem")
	}
}

// The editor: the flag is saved, shown on the button, and its change is in History.
func TestTheGatedFlagIsSavedShownAndRecorded(t *testing.T) {
	e := newButtonEnv(t)
	id := e.button(stagingButton())

	rec := e.a.do("POST", "/api/buttons/"+itoa(id), e.admin, gatedStaging())
	want(t, rec, http.StatusOK)
	var answer struct {
		Button struct {
			Gated bool `json:"gated"`
		} `json:"button"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || !answer.Button.Gated {
		t.Errorf("the saved button: %s (%v)", rec.Body.String(), err)
	}
	ev, ok := e.event("button.change", store.ResultOK)
	if !ok || !strings.Contains(ev.Detail, "now: ") || !strings.HasSuffix(ev.Detail, ", gated") {
		t.Errorf("the change line: %+v (found %v)", ev, ok)
	}

	rec = e.a.do("GET", "/api/apps", e.viewer, nil)
	want(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"gated":true`) {
		t.Errorf("the card does not carry the flag: %s", rec.Body.String())
	}

	// And it can be turned off again.
	want(t, e.a.do("POST", "/api/buttons/"+itoa(id), e.admin, stagingButton()), http.StatusOK)
	if got, _ := store.GetButton(e.a.db, int64(id)); got.Gated {
		t.Error("the flag was not cleared")
	}
}
