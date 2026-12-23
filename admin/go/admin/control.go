package admin

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"

	"github.com/rs/zerolog/log"

	. "github.com/onlineconf/onlineconf/admin/go/common"
	"github.com/onlineconf/onlineconf/admin/go/resolver"
)

// Control parameters are the /onlineconf settings the admin reads for its
// own behavior. They are read by path — not through the requesting user's
// ACL, since a global fact must not depend on who asks — following
// symlinks up to controlSymlinkHops. A switch or another text is a plain,
// unencrypted text at the end of the chain (text): anything else is
// "absent". A list is any of the forms the lists of /onlineconf are written
// in (list).
//
// A setting whose value is shown to every user rather than consulted is
// read by shownText, which follows no symlink.

// controlSymlinkHops bounds the symlink chain of a control parameter. It
// is a constant of its own rather than the deletion check's symlink depth,
// which is itself destined to become a control parameter.
const controlSymlinkHops = 5

// controlParameter is the path of such a setting.
type controlParameter string

const (
	// valueEncryptionSwitch enables encrypted writes when truthy. Absent
	// means off; fresh installations are seeded with "1" by schema.sql and
	// the example dumps.
	valueEncryptionSwitch = controlParameter("/onlineconf/value-encryption")
	// revealPolicy holds "rw" (default: write access needed to reveal a
	// secret) or "ro" (read access suffices).
	revealPolicy = controlParameter("/onlineconf/value-encryption/reveal")
	// activeKeyID names the key new encryptions use; writing a new id is
	// how a key is rotated. Absent, the registry's active key stays.
	activeKeyID = controlParameter("/onlineconf/value-encryption/key-id")
	// deletedSymlinksCheckDisabled switches the deletion check for
	// referring symlinks and templates off when truthy.
	deletedSymlinksCheckDisabled = controlParameter("/onlineconf/disable-deleted-key-symlinks-check")
	// freezeSwitch makes every parameter read-only when truthy, for
	// everyone who is not on the whitelist. Absent means off, and nothing
	// seeds it.
	freezeSwitch = controlParameter("/onlineconf/freeze/enable")
	// freezeWhitelist lists the users, and the user groups as group:<name>,
	// a freeze does not apply to. Absent means nobody.
	freezeWhitelist = controlParameter("/onlineconf/freeze/whitelist")
	// bannerMessage is a text for every user of the UI, which shows it in
	// a banner: a shown value, read by shownText.
	bannerMessage = controlParameter("/onlineconf/banner-message")
)

// controlRow is what the tree holds at the path of a setting.
type controlRow struct {
	contentType string
	encrypted   bool
	value       sql.NullString
}

// controlRowAt reads the live row at a path; ok is false when there is
// none.
func controlRowAt(ctx context.Context, path string) (row controlRow, ok bool, err error) {
	err = DB.QueryRowContext(ctx, "SELECT ContentType, Encrypted, Value FROM my_config_tree WHERE Path = ? AND NOT Deleted", path).
		Scan(&row.contentType, &row.encrypted, &row.value)
	if err == sql.ErrNoRows {
		return controlRow{}, false, nil
	} else if err != nil {
		return controlRow{}, false, err
	}
	return row, true, nil
}

// text returns the row's plain text; ok is false when it holds none: any
// other type, an encrypted value, no value.
func (r controlRow) text() (value string, ok bool) {
	if r.contentType != ContentTypeText || r.encrypted || !r.value.Valid {
		return "", false
	}
	return r.value.String, true
}

var errEncryptedList = errors.New("the value is encrypted")

// strings reads the row as a list of strings, the way the resolver reads
// the lists of /onlineconf: comma-separated in a Text or a List, an array
// of strings in JSON or YAML, nothing in a Null.
func (r controlRow) strings() ([]string, error) {
	if r.encrypted {
		return nil, errEncryptedList
	}
	param := resolver.Param{ContentType: r.contentType, Value: NullString{NullString: r.value}}
	return param.Strings()
}

// row returns what the parameter holds at the end of its symlink chain; ok
// is false when there is nothing: no such parameter, or a chain that is
// too long or cyclic.
func (c controlParameter) row(ctx context.Context) (controlRow, bool, error) {
	path := string(c)
	for hop := 0; hop <= controlSymlinkHops; hop++ {
		row, ok, err := controlRowAt(ctx, path)
		if err != nil || !ok {
			return controlRow{}, false, err
		}
		if row.contentType == ContentTypeSymlink && row.value.Valid {
			path = row.value.String
			continue
		}
		return row, true, nil
	}
	log.Ctx(ctx).Warn().Str("path", string(c)).Int("hops", controlSymlinkHops).Msg("control parameter: symlink chain too long or cyclic, treated as absent")
	return controlRow{}, false, nil
}

// text returns the parameter's plain text; ok is false when there is none.
func (c controlParameter) text(ctx context.Context) (value string, ok bool, err error) {
	row, ok, err := c.row(ctx)
	if err != nil || !ok {
		return "", false, err
	}
	value, ok = row.text()
	return value, ok, nil
}

// list returns the parameter as a list of strings (controlRow.strings). An
// absent parameter is an empty list. A value that is no such list — a type
// that holds none, an encrypted value, a JSON or YAML value of another
// shape — is an empty list too, and invalid says why: what an unreadable
// list means is the caller's to decide.
func (c controlParameter) list(ctx context.Context) (items []string, invalid error, err error) {
	row, ok, err := c.row(ctx)
	if err != nil || !ok {
		return nil, nil, err
	}
	items, invalid = row.strings()
	if invalid != nil {
		return nil, invalid, nil
	}
	return items, nil, nil
}

// shownText returns the plain text of a parameter whose value is shown to
// every user. No symlink is followed: one can be created to a parameter
// its author cannot read, so following it would publish any text of the
// tree at the wish of whoever may write the setting. A symlink there, like
// anything else that is not a plain, unencrypted text, is no text.
func (c controlParameter) shownText(ctx context.Context) (value string, ok bool, err error) {
	row, ok, err := controlRowAt(ctx, string(c))
	if err != nil || !ok {
		return "", false, err
	}
	value, ok = row.text()
	return value, ok, nil
}

// enabled reports whether the parameter holds a truthy value; absent means
// off.
func (c controlParameter) enabled(ctx context.Context) (bool, error) {
	value, ok, err := c.text(ctx)
	if err != nil || !ok {
		return false, err
	}
	return truthy(value), nil
}

// truthy is the switch convention of /onlineconf: anything but "" and "0".
func truthy(value string) bool {
	return value != "" && value != "0"
}

// requestMemo holds what one request reads once and judges all of its rows
// by: the reveal policy (revealRequiresWrite) and the freeze as the
// request's user meets it (freezeAt). Nothing outlives the request, so a
// change of either applies to the next request on every instance.
// requestMemoMiddleware attaches one to every request of the admin API; a
// background context carries none and reads the database each time.
type requestMemo struct {
	mu sync.Mutex

	policyRead   bool
	requireWrite bool

	freezeRead bool
	freeze     freezeStatus
}

type requestMemoKey struct{}

// withRequestMemo attaches a fresh memo to a request's context.
func withRequestMemo(ctx context.Context) context.Context {
	return context.WithValue(ctx, requestMemoKey{}, &requestMemo{})
}

// requestMemoMiddleware gives every request of the admin API its memo.
func requestMemoMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		next.ServeHTTP(w, req.WithContext(withRequestMemo(req.Context())))
	})
}
