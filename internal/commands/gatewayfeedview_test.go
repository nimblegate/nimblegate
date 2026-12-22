// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"testing"
	"time"

	"nimblegate/internal/gateway"
)

func TestFeedSplit(t *testing.T) {
	for _, c := range []struct{ in, loc, msg string }{
		{"deploy.sh:11 - rm -rf on a protected path (/)", "deploy.sh:11", "rm -rf on a protected path (/)"},
		{"work.txt:1 : OpenSSH private key", "work.txt:1", "OpenSSH private key"},
		{"key.pem:1", "key.pem:1", ""},
		{"src/a.go:12:5 TODO with no owner", "src/a.go:12:5", "TODO with no owner"},
		{"index.html - missing meta description", "index.html", "missing meta description"},
		{"TODO with no owner", "", "TODO with no owner"},
		{"push rejected: see above", "", "push rejected: see above"},
	} {
		loc, msg := feedSplit(c.in)
		if loc != c.loc || msg != c.msg {
			t.Errorf("feedSplit(%q) = %q, %q; want %q, %q", c.in, loc, msg, c.loc, c.msg)
		}
	}
}

func TestFeedGroups_mostSevereFirst(t *testing.T) {
	g := feedGroups([]gateway.Finding{
		{ID: "w", Severity: "WARN", Message: "a.go:1 - x"},
		{ID: "b", Severity: "BLOCK", Message: "b.go:2 - y"},
		{ID: "w", Severity: "WARN", Message: "a.go:9 - z"},
		{ID: "i", Severity: "INFO"},
	})
	if len(g) != 3 || g[0].ID != "b" || g[1].ID != "w" || g[2].ID != "i" {
		t.Fatalf("groups = %+v", g)
	}
	if len(g[1].Items) != 2 || g[1].Items[1].Loc != "a.go:9" {
		t.Errorf("same rule must collect its lines: %+v", g[1])
	}
}

func TestFeedPopID_stableAndDistinct(t *testing.T) {
	r := gateway.DecisionRow{Time: time.Unix(100, 0), Repo: "api", Refs: []string{"refs/heads/main"}}
	if feedPopID(r) != feedPopID(r) {
		t.Fatal("the id must be the same on every render, or a refresh loses the popover")
	}
	o := r
	o.Repo = "web"
	if feedPopID(r) == feedPopID(o) {
		t.Fatal("two pushes at the same moment in different repos need different ids")
	}
}
