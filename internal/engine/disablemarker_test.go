// SPDX-License-Identifier: AGPL-3.0-only

package engine

import "testing"

func TestDisableMarkerOnLine(t *testing.T) {
	for _, c := range []struct {
		line string
		id   string
		next bool
		ok   bool
	}{
		{"// appframes:disable security/no-hardcoded-credentials", "security/no-hardcoded-credentials", false, true},
		{"  # appframes:disable-next-line commands/curl-pipe-shell", "commands/curl-pipe-shell", true, true},
		{"<!-- appframes:disable html/seo-meta -->", "html/seo-meta", false, true},
		{"\ufeff// appframes:disable encoding/no-bom", "encoding/no-bom", false, true},
		{"appframes:disable security/no-innerHTML-user-input", "security/no-innerHTML-user-input", false, true},
		{`x := "appframes:disable security/no-hardcoded-credentials"`, "", false, false},
		{"// see appframes:disable security/x for how to opt out", "", false, false},
		{"// appframes:disable", "", false, false},
	} {
		id, next, ok := DisableMarkerOnLine(c.line)
		if id != c.id || next != c.next || ok != c.ok {
			t.Errorf("%q: got (%q, %v, %v), want (%q, %v, %v)", c.line, id, next, ok, c.id, c.next, c.ok)
		}
	}
}
