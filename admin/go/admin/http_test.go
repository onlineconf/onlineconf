//go:build !integration

package admin

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	. "github.com/onlineconf/onlineconf/admin/go/common"
)

func TestRevealQuery(t *testing.T) {
	for _, c := range []struct {
		query string
		want  bool
		bad   bool
	}{
		{"", false, false},
		{"?reveal=1", true, false},
		{"?reveal=yes", false, true},
		{"?reveal=0", false, true},
	} {
		got, err := revealQuery(httptest.NewRequest("GET", "/config/a"+c.query, nil))
		response, isResponse := err.(ErrorResponse)
		if c.bad != (err != nil) || got != c.want || (c.bad && (!isResponse || response.HTTPCode != 400 || response.ErrorCode != "InvalidParam")) {
			t.Errorf("revealQuery(%q) = %v, %v", c.query, got, err)
		}
	}
}

func TestFormInt(t *testing.T) {
	for _, c := range []struct {
		value string
		want  int
		bad   bool
	}{
		{"12", 12, false},
		{"abc", 0, true},
		{"", 0, true},
	} {
		got, err := formInt(url.Values{"version": {c.value}}, "version")
		response, isResponse := err.(ErrorResponse)
		if c.bad != (err != nil) || got != c.want || (c.bad && (!isResponse || response.HTTPCode != 400 || response.ErrorCode != "InvalidParam")) {
			t.Errorf("formInt(%q) = %v, %v", c.value, got, err)
		}
	}
	if _, err := formInt(url.Values{}, "version"); err == nil {
		t.Errorf("an absent field parsed")
	}
}

func TestTrimBannerMessage(t *testing.T) {
	if got := trimBannerMessage("  until 9 January\nask the duty engineer \n"); got != "until 9 January\nask the duty engineer" {
		t.Errorf("a message is trimmed outside and kept inside: %q", got)
	}
	if got := trimBannerMessage(" \n\t "); got != "" {
		t.Errorf("a blank message = %q, want none", got)
	}
	exact := strings.Repeat("\u0436", bannerMessageLimit)
	if got := trimBannerMessage(exact); got != exact {
		t.Errorf("a message of the limit's length was cut to %d characters", utf8.RuneCountInString(got))
	}
	// cut on a character boundary, an ellipsis in place of the rest
	long := strings.Repeat("\u0436", bannerMessageLimit+1)
	got := trimBannerMessage(long)
	if n := utf8.RuneCountInString(got); n != bannerMessageLimit || !utf8.ValidString(got) {
		t.Errorf("a long message was cut to %d characters, valid: %v", n, utf8.ValidString(got))
	}
	if want := strings.Repeat("\u0436", bannerMessageLimit-1) + "\u2026"; got != want {
		t.Errorf("a long message does not end where it was cut: ...%q", got[len(got)-9:])
	}
	// no space is left before the ellipsis
	spaced := strings.Repeat("a", bannerMessageLimit-3) + "   " + strings.Repeat("b", 10)
	if got := trimBannerMessage(spaced); got != strings.Repeat("a", bannerMessageLimit-3)+"\u2026" {
		t.Errorf("a message cut after spaces ends with %q", got[len(got)-6:])
	}
}
