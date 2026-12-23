//go:build !integration

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	. "github.com/onlineconf/onlineconf/admin/go/common"
)

// The access to a parameter, as my_config_tree_access answers it.
var (
	accessNone  = nullBool(false, false)
	accessRead  = nullBool(true, false)
	accessWrite = nullBool(true, true)
)

// freezeStub stands in for the reader of the freeze: it answers one status
// and records the user of every read.
type freezeStub struct {
	status freezeStatus
	err    error
	asked  []string
}

func stubFreeze(t *testing.T, status freezeStatus, err error) *freezeStub {
	t.Helper()
	stub := &freezeStub{status: status, err: err}
	orig := freezeStatusOf
	t.Cleanup(func() { freezeStatusOf = orig })
	freezeStatusOf = func(ctx context.Context, user string) (freezeStatus, error) {
		stub.asked = append(stub.asked, user)
		return stub.status, stub.err
	}
	return stub
}

// requestContext is the context a handler of the admin API is given: it
// names the user and carries the memo of the request.
func requestContext(t *testing.T, user string) context.Context {
	t.Helper()
	var ctx context.Context
	handler := UsernameMiddleware(requestMemoMiddleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx = AddUsernameToRequest(req, user).Context()
	})))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	return ctx
}

// Whether a freeze reaches a path: everything but its own settings.
var freezeReaches = map[string]bool{
	"/":                           true,
	"/a/b":                        true,
	"/onlineconf":                 true,
	"/onlineconf/banner-message":  true,
	"/onlineconf/freeze":          false,
	"/onlineconf/freeze/enable":   false,
	"/onlineconf/freeze/a/b":      false,
	"/onlineconf/freezer":         true,
	"/onlineconf/freeze-2/enable": true,
	"/a/onlineconf/freeze/enable": true,
	"/onlineconf/Freeze/enable":   true,
}

func TestFreezeAccess(t *testing.T) {
	for _, applies := range []bool{false, true} {
		stubFreeze(t, freezeStatus{applies: applies}, nil)
		for path, reached := range freezeReaches {
			frozen, err := freezeAppliesTo(context.Background(), path)
			if err != nil || frozen != (applies && reached) {
				t.Errorf("the freeze applies to the user: %v; freezeAppliesTo(%q) = %v, %v", applies, path, frozen, err)
			}
			for _, rw := range []NullBool{accessNone, accessRead, accessWrite} {
				want := rw
				if applies && reached && rw == accessWrite {
					want = accessRead
				}
				got, err := freezeAccess(context.Background(), path, rw)
				if err != nil || got != want {
					t.Errorf("the freeze applies to the user: %v; freezeAccess(%q, %+v) = %+v, %v; want %+v", applies, path, rw.NullBool, got.NullBool, err, want.NullBool)
				}
			}
		}
	}
}

func TestFreezeIsReadOncePerRequest(t *testing.T) {
	stub := stubFreeze(t, freezeStatus{applies: true}, nil)
	ctx := requestContext(t, "alice")

	// what costs no read: access that is not write access, and the freeze's
	// own settings
	freezeAccess(ctx, "/a", accessNone)
	freezeAccess(ctx, "/a", accessRead)
	freezeAccess(ctx, "/onlineconf/freeze/enable", accessWrite)
	freezeAppliesTo(ctx, "/onlineconf/freeze")
	if err := freezeRefusal(ctx, "/onlineconf/freeze/whitelist"); err != nil {
		t.Errorf("a write of the whitelist is refused during a freeze: %v", err)
	}
	if len(stub.asked) != 0 {
		t.Errorf("the status was read %d times for rows that do not need it", len(stub.asked))
	}

	// the rows of a listing, a check and a refusal: one read, for the user
	// of the request
	for i := 0; i < 100; i++ {
		if rw, err := freezeAccess(ctx, fmt.Sprintf("/a/%d", i), accessWrite); err != nil || rw != accessRead {
			t.Fatalf("row %d: access %+v, %v", i, rw.NullBool, err)
		}
	}
	freezeAppliesTo(ctx, "/b")
	freezeRefusal(ctx, "/c")
	if !reflect.DeepEqual(stub.asked, []string{"alice"}) {
		t.Errorf("the status was read for %q, want one read for alice", stub.asked)
	}

	// a request keeps the state it read; the end of the freeze is the next
	// request's
	stub.status = freezeStatus{}
	if rw, _ := freezeAccess(ctx, "/a", accessWrite); rw != accessRead {
		t.Errorf("the rows of one request are judged by two states")
	}
	if rw, _ := freezeAccess(requestContext(t, "alice"), "/a", accessWrite); rw != accessWrite {
		t.Errorf("the next request does not see the end of the freeze")
	}

	// a context without a memo reads each time
	stub.asked = nil
	for i := 0; i < 3; i++ {
		freezeAccess(context.Background(), "/a", accessWrite)
	}
	if len(stub.asked) != 3 {
		t.Errorf("a context without a memo read the status %d times for 3 rows", len(stub.asked))
	}
}

func TestFreezeStatusUnreadable(t *testing.T) {
	noDatabase := errors.New("no database")
	stub := stubFreeze(t, freezeStatus{}, noDatabase)
	ctx := requestContext(t, "alice")

	if rw, err := freezeAccess(ctx, "/a", accessWrite); err != noDatabase || rw != accessNone {
		t.Errorf("freezeAccess on an unknown state = %+v, %v; want no access and the error", rw.NullBool, err)
	}
	if frozen, err := freezeAppliesTo(ctx, "/a"); err != noDatabase || frozen {
		t.Errorf("freezeAppliesTo on an unknown state = %v, %v", frozen, err)
	}
	// the failure of the read, not a refusal that looks like a missing right
	if err := freezeRefusal(ctx, "/a"); err != noDatabase {
		t.Errorf("freezeRefusal on an unknown state = %v", err)
	}
	// a failed read is not kept for the rest of the request
	if len(stub.asked) != 3 {
		t.Errorf("the status was read %d times in 3 failed attempts", len(stub.asked))
	}
	// nor does it fail what does not depend on it
	if rw, err := freezeAccess(ctx, "/a", accessRead); err != nil || rw != accessRead {
		t.Errorf("read access on an unknown state = %+v, %v", rw.NullBool, err)
	}
	if err := freezeRefusal(ctx, "/onlineconf/freeze/enable"); err != nil {
		t.Errorf("a write of the switch on an unknown state: %v", err)
	}
}

// logLines decodes what a zerolog logger wrote.
func logLines(t *testing.T, out *bytes.Buffer) []map[string]interface{} {
	t.Helper()
	var lines []map[string]interface{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var fields map[string]interface{}
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		lines = append(lines, fields)
	}
	return lines
}

func TestFreezeRefusal(t *testing.T) {
	var out bytes.Buffer
	ctx := zerolog.New(&out).WithContext(context.Background())

	stubFreeze(t, freezeStatus{}, nil)
	if err := freezeRefusal(ctx, "/a/b"); err != nil || out.Len() != 0 {
		t.Errorf("without a freeze: %v, logged %q", err, out.String())
	}

	// the error of a missing right itself, so that the client is answered
	// the same; the log names the freeze and the parameter
	stubFreeze(t, freezeStatus{applies: true}, nil)
	if err := freezeRefusal(ctx, "/a/b"); err != ErrAccessDenied {
		t.Errorf("during a freeze: %v, want ErrAccessDenied", err)
	}
	lines := logLines(t, &out)
	if len(lines) != 1 || lines[0]["level"] != "info" || lines[0]["message"] != "modification refused: freeze" || lines[0]["path"] != "/a/b" {
		t.Errorf("a refusal is logged as %v", lines)
	}

	// the freeze's own settings: no refusal, no line
	out.Reset()
	if err := freezeRefusal(ctx, "/onlineconf/freeze/enable"); err != nil || out.Len() != 0 {
		t.Errorf("a write of the switch during a freeze: %v, logged %q", err, out.String())
	}

	// a whitelist that is no list admits nobody, and the refusal says so
	stubFreeze(t, freezeStatus{applies: true, whitelistInvalid: errors.New("not a list")}, nil)
	if err := freezeRefusal(ctx, "/a/b"); err != ErrAccessDenied {
		t.Errorf("with an unreadable whitelist: %v, want ErrAccessDenied", err)
	}
	lines = logLines(t, &out)
	if len(lines) != 2 || lines[0]["level"] != "warn" || lines[0]["path"] != "/onlineconf/freeze/whitelist" || lines[0]["error"] != "not a list" ||
		lines[1]["message"] != "modification refused: freeze" || lines[1]["path"] != "/a/b" {
		t.Errorf("a refusal with an unreadable whitelist is logged as %v", lines)
	}

	// a read that lowers the access logs nothing
	out.Reset()
	if rw, err := freezeAccess(ctx, "/a/b", accessWrite); err != nil || rw != accessRead || out.Len() != 0 {
		t.Errorf("a lowered read: %+v, %v, logged %q", rw.NullBool, err, out.String())
	}
}

// requestContextWithPolicy is a request whose reveal policy is read already.
func requestContextWithPolicy(t *testing.T, requireWrite bool) context.Context {
	t.Helper()
	ctx := requestContext(t, "alice")
	memo := ctx.Value(requestMemoKey{}).(*requestMemo)
	memo.policyRead, memo.requireWrite = true, requireWrite
	return ctx
}

// A served row: the right to reveal a secret is taken from the access the
// access rights give, and the access is lowered after it.
func TestFinishScanDuringFreeze(t *testing.T) {
	for _, c := range []struct {
		name      string
		applies   bool
		param     Parameter
		rw        NullBool
		canReveal bool
		value     string
	}{
		{"a parameter, no freeze", false, Parameter{Path: "/a", RW: accessWrite, Value: NullStringOf("1")}, accessWrite, false, "1"},
		{"a parameter", true, Parameter{Path: "/a", RW: accessWrite, Value: NullStringOf("1")}, accessRead, false, "1"},
		{"a parameter read only", true, Parameter{Path: "/a", RW: accessRead, Value: NullStringOf("1")}, accessRead, false, "1"},
		{"a parameter out of sight", true, Parameter{Path: "/a", RW: accessNone, Value: NullStringOf("1")}, accessNone, false, ""},
		{"a secret, no freeze", false, Parameter{Path: "/a", Encrypted: true, RW: accessWrite, Value: NullStringOf("envelope")}, accessWrite, true, ""},
		{"a secret", true, Parameter{Path: "/a", Encrypted: true, RW: accessWrite, Value: NullStringOf("envelope")}, accessRead, true, ""},
		{"a secret read only", true, Parameter{Path: "/a", Encrypted: true, RW: accessRead, Value: NullStringOf("envelope")}, accessRead, false, ""},
		{"the switch", true, Parameter{Path: "/onlineconf/freeze/enable", RW: accessWrite, Value: NullStringOf("1")}, accessWrite, false, "1"},
		{"a secret among the settings", true, Parameter{Path: "/onlineconf/freeze/a", Encrypted: true, RW: accessWrite, Value: NullStringOf("envelope")}, accessWrite, true, ""},
	} {
		stubFreeze(t, freezeStatus{applies: c.applies}, nil)
		p := c.param
		if err := p.finishScan(requestContextWithPolicy(t, true)); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if p.RW != c.rw || p.CanReveal != c.canReveal || p.Value.String != c.value {
			t.Errorf("%s: served rw %+v, can_reveal %v, value %q; want rw %+v, can_reveal %v, value %q",
				c.name, p.RW.NullBool, p.CanReveal, p.Value.String, c.rw.NullBool, c.canReveal, c.value)
		}
	}

	noDatabase := errors.New("no database")
	stubFreeze(t, freezeStatus{}, noDatabase)
	p := Parameter{Path: "/a", RW: accessWrite}
	if err := p.finishScan(requestContextWithPolicy(t, true)); err != noDatabase {
		t.Errorf("a row served on an unknown state: %v", err)
	}
}

// A reveal goes by the right the read computed, not by the access: write
// access without the right reveals nothing.
func TestRevealWithoutTheRight(t *testing.T) {
	ctx := context.Background()
	secret := Parameter{Path: "/a", Encrypted: true, RW: accessWrite}
	if err := RevealParameter(ctx, &secret); err != ErrRevealDenied {
		t.Errorf("a secret revealed without the right: %v", err)
	}
	plain := Parameter{Path: "/a", RW: accessRead, Value: NullStringOf("1")}
	if err := RevealParameter(ctx, &plain); err != nil || plain.Value.String != "1" {
		t.Errorf("a plaintext parameter: %v, value %q", err, plain.Value.String)
	}
	entries := []LogEntry{
		{NodeID: 1, Path: "/a", Encrypted: true, RW: accessWrite},
		{NodeID: 1, Path: "/a", RW: accessWrite, Value: NullStringOf("1")},
	}
	if err := RevealLog(ctx, entries, "/a"); err != nil || entries[0].Value.Valid || entries[1].Value.String != "1" {
		t.Errorf("history revealed without the right: %v, %+v", err, entries)
	}
}

func TestSplitWhitelist(t *testing.T) {
	for _, c := range []struct {
		name          string
		entries       []string
		users, groups []string
	}{
		{"nothing", nil, nil, nil},
		{"users and groups", []string{"alice", "group:release-managers", "bob"}, []string{"alice", "bob"}, []string{"release-managers"}},
		{"entries of a JSON array are trimmed", []string{" alice ", "\tgroup: release managers \n"}, []string{"alice"}, []string{"release managers"}},
		{"an empty entry is dropped", []string{"", "  ", "alice"}, []string{"alice"}, nil},
		{"a group without a name is dropped", []string{"group:", "group:  "}, nil, nil},
		{"the prefix is lower case", []string{"Group:release", "GROUP:release"}, []string{"Group:release", "GROUP:release"}, nil},
		{"an e-mail address is a user", []string{"alice@example.com"}, []string{"alice@example.com"}, nil},
		{"the root group has no meaning of its own", []string{"group:root", "root"}, []string{"root"}, []string{"root"}},
	} {
		users, groups := splitWhitelist(c.entries)
		if !reflect.DeepEqual(users, c.users) || !reflect.DeepEqual(groups, c.groups) {
			t.Errorf("%s: splitWhitelist(%q) = %q, %q; want %q, %q", c.name, c.entries, users, groups, c.users, c.groups)
		}
	}
}

func TestWhitelistNamesUser(t *testing.T) {
	users := []string{"alice", "Bob@Example.com", "\u00e9mile"}
	for user, want := range map[string]bool{
		"alice":           true,
		"Alice":           true,
		"ALICE":           true,
		"bob@example.com": true,
		"alic":            false,
		"alice2":          false,
		"":                false,
		// the letters of any script are folded
		"\u00e9mile": true,
		"\u00c9mile": true,
	} {
		if got := whitelistNamesUser(users, user); got != want {
			t.Errorf("whitelistNamesUser(%q) = %v, want %v", user, got, want)
		}
	}
	if whitelistNamesUser(nil, "alice") {
		t.Errorf("an empty whitelist names a user")
	}
}
