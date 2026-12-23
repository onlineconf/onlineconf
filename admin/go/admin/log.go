package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"hash/crc32"
	"regexp"
	"strings"

	"github.com/rs/zerolog/log"

	. "github.com/onlineconf/onlineconf/admin/go/common"
)

type LogEntry struct {
	ID          int        `json:"id"`
	NodeID      int        `json:"-"`
	Path        string     `json:"path"`
	Version     int        `json:"version"`
	ContentType string     `json:"mime"`
	Encrypted   bool       `json:"encrypted"`
	CanReveal   bool       `json:"can_reveal,omitempty"`
	Value       NullString `json:"data"`
	MTime       string     `json:"mtime"`
	Author      string     `json:"author"`
	Comment     NullString `json:"comment"`
	Deleted     bool       `json:"deleted"`
	RW          NullBool   `json:"rw"`
	Same        bool       `json:"same"`
	storedValue NullString // the stored form of Value, kept aside for a reveal
}

type LogFilter struct {
	Path   string
	Author string
	Branch string
	From   string
	Till   string
	All    bool
}

type logNotifyEntry struct {
	Version     int        `json:"version"`
	ContentType string     `json:"mime"`
	Encrypted   bool       `json:"encrypted"`
	Value       NullString `json:"data"`
	Author      string     `json:"author"`
	Comment     NullString `json:"comment"`
	Deleted     bool       `json:"deleted"`
}

var notifyDB *sql.DB

var ErrNoSuchVersion = errors.New("no such version")

var tillRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

var avatars = []rune("🐀🐁🐂🐃🐄🐅🐆🐇🐈🐉🐊🐋🐌🐍🐎🐏🐐🐑🐒🐓🐕🐖🐗🐘🐙🐛🐜🐝🐞🐟🐠🐡🐢🐥🐨🐩🐪🐫🐬🐭🐮🐯🐰🐱🐲🐳🐴🐵🐶🐷🐸🐹🐺🐻🐼" +
	"🐿🦀🦁🦂🦃🦄🦅🦆🦇🦈🦉🦊🦋🦌🦍🦎🦏🦐🦑🦒🦓🦔🦕🦖🦗🦘🦙🦚🦛🦜🦝🦞🦟🦠🦡🦢🦥🦦🦧🦨🦩")

func SelectLog(ctx context.Context, filter LogFilter, lastID int) ([]LogEntry, error) {
	condition := make([]string, 0, 7) // at most one per LogFilter field plus lastID
	bind := make([]interface{}, 0, 7) // Username plus one per filter field

	// Each entry is shown at the path it was actually written at (l.Path), so a
	// path filter naturally returns the history of everything that ever lived
	// there — the current occupant and any soft-deleted former occupants alike.
	bind = append(bind, Username(ctx))
	if filter.Path != "" {
		condition = append(condition, "l.Path = ?")
		bind = append(bind, filter.Path)
	}
	if filter.Author != "" {
		condition = append(condition, "l.Author = ?")
		bind = append(bind, filter.Author)
	}
	if filter.Branch != "" {
		condition = append(condition, "l.Path LIKE ?")
		bind = append(bind, likeEscape(filter.Branch)+"%")
	}
	if filter.From != "" {
		condition = append(condition, "l.MTime >= ?")
		bind = append(bind, filter.From)
	}
	if filter.Till != "" {
		if tillRe.MatchString(filter.Till) {
			condition = append(condition, "l.MTime < ? + interval 1 day")
		} else {
			condition = append(condition, "l.MTime < ?")
		}
		bind = append(bind, filter.Till)
	}
	if !filter.All {
		condition = append(condition, "my_config_tree_notification(t.ID) <> 'none'")
	}
	if lastID != 0 {
		condition = append(condition, "l.ID < ?")
		bind = append(bind, lastID)
	}

	// Same ("is this version what the tree holds now?") is computed here
	// rather than in SQL: an encrypted value carries a fresh nonce per
	// version, so equal plaintexts never compare equal as ciphertext
	query := `
		SELECT
			l.ID, l.NodeID, l.Path, l.Version, l.Value, l.ContentType, l.Encrypted, l.Author, l.MTime, l.Comment, l.Deleted,
			my_config_tree_access(t.ID, ?) AS RW,
			t.Value, t.ContentType, t.Encrypted, t.Deleted
		FROM my_config_tree_log l JOIN my_config_tree t ON t.ID = l.NodeID
	`
	if len(condition) > 0 {
		query += "WHERE " + strings.Join(condition, " AND ") + "\n"
	}
	query += "ORDER BY l.ID DESC\nLIMIT 50\n"

	rows, err := DB.QueryContext(ctx, query, bind...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]LogEntry, 0)
	for rows.Next() {
		var l LogEntry
		var current struct {
			Value       NullString
			ContentType string
			Encrypted   bool
			Deleted     bool
		}
		err := rows.Scan(&l.ID, &l.NodeID, &l.Path, &l.Version, &l.Value, &l.ContentType, &l.Encrypted, &l.Author, &l.MTime, &l.Comment, &l.Deleted, &l.RW,
			&current.Value, &current.ContentType, &current.Encrypted, &current.Deleted)
		if err != nil {
			return nil, err
		}
		l.Same = l.ContentType == current.ContentType && l.Deleted == current.Deleted &&
			storedValuesEqual(ctx, l.Encrypted, l.Value, current.Encrypted, current.Value)
		if !l.RW.Valid {
			l.Value = NullString{}
		} else {
			l.storedValue = l.Value
			if l.Encrypted {
				l.Value = NullString{}
			}
		}
		list = append(list, l)
	}
	// what an entry needs from the database is read once the listing is
	// read and its connection free, as for the rows of the tree
	// (scanParameters): the reveal right, and then the access as a freeze
	// leaves it — by the path of the entry, which is where a rollback to it
	// would write
	for i := range list {
		l := &list[i]
		if !l.RW.Valid {
			continue
		}
		if l.Encrypted {
			requireWrite, err := revealRequiresWrite(ctx)
			if err != nil {
				return nil, err
			}
			l.CanReveal = canReveal(requireWrite, l.RW)
		}
		if l.RW, err = freezeAccess(ctx, l.Path, l.RW); err != nil {
			return nil, err
		}
	}
	return list, nil
}

// storedValuesEqual compares a history version with the tree's current
// value — by plaintext when either side is encrypted. A value the keyring
// cannot open compares unequal (and is logged): a listing never fails on
// one bad row.
func storedValuesEqual(ctx context.Context, aEncrypted bool, a NullString, bEncrypted bool, b NullString) bool {
	if !aEncrypted && !bEncrypted {
		return a == b
	}
	pa, err := decryptStored(aEncrypted, a)
	if err == nil {
		var pb NullString
		if pb, err = decryptStored(bEncrypted, b); err == nil {
			return pa == pb
		}
	}
	log.Ctx(ctx).Warn().Err(err).Msg("cannot compare an encrypted history entry with the current value")
	return false
}

func LogLastVersion(ctx context.Context, tx *sql.Tx, path, comment string) error {
	if comment == "" {
		return ErrCommentRequired
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO my_config_tree_log (NodeID, Path, Version, Value, ContentType, Encrypted, Author, MTime, Comment, Deleted)
		SELECT ID, Path, Version, Value, ContentType, Encrypted, ?, MTime, ?, Deleted
		FROM my_config_tree
		WHERE Path = ?
	`, Username(ctx), comment, path)
	if err != nil {
		return err
	}

	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	return notify(ctx, tx, id)
}

// LogMovedDescendants records a change-log entry for every live descendant
// relocated by a subtree move, stamping each with its new path so its history
// stays visible there. A subtree move only re-stamps the root's path with a
// version bump; the descendants' paths are rewritten in bulk without a version
// bump or a log row, so without this their existing log rows would keep their
// pre-move paths and their history would disappear from the new location. Each
// gets the same comment as the root move (its own new path is in Path).
//
// Descendant entries deliberately produce no change notifications: the root
// move already emitted one, and a bulk move must not flood the feed with a
// message per descendant. For the legacy notifyDB delivery that is achieved
// by not calling notify here; for the botapi-based delivery (onlineconf-bot)
// the rows are marked Silent and the notification feed skips them. Callers
// must bump the descendants' Version first so the new (NodeID, Version) rows
// do not collide with the existing ones. Soft-deleted descendants are
// skipped — they are tombstones and keep their pre-move path.
func LogMovedDescendants(ctx context.Context, tx *sql.Tx, newPath, comment string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO my_config_tree_log (NodeID, Path, Version, Value, ContentType, Encrypted, Author, MTime, Comment, Deleted, Silent)
		SELECT ID, Path, Version, Value, ContentType, Encrypted, ?, MTime, ?, Deleted, true
		FROM my_config_tree
		WHERE Path LIKE ? AND NOT Deleted
	`, Username(ctx), comment, likeEscape(newPath)+"/%")
	return err
}

func notify(ctx context.Context, tx *sql.Tx, versionId int64) error {
	if notifyDB == nil {
		return nil
	}

	var path, notification string
	row := tx.QueryRowContext(ctx, `
		SELECT t.Path, my_config_tree_notification(t.ID) AS Notification
		FROM my_config_tree t
		JOIN my_config_tree_log l ON l.NodeID = t.ID
		WHERE l.ID = ?
	`, versionId)
	err := row.Scan(&path, &notification)
	if err != nil {
		return err
	}
	if notification == "none" {
		return nil
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT l.Version, l.Value, l.ContentType, l.Encrypted, l.Author, l.Comment, l.Deleted
		FROM (SELECT NodeID, Version FROM my_config_tree_log WHERE ID = ?) s
		JOIN my_config_tree_log l ON l.NodeID = s.NodeID AND (l.Version BETWEEN s.Version - 1 AND s.Version)
		ORDER BY l.ID DESC
	`, versionId)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		return ErrNoSuchVersion
	}
	var new logNotifyEntry
	err = rows.Scan(&new.Version, &new.Value, &new.ContentType, &new.Encrypted, &new.Author, &new.Comment, &new.Deleted)
	if err != nil {
		return err
	}
	message := string(avatars[int(crc32.ChecksumIEEE([]byte(new.Author)))%len(avatars)]) + " " + new.Author + "\n"
	if rows.Next() {
		var old logNotifyEntry
		err := rows.Scan(&old.Version, &old.Value, &old.ContentType, &old.Encrypted, &old.Author, &old.Comment, &old.Deleted)
		if err != nil {
			return err
		}
		if new.Deleted {
			message += "❌️"
		} else if old.Deleted {
			message += "🆕️"
		} else {
			message += "✏️"
		}
	} else if new.Version == 1 {
		message += "🆕️"
	} else {
		return ErrNoSuchVersion
	}
	message += " " + path
	if !new.Deleted && notification == "with-value" {
		message += " ➾ "
		switch {
		case !new.Value.Valid:
			message += "∅"
		case new.Encrypted:
			// the renderer never decrypts: the log row holds ciphertext, and
			// the message is headed for a chat channel
			message += valueSymbol(new.ContentType, true)
		case new.ContentType == ContentTypeCase:
			message += contentTypeSymbol(new.ContentType)
			var data []CaseBranch
			err = json.Unmarshal([]byte(new.Value.String), &data)
			if err == nil {
				for _, c := range data {
					message += "\n"
					switch {
					case c.Server.Valid:
						message += "ⓗ«" + c.Server.String + "»: "
					case c.Group.Valid:
						message += "ⓖ«" + c.Group.String + "»: "
					case c.Datacenter.Valid:
						message += "ⓓ«" + c.Datacenter.String + "»: "
					case c.Service.Valid:
						message += "ⓢ«" + c.Service.String + "»: "
					default:
						message += "☆️: "
					}
					switch {
					case !c.Value.Valid || c.ContentType == ContentTypeNull:
						message += "∅"
					default:
						message += contentTypeSymbol(c.ContentType) + "«" + c.Value.String + "»"
					}
				}
			} else {
				message += "«" + new.Value.String + "»"
			}
		default:
			message += contentTypeSymbol(new.ContentType) + "«" + new.Value.String + "»"
		}
	}
	if new.Comment.Valid {
		message += "\n🗒 " + new.Comment.String
	}
	return emitNotification(ctx, message)
}

// valueSymbol renders the value-type marker of a notification message: the
// content-type symbol, prefixed with a lock for an encrypted value, whose
// content is never shown.
func valueSymbol(contentType string, encrypted bool) string {
	symbol := contentTypeSymbol(contentType)
	if encrypted {
		return "🔒" + symbol
	}
	return symbol
}

func contentTypeSymbol(contentType string) string {
	switch contentType {
	case ContentTypeSymlink:
		return "➦"
	case ContentTypeCase:
		return "☰"
	case ContentTypeTemplate:
		return "✄"
	case ContentTypeJSON:
		return "ⓙ"
	case ContentTypeYAML:
		return "ⓨ"
	default:
		return ""
	}
}

func insertNotification(ctx context.Context, message string) error {
	_, err := notifyDB.ExecContext(ctx, "INSERT INTO my_change_notification (Origin, Message) VALUES ('onlineconf', ?)", message)
	return err
}

// sealHistory rewrites the history rows of a node that holds an encrypted
// value so that no plaintext of a secret stays in the log — in the same
// transaction as the write that made it encrypted, under the key that write
// used (keyID). Only what an encrypted
// parameter could have carried is sealed: a version of an eligible type is
// enveloped whole and marked; null, symlink, case and template versions
// stay as they are. Only the rows that need sealing are read — a plaintext
// version of an eligible type — so a write to a parameter whose history is
// sealed reads nothing. Only the given node's rows are touched: a former
// occupant of the path is another node.
func sealHistory(ctx context.Context, tx *sql.Tx, nodeID int, keyID string) error {
	rows, err := tx.QueryContext(ctx, "SELECT ID, Value FROM my_config_tree_log WHERE NodeID = ? AND NOT Encrypted AND Value IS NOT NULL AND ContentType IN ("+sealableTypes+")", nodeID)
	if err != nil {
		return err
	}
	type logRow struct {
		id    int64
		value string
	}
	var pending []logRow
	for rows.Next() {
		var r logRow
		if err := rows.Scan(&r.id, &r.value); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close() // before reusing the connection below
	for _, r := range pending {
		envelope, err := EncryptWith(keyID, r.value)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE my_config_tree_log SET Value = ?, Encrypted = true WHERE ID = ?", envelope, r.id); err != nil {
			return err
		}
	}
	return nil
}

// sealableTypes is EncryptionEligible as SQL: the content types a plaintext
// version could have held a secret as.
var sealableTypes = "'" + strings.Join(EncryptionEligibleTypes, "', '") + "'"

func sealHistoryByPath(ctx context.Context, tx *sql.Tx, path string, keyID string) error {
	var id int
	if err := tx.QueryRowContext(ctx, "SELECT ID FROM my_config_tree WHERE Path = ?", path).Scan(&id); err != nil {
		return err
	}
	return sealHistory(ctx, tx, id, keyID)
}

// notificationSink buffers change notifications produced while a transaction is
// open so they are delivered only after it commits. Notifications live in a
// separate database (notifyDB) that cannot enlist in the transaction, so
// writing them inline leaks a phantom notification whenever the transaction
// later rolls back. Buffer during the tx, flush after commit.
//
// A sink is created per write operation (withNotifications), lives only in that
// request's context, and is touched solely by the goroutine that created it —
// synchronously, via emitNotification then commitAndNotify. It is therefore NOT
// safe for concurrent use: do not share it across goroutines (e.g. by fanning
// out emitNotification calls), or the unsynchronized messages slice will race.
type notificationSink struct {
	messages []string
}

type notificationSinkKey struct{}

// withNotifications attaches a notificationSink to the context and returns it.
// Call before opening the transaction; flush the returned sink after commit
// (commitAndNotify does both).
func withNotifications(ctx context.Context) (context.Context, *notificationSink) {
	sink := &notificationSink{}
	return context.WithValue(ctx, notificationSinkKey{}, sink), sink
}

// emitNotification buffers the message for post-commit delivery when a sink is
// present on the context; otherwise it delivers immediately.
func emitNotification(ctx context.Context, message string) error {
	if sink, ok := ctx.Value(notificationSinkKey{}).(*notificationSink); ok {
		sink.messages = append(sink.messages, message)
		return nil
	}
	return insertNotification(ctx, message)
}

// commitAndNotify commits the transaction and, only on success, delivers the
// notifications buffered during it.
func commitAndNotify(ctx context.Context, tx *sql.Tx, sink *notificationSink) error {
	if err := tx.Commit(); err != nil {
		return err
	}
	// The change is durable now; a delivery failure is logged rather than
	// returned so we never report failure for an operation that succeeded.
	for _, message := range sink.messages {
		if err := insertNotification(ctx, message); err != nil {
			log.Ctx(ctx).Error().Err(err).Msg("failed to deliver change notification")
		}
	}
	return nil
}
