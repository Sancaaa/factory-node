package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// A button is one workflow of an app, fixed in advance by an admin: the
// workflow's file name, the ref, and the inputs. Pressing it starts that
// workflow on GitHub (roadmap, "Safety of a button press").

// Roles a button may require. Only the two that can press: a viewer cannot.
const (
	ButtonOperator = RoleOperator
	ButtonAdmin    = RoleAdmin
)

// Limits. GitHub allows more inputs than this; the tool keeps the form small.
const (
	// MaxInputs counts the request_id the tool adds, so the admin has one less.
	MaxInputs      = 10
	MaxAskedLength = 200 // characters of a value typed at press time
	maxFixedLength = 500
	maxPattern     = 200
	maxLabel       = 40
	maxAskLabel    = 60
	maxRef         = 255
)

// RequestIDInput is the input every dispatch carries (OD-25's convention). It
// is the tool's, so an admin cannot use the name.
const RequestIDInput = "request_id"

// InvalidError is a button (or its inputs) that cannot be saved. Its text is a
// sentence for the person who typed it, so the handler can show it as it is.
type InvalidError struct{ Message string }

func (e *InvalidError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &InvalidError{Message: fmt.Sprintf(format, args...)}
}

// Input is one workflow input of a button. Either the admin fixes its value, or
// it is asked at press time (Ask), in which case Pattern says what is accepted.
type Input struct {
	Name    string `json:"name"`
	Value   string `json:"value,omitempty"`   // fixed inputs
	Ask     bool   `json:"ask,omitempty"`     // asked at press time
	Label   string `json:"label,omitempty"`   // asked: what the field is called
	Pattern string `json:"pattern,omitempty"` // asked: the whole value must match it
}

type Button struct {
	ID            int64   `json:"id"`
	AppID         int64   `json:"app_id"`
	Label         string  `json:"label"`
	Workflow      string  `json:"workflow"` // the file name, such as deploy.yml
	Ref           string  `json:"ref"`
	Inputs        []Input `json:"inputs"`
	Role          string  `json:"role"` // who may press it: operator or admin
	StrongConfirm bool    `json:"strong_confirm"`
	Gated         bool    `json:"gated"` // a press is refused on a bad security summary (FN9)
	Position      int     `json:"position"`
	CreatedAt     int64   `json:"created_at"`
}

const buttonColumns = `id, app_id, label, workflow, ref, inputs, role, strong_confirm, gated, position, created_at`

var (
	inputNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
	workflowFileRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}\.ya?ml$`)
	refRe          = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,255}$`)
)

// anchored makes a pattern match the whole value. Without it "[0-9]+" would
// accept "x1y"; with (?:...) around it, "a|b" still means "all of a, or all
// of b". Go's regexp (RE2) cannot be made to run for a very long time, so an
// admin's pattern is not a way to stall the server.
func anchored(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile("^(?:" + pattern + ")$")
}

// Check is the server-side test of a value typed at press time. It never
// trusts the browser's own check.
func (in Input) Check(value string) error {
	label := in.Label
	if label == "" {
		label = in.Name
	}
	if value == "" {
		return invalid("%s is required.", label)
	}
	if len([]rune(value)) > MaxAskedLength {
		return invalid("%s is at most %d characters.", label, MaxAskedLength)
	}
	re, err := anchored(in.Pattern)
	if err != nil {
		return invalid("The pattern of %s is not valid. Ask an admin to fix the button.", label)
	}
	if !re.MatchString(value) {
		return invalid("%s does not have the expected form (%s).", label, in.Pattern)
	}
	return nil
}

// cleanInputs checks the list an admin typed and returns it tidied: fixed
// inputs keep only a value, asked ones only a label and a pattern.
func cleanInputs(inputs []Input) ([]Input, error) {
	if len(inputs) > MaxInputs-1 {
		return nil, invalid("A button has at most %d inputs (the request_id the tool adds makes %d).", MaxInputs-1, MaxInputs)
	}
	seen := map[string]bool{}
	clean := make([]Input, 0, len(inputs))
	for _, in := range inputs {
		in.Name = strings.TrimSpace(in.Name)
		if !inputNameRe.MatchString(in.Name) {
			return nil, invalid("An input name starts with a letter or _ and has letters, digits, _ or - (at most 64 characters).")
		}
		if strings.EqualFold(in.Name, RequestIDInput) {
			return nil, invalid("The input name request_id is reserved: the tool adds it to every run.")
		}
		key := strings.ToLower(in.Name)
		if seen[key] {
			return nil, invalid("The input %s is listed twice.", in.Name)
		}
		seen[key] = true

		if in.Ask {
			in.Value = ""
			in.Label = strings.TrimSpace(in.Label)
			if in.Label == "" {
				in.Label = in.Name
			}
			if len([]rune(in.Label)) > maxAskLabel {
				return nil, invalid("The label of %s is at most %d characters.", in.Name, maxAskLabel)
			}
			if in.Pattern == "" {
				return nil, invalid("The asked input %s needs a pattern: what a person may type.", in.Name)
			}
			if len([]rune(in.Pattern)) > maxPattern {
				return nil, invalid("The pattern of %s is at most %d characters.", in.Name, maxPattern)
			}
			if _, err := anchored(in.Pattern); err != nil {
				return nil, invalid("The pattern of %s is not a valid regular expression.", in.Name)
			}
		} else {
			in.Label, in.Pattern = "", ""
			if len([]rune(in.Value)) > maxFixedLength {
				return nil, invalid("The value of %s is at most %d characters.", in.Name, maxFixedLength)
			}
		}
		clean = append(clean, in)
	}
	return clean, nil
}

// CleanRef accepts a branch or tag name that git would: no spaces, no "..", no
// leading dash (which a command line would read as an option), and so on.
func CleanRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	bad := !refRe.MatchString(ref) ||
		strings.Contains(ref, "..") || strings.Contains(ref, "//") ||
		strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "/") ||
		strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") || strings.HasSuffix(ref, ".lock")
	if bad {
		return "", invalid("That is not a branch or tag name: use letters, digits, . _ - and /, with no spaces and no \"..\".")
	}
	return ref, nil
}

// CleanWorkflowFile accepts the file name of a workflow (deploy.yml), not a path.
func CleanWorkflowFile(file string) (string, error) {
	file = strings.TrimSpace(file)
	if !workflowFileRe.MatchString(file) || strings.Contains(file, "..") {
		return "", invalid("The workflow is a file name such as deploy.yml (ending in .yml or .yaml).")
	}
	return file, nil
}

// Clean checks every field of a button the way an admin typed it, and tidies it.
func (b *Button) Clean() error {
	b.Label = strings.TrimSpace(b.Label)
	if n := len([]rune(b.Label)); n < 1 || n > maxLabel {
		return invalid("A button label is 1 to %d characters.", maxLabel)
	}
	for _, c := range b.Label {
		if unicode.IsControl(c) {
			return invalid("A button label has no control characters.")
		}
	}
	var err error
	if b.Workflow, err = CleanWorkflowFile(b.Workflow); err != nil {
		return err
	}
	if b.Ref, err = CleanRef(b.Ref); err != nil {
		return err
	}
	if b.Inputs, err = cleanInputs(b.Inputs); err != nil {
		return err
	}
	if b.Role != ButtonOperator && b.Role != ButtonAdmin {
		return invalid("A button is for operators or for admins.")
	}
	if b.Position < 0 || b.Position > 9999 {
		return invalid("The position is a number from 0 to 9999.")
	}
	return nil
}

// NextButtonPosition is the position that puts a new button last in its app.
func NextButtonPosition(db *sql.DB, appID int64) (int, error) {
	var last int
	if err := db.QueryRow(`SELECT COALESCE(MAX(position), 0) FROM buttons WHERE app_id = ?`, appID).Scan(&last); err != nil {
		return 0, fmt.Errorf("read the last button position: %w", err)
	}
	return last + 1, nil
}

// boolInt is how SQLite keeps a yes/no: 1 or 0 (as users.disabled does).
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func inputsJSON(inputs []Input) (string, error) {
	if inputs == nil {
		inputs = []Input{}
	}
	data, err := json.Marshal(inputs)
	if err != nil {
		return "", fmt.Errorf("encode the inputs: %w", err)
	}
	return string(data), nil
}

// CreateButton adds a button after cleaning it. The caller has found the app.
func CreateButton(db *sql.DB, b Button) (Button, error) {
	if err := b.Clean(); err != nil {
		return Button{}, err
	}
	inputs, err := inputsJSON(b.Inputs)
	if err != nil {
		return Button{}, err
	}
	b.CreatedAt = time.Now().Unix()
	res, err := db.Exec(
		`INSERT INTO buttons (app_id, label, workflow, ref, inputs, role, strong_confirm, gated, position, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.AppID, b.Label, b.Workflow, b.Ref, inputs, b.Role, boolInt(b.StrongConfirm), boolInt(b.Gated), b.Position, b.CreatedAt)
	if err != nil {
		return Button{}, fmt.Errorf("store the button: %w", err)
	}
	if b.ID, err = res.LastInsertId(); err != nil {
		return Button{}, fmt.Errorf("read the new button's id: %w", err)
	}
	return b, nil
}

func scanButton(row interface{ Scan(...any) error }) (Button, error) {
	var b Button
	var inputs string
	var strong, gated int
	if err := row.Scan(&b.ID, &b.AppID, &b.Label, &b.Workflow, &b.Ref, &inputs, &b.Role, &strong, &gated, &b.Position, &b.CreatedAt); err != nil {
		return Button{}, err
	}
	b.StrongConfirm = strong == 1
	b.Gated = gated == 1
	b.Inputs = []Input{}
	if err := json.Unmarshal([]byte(inputs), &b.Inputs); err != nil {
		return Button{}, fmt.Errorf("read the inputs of button %d: %w", b.ID, err)
	}
	return b, nil
}

func GetButton(db *sql.DB, id int64) (Button, error) {
	b, err := scanButton(db.QueryRow(`SELECT `+buttonColumns+` FROM buttons WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Button{}, ErrNotFound
	}
	if err != nil {
		return Button{}, fmt.Errorf("look up the button: %w", err)
	}
	return b, nil
}

// ListButtons returns an app's buttons in display order.
func ListButtons(db *sql.DB, appID int64) ([]Button, error) {
	rows, err := db.Query(`SELECT `+buttonColumns+` FROM buttons WHERE app_id = ? ORDER BY position, id`, appID)
	if err != nil {
		return nil, fmt.Errorf("list buttons: %w", err)
	}
	defer rows.Close()

	buttons := []Button{}
	for rows.Next() {
		b, err := scanButton(rows)
		if err != nil {
			return nil, err
		}
		buttons = append(buttons, b)
	}
	return buttons, rows.Err()
}

// UpdateButton replaces everything an admin can set (the app stays).
func UpdateButton(db *sql.DB, b Button) error {
	if err := b.Clean(); err != nil {
		return err
	}
	inputs, err := inputsJSON(b.Inputs)
	if err != nil {
		return err
	}
	res, err := db.Exec(
		`UPDATE buttons SET label = ?, workflow = ?, ref = ?, inputs = ?, role = ?, strong_confirm = ?, gated = ?, position = ? WHERE id = ?`,
		b.Label, b.Workflow, b.Ref, inputs, b.Role, boolInt(b.StrongConfirm), boolInt(b.Gated), b.Position, b.ID)
	if err != nil {
		return fmt.Errorf("change the button: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteButton removes a button. Its dispatches stay: they are History.
func DeleteButton(db *sql.DB, id int64) error {
	res, err := db.Exec(`DELETE FROM buttons WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("remove the button: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
