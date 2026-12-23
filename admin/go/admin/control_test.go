//go:build !integration

package admin

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	. "github.com/onlineconf/onlineconf/admin/go/common"
)

// rowOf builds what a setting's path holds: a value of a type, or NULL.
func rowOf(contentType string, value *string) controlRow {
	row := controlRow{contentType: contentType}
	if value != nil {
		row.value = sql.NullString{String: *value, Valid: true}
	}
	return row
}

func strPtr(s string) *string { return &s }

func TestControlRowText(t *testing.T) {
	for _, c := range []struct {
		name string
		row  controlRow
		want string
		ok   bool
	}{
		{"a text", rowOf(ContentTypeText, strPtr("1")), "1", true},
		{"an empty text", rowOf(ContentTypeText, strPtr("")), "", true},
		{"a text without a value", rowOf(ContentTypeText, nil), "", false},
		{"a null", rowOf(ContentTypeNull, nil), "", false},
		{"a JSON value", rowOf(ContentTypeJSON, strPtr("1")), "", false},
		{"a YAML value", rowOf(ContentTypeYAML, strPtr("true")), "", false},
		{"a list", rowOf(ContentTypeList, strPtr("1")), "", false},
		{"a template", rowOf(ContentTypeTemplate, strPtr("1")), "", false},
		{"a case", rowOf(ContentTypeCase, strPtr(`[{"mime":"text/plain","value":"1"}]`)), "", false},
		{"a symlink left unfollowed", rowOf(ContentTypeSymlink, strPtr("/a/text")), "", false},
		{"an encrypted text", controlRow{contentType: ContentTypeText, encrypted: true, value: sql.NullString{String: "envelope", Valid: true}}, "", false},
	} {
		got, ok := c.row.text()
		if got != c.want || ok != c.ok {
			t.Errorf("%s: text() = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestControlRowStrings(t *testing.T) {
	for _, c := range []struct {
		name string
		row  controlRow
		want []string
		bad  bool
	}{
		{"a null", rowOf(ContentTypeNull, nil), nil, false},
		{"a text", rowOf(ContentTypeText, strPtr("alice, bob ,,group:release")), []string{"alice", "bob", "group:release"}, false},
		{"an empty text", rowOf(ContentTypeText, strPtr("")), []string{}, false},
		{"a list", rowOf(ContentTypeList, strPtr("alice,bob")), []string{"alice", "bob"}, false},
		{"a JSON array", rowOf(ContentTypeJSON, strPtr(`["alice", "group:release"]`)), []string{"alice", "group:release"}, false},
		{"a YAML array", rowOf(ContentTypeYAML, strPtr("- alice\n- group:release\n")), []string{"alice", "group:release"}, false},
		{"a JSON string", rowOf(ContentTypeJSON, strPtr(`"alice"`)), nil, true},
		{"a JSON object", rowOf(ContentTypeJSON, strPtr(`{"users": ["alice"]}`)), nil, true},
		{"a JSON array of numbers", rowOf(ContentTypeJSON, strPtr(`[1, 2]`)), nil, true},
		{"a YAML mapping", rowOf(ContentTypeYAML, strPtr("users: [alice]")), nil, true},
		{"a case", rowOf(ContentTypeCase, strPtr(`[{"mime":"text/plain","value":"alice"}]`)), nil, true},
		{"a template", rowOf(ContentTypeTemplate, strPtr("alice")), nil, true},
		{"a symlink left unfollowed", rowOf(ContentTypeSymlink, nil), nil, true},
		{"an encrypted list", controlRow{contentType: ContentTypeList, encrypted: true, value: sql.NullString{String: "envelope", Valid: true}}, nil, true},
	} {
		got, err := c.row.strings()
		if c.bad != (err != nil) || (!c.bad && len(got)+len(c.want) != 0 && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("%s: strings() = %q, %v; want %q, an error: %v", c.name, got, err, c.want, c.bad)
		}
	}
}

func TestTruthy(t *testing.T) {
	for value, want := range map[string]bool{"": false, "0": false, "1": true, "yes": true, " 0": true, "00": true} {
		if got := truthy(value); got != want {
			t.Errorf("truthy(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestRequestMemoMiddleware(t *testing.T) {
	var memos []*requestMemo
	h := requestMemoMiddleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		memo, _ := req.Context().Value(requestMemoKey{}).(*requestMemo)
		memos = append(memos, memo)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if len(memos) != 2 || memos[0] == nil || memos[1] == nil {
		t.Fatalf("a request carries no memo: %v", memos)
	}
	if memos[0] == memos[1] || memos[0].policyRead || memos[0].freezeRead {
		t.Errorf("a request does not start with a memo of its own, empty")
	}
}
