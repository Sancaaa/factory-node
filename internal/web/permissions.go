// Copied from infra-node internal/web/permissions.go on 2026-12-03, trimmed for factory-node.

package web

import "factory-node/internal/store"

// Action is something a person can try to do. Every route names the action it
// needs, and can() is the ONE place that says who may do it: the rules of the
// roadmap's "Roles" table can be audited by reading this file. The browser
// only hides buttons; it decides nothing.
//
// Only the actions that exist today are here. Each milestone adds its own: FN3
// brought pressing buttons.
type Action string

const (
	// Any logged-in person, whatever their role: their own profile and password.
	ActionSelf Action = "self"
	// Look at things: History, apps and their runs; releases later.
	ActionView Action = "view"
	// Users page: create, change a role, reset a password or an authenticator,
	// disable.
	ActionManageUsers Action = "users.manage"
	// Settings → GitHub accounts and tokens, and adding, renaming or removing
	// apps. Reading apps and runs is ActionView.
	ActionManageGitHub Action = "github.manage"
	// Press a button. This is only the lowest bar (an operator); which buttons a
	// person may press also depends on the button's own role: canPress, below.
	ActionPress Action = "button.press"
	// Settings → Other dashboards: the addresses the sidebar links to (OD-34).
	ActionSettings Action = "settings.manage"
)

// roleRank orders the roles: a higher role can do everything a lower one can.
var roleRank = map[string]int{
	store.RoleViewer:   1,
	store.RoleOperator: 2,
	store.RoleAdmin:    3,
}

// minRole is the lowest role that may do each action.
var minRole = map[Action]string{
	ActionSelf:         store.RoleViewer,
	ActionView:         store.RoleViewer,
	ActionManageUsers:  store.RoleAdmin,
	ActionManageGitHub: store.RoleAdmin,
	ActionPress:        store.RoleOperator,
	ActionSettings:     store.RoleAdmin,
}

// can reports whether a user may do an action. Anything not listed is refused,
// and so is a disabled user or a role nobody has heard of: a missing key in a
// Go map gives 0, which never reaches the lowest rank.
func can(u store.User, a Action) bool {
	need, ok := minRole[a]
	if !ok || u.Disabled {
		return false
	}
	have := roleRank[u.Role]
	return have > 0 && have >= roleRank[need]
}

// canPress reports whether a user may press this button: they may press at all
// (can), and their role is at least the one the button asks for. An operator
// presses the buttons marked operator, an admin all of them. A button with a
// role nobody has heard of cannot be pressed by anyone (rank 0 is never
// reached), the same way an unknown action is refused.
func canPress(u store.User, b store.Button) bool {
	need := roleRank[b.Role]
	return can(u, ActionPress) && need > 0 && roleRank[u.Role] >= need
}
