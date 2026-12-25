package server

import "testing"

// TestSSParseInitPassword covers the initial-credential parser. ScopeSentry prints
// "User/Password: <user>/<pass>" once at startup and the password itself may contain
// slashes, so only the FIRST slash separates user from password.
func TestSSParseInitPassword(t *testing.T) {
	cases := []struct {
		name string
		in   string
		user string
		pass string
		ok   bool
	}{
		{"with slash in password", "User/Password: ScopeSentry/4g>zb%tAb/nj5>Sq", "ScopeSentry", "4g>zb%tAb/nj5>Sq", true},
		{"plain", "User/Password: admin/abc123", "admin", "abc123", true},
		{"with prefix noise", "2026-12-25 20:30:37 INFO User/Password: ScopeSentry/pw", "ScopeSentry", "pw", true},
		{"missing", "nothing here", "", "", false},
	}
	for _, c := range cases {
		u, p, ok := ssParseInitPassword(c.in)
		if ok != c.ok {
			t.Errorf("%s: ok=%v want %v", c.name, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if u != c.user || p != c.pass {
			t.Errorf("%s: user=%q pass=%q want %q/%q", c.name, u, p, c.user, c.pass)
		}
	}
}

// TestSSComposeReady reports whether a compose directory carries both files the
// deploy flow needs.
func TestSSComposeReady(t *testing.T) {
	if ssComposeReady(t.TempDir()) {
		t.Error("an empty directory must not be reported as ready")
	}
}
