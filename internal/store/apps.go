package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrInvalidAppName = errors.New("An app name is 1 to 60 characters.")

// App is one GitHub repository shown as a card. Only what the admin typed is
// stored; runs, workflows and the default branch are read from GitHub.
type App struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	Position  int    `json:"position"`
	CreatedAt int64  `json:"created_at"`
}

const appColumns = `id, name, owner, repo, position, created_at`

// CleanAppName trims the name and checks its length (in characters, so a name
// in any language counts fairly).
func CleanAppName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := len([]rune(name)); n < 1 || n > 60 {
		return "", ErrInvalidAppName
	}
	return name, nil
}

// NextAppPosition is the position that puts a new app last.
func NextAppPosition(db *sql.DB) (int, error) {
	var last int
	if err := db.QueryRow(`SELECT COALESCE(MAX(position), 0) FROM apps`).Scan(&last); err != nil {
		return 0, fmt.Errorf("read the last position: %w", err)
	}
	return last + 1, nil
}

// CreateApp adds an app. The caller has checked owner and repo (names GitHub
// would accept, an existing account, a repository the token can reach).
func CreateApp(db *sql.DB, name, owner, repo string, position int) (App, error) {
	name, err := CleanAppName(name)
	if err != nil {
		return App{}, err
	}
	now := time.Now().Unix()
	res, err := db.Exec(
		`INSERT INTO apps (name, owner, repo, position, created_at) VALUES (?, ?, ?, ?, ?)`,
		name, owner, repo, position, now)
	if err != nil {
		return App{}, fmt.Errorf("store the app: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return App{}, fmt.Errorf("read the new app's id: %w", err)
	}
	return App{ID: id, Name: name, Owner: owner, Repo: repo, Position: position, CreatedAt: now}, nil
}

func scanApp(row interface{ Scan(...any) error }) (App, error) {
	var a App
	err := row.Scan(&a.ID, &a.Name, &a.Owner, &a.Repo, &a.Position, &a.CreatedAt)
	return a, err
}

// ListApps returns the apps in display order. The id breaks ties, so two apps
// with the same position keep a steady order between refreshes.
func ListApps(db *sql.DB) ([]App, error) {
	rows, err := db.Query(`SELECT ` + appColumns + ` FROM apps ORDER BY position, id`)
	if err != nil {
		return nil, fmt.Errorf("list apps: %w", err)
	}
	defer rows.Close()

	apps := []App{}
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, fmt.Errorf("read an app: %w", err)
		}
		apps = append(apps, a)
	}
	return apps, rows.Err()
}

func GetApp(db *sql.DB, id int64) (App, error) {
	a, err := scanApp(db.QueryRow(`SELECT `+appColumns+` FROM apps WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return App{}, ErrNotFound
	}
	if err != nil {
		return App{}, fmt.Errorf("look up the app: %w", err)
	}
	return a, nil
}

// UpdateApp changes the two things an app may change: its name and position.
// Its repository cannot be edited; remove the app and add it again.
func UpdateApp(db *sql.DB, id int64, name string, position int) error {
	name, err := CleanAppName(name)
	if err != nil {
		return err
	}
	res, err := db.Exec(`UPDATE apps SET name = ?, position = ? WHERE id = ?`, name, position, id)
	if err != nil {
		return fmt.Errorf("change the app: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func DeleteApp(db *sql.DB, id int64) error {
	res, err := db.Exec(`DELETE FROM apps WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("remove the app: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
