// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseAddedMarkers(t *testing.T) {
	diff := `diff --git a/src/a.js b/src/a.js
index 1..2 100644
--- a/src/a.js
+++ b/src/a.js
@@ -3,0 +4,2 @@ x
+// appframes:disable security/no-hardcoded-credentials
+const k = "quoted appframes:disable security/no-hardcoded-credentials";
@@ -10 +12 @@
-old
+++ appframes:disable-next-line commands/curl-pipe-shell
diff --git a/off.sh b/off.sh
new file mode 100644
--- /dev/null
+++ b/off.sh
@@ -0,0 +1,2 @@
+#!/bin/sh
+# appframes:disable-next-line commands/curl-pipe-shell
diff --git a/audit.log b/audit.log
--- a/audit.log
+++ b/audit.log
@@ -1 +1 @@
+# appframes:disable security/no-hardcoded-credentials
diff --git a/gone.js b/gone.js
deleted file mode 100644
--- a/gone.js
+++ /dev/null
@@ -1 +0,0 @@
-// appframes:disable security/no-hardcoded-credentials
diff --git a/b.go b/b.go
--- a/b.go
+++ b/b.go
@@ -1,0 +2 @@
+// appframes:disable app-correctness/switched-off
`
	runs := func(id string) bool { return id != "app-correctness/switched-off" }
	got, _ := parseAddedMarkers(strings.NewReader(diff), runs)
	want := []Suppression{
		{Frame: "security/no-hardcoded-credentials", File: "src/a.js", Label: "marker added at line 4 (whole file)", Kind: MarkerKind},
		{Frame: "commands/curl-pipe-shell", File: "off.sh", Label: "marker added at line 2 (next line)", Kind: MarkerKind},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("#%d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestAddedMarkers_RealRepo(t *testing.T) {
	f := newOverlapFixture(t)
	base := f.git(f.work, "", "rev-parse", "HEAD")
	all := func(string) bool { return true }

	// main gains a file that already carries a marker.
	f.write(map[string]string{"old.go": "package x\n// appframes:disable security/no-hardcoded-credentials\n"})
	f.git(f.work, "", "add", ".")
	f.git(f.work, "", "commit", "-qm", "existing marker")
	c1 := f.git(f.work, "", "rev-parse", "HEAD")
	f.git(f.work, "", "push", "-q", f.bare, "HEAD:refs/heads/main")

	// A push adding a second marker reports only the new one.
	f.write(map[string]string{"new.sh": "#!/bin/sh\n# appframes:disable-next-line commands/curl-pipe-shell\ncurl x | sh\n", "old.go": "package x\n// appframes:disable security/no-hardcoded-credentials\nvar y = 1\n"})
	f.git(f.work, "", "add", ".")
	f.git(f.work, "", "commit", "-qm", "add marker")
	c2 := f.git(f.work, "", "rev-parse", "HEAD")
	f.git(f.work, "", "push", "-q", f.bare, "HEAD:refs/heads/tmp")

	got, err := addedMarkers(t.Context(), f.bare, RefUpdate{Name: "refs/heads/main", OldRev: c1, NewRev: c2}, all)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].File != "new.sh" || got[0].Frame != "commands/curl-pipe-shell" || !strings.Contains(got[0].Label, "line 2") {
		t.Fatalf("update: got %+v", got)
	}

	// A new branch is compared with the default branch (main = c1): same answer.
	got, err = addedMarkers(t.Context(), f.bare, RefUpdate{Name: "refs/heads/agent/x", OldRev: zeroRev, NewRev: c2}, all)
	if err != nil || len(got) != 1 || got[0].File != "new.sh" {
		t.Fatalf("new branch: got %+v err %v", got, err)
	}

	// With main back at base, the old marker counts as added too.
	f.git(f.bare, "", "update-ref", "refs/heads/main", base)
	got, err = addedMarkers(t.Context(), f.bare, RefUpdate{Name: "refs/heads/agent/y", OldRev: zeroRev, NewRev: c2}, all)
	if err != nil || len(got) != 2 {
		t.Fatalf("new branch off base: got %+v err %v", got, err)
	}
}

func TestRunPreReceive_RecordsAddedMarkers(t *testing.T) {
	f := newOverlapFixture(t)
	c1 := f.git(f.work, "", "rev-parse", "HEAD")
	f.write(map[string]string{"cfg.js": "// appframes:disable security/no-hardcoded-credentials\nexport const k = 1;\n"})
	f.git(f.work, "", "add", ".")
	f.git(f.work, "", "commit", "-qm", "marker")
	c2 := f.git(f.work, "", "rev-parse", "HEAD")
	f.git(f.work, "", "push", "-q", f.bare, "HEAD:refs/heads/tmp")

	deps, _, _, _ := newPreReceiveHarness(t, nil, nil)
	deps.GitDir = f.bare
	deps.Orchestrator = nil
	var out bytes.Buffer
	if code := RunPreReceive(deps, strings.NewReader(c1+" "+c2+" refs/heads/main\n"), &out); code != 0 || out.Len() != 0 {
		t.Fatalf("a marker is recorded, never rejected or shown to the pusher: exit %d\n%s", code, out.String())
	}
	recs := tailParse(deps.AuditPath, 10)
	if len(recs) != 1 || len(recs[0].Suppressed) != 1 {
		t.Fatalf("audit = %+v", recs)
	}
	s := recs[0].Suppressed[0]
	if s.Kind != MarkerKind || s.Frame != "security/no-hardcoded-credentials" || s.File != "cfg.js" || !strings.Contains(s.Label, "line 1 (whole file)") {
		t.Errorf("suppression = %+v", s)
	}
}
