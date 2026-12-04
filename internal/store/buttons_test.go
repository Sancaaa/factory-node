package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func validButton(appID int64) Button {
	return Button{
		AppID: appID, Label: "Deploy staging", Workflow: "deploy.yml", Ref: "main",
		Inputs: []Input{{Name: "environment", Value: "staging"}},
		Role:   ButtonOperator,
	}
}

func TestButtonInputsAreValidated(t *testing.T) {
	nine := make([]Input, 9)
	for i := range nine {
		nine[i] = Input{Name: "n" + string(rune('a'+i)), Value: "x"}
	}
	ten := append(append([]Input{}, nine...), Input{Name: "nj", Value: "x"})

	bad := map[string][]Input{
		"request_id is reserved":          {{Name: "request_id", Value: "x"}},
		"request_id in capitals too":      {{Name: "Request_ID", Value: "x"}},
		"a name that starts with a digit": {{Name: "1x", Value: "x"}},
		"a name with a space":             {{Name: "a b", Value: "x"}},
		"an empty name":                   {{Name: "", Value: "x"}},
		"a name that is too long":         {{Name: strings.Repeat("a", 65), Value: "x"}},
		"the same name twice":             {{Name: "env", Value: "a"}, {Name: "env", Value: "b"}},
		"the same name in other case":     {{Name: "env", Value: "a"}, {Name: "ENV", Value: "b"}},
		"a pattern that does not compile": {{Name: "v", Ask: true, Pattern: "(["}},
		"an asked input without pattern":  {{Name: "v", Ask: true}},
		"ten inputs (request_id is more)": ten,
	}
	for why, inputs := range bad {
		b := validButton(1)
		b.Inputs = inputs
		var refused *InvalidError
		if err := b.Clean(); !errors.As(err, &refused) {
			t.Errorf("%s: Clean() = %v, want an InvalidError", why, err)
		}
	}

	good := validButton(1)
	good.Inputs = append(nine[:8:8], Input{Name: "version", Ask: true, Label: " Version ", Pattern: `v?[0-9]+\.[0-9]+\.[0-9]+`, Value: "ignored"})
	if err := good.Clean(); err != nil {
		t.Fatalf("nine inputs, one asked: %v", err)
	}
	asked := good.Inputs[8]
	if asked.Label != "Version" || asked.Value != "" {
		t.Errorf("an asked input is tidied: %+v", asked)
	}
}

func TestAnAskedValueMustMatchTheWholePattern(t *testing.T) {
	version := Input{Name: "version", Ask: true, Pattern: `v?[0-9]+\.[0-9]+\.[0-9]+`}
	for _, ok := range []string{"1.2.3", "v1.2.3", "v10.20.30"} {
		if err := version.Check(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	// Anchored at both ends: a match inside the text is not enough.
	for _, bad := range []string{"", "1.2", "x1.2.3", "1.2.3x", "1.2.3\n", " 1.2.3", "v1.2.3; rm -rf /", strings.Repeat("1", 201)} {
		if err := version.Check(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}

	// An alternation is anchored as a whole, not branch by branch.
	either := Input{Name: "env", Ask: true, Pattern: `staging|production`}
	if either.Check("staging") != nil || either.Check("production") != nil {
		t.Error("an alternative was refused")
	}
	if either.Check("stagingx") == nil || either.Check("xproduction") == nil {
		t.Error("text around an alternative was accepted")
	}
}

func TestRefsAndWorkflowFilesAreChecked(t *testing.T) {
	for _, ok := range []string{"main", "release/1.2", "v1.2.3", "feature_x-1"} {
		if _, err := CleanRef(ok); err != nil {
			t.Errorf("ref %q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "a b", "a..b", "-x", "/x", "x/", "a//b", "x.", "x.lock", "a~b", "a^b", "a:b", "a\nb"} {
		if _, err := CleanRef(bad); err == nil {
			t.Errorf("ref %q accepted", bad)
		}
	}
	for _, ok := range []string{"deploy.yml", "build-and-test.yaml", "a_b.c.yml"} {
		if _, err := CleanWorkflowFile(ok); err != nil {
			t.Errorf("workflow %q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "deploy", "deploy.txt", "../deploy.yml", "a/deploy.yml", "a b.yml", ".github/workflows/deploy.yml"} {
		if _, err := CleanWorkflowFile(bad); err == nil {
			t.Errorf("workflow %q accepted", bad)
		}
	}
}

func TestButtonsRoundTripAndAreRemovedWithTheirApp(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), DBFile))
	app, err := CreateApp(db, "Shop", "octo", "shop", 1)
	if err != nil {
		t.Fatal(err)
	}

	b := validButton(app.ID)
	b.Inputs = append(b.Inputs, Input{Name: "version", Ask: true, Label: "Version", Pattern: `[0-9]+`})
	b.StrongConfirm = true
	b.Position = 2
	b, err = CreateButton(db, b)
	if err != nil {
		t.Fatal(err)
	}
	first := validButton(app.ID)
	first.Label = "Test"
	first.Position = 1
	if first, err = CreateButton(db, first); err != nil {
		t.Fatal(err)
	}
	if next, err := NextButtonPosition(db, app.ID); err != nil || next != 3 {
		t.Errorf("next position = %d, %v, want 3", next, err)
	}

	list, err := ListButtons(db, app.ID)
	if err != nil || len(list) != 2 || list[0].ID != first.ID || list[1].ID != b.ID {
		t.Fatalf("order: %+v, %v", list, err)
	}
	got := list[1]
	if !got.StrongConfirm || len(got.Inputs) != 2 || got.Inputs[0].Value != "staging" || !got.Inputs[1].Ask || got.Inputs[1].Pattern != `[0-9]+` {
		t.Errorf("round trip: %+v", got)
	}

	// An edit replaces what the admin can set.
	got.Label, got.Role, got.StrongConfirm, got.Inputs = "Deploy production", ButtonAdmin, false, nil
	if err := UpdateButton(db, got); err != nil {
		t.Fatal(err)
	}
	if again, _ := GetButton(db, got.ID); again.Label != "Deploy production" || again.Role != ButtonAdmin || again.StrongConfirm || len(again.Inputs) != 0 {
		t.Errorf("after the edit: %+v", again)
	}
	got.Role = "viewer"
	if err := UpdateButton(db, got); err == nil {
		t.Error("a button for viewers was accepted")
	}
	if err := UpdateButton(db, Button{ID: 999, AppID: app.ID, Label: "x", Workflow: "a.yml", Ref: "main", Role: ButtonAdmin}); !errors.Is(err, ErrNotFound) {
		t.Errorf("changing a missing button: %v", err)
	}

	// A dispatch outlives its app: only the buttons go with it.
	d, err := CreateDispatchUnlessBusy(db, Dispatch{ButtonID: b.ID, AppID: app.ID, UserID: 1, Username: "otto", RequestID: "0123456789abcdef", Ref: "main", Inputs: map[string]string{"environment": "staging"}, CreatedAt: 1000}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteApp(db, app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := GetButton(db, b.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a button outlived its app: %v", err)
	}
	last, err := LastDispatches(db, app.ID)
	if err != nil || last[b.ID].ID != d.ID || last[b.ID].Inputs["environment"] != "staging" {
		t.Errorf("the dispatch did not survive: %+v, %v", last, err)
	}
	if err := DeleteButton(db, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing a missing button: %v", err)
	}
}

func TestADispatchIsRefusedWhileTheButtonsPreviousOneIsBeingFollowed(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), DBFile))
	press := func(buttonID, at, since int64) (Dispatch, error) {
		return CreateDispatchUnlessBusy(db, Dispatch{ButtonID: buttonID, AppID: 1, UserID: 1, Username: "otto", RequestID: "r", Ref: "main", Inputs: map[string]string{}, CreatedAt: at}, since)
	}

	first, err := press(1, 1000, 880)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := press(1, 1001, 881); !errors.Is(err, ErrButtonBusy) {
		t.Errorf("a second press while the first is dispatched: %v", err)
	}
	if _, err := press(2, 1001, 881); err != nil {
		t.Errorf("another button is not blocked: %v", err)
	}
	// Older than the window: no longer blocks.
	if _, err := press(1, 1200, 1100); err != nil {
		t.Errorf("a press after the window: %v", err)
	}

	// Once it has ended, the button is free at once, and a late answer cannot change it.
	if err := FinishDispatch(db, first.ID, DispatchFound, 77, "https://github.com/o/r/actions/runs/77", ""); err != nil {
		t.Fatal(err)
	}
	if err := FinishDispatch(db, first.ID, DispatchNotFound, 0, "", "late"); err != nil {
		t.Fatal(err)
	}
	last, _ := LastDispatches(db, 1)
	if got := last[1]; got.ID == first.ID {
		t.Error("the newest dispatch of the button is the first one")
	}
	var state string
	if err := db.QueryRow(`SELECT state FROM dispatches WHERE id = ?`, first.ID).Scan(&state); err != nil || state != DispatchFound {
		t.Errorf("a final state was overwritten: %q, %v", state, err)
	}
}

func TestLeftoverDispatchesAreExpired(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), DBFile))
	for _, at := range []int64{100, 200} {
		if _, err := CreateDispatchUnlessBusy(db, Dispatch{ButtonID: at, AppID: 1, UserID: 1, Username: "otto", RequestID: "r", Ref: "main", Inputs: map[string]string{}, CreatedAt: at}, 0); err != nil {
			t.Fatal(err)
		}
	}
	n, err := ExpireDispatches(db, 150, "restarted")
	if err != nil || n != 1 {
		t.Fatalf("expired %d, %v, want 1", n, err)
	}
	last, _ := LastDispatches(db, 1)
	if last[100].State != DispatchNotFound || last[100].Error != "restarted" || last[200].State != DispatchSent {
		t.Errorf("after expiring: %+v", last)
	}
}

// FN9's one migration adds buttons.gated. A button made before it is not gated,
// and the flag is stored and changed like the other columns.
func TestTheGatedColumnDefaultsToNoAndRoundTrips(t *testing.T) {
	all := migrations
	if !strings.Contains(all[len(all)-1], "gated") {
		t.Fatalf("the last migration is not the gated column: %s", all[len(all)-1])
	}
	path := filepath.Join(t.TempDir(), DBFile)

	// The schema as it was before FN9, with a button in it.
	withMigrations(t, all[:len(all)-1])
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	app, err := CreateApp(db, "Shop", "octo", "shop", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO buttons (app_id, label, workflow, ref, role, created_at) VALUES (?, 'Old', 'deploy.yml', 'main', 'admin', 1)`, app.ID); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// Opened by this version: the column is there, 0 for the old button.
	migrations = all
	db = openTestDB(t, path)
	if got := schemaVersion(t, db); got != len(all) {
		t.Errorf("schema version = %d, want %d", got, len(all))
	}
	old, err := GetButton(db, 1)
	if err != nil || old.Gated {
		t.Fatalf("the old button: %+v, %v", old, err)
	}

	b := validButton(app.ID)
	b.Gated = true
	if b, err = CreateButton(db, b); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetButton(db, b.ID); !got.Gated {
		t.Errorf("a gated button came back ungated: %+v", got)
	}
	b.Gated = false
	if err := UpdateButton(db, b); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetButton(db, b.ID); got.Gated {
		t.Errorf("the flag was not cleared: %+v", got)
	}
	list, _ := ListButtons(db, app.ID)
	if len(list) != 2 {
		t.Errorf("list: %+v", list)
	}
}
