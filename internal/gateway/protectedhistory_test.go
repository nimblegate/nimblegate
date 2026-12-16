// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"nimblegate/internal/engine"
)

func TestDecide_ProtectedRewrite(t *testing.T) {
	p := Policy{Enabled: true, ProtectedRefs: []string{"refs/heads/main"}}
	main := RefUpdate{Name: "refs/heads/main", OldRev: "a", NewRev: "b"}

	d := Decide(p, []RefUpdate{main}, map[string][]engine.CheckResult{}, map[string]HistoryCheck{main.Name: {Rewritten: true}})
	if d.Accept {
		t.Fatal("a rewrite of a protected branch must be rejected")
	}
	if len(d.Messages) != 1 || !strings.Contains(d.Messages[0], "BLOCK ["+ProtectedRewriteID+"]") || !strings.Contains(d.Messages[0], "pull, merge") {
		t.Errorf("pusher message must name the rule and the fix, got %q", d.Messages)
	}
	if len(d.Findings) != 1 || d.Findings[0].ID != ProtectedRewriteID || d.Findings[0].Severity != "BLOCK" {
		t.Errorf("findings = %+v", d.Findings)
	}

	if d := Decide(p, []RefUpdate{main}, map[string][]engine.CheckResult{}, map[string]HistoryCheck{}); !d.Accept {
		t.Errorf("a fast-forward (no history verdict) must pass, got %+v", d)
	}

	d = Decide(p, []RefUpdate{main}, map[string][]engine.CheckResult{}, map[string]HistoryCheck{main.Name: {Err: errors.New("bad object b")}})
	if d.Accept || !d.ScanFailed {
		t.Fatalf("a failed history check must fail closed as a scan failure, got %+v", d)
	}
	if len(d.Messages) != 1 || d.Messages[0] != "refs/heads/main: rejected" {
		t.Errorf("pusher must get only the neutral line, got %q", d.Messages)
	}
	if len(d.ScanFailures) != 1 || !strings.Contains(d.ScanFailures[0], "bad object b") {
		t.Errorf("the cause belongs operator-side, got %q", d.ScanFailures)
	}

	if d := Decide(Policy{Enabled: false}, []RefUpdate{main}, nil, map[string]HistoryCheck{main.Name: {Rewritten: true}}); !d.Accept {
		t.Error("a pass-through repo checks nothing")
	}
}

// historyFixture: bare repo whose main is base -> c1, plus the objects of c2, a
// commit off base that drops c1 (what a forced push sends).
func historyFixture(t *testing.T) (f *overlapFixture, base, c1, c2 string) {
	t.Helper()
	f = newOverlapFixture(t)
	base = f.git(f.work, "", "rev-parse", "HEAD")
	f.write(map[string]string{"a.txt": "a1\n"})
	f.git(f.work, "", "commit", "-qam", "c1")
	c1 = f.git(f.work, "", "rev-parse", "HEAD")
	f.git(f.work, "", "push", "-q", f.bare, "HEAD:refs/heads/main")
	f.git(f.work, "", "reset", "-q", "--hard", base)
	f.write(map[string]string{"b.txt": "b2\n"})
	f.git(f.work, "", "commit", "-qam", "c2")
	c2 = f.git(f.work, "", "rev-parse", "HEAD")
	f.git(f.work, "", "push", "-q", f.bare, "HEAD:refs/heads/tmp")
	return f, base, c1, c2
}

func TestCheckProtectedHistory_RealRepo(t *testing.T) {
	f, base, c1, c2 := historyFixture(t)
	p := Policy{Enabled: true, DeleteProtectedRefs: []string{"refs/heads/production"}}
	ctx := t.Context()

	got := checkProtectedHistory(ctx, f.bare, p, []RefUpdate{
		{Name: "refs/heads/main", OldRev: c1, NewRev: c2},        // rewrite: rejected
		{Name: "refs/heads/production", OldRev: c1, NewRev: c2},  // listed in delete-protected-refs
		{Name: "refs/heads/feature", OldRev: c1, NewRev: c2},     // feature branches may be rewritten
		{Name: "refs/heads/master", OldRev: base, NewRev: c1},    // fast-forward
		{Name: "refs/heads/main", OldRev: zeroRev, NewRev: c2},   // create
		{Name: "refs/heads/master", OldRev: c1, NewRev: zeroRev}, // delete: Decide's case
	})
	if len(got) != 2 || !got["refs/heads/main"].Rewritten || !got["refs/heads/production"].Rewritten {
		t.Fatalf("want rewrites of main and production only, got %+v", got)
	}

	got = checkProtectedHistory(ctx, f.bare, p, []RefUpdate{{Name: "refs/heads/main", OldRev: c1, NewRev: strings.Repeat("e", 40)}})
	if h := got["refs/heads/main"]; h.Err == nil || h.Rewritten {
		t.Errorf("an unknown new rev must be a check error, not a verdict, got %+v", h)
	}
}

func TestRunPreReceive_ProtectedRewrite(t *testing.T) {
	f, base, c1, c2 := historyFixture(t)
	setup := func(observe bool) PreReceiveDeps {
		deps, _, _, _ := newPreReceiveHarness(t, nil, nil)
		deps.GitDir = f.bare
		deps.Orchestrator = nil
		deps.Policy.Observe = observe
		return deps
	}

	deps := setup(false)
	var out bytes.Buffer
	if code := RunPreReceive(deps, strings.NewReader(c1+" "+c2+" refs/heads/main\n"), &out); code == 0 {
		t.Fatal("enforce mode must reject a forced push to main")
	}
	if !strings.Contains(out.String(), ProtectedRewriteID) {
		t.Errorf("rejection must name the rule, got:\n%s", out.String())
	}
	recs := tailParse(deps.AuditPath, 10)
	if len(recs) != 1 || recs[0].Accept || len(recs[0].Findings) != 1 || recs[0].Findings[0].ID != ProtectedRewriteID {
		t.Errorf("audit = %+v", recs)
	}

	out.Reset()
	if code := RunPreReceive(deps, strings.NewReader(base+" "+c1+" refs/heads/main\n"), &out); code != 0 {
		t.Fatalf("a fast-forward of main must pass, got exit %d:\n%s", code, out.String())
	}

	deps = setup(true)
	out.Reset()
	if code := RunPreReceive(deps, strings.NewReader(c1+" "+c2+" refs/heads/main\n"), &out); code != 0 || out.Len() != 0 {
		t.Fatalf("observe mode relays silently, got exit %d:\n%s", code, out.String())
	}
	if recs := tailParse(deps.AuditPath, 10); len(recs) != 1 || !recs[0].Observed {
		t.Errorf("observe mode must record the would-block, got %+v", recs)
	}
}
