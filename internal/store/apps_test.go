package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestAccountsAreUniqueIgnoringCaseAndKeptWhileAnAppUsesThem(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), DBFile))

	a, err := CreateAccount(db, "Octo-Cat")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateAccount(db, "octo-cat"); !errors.Is(err, ErrAccountTaken) {
		t.Errorf("a second account that differs only by case: %v, want ErrAccountTaken", err)
	}
	found, err := GetAccountByLogin(db, "OCTO-CAT")
	if err != nil || found.ID != a.ID {
		t.Errorf("lookup ignoring case: %+v, %v", found, err)
	}

	if err := SetTokenSetAt(db, a.ID, 1234); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetAccount(db, a.ID); got.TokenSetAt != 1234 {
		t.Errorf("token_set_at = %d", got.TokenSetAt)
	}
	if err := SetTokenSetAt(db, 999, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("token time of a missing account: %v", err)
	}

	app, err := CreateApp(db, "  Shop  ", "octo-cat", "shop-api", 1)
	if err != nil {
		t.Fatal(err)
	}
	if app.Name != "Shop" {
		t.Errorf("name = %q, want it trimmed", app.Name)
	}
	// The owner matches the login whatever the case.
	if err := DeleteAccount(db, a.ID); !errors.Is(err, ErrAccountInUse) {
		t.Errorf("removing an account in use: %v, want ErrAccountInUse", err)
	}
	if err := DeleteApp(db, app.ID); err != nil {
		t.Fatal(err)
	}
	if err := DeleteAccount(db, a.ID); err != nil {
		t.Errorf("removing a free account: %v", err)
	}
	if err := DeleteAccount(db, a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing it twice: %v", err)
	}
}

func TestAppsAreOrderedByPositionAndMayShareARepository(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), DBFile))

	second, err := CreateApp(db, "second", "octo", "shared", 2)
	if err != nil {
		t.Fatal(err)
	}
	first, err := CreateApp(db, "first", "octo", "shared", 1) // the same repository: allowed
	if err != nil {
		t.Fatal(err)
	}
	next, err := NextAppPosition(db)
	if err != nil || next != 3 {
		t.Errorf("next position = %d, %v, want 3", next, err)
	}

	apps, err := ListApps(db)
	if err != nil || len(apps) != 2 || apps[0].ID != first.ID || apps[1].ID != second.ID {
		t.Fatalf("order: %+v, %v", apps, err)
	}

	if err := UpdateApp(db, first.ID, "renamed", 5); err != nil {
		t.Fatal(err)
	}
	apps, _ = ListApps(db)
	if apps[0].ID != second.ID || apps[1].Name != "renamed" {
		t.Errorf("after the change: %+v", apps)
	}
	if err := UpdateApp(db, first.ID, "   ", 5); !errors.Is(err, ErrInvalidAppName) {
		t.Errorf("an empty name: %v", err)
	}
	if err := UpdateApp(db, 999, "x", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("changing a missing app: %v", err)
	}
	if err := DeleteApp(db, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing a missing app: %v", err)
	}
}
