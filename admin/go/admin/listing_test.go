//go:build !integration

package admin

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	. "github.com/onlineconf/onlineconf/admin/go/common"
)

// canned is a database that answers a query, by its text, with the rows a
// test gives it.
type canned func(query string) (columns int, rows [][]driver.Value)

func (c canned) Connect(context.Context) (driver.Conn, error) { return cannedConn{c}, nil }
func (c canned) Driver() driver.Driver                        { return cannedDriver{} }

type cannedDriver struct{}

func (cannedDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("not opened by name")
}

type cannedConn struct{ answer canned }

func (c cannedConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no statements") }
func (c cannedConn) Close() error                        { return nil }
func (c cannedConn) Begin() (driver.Tx, error)           { return nil, errors.New("no transactions") }

func (c cannedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	columns, rows := c.answer(query)
	return &cannedRows{columns: make([]string, columns), rows: rows}, nil
}

type cannedRows struct {
	columns []string
	rows    [][]driver.Value
}

func (r *cannedRows) Columns() []string { return r.columns }
func (r *cannedRows) Close() error      { return nil }

func (r *cannedRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

// A listing is read to its end before the rules that read the database
// themselves are applied to its rows, so that a request never needs a
// second connection while its first is busy. Here the pool has one: a rule
// applied to a row while the listing is still open would wait for it until
// the deadline.
func TestListingNeedsOneConnection(t *testing.T) {
	// a secret the user may write, as selectFields lists it: its row asks
	// for the reveal policy
	param := func(id int64, parent driver.Value, path string) []driver.Value {
		name := path[strings.LastIndex(path, "/")+1:]
		return []driver.Value{id, name, parent, path, "envelope", "text/plain", true, "", "", int64(1), "2026-01-01 00:00:00", false, int64(0), false, true, "none", false}
	}
	// a version of it, as SelectLog lists it
	entry := func(id int64) []driver.Value {
		return []driver.Value{id, int64(2), "/a/b", id, "envelope", "text/plain", true, "alice", "2026-01-01 00:00:00", "c", false, true, "envelope", "text/plain", true, false}
	}
	var listing [][]driver.Value
	settings := 0
	db := sql.OpenDB(canned(func(query string) (int, [][]driver.Value) {
		switch {
		case strings.Contains(query, "FROM my_config_tree_log"):
			return 16, [][]driver.Value{entry(7), entry(6)}
		case strings.Contains(query, "my_config_tree_access"):
			return 17, listing
		}
		// a setting, read by its path: there is none
		settings++
		return 3, nil
	}))
	db.SetMaxOpenConns(1)
	orig := DB
	DB = db
	t.Cleanup(func() {
		DB = orig
		db.Close()
	})
	// each listing with a deadline of its own, so that one that waits does
	// not fail the rest
	within := func(name string, list func(ctx context.Context) (interface{}, bool, error)) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if rows, ok, err := list(ctx); err != nil {
			t.Errorf("%s: %v", name, err)
		} else if !ok {
			t.Errorf("%s: %+v", name, rows)
		}
	}

	listing = [][]driver.Value{param(2, int64(1), "/a/b"), param(3, int64(1), "/a/c")}
	within("the children of a parameter", func(ctx context.Context) (interface{}, bool, error) {
		parent := ParameterWithChildren{Parameter: Parameter{ID: 1, Path: "/a", NumChildren: 2}}
		err := SelectChildren(ctx, []*ParameterWithChildren{&parent})
		return parent.Children, len(parent.Children) == 2 && parent.Children[1].CanReveal && !parent.Children[1].Value.Valid, err
	})

	listing = [][]driver.Value{param(1, nil, "/a"), param(2, int64(1), "/a/b"), param(3, int64(1), "/a/c")}
	within("the batch read", func(ctx context.Context) (interface{}, bool, error) {
		batch, err := SelectWithChildrenMulti(ctx, []string{"/a"})
		a := batch["/a"]
		return batch, a != nil && a.CanReveal && len(a.Children) == 2 && a.Children[1].CanReveal, err
	})
	within("the search", func(ctx context.Context) (interface{}, bool, error) {
		found, err := SearchParameters(ctx, "a")
		return found, len(found) == 3 && found[2].CanReveal && !found[2].Value.Valid, err
	})
	within("the history", func(ctx context.Context) (interface{}, bool, error) {
		history, err := SelectLog(ctx, LogFilter{Path: "/a/b", All: true}, 0)
		return history, len(history) == 2 && history[1].CanReveal && !history[1].Value.Valid, err
	})

	// the rows did ask: the test would pass on rules that read nothing
	if settings == 0 {
		t.Errorf("no row read a setting")
	}
}
