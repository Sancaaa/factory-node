// Copied from infra-node internal/store/store_test.go on 2026-12-03, trimmed for factory-node.

package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func openTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	// Closed before the temp folder is removed: Windows cannot delete an open file.
	t.Cleanup(func() { db.Close() })
	return db
}

func schemaVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

// withMigrations swaps the real list for a small test one, so the runner is
// tested on its own and not through the real schema.
func withMigrations(t *testing.T, list []string) {
	t.Helper()
	saved := migrations
	migrations = list
	t.Cleanup(func() { migrations = saved })
}

func TestNewDatabaseIsAtTheLatestVersion(t *testing.T) {
	db := openTestDB(t, filepath.Join(t.TempDir(), DBFile))

	if got := schemaVersion(t, db); got != len(migrations) {
		t.Errorf("schema version = %d, want %d", got, len(migrations))
	}
}

// A migration must never run twice (it would fail with "table already exists"),
// and an old database catches up with the ones it has not seen.
func TestMigrationsRunOnceAndAnOldDatabaseCatchesUp(t *testing.T) {
	withMigrations(t, []string{
		`CREATE TABLE sample (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`ALTER TABLE sample ADD COLUMN note TEXT NOT NULL DEFAULT ''`,
	})
	path := filepath.Join(t.TempDir(), DBFile)

	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := schemaVersion(t, db); got != 2 {
		t.Errorf("after the first open: schema version = %d, want 2", got)
	}
	if _, err := db.Exec(`INSERT INTO sample (name) VALUES ('kept')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// Opened again: nothing runs again, the row is still there.
	db, err = OpenDB(path)
	if err != nil {
		t.Fatalf("the second open: %v", err)
	}
	var name string
	if err := db.QueryRow(`SELECT name FROM sample`).Scan(&name); err != nil || name != "kept" {
		t.Fatalf("after the second open: name=%q err=%v", name, err)
	}
	db.Close()

	// A new release adds a migration: the old database gets just that one.
	migrations = append(migrations, `CREATE TABLE other (id INTEGER PRIMARY KEY)`)
	db = openTestDB(t, path)
	if got := schemaVersion(t, db); got != 3 {
		t.Errorf("after the third open: schema version = %d, want 3", got)
	}
	if _, err := db.Exec(`INSERT INTO other (id) VALUES (1)`); err != nil {
		t.Errorf("the new table: %v", err)
	}
}

// A migration that fails leaves the version where it was, so the next start
// tries it again instead of skipping it.
func TestFailedMigrationIsNotRecorded(t *testing.T) {
	withMigrations(t, []string{
		`CREATE TABLE sample (id INTEGER PRIMARY KEY)`,
		`THIS IS NOT SQL`,
	})
	path := filepath.Join(t.TempDir(), DBFile)

	if db, err := OpenDB(path); err == nil {
		db.Close()
		t.Fatal("a broken migration was accepted")
	} else if !strings.Contains(err.Error(), "migration 2") {
		t.Errorf("the error does not say which migration failed: %v", err)
	}

	// The first one had committed; the second left no trace.
	migrations = migrations[:1]
	db := openTestDB(t, path)
	if got := schemaVersion(t, db); got != 1 {
		t.Errorf("schema version = %d, want 1", got)
	}
}

func TestDatabaseFromANewerVersionIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), DBFile)
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if db, err := OpenDB(path); err == nil {
		db.Close()
		t.Fatal("a database from a newer version was opened")
	} else if !strings.Contains(err.Error(), "newer version") {
		t.Errorf("the error does not say why: %v", err)
	}
}

func TestPrepareDirCreatesItPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	warning, err := PrepareDir(dir)
	if err != nil || warning != "" {
		t.Fatalf("warning=%q err=%v", warning, err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("the directory was not created: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("mode %04o, want 0700", info.Mode().Perm())
	}
}

func TestPrepareDirWarnsAboutAnOpenOne(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits to check")
	}
	dir := t.TempDir()

	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	warning, err := PrepareDir(dir)
	if err != nil || !strings.Contains(warning, "chmod 700") {
		t.Errorf("0755: warning=%q err=%v", warning, err)
	}
	// It only warns: the mode is the owner's to change.
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o755 {
		t.Errorf("PrepareDir changed the mode to %04o", info.Mode().Perm())
	}

	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if warning, err := PrepareDir(dir); err != nil || warning != "" {
		t.Errorf("0700: warning=%q err=%v", warning, err)
	}
}

func TestPrepareDirRefusesAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareDir(file); err == nil {
		t.Fatal("a file was accepted as the data directory")
	}
}
