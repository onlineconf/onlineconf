//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The freeze suite. A freeze concerns every test of the package, which run
// in sequence: each test here registers the end of its freeze before it
// declares one. The end is a write of the switch by admin, which a freeze
// never stands in the way of whatever the test left in the whitelist. While
// a freeze is on admin is off the whitelist like everybody else, so a test
// creates what it needs outside the freeze's own settings before it
// declares one.

const (
	freezeBranch    = "/onlineconf/freeze"
	freezeSwitch    = freezeBranch + "/enable"
	freezeWhitelist = freezeBranch + "/whitelist"

	// what a write without the right to it is answered, word for word; a
	// write a freeze stands in the way of is answered the same
	accessDenied = `{"error":"AccessDenied","message":"Access denied"}`

	// the message for every user, which knows nothing of freezes
	bannerMessage = "/onlineconf/banner-message"
)

// putParam writes a plaintext value at a path whatever is there: a new
// parameter, a deleted one brought back, or a new version.
func putParam(t *testing.T, path, mime, data string) {
	t.Helper()
	putParamForm(t, path, url.Values{"mime": {mime}, "data": {data}, "encrypted": {"0"}})
}

func putParamForm(t *testing.T, path string, form url.Values) {
	t.Helper()
	form.Set("comment", "put")
	if status, _ := adminReq(t, "GET", "/config"+path, nil); status == http.StatusOK {
		form.Set("version", strconv.Itoa(paramVersion(t, path)))
	}
	if status, body := adminReq(t, "POST", "/config"+path, form); status != http.StatusOK {
		t.Fatalf("put %s %v: status %d, body %s", path, form, status, body)
	}
}

// dropParam deletes a parameter if there is one.
func dropParam(t *testing.T, path string) {
	t.Helper()
	if status, _ := adminReq(t, "GET", "/config"+path, nil); status == http.StatusOK {
		deleteParam(t, path, "drop")
	}
}

// declareFreeze turns the freeze on with the given whitelist until the
// test ends.
func declareFreeze(t *testing.T, whitelist string) {
	t.Helper()
	ensureParam(t, freezeBranch, "application/x-null", "", "the settings of the freeze")
	t.Cleanup(func() { endFreeze(t) })
	putParam(t, freezeWhitelist, "application/x-list", whitelist)
	putParam(t, freezeSwitch, "text/plain", "1")
}

// endFreeze leaves no freeze and an empty whitelist behind.
func endFreeze(t *testing.T) {
	t.Helper()
	putParam(t, freezeSwitch, "text/plain", "0")
	putParam(t, freezeWhitelist, "application/x-list", "")
}

// touchAs is the cheapest modification: a new description, which leaves no
// version behind.
func touchAs(t *testing.T, user, path string) (int, []byte) {
	t.Helper()
	return reqAs(t, user, user, "POST", "/config"+path, url.Values{"summary": {""}, "description": {"touched by " + user}})
}

func isDenied(status int, body []byte) bool {
	return status == http.StatusForbidden && string(body) == accessDenied
}

func expectDenied(t *testing.T, what string, status int, body []byte) {
	t.Helper()
	if !isDenied(status, body) {
		t.Errorf("%s: status %d, body %s; want 403 %s", what, status, body, accessDenied)
	}
}

// rwAs is the rw a demo user, whose password is the user's name, is served
// for a parameter: "true", "false" or "null".
func rwAs(t *testing.T, user, path string) string {
	t.Helper()
	status, info := getParamInfoAs(t, user, user, path, "")
	if status != http.StatusOK {
		t.Fatalf("GET /config%s as %s: status %d", path, user, status)
	}
	if info.RW == nil {
		return "null"
	}
	return strconv.FormatBool(*info.RW)
}

// servedRW collects the rw of every row of a response that carries a path —
// a parameter of a listing, an entry of a history — under that path.
func servedRW(t *testing.T, body []byte) map[string][]string {
	t.Helper()
	var response interface{}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("%v in %s", err, body)
	}
	rows := map[string][]string{}
	var walk func(v interface{})
	walk = func(v interface{}) {
		switch v := v.(type) {
		case map[string]interface{}:
			if path, ok := v["path"].(string); ok {
				switch rw := v["rw"].(type) {
				case bool:
					rows[path] = append(rows[path], strconv.FormatBool(rw))
				case nil:
					rows[path] = append(rows[path], "null")
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []interface{}:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(response)
	return rows
}

// adminLogLineSince reports whether the admin has logged, since the given
// moment, a line that holds every one of the needles.
func adminLogLineSince(t *testing.T, since time.Time, timeout time.Duration, needles ...string) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		logs, _ := compose("logs", "--since", since.UTC().Format(time.RFC3339), "onlineconf-admin")
	lines:
		for _, line := range strings.Split(logs, "\n") {
			for _, needle := range needles {
				if !strings.Contains(line, needle) {
					continue lines
				}
			}
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(2 * time.Second)
	}
}

// TestFreezeReadOnly: with the freeze on and nobody on the whitelist, what
// a user could write is served read-only everywhere a row is served, and
// every write of the tree is refused as a write without the right to it is,
// leaving no trace but a line in the log. Reading and revealing go on. A
// root user is frozen like anybody else, and keeps what is not a parameter:
// the access rights, the user groups, the monitoring list. Once the freeze
// has ended the rows are writable again and the same writes pass.
func TestFreezeReadOnly(t *testing.T) {
	pid := os.Getpid()
	token := fmt.Sprintf("it-frz-%d", pid)
	base := "/gopher/" + token // meerkat writes below /gopher
	set, mv, del, gone, secret := base+"/set", base+"/mv", base+"/del", base+"/gone", base+"/secret"
	mkParam(t, base, "application/x-null", "", "mk")
	mkParam(t, set, "text/plain", token+" v1", "mk")
	editParam(t, set, "text/plain", token+" v2", "edit")
	entry := logEntryID(t, set, "mk")
	mkParam(t, mv, "text/plain", "m", "mk")
	mkParam(t, del, "text/plain", "d", "mk")
	mkParam(t, gone, "text/plain", "g", "mk")
	goneEntry := logEntryID(t, gone, "mk")
	deleteParam(t, gone, "rm")
	mkEncrypted(t, secret, "text/plain", "frozen-secret", "mk")

	// below /onlineconf meerkat sees nothing, but for what a group shows it
	outside, readonly, roSecret := uniqPath("frz-outside"), uniqPath("frz-ro"), uniqPath("frz-ro-secret")
	mkParam(t, outside, "text/plain", "o", "mk")
	mkParam(t, readonly, "text/plain", "r", "mk")
	mkEncrypted(t, roSecret, "text/plain", "read-only-secret", "mk")
	readers := token + "-readers"
	adminReqOK(t, "POST", "/group/"+readers, nil)
	t.Cleanup(func() { adminReq(t, "DELETE", "/group/"+readers, nil) })
	adminReqOK(t, "POST", "/group/"+readers+"/meerkat", nil)
	adminReqOK(t, "POST", "/access"+readonly, url.Values{"group": {readers}, "rw": {"false"}})
	adminReqOK(t, "POST", "/access"+roSecret, url.Values{"group": {readers}, "rw": {"false"}})

	group := token + "-ops"
	t.Cleanup(func() { adminReq(t, "DELETE", "/group/"+group, nil) })
	host := fmt.Sprintf("it-frz-host-%d", pid)
	dbQuery(t, "INSERT INTO my_config_activity (Host, Package) VALUES ("+sqlQuote(host)+", 'it')")
	t.Cleanup(func() { dbQuery(t, "DELETE FROM my_config_activity WHERE Host = "+sqlQuote(host)) })

	// every way a row is served, and the rows it holds that meerkat may write
	listings := []struct {
		name   string
		method string
		path   string
		form   url.Values
		rows   []string
	}{
		{"the parameter", "GET", "/config" + set, nil, []string{set}},
		{"the parameter with its children", "GET", "/config" + base, nil, []string{base, set, mv, del, secret}},
		// from the grandparent, so that the rows come from two levels
		{"the subtree", "GET", "/config/gopher?depth=subtree", nil, []string{base, set, mv, del, secret}},
		{"the batch read", "POST", "/batch/GET/config", url.Values{"id[]": {base, set}}, []string{base, set, mv, del, secret}},
		{"the search", "GET", "/search?term=" + url.QueryEscape(token), nil, []string{base, set}},
		{"the history", "GET", "/log" + set, nil, []string{set}},
		{"the history of a deleted parameter", "GET", "/log" + gone, nil, []string{gone}},
		{"the global history", "GET", "/global-log?all=1&branch=" + url.QueryEscape(base), nil, []string{base, set, mv, del, gone, secret}},
	}
	expectServed := func(state, user, want string) {
		t.Helper()
		for _, l := range listings {
			status, body := reqAs(t, user, user, l.method, l.path, l.form)
			if status != http.StatusOK {
				t.Errorf("%s: %s as %s: status %d, body %s", state, l.name, user, status, body)
				continue
			}
			rows := servedRW(t, body)
			for _, path := range l.rows {
				if len(rows[path]) == 0 {
					t.Errorf("%s: %s as %s holds no row of %s", state, l.name, user, path)
				}
				for _, rw := range rows[path] {
					if rw != want {
						t.Errorf("%s: %s as %s serves %s with rw %s, want %s", state, l.name, user, path, rw, want)
					}
				}
			}
		}
	}
	// the rows a freeze has nothing to lower, and the secrets: read access
	// reveals nothing under the default policy, a freeze or not
	expectUnchanged := func(state string) {
		t.Helper()
		if rw := rwAs(t, "meerkat", readonly); rw != "false" {
			t.Errorf("%s: a parameter meerkat may read is served with rw %s", state, rw)
		}
		if status, info := getParamInfoAs(t, "meerkat", "meerkat", outside, ""); status != http.StatusOK || info.RW != nil || info.Data != nil {
			t.Errorf("%s: a parameter meerkat may not see is served as %+v, status %d", state, info, status)
		}
		if status, info := getParamInfoAs(t, "meerkat", "meerkat", roSecret, ""); status != http.StatusOK || info.RW == nil || *info.RW || info.CanReveal || info.Data != nil {
			t.Errorf("%s: a secret meerkat may read is served as %+v, status %d", state, info, status)
		}
		status, body := reqAs(t, "meerkat", "meerkat", "GET", "/config"+roSecret+"?reveal=1", nil)
		expectError(t, status, body, http.StatusForbidden, "RevealDenied")
	}

	ver := func(path string) string { return strconv.Itoa(paramVersion(t, path)) }
	// the writes of the tree, in an order in which each passes when it is
	// not refused
	writes := []struct {
		name   string
		method string
		path   string
		form   func() url.Values
	}{
		{"a create", "POST", "/config" + base + "/new", func() url.Values {
			return url.Values{"mime": {"text/plain"}, "data": {"n"}, "comment": {"c"}}
		}},
		{"a new version", "POST", "/config" + set, func() url.Values {
			return url.Values{"version": {ver(set)}, "mime": {"text/plain"}, "data": {"v3"}, "comment": {"c"}}
		}},
		{"a description", "POST", "/config" + set, func() url.Values {
			return url.Values{"summary": {"s"}, "description": {"d"}}
		}},
		{"a notification setting", "POST", "/config" + set, func() url.Values {
			return url.Values{"notification": {"with-value"}}
		}},
		{"a restore", "POST", "/config" + set, func() url.Values {
			return url.Values{"version": {ver(set)}, "restore": {strconv.Itoa(entry)}, "comment": {"c"}}
		}},
		{"a restore of a deleted parameter", "POST", "/config" + gone, func() url.Values {
			return url.Values{"restore": {strconv.Itoa(goneEntry)}, "comment": {"c"}}
		}},
		{"a move", "POST", "/config" + mv, func() url.Values {
			return url.Values{"version": {ver(mv)}, "path": {mv + "-moved"}, "comment": {"c"}}
		}},
		{"a deletion", "DELETE", "/config" + del, func() url.Values {
			return url.Values{"version": {ver(del)}, "comment": {"c"}}
		}},
	}
	write := func(i int, user string) (int, []byte) {
		return reqAs(t, user, user, writes[i].method, writes[i].path, writes[i].form())
	}
	accessChange := func(user string) (int, []byte) {
		return reqAs(t, user, user, "POST", "/access"+set, url.Values{"group": {"sysadmin"}, "rw": {"true"}})
	}
	accessRows := func() int {
		return dbInt(t, "SELECT COUNT(*) FROM my_config_tree_group tg JOIN my_config_tree t ON t.ID = tg.NodeID WHERE t.Path = "+sqlQuote(set))
	}
	// everything a refused write could have changed
	snapshot := func() string {
		return fmt.Sprint(dbQuery(t, `SELECT
			(SELECT COUNT(*) FROM my_config_tree),
			(SELECT COUNT(*) FROM my_config_tree WHERE Deleted),
			(SELECT COALESCE(SUM(Version), 0) FROM my_config_tree),
			(SELECT COUNT(*) FROM my_config_tree_log),
			(SELECT COUNT(*) FROM my_config_tree_group),
			(SELECT CONCAT_WS('|', Value, Summary, Description, COALESCE(Notification, 'inherited')) FROM my_config_tree WHERE Path = `+sqlQuote(set)+`)`))
	}

	// before any freeze: on a fresh stack nothing of it exists, and nothing
	// means no freeze
	status, body := touchAs(t, "meerkat", outside)
	if !isDenied(status, body) {
		t.Fatalf("a write without the right to it is answered %d %s, want 403 %s", status, body, accessDenied)
	}
	expectServed("before the freeze", "meerkat", "true")
	expectUnchanged("before the freeze")
	if status, body := accessChange("meerkat"); status != http.StatusOK {
		t.Errorf("an access change by meerkat before the freeze: status %d, body %s", status, body)
	}
	if status, body := reqAs(t, "meerkat", "meerkat", "DELETE", "/access"+set, url.Values{"group": {"sysadmin"}}); status != http.StatusOK || accessRows() != 0 {
		t.Errorf("an access reset by meerkat before the freeze: status %d, body %s", status, body)
	}

	start := time.Now()
	declareFreeze(t, "")
	before := snapshot()

	expectServed("during the freeze", "meerkat", "false")
	expectServed("during the freeze", "admin", "false")
	expectUnchanged("during the freeze")

	// a write without the right to it stays what it was, and is not the
	// freeze's in the log either
	status, body = touchAs(t, "meerkat", outside)
	expectDenied(t, "a write without the right to it, during the freeze", status, body)
	status, body = touchAs(t, "meerkat", readonly)
	expectDenied(t, "a write with read access, during the freeze", status, body)
	for _, user := range []string{"meerkat", "admin"} {
		for i, w := range writes {
			status, body := write(i, user)
			expectDenied(t, w.name+" by "+user, status, body)
		}
	}
	if after := snapshot(); after != before {
		t.Errorf("the refused writes left a trace: %s before, %s after", before, after)
	}
	// the log is where a refusal is the freeze's: it names the row that was
	// asked for — the parent for a create and for a restore of a deleted
	// parameter, the parameter itself for the rest
	if !adminLogLineSince(t, start, 10*time.Second, "modification refused: freeze", `"path":"`+del+`"`) {
		t.Errorf("the refusal of the last write is not in the log as the freeze's")
	}
	for _, path := range []string{base, set, mv} {
		if !adminLogLineSince(t, start, 0, "modification refused: freeze", `"path":"`+path+`"`) {
			t.Errorf("the log does not name the freeze for a refused write of %s", path)
		}
	}
	for _, path := range []string{outside, readonly, freezeSwitch, freezeWhitelist} {
		if adminLogLineSince(t, start, 0, "modification refused: freeze", `"path":"`+path+`"`) {
			t.Errorf("the log names the freeze for %s, which it did not refuse", path)
		}
	}

	// reading is not affected
	for _, ep := range []string{
		"/config" + set, "/config" + base + "?depth=subtree", "/log" + set, "/global-log",
		"/search?term=" + url.QueryEscape(token), "/access" + set, "/group/", "/group/" + readers, "/user?term=meer",
		"/monitoring", "/whoami", "/ui-config",
	} {
		if status, body := reqAs(t, "meerkat", "meerkat", "GET", ep, nil); status != http.StatusOK {
			t.Errorf("GET %s during the freeze: status %d, body %s", ep, status, body)
		}
	}
	// nor is revealing: the right to it is the one from before the freeze,
	// beside an rw that says read-only, and a reveal writes its audit row
	if status, info := getParamInfoAs(t, "meerkat", "meerkat", secret, ""); status != http.StatusOK || info.RW == nil || *info.RW || !info.Encrypted || !info.CanReveal || info.Data != nil {
		t.Errorf("a secret during the freeze is served as %+v, status %d; want rw false, can_reveal true, no value", info, status)
	}
	if status, info := getParamInfoAs(t, "meerkat", "meerkat", secret, "?reveal=1"); status != http.StatusOK || dataOf(info) != "frozen-secret" || info.RW == nil || *info.RW {
		t.Errorf("a reveal during the freeze: status %d, %+v", status, info)
	}
	if status, body := reqAs(t, "meerkat", "meerkat", "GET", "/log"+secret+"?reveal=1", nil); status != http.StatusOK || !strings.Contains(string(body), "frozen-secret") {
		t.Errorf("a reveal of the history during the freeze: status %d, body %s", status, body)
	}
	if got := dbInt(t, "SELECT COUNT(*) FROM my_config_audit WHERE Path = "+sqlQuote(secret)+" AND User = 'meerkat'"); got != 2 {
		t.Errorf("the reveals during the freeze left %d audit rows, want 2", got)
	}

	// what is not a parameter is not frozen. The access rights of one go by
	// write access to it, which the freeze took, or by root, which it left
	status, body = accessChange("meerkat")
	expectError(t, status, body, http.StatusForbidden, "Forbidden")
	if accessRows() != 0 {
		t.Errorf("the access change refused to meerkat left a row")
	}
	if status, body := accessChange("admin"); status != http.StatusOK || accessRows() != 1 {
		t.Errorf("an access change by a root user during the freeze: status %d, body %s", status, body)
	}
	if status, body := adminReq(t, "DELETE", "/access"+set, url.Values{"group": {"sysadmin"}}); status != http.StatusOK || accessRows() != 0 {
		t.Errorf("an access reset by a root user during the freeze: status %d, body %s", status, body)
	}
	for _, op := range []struct{ name, method, path string }{
		{"a new group", "POST", "/group/" + group},
		{"a new group member", "POST", "/group/" + group + "/rabbit"},
		{"a group member removed", "DELETE", "/group/" + group + "/rabbit"},
		{"a group deleted", "DELETE", "/group/" + group},
		{"a server deleted from monitoring", "DELETE", "/monitoring/" + host},
	} {
		if status, body := adminReq(t, op.method, op.path, nil); status != http.StatusOK {
			t.Errorf("%s by a root user during the freeze: status %d, body %s", op.name, status, body)
		}
	}
	if got := dbInt(t, "SELECT COUNT(*) FROM my_config_activity WHERE Host = "+sqlQuote(host)); got != 0 {
		t.Errorf("the server is still in monitoring")
	}

	endFreeze(t)
	expectServed("after the freeze", "meerkat", "true")
	expectServed("after the freeze", "admin", "true")
	expectUnchanged("after the freeze")
	for i, w := range writes {
		if status, body := write(i, "meerkat"); status != http.StatusOK {
			t.Errorf("%s after the freeze: status %d, body %s", w.name, status, body)
		}
	}
	if info := getParamInfo(t, set, ""); dataOf(info) != token+" v1" {
		t.Errorf("after the freeze the restore left %s", dataOf(info))
	}
	if info := getParamInfo(t, gone, ""); dataOf(info) != "g" {
		t.Errorf("after the freeze the deleted parameter came back as %s", dataOf(info))
	}
	if status, _ := adminReq(t, "GET", "/config"+mv+"-moved", nil); status != http.StatusOK {
		t.Errorf("after the freeze the moved parameter is not at its new path: status %d", status)
	}
	if status, _ := adminReq(t, "GET", "/config"+del, nil); status != http.StatusNotFound {
		t.Errorf("after the freeze the deleted parameter is still there: status %d", status)
	}
	if status, body := accessChange("meerkat"); status != http.StatusOK {
		t.Errorf("an access change by meerkat after the freeze: status %d, body %s", status, body)
	}
	adminReq(t, "DELETE", "/access"+set, url.Values{"group": {"sysadmin"}})
}

// TestFreezeWhitelist: who the whitelist names, in each of the forms a list
// is written in, and that it exempts from the freeze and from nothing else.
func TestFreezeWhitelist(t *testing.T) {
	pid := os.Getpid()
	p := fmt.Sprintf("/gopher/it-frz-wl-%d", pid)
	mkParam(t, p, "text/plain", "x", "mk")
	outside := uniqPath("frz-wl-outside") // meerkat has no access there
	mkParam(t, outside, "text/plain", "o", "mk")
	list := uniqPath("frz-wl-list")
	mkParam(t, list, "application/x-list", "rabbit, meerkat", "mk")
	start := time.Now()
	declareFreeze(t, "")

	// the freeze as a user meets it: in the rw served and at a write
	expect := func(name, user string, want bool) {
		t.Helper()
		rw := rwAs(t, user, p)
		status, body := touchAs(t, user, p)
		if want && (rw != "true" || status != http.StatusOK) || !want && (rw != "false" || !isDenied(status, body)) {
			t.Errorf("%s: %s is served rw %s, and a write is answered %d %s; want %s on the whitelist: %v", name, user, rw, status, body, user, want)
		}
	}

	for _, c := range []struct {
		name, mime, data string
		want             bool
	}{
		{"nobody", "application/x-list", "", false},
		{"by name", "application/x-list", "meerkat", true},
		{"by name in a text", "text/plain", "rabbit, meerkat ,beaver", true},
		{"removed", "text/plain", "rabbit, beaver", false},
		{"by name in another case", "application/x-list", "MeerKat", true},
		{"by a part of the name", "application/x-list", "meer, meerkat2", false},
		{"by group", "application/x-list", "rabbit, group:gopher-developer", true},
		{"by one of the groups", "application/x-list", "group:sysadmin,group: gopher-developer ,group:it-no-such-group", true},
		{"by another user's group", "application/x-list", "group:sysadmin", false},
		{"by a group that does not exist", "application/x-list", fmt.Sprintf("group:it-no-such-group-%d", pid), false},
		{"a group's name without the prefix names a user", "application/x-list", "gopher-developer", false},
		{"the prefix in another case names a user", "application/x-list", "Group:gopher-developer", false},
		{"a group without a name", "application/x-list", "group:, group: ", false},
		{"a JSON array", "application/json", `["rabbit", " meerkat "]`, true},
		{"a JSON array of groups", "application/json", `["group:sysadmin", "group:gopher-developer"]`, true},
		{"a YAML array", "application/x-yaml", "- rabbit\n- group:gopher-developer\n", true},
		{"a JSON object", "application/json", `{"users": ["meerkat"]}`, false},
		{"a JSON string", "application/json", `"meerkat"`, false},
		{"a null", "application/x-null", "", false},
		{"a symlink to a list", "application/x-symlink", list, true},
		{"a case", "application/x-case", `[{"mime":"text/plain","value":"meerkat"}]`, false},
		{"a template", "application/x-template", "meerkat", false},
	} {
		putParam(t, freezeWhitelist, c.mime, c.data)
		expect(c.name, "meerkat", c.want)
	}
	// a whitelist that cannot be read admits nobody, and the log says why
	if !adminLogsSince(t, start, "the freeze whitelist cannot be read as a list", 10*time.Second) {
		t.Errorf("a whitelist that is no list was not reported in the log")
	}
	start = time.Now()
	putParamForm(t, freezeWhitelist, url.Values{"mime": {"application/x-list"}, "data": {"meerkat"}, "encrypted": {"1"}})
	expect("an encrypted list", "meerkat", false)
	if !adminLogsSince(t, start, "the freeze whitelist cannot be read as a list", 10*time.Second) {
		t.Errorf("an encrypted whitelist was not reported in the log")
	}

	// the whitelist exempts from the freeze and from nothing else
	putParam(t, freezeWhitelist, "application/x-list", "meerkat")
	if rw := rwAs(t, "meerkat", outside); rw != "null" {
		t.Errorf("on the whitelist meerkat is served rw %s where it has no access", rw)
	}
	status, body := touchAs(t, "meerkat", outside)
	expectDenied(t, "a write by a whitelisted user without the right to it", status, body)
	// root is on it like anybody else: by name or by its group
	expect("root off the whitelist", "admin", false)
	putParam(t, freezeWhitelist, "application/x-list", "group:root")
	expect("the root group on the whitelist", "admin", true)
	expect("the root group on the whitelist", "meerkat", false)
}

// TestFreezeControls: the freeze does not apply to its own settings. Off
// the whitelist, whoever has write access to them is served them writable,
// changes them and ends the freeze, and a root user can hand that access
// out; nothing passes the border of the branch in either direction, and a
// user without access there is refused as anywhere.
func TestFreezeControls(t *testing.T) {
	pid := os.Getpid()
	outside := uniqPath("frz-ctl")
	mkParam(t, outside, "text/plain", "x", "mk")
	gopher := fmt.Sprintf("/gopher/it-frz-ctl-%d", pid)
	mkParam(t, gopher, "text/plain", "x", "mk")
	// a neighbor of the branch is not one of the settings
	neighbor := fmt.Sprintf("%s-it-%d", freezeBranch, pid)
	mkParam(t, neighbor, "text/plain", "x", "mk")
	start := time.Now()
	declareFreeze(t, "")

	// admin is frozen like everybody else...
	for _, path := range []string{outside, gopher, neighbor, "/onlineconf"} {
		if rw := rwAs(t, "admin", path); rw != "false" {
			t.Errorf("during the freeze admin is served %s with rw %s", path, rw)
		}
	}
	status, body := touchAs(t, "admin", outside)
	expectDenied(t, "a write by admin outside the settings", status, body)
	status, body = touchAs(t, "admin", neighbor)
	expectDenied(t, "a write beside the settings", status, body)
	status, body = adminReq(t, "POST", "/config"+neighbor+"-new", url.Values{"mime": {"text/plain"}, "data": {"1"}, "comment": {"mk"}})
	expectDenied(t, "a create beside the settings", status, body)

	// ...but for the settings of the freeze, which one listing serves
	// writable among rows that are not
	rows := servedRW(t, adminReqOK(t, "GET", "/config/onlineconf?depth=subtree", nil))
	for path, want := range map[string]string{freezeBranch: "true", freezeSwitch: "true", freezeWhitelist: "true", neighbor: "false", outside: "false", "/onlineconf": "false"} {
		if len(rows[path]) != 1 || rows[path][0] != want {
			t.Errorf("the subtree of /onlineconf serves %s with rw %v, want %s", path, rows[path], want)
		}
	}
	// parameters there are created, written, described, restored, renamed
	// and deleted under the access rights alone
	putParam(t, freezeWhitelist, "application/x-list", "rabbit")
	note := fmt.Sprintf("%s/it-note-%d", freezeBranch, pid)
	mkParam(t, note, "text/plain", "n1", "mk")
	editParam(t, note, "text/plain", "n2", "edit")
	if status, body := touchAs(t, "admin", note); status != http.StatusOK {
		t.Errorf("a description below the settings: status %d, body %s", status, body)
	}
	setNotification(t, note, "with-value")
	if status, body := restore(t, note, logEntryID(t, note, "mk")); status != http.StatusOK {
		t.Errorf("a restore below the settings: status %d, body %s", status, body)
	}
	moveParam(t, note, note+"-renamed", "a rename inside the settings")
	deleteParam(t, note+"-renamed", "rm")
	// and so are their access rights
	adminReqOK(t, "POST", "/access"+freezeBranch, url.Values{"group": {"sysadmin"}, "rw": {"false"}})
	adminReqOK(t, "DELETE", "/access"+freezeBranch, url.Values{"group": {"sysadmin"}})

	// nothing is moved out of the settings or into them: one end of such a
	// move is frozen
	moved := uniqPath("frz-ctl-moved")
	status, body = adminReq(t, "POST", "/config"+freezeSwitch, url.Values{"version": {strconv.Itoa(paramVersion(t, freezeSwitch))}, "path": {moved}, "comment": {"mv"}})
	expectDenied(t, "a move of the switch out of the settings", status, body)
	status, body = adminReq(t, "POST", "/config"+outside, url.Values{"version": {strconv.Itoa(paramVersion(t, outside))}, "path": {freezeBranch + "/moved-in"}, "comment": {"mv"}})
	expectDenied(t, "a move into the settings", status, body)
	if status, _ := adminReq(t, "GET", "/config"+moved, nil); status != http.StatusNotFound {
		t.Errorf("the refused move of the switch left a parameter at %s", moved)
	}
	if info := getParamInfo(t, freezeSwitch, ""); dataOf(info) != "1" {
		t.Errorf("the switch after the refused moves: %+v", info)
	}
	// the log has the frozen end of each: the new parent, the parameter
	for _, path := range []string{"/onlineconf", outside} {
		if !adminLogLineSince(t, start, 10*time.Second, "modification refused: freeze", `"path":"`+path+`"`) {
			t.Errorf("the log does not name the freeze for the refused move at %s", path)
		}
	}

	// meerkat has no rights on the settings: it is served none, and refused
	// as anywhere
	if rw := rwAs(t, "meerkat", freezeSwitch); rw != "null" {
		t.Errorf("meerkat is served the switch with rw %s", rw)
	}
	swVersion := strconv.Itoa(paramVersion(t, freezeSwitch))
	unfreeze := url.Values{"version": {swVersion}, "mime": {"text/plain"}, "data": {"0"}, "comment": {"unfreeze"}}
	status, body = reqAs(t, "meerkat", "meerkat", "POST", "/config"+freezeSwitch, unfreeze)
	expectDenied(t, "the switch written without the right to it", status, body)
	status, body = reqAs(t, "meerkat", "meerkat", "DELETE", "/config"+freezeSwitch, url.Values{"version": {swVersion}, "comment": {"unfreeze"}})
	expectDenied(t, "the switch deleted without the right to it", status, body)
	status, body = reqAs(t, "meerkat", "meerkat", "POST", "/config"+freezeBranch+"/mine", url.Values{"mime": {"text/plain"}, "data": {"1"}, "comment": {"mk"}})
	expectDenied(t, "a setting created without the right to it", status, body)
	access := url.Values{"group": {"squirrel-developer"}, "rw": {"false"}}
	status, body = reqAs(t, "meerkat", "meerkat", "POST", "/access"+freezeSwitch, access)
	expectError(t, status, body, http.StatusForbidden, "Forbidden")
	if rw := rwAs(t, "admin", gopher); rw != "false" {
		t.Fatalf("the freeze ended by a user without access to the switch")
	}

	// a root user hands the switch out during the freeze. Its holder is
	// frozen elsewhere, is served the switch writable, may edit its access
	// rights, and ends the freeze without being on the whitelist
	adminReqOK(t, "POST", "/access"+freezeSwitch, url.Values{"group": {"gopher-developer"}, "rw": {"true"}})
	t.Cleanup(func() {
		adminReq(t, "DELETE", "/access"+freezeSwitch, url.Values{"group": {"gopher-developer"}})
		adminReq(t, "DELETE", "/access"+freezeSwitch, url.Values{"group": {"squirrel-developer"}})
	})
	if sw, own := rwAs(t, "meerkat", freezeSwitch), rwAs(t, "meerkat", gopher); sw != "true" || own != "false" {
		t.Errorf("the holder of the switch is served it with rw %s, and a parameter of its own with rw %s", sw, own)
	}
	status, body = touchAs(t, "meerkat", gopher)
	expectDenied(t, "a write by the holder of the switch", status, body)
	status, body = reqAs(t, "meerkat", "meerkat", "POST", "/access"+gopher, access)
	expectError(t, status, body, http.StatusForbidden, "Forbidden")
	if status, body := reqAs(t, "meerkat", "meerkat", "POST", "/access"+freezeSwitch, access); status != http.StatusOK {
		t.Errorf("an access change of the switch by its holder: status %d, body %s", status, body)
	}
	status, body = reqAs(t, "meerkat", "meerkat", "POST", "/config"+freezeSwitch, unfreeze)
	if status != http.StatusOK {
		t.Fatalf("the switch written by a user with access to it: status %d, body %s", status, body)
	}
	for _, user := range []string{"admin", "meerkat"} {
		if rw := rwAs(t, user, gopher); rw != "true" {
			t.Errorf("after the switch was written off, %s is served rw %s", user, rw)
		}
	}
	if status, body := touchAs(t, "meerkat", gopher); status != http.StatusOK {
		t.Errorf("a write after the freeze: status %d, body %s", status, body)
	}
}

// TestFreezeSwitchForms: the switch is on while it holds a plain text other
// than "" and "0", directly or through a symlink, and off in every other
// form, absent and deleted included.
func TestFreezeSwitchForms(t *testing.T) {
	p := uniqPath("frz-forms")
	mkParam(t, p, "text/plain", "x", "mk")
	on, off, secret := uniqPath("frz-forms-on"), uniqPath("frz-forms-off"), uniqPath("frz-forms-secret")
	mkParam(t, on, "text/plain", "1", "mk")
	mkParam(t, off, "text/plain", "0", "mk")
	mkEncrypted(t, secret, "text/plain", "1", "mk")
	ensureParam(t, freezeBranch, "application/x-null", "", "the settings of the freeze")
	t.Cleanup(func() { endFreeze(t) })
	putParam(t, freezeWhitelist, "application/x-list", "")

	expect := func(form string, want bool) {
		t.Helper()
		rw := rwAs(t, "admin", p)
		status, body := touchAs(t, "admin", p)
		if want && (rw != "false" || !isDenied(status, body)) || !want && (rw != "true" || status != http.StatusOK) {
			t.Errorf("the switch as %s: rw is served %s, a write is answered %d %s; want a freeze: %v", form, rw, status, body, want)
		}
	}

	dropParam(t, freezeSwitch)
	expect("no parameter", false)
	for _, c := range []struct {
		name, mime, data string
		want             bool
	}{
		{"0", "text/plain", "0", false},
		{"1", "text/plain", "1", true},
		{"an empty text", "text/plain", "", false},
		// the convention of the switches under /onlineconf: anything else is on
		{"the text false", "text/plain", "false", true},
		{"a null", "application/x-null", "", false},
		{"a JSON 1", "application/json", "1", false},
		{"a YAML true", "application/x-yaml", "true", false},
		{"a list 1", "application/x-list", "1", false},
		{"a template 1", "application/x-template", "1", false},
		{"a case of 1", "application/x-case", `[{"mime":"text/plain","value":"1"}]`, false},
		{"a symlink to a text 0", "application/x-symlink", off, false},
		{"a symlink to an encrypted 1", "application/x-symlink", secret, false},
		{"a symlink to itself", "application/x-symlink", freezeSwitch, false},
		{"a symlink to a text 1", "application/x-symlink", on, true},
	} {
		putParam(t, freezeSwitch, c.mime, c.data)
		expect(c.name, c.want)
	}
	// the target of the symlink is outside the settings and frozen with the
	// rest: such a freeze is ended by rewriting the symlink itself
	if rw := rwAs(t, "admin", on); rw != "false" {
		t.Errorf("the target of the switch is served with rw %s", rw)
	}
	status, body := setParam(t, on, url.Values{"mime": {"text/plain"}, "data": {"0"}})
	expectDenied(t, "a write of the target of the switch", status, body)
	putParamForm(t, freezeSwitch, url.Values{"mime": {"text/plain"}, "data": {"1"}, "encrypted": {"1"}})
	expect("an encrypted 1", false)

	putParam(t, freezeSwitch, "text/plain", "1")
	expect("1 again", true)
	deleteParam(t, freezeSwitch, "unfreeze by deletion")
	expect("a deleted parameter", false)
}

// uiBanner is the banner /ui-config serves a demo user, and the answer as
// it is served.
func uiBanner(t *testing.T, user string) (string, string) {
	t.Helper()
	status, body := reqAs(t, user, user, "GET", "/ui-config", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /ui-config as %s: status %d, body %s", user, status, body)
	}
	var config struct {
		Banner string `json:"banner"`
	}
	if err := json.Unmarshal(body, &config); err != nil {
		t.Fatalf("GET /ui-config as %s: %v in %s", user, err, body)
	}
	return config.Banner, string(body)
}

// TestBannerMessage: the text of /onlineconf/banner-message is served with
// /ui-config to every user, those who cannot read the parameter included,
// trimmed and cut, a freeze or not; anything but a plain text is no
// message, and a symlink there is not followed — its target would be
// published to users who cannot read it. The parameter is one like any
// other: a freeze makes it read-only.
func TestBannerMessage(t *testing.T) {
	pid := os.Getpid()
	hidden := fmt.Sprintf("not-for-meerkat-%d", pid)
	target := uniqPath("banner-target")
	mkParam(t, target, "text/plain", hidden, "mk")
	if rw := rwAs(t, "meerkat", target); rw != "null" {
		t.Fatalf("meerkat is served the symlink's target with rw %s", rw)
	}
	dropParam(t, bannerMessage)
	t.Cleanup(func() { dropParam(t, bannerMessage) })

	users := []string{"admin", "meerkat"}
	expect := func(what, want string) {
		t.Helper()
		for _, user := range users {
			banner, served := uiBanner(t, user)
			if banner != want || (want == "") != !strings.Contains(served, `"banner"`) || strings.Contains(served, hidden) {
				t.Errorf("%s: %s is served %s, want the banner %q", what, user, served, want)
			}
		}
	}

	expect("no parameter", "")
	putParam(t, bannerMessage, "text/plain", "  Freeze until 9 January.\nUrgent changes: the duty engineer.\n")
	expect("a text", "Freeze until 9 January.\nUrgent changes: the duty engineer.")
	if rw := rwAs(t, "meerkat", bannerMessage); rw != "null" {
		t.Errorf("meerkat, who is served the banner, is served its parameter with rw %s", rw)
	}
	putParam(t, bannerMessage, "text/plain", "<b>until 10 January</b>")
	expect("a reworded text", "<b>until 10 January</b>")

	putParam(t, bannerMessage, "text/plain", strings.Repeat("\u0436", 600))
	if banner, _ := uiBanner(t, "meerkat"); utf8.RuneCountInString(banner) != 500 || banner != strings.Repeat("\u0436", 499)+"\u2026" {
		t.Errorf("a text of 600 characters is served as %d characters, not as its first 499 and an ellipsis", utf8.RuneCountInString(banner))
	}
	putParam(t, bannerMessage, "text/plain", " \n ")
	expect("a blank text", "")

	for _, c := range []struct{ name, mime, data string }{
		{"a JSON string", "application/json", `"a JSON message"`},
		{"a YAML string", "application/x-yaml", "a YAML message"},
		{"a list", "application/x-list", "a list, of messages"},
		{"a template", "application/x-template", "a template message"},
		{"a case", "application/x-case", `[{"mime":"text/plain","value":"a case message"}]`},
		{"a null", "application/x-null", ""},
		{"a symlink to a text", "application/x-symlink", target},
	} {
		putParam(t, bannerMessage, c.mime, c.data)
		expect(c.name, "")
	}
	putParamForm(t, bannerMessage, url.Values{"mime": {"text/plain"}, "data": {"an encrypted message"}, "encrypted": {"1"}})
	expect("an encrypted text", "")

	// a freeze changes nothing of what is served, and the parameter is
	// frozen with the rest: it is written before the freeze, or by somebody
	// on the whitelist
	putParam(t, bannerMessage, "text/plain", "written before the freeze")
	declareFreeze(t, "")
	expect("during a freeze", "written before the freeze")
	if rw := rwAs(t, "admin", bannerMessage); rw != "false" {
		t.Errorf("during a freeze admin is served the banner message with rw %s", rw)
	}
	status, body := setParam(t, bannerMessage, url.Values{"mime": {"text/plain"}, "data": {"written during the freeze"}})
	expectDenied(t, "the banner message written during a freeze", status, body)
	expect("after the refused write", "written before the freeze")
	putParam(t, freezeWhitelist, "application/x-list", "admin")
	putParam(t, bannerMessage, "text/plain", "written by a whitelisted user")
	expect("written from the whitelist", "written by a whitelisted user")

	// the end of the freeze does not take the banner down: its text does
	endFreeze(t)
	expect("after the freeze", "written by a whitelisted user")
	putParam(t, bannerMessage, "text/plain", "")
	expect("an empty text", "")
	putParam(t, bannerMessage, "text/plain", "once more")
	expect("a text again", "once more")
	deleteParam(t, bannerMessage, "take the banner down")
	expect("a deleted parameter", "")

	// the freeze has no endpoint of its own
	if status, body := adminReq(t, "GET", "/freeze-status", nil); status != http.StatusNotFound {
		t.Errorf("GET /freeze-status: status %d, body %s; want 404", status, body)
	}
}
