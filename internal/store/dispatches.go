package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// How a dispatch stands. dispatched: sent to GitHub, the run not found yet.
// found: the run was found by its request_id. not_found: it was not, in time.
// failed: GitHub refused to start it.
const (
	DispatchSent     = "dispatched"
	DispatchFound    = "found"
	DispatchNotFound = "not_found"
	DispatchFailed   = "failed"
)

// ErrButtonBusy: the same button has a dispatch that is still being followed.
var ErrButtonBusy = errors.New("That button was pressed a moment ago and its run is not found yet.")

// Dispatch is one press of a button. The user's name is copied in and there is
// no foreign key to the button: the record outlives all of them.
type Dispatch struct {
	ID        int64             `json:"id"`
	ButtonID  int64             `json:"button_id"`
	AppID     int64             `json:"app_id"`
	UserID    int64             `json:"-"`
	Username  string            `json:"username"`
	RequestID string            `json:"request_id"`
	Ref       string            `json:"ref"`
	Inputs    map[string]string `json:"inputs"` // what was sent, without request_id
	State     string            `json:"state"`
	RunID     int64             `json:"run_id"`  // 0 until found
	RunURL    string            `json:"run_url"` // "" until found, and when GitHub's link was not on github.com
	Error     string            `json:"error"`   // a sentence, for failed and not_found
	CreatedAt int64             `json:"created_at"`
}

const dispatchColumns = `id, button_id, app_id, user_id, username, request_id, ref, inputs, state, run_id, run_url, error, created_at`

// CreateDispatchUnlessBusy stores a new dispatch in state "dispatched", unless
// the same button already has one in that state created after busySince (unix
// seconds): then it returns ErrButtonBusy and stores nothing. It is ONE
// statement, so two presses at the same moment cannot both pass the check.
func CreateDispatchUnlessBusy(db *sql.DB, d Dispatch, busySince int64) (Dispatch, error) {
	inputs, err := json.Marshal(d.Inputs)
	if err != nil {
		return Dispatch{}, fmt.Errorf("encode the inputs: %w", err)
	}
	d.State = DispatchSent
	res, err := db.Exec(
		`INSERT INTO dispatches (button_id, app_id, user_id, username, request_id, ref, inputs, state, created_at)
		 SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?
		 WHERE NOT EXISTS (SELECT 1 FROM dispatches WHERE button_id = ? AND state = ? AND created_at > ?)`,
		d.ButtonID, d.AppID, d.UserID, d.Username, d.RequestID, d.Ref, string(inputs), d.State, d.CreatedAt,
		d.ButtonID, DispatchSent, busySince)
	if err != nil {
		return Dispatch{}, fmt.Errorf("store the dispatch: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Dispatch{}, ErrButtonBusy
	}
	if d.ID, err = res.LastInsertId(); err != nil {
		return Dispatch{}, fmt.Errorf("read the new dispatch's id: %w", err)
	}
	return d, nil
}

// FinishDispatch records how a dispatch ended. It only changes a dispatch that
// is still "dispatched", so a late answer cannot overwrite a final one.
func FinishDispatch(db *sql.DB, id int64, state string, runID int64, runURL, message string) error {
	_, err := db.Exec(
		`UPDATE dispatches SET state = ?, run_id = ?, run_url = ?, error = ? WHERE id = ? AND state = ?`,
		state, runID, runURL, message, id, DispatchSent)
	if err != nil {
		return fmt.Errorf("record the end of the dispatch: %w", err)
	}
	return nil
}

// ExpireDispatches turns every dispatch still "dispatched" and created before
// olderThan (unix seconds) into "not_found". It is for the start of the
// server: whatever was following those runs died with the old process.
func ExpireDispatches(db *sql.DB, olderThan int64, message string) (int64, error) {
	res, err := db.Exec(
		`UPDATE dispatches SET state = ?, error = ? WHERE state = ? AND created_at < ?`,
		DispatchNotFound, message, DispatchSent, olderThan)
	if err != nil {
		return 0, fmt.Errorf("expire old dispatches: %w", err)
	}
	return res.RowsAffected()
}

func scanDispatch(row interface{ Scan(...any) error }) (Dispatch, error) {
	var d Dispatch
	var inputs string
	err := row.Scan(&d.ID, &d.ButtonID, &d.AppID, &d.UserID, &d.Username, &d.RequestID, &d.Ref, &inputs,
		&d.State, &d.RunID, &d.RunURL, &d.Error, &d.CreatedAt)
	if err != nil {
		return Dispatch{}, err
	}
	d.Inputs = map[string]string{}
	if err := json.Unmarshal([]byte(inputs), &d.Inputs); err != nil {
		return Dispatch{}, fmt.Errorf("read the inputs of dispatch %d: %w", d.ID, err)
	}
	return d, nil
}

// LastDispatches returns the newest dispatch of each button of an app, by
// button id: what a button's card line shows.
func LastDispatches(db *sql.DB, appID int64) (map[int64]Dispatch, error) {
	rows, err := db.Query(
		`SELECT `+dispatchColumns+` FROM dispatches d
		 WHERE app_id = ? AND id = (SELECT MAX(id) FROM dispatches WHERE button_id = d.button_id)`, appID)
	if err != nil {
		return nil, fmt.Errorf("read the last dispatches: %w", err)
	}
	defer rows.Close()

	last := map[int64]Dispatch{}
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return nil, err
		}
		last[d.ButtonID] = d
	}
	return last, rows.Err()
}
