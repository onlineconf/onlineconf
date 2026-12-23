package admin

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	. "github.com/onlineconf/onlineconf/admin/go/common"
)

// A freeze makes the parameters read-only: while freezeSwitch is on, write
// access to a parameter counts as read access for everyone who is not on
// freezeWhitelist. That is all there is to it. The access is lowered where
// it is served (freezeAccess) and where a write is checked (freezeRefusal),
// so a parameter goes out with rw false, and a write of it is refused as
// one without the right to it is. What does not go by the access to a
// parameter is not frozen: the user groups, the monitoring list, and the
// access rights as a root user edits them.
//
// The switch and the whitelist are control parameters, read from the
// database once per request (freezeAt). Nothing is cached between
// requests, so a freeze starts and ends with the next request on every
// instance.
//
// The freeze does not apply to its own settings: the parameters of the
// branch freezeControls keep the access their access rights give. So
// whoever may write the switch can end a freeze whatever the whitelist
// holds, and a freeze cannot lock everyone out.

// freezeControls is the branch of the freeze's own settings.
const freezeControls = "/onlineconf/freeze"

// isFreezeControlPath reports whether a path is freezeControls or below it.
func isFreezeControlPath(path string) bool {
	return path == freezeControls || strings.HasPrefix(path, freezeControls+"/")
}

// freezeAppliesTo reports whether a freeze stands in the way of a write of
// the parameter at path by the request's user: the switch is on, the user
// is not on the whitelist, and the path is not one of the freeze's own
// settings.
func freezeAppliesTo(ctx context.Context, path string) (bool, error) {
	status, err := freezeAt(ctx, path)
	return status.applies, err
}

// freezeAccess is the access to a parameter as a freeze leaves it: write
// access becomes read access where the freeze applies. Only write access
// asks whether one does.
func freezeAccess(ctx context.Context, path string, rw NullBool) (NullBool, error) {
	if !rw.Valid || !rw.Bool {
		return rw, nil
	}
	frozen, err := freezeAppliesTo(ctx, path)
	if err != nil {
		return NullBool{}, err
	}
	if frozen {
		rw.Bool = false
	}
	return rw, nil
}

// freezeRefusal is the answer to a write of the parameter at path by a user
// who has write access to it: nil, or where a freeze applies the error of a
// missing right, which is what the lowered access amounts to. The client is
// told no difference; the log is where a refusal is the freeze's.
func freezeRefusal(ctx context.Context, path string) error {
	status, err := freezeAt(ctx, path)
	if err != nil || !status.applies {
		return err
	}
	if status.whitelistInvalid != nil {
		log.Ctx(ctx).Warn().Err(status.whitelistInvalid).Str("path", string(freezeWhitelist)).Msg("the freeze whitelist cannot be read as a list: nobody is whitelisted")
	}
	log.Ctx(ctx).Info().Str("path", path).Msg("modification refused: freeze")
	return ErrAccessDenied
}

// freezeStatus is the freeze as one user meets it.
type freezeStatus struct {
	// the switch is on and the user is not on the whitelist
	applies bool
	// why the whitelist could not be read as a list, when it could not: it
	// then admits nobody
	whitelistInvalid error
}

// freezeStatusOf is selectFreezeStatus; the unit tests replace it.
var freezeStatusOf = selectFreezeStatus

// freezeAt is the freeze as it concerns a write of the parameter at path
// by the request's user: none for the freeze's own settings, and for any
// other parameter the status of the user. A request reads the status at
// the first parameter that asks and keeps it in the memo its context
// carries (withRequestMemo), so that every row of one response is judged
// alike; a context without a memo reads the database each time.
func freezeAt(ctx context.Context, path string) (freezeStatus, error) {
	if isFreezeControlPath(path) {
		return freezeStatus{}, nil
	}
	memo, _ := ctx.Value(requestMemoKey{}).(*requestMemo)
	if memo != nil {
		memo.mu.Lock()
		defer memo.mu.Unlock()
		if memo.freezeRead {
			return memo.freeze, nil
		}
	}
	status, err := freezeStatusOf(ctx, Username(ctx))
	if err != nil {
		return freezeStatus{}, err
	}
	if memo != nil {
		memo.freezeRead, memo.freeze = true, status
	}
	return status, nil
}

// selectFreezeStatus reads the freeze as the user meets it: the switch and,
// while it is on, whether the whitelist names the user.
func selectFreezeStatus(ctx context.Context, user string) (freezeStatus, error) {
	enabled, err := freezeSwitch.enabled(ctx)
	if err != nil || !enabled {
		return freezeStatus{}, err
	}
	entries, invalid, err := freezeWhitelist.list(ctx)
	if err != nil {
		return freezeStatus{}, err
	}
	users, groups := splitWhitelist(entries)
	if whitelistNamesUser(users, user) {
		return freezeStatus{}, nil
	}
	member, err := userInAnyGroup(ctx, user, groups)
	if err != nil {
		return freezeStatus{}, err
	}
	return freezeStatus{applies: !member, whitelistInvalid: invalid}, nil
}

// whitelistGroupPrefix marks a whitelist entry that names a user group, as
// the Access page manages them; any other entry names a user.
const whitelistGroupPrefix = "group:"

// splitWhitelist sorts the entries of the whitelist into users and user
// groups. Entries are trimmed, and so is a group's name; an empty entry
// and a group without a name are dropped.
func splitWhitelist(entries []string) (users, groups []string) {
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if strings.HasPrefix(entry, whitelistGroupPrefix) {
			if group := strings.TrimSpace(entry[len(whitelistGroupPrefix):]); group != "" {
				groups = append(groups, group)
			}
		} else if entry != "" {
			users = append(users, entry)
		}
	}
	return users, groups
}

// whitelistNamesUser reports whether the user is one of the listed.
// Letters match without regard to case, as they do where access rights and
// group membership are looked up by the user's name.
func whitelistNamesUser(users []string, user string) bool {
	if user == "" {
		return false
	}
	for _, name := range users {
		if strings.EqualFold(name, user) {
			return true
		}
	}
	return false
}

// userInAnyGroup reports whether the user is a member of one of the user
// groups: one query whatever their number. A group that does not exist has
// no members.
func userInAnyGroup(ctx context.Context, user string, groups []string) (bool, error) {
	if len(groups) == 0 {
		return false, nil
	}
	marks := make([]string, len(groups))
	bind := make([]interface{}, 0, len(groups)+1)
	bind = append(bind, user)
	for i, group := range groups {
		marks[i] = "?"
		bind = append(bind, group)
	}
	var member bool
	err := DB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM my_config_user_group ug
			JOIN my_config_group g ON g.ID = ug.GroupID
			WHERE ug.User = ? AND g.Name IN (`+strings.Join(marks, ", ")+`)
		)
	`, bind...).Scan(&member)
	return member, err
}
