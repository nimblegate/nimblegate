// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nimblegate/internal/gateway"
)

func ovSeedRepo(t *testing.T, root, name, toml string, recs ...gateway.AuditRecord) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gateway.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		r.Repo = name
		if err := gateway.AppendAudit(filepath.Join(dir, "audit.log"), r); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOverview_showsReposPushesAndCharts(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	ovSeedRepo(t, root, "api", "enabled = true\nupstream-url = \"https://example.com/api.git\"\n",
		gateway.AuditRecord{Time: now.Add(-3 * time.Minute), Refs: []string{"refs/heads/main"}, Accept: true},
		gateway.AuditRecord{Time: now.Add(-2 * time.Minute), Refs: []string{"refs/heads/agent/fix"},
			Findings: []gateway.Finding{{ID: "security/no-hardcoded-credentials", Severity: "BLOCK"}}})
	ovSeedRepo(t, root, "web", "enabled = true\nobserve = true\n")
	if err := gateway.WriteRelayStatus(root, "api", gateway.RelayStatus{LastAttempt: now, OK: false, Error: "exit status 128"}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	serveHome(root, filepath.Join(root, "no-keys"))(rec, httptest.NewRequest("GET", "/", nil))
	b := rec.Body.String()
	for _, want := range []string{
		`class="gw-content gw-v2"`,
		`href="/" class="gw-railitem active"`,
		`hx-get="/overview/body" hx-trigger="every 60s"`,
		`hx-get="/overview/checks" hx-trigger="load"`,
		`<a href="/feed?repo=api">api</a>`,
		`gw-pill gw-pill-block">BLOCK 1</span>`,
		`agent/fix`,
		`api: relay to the upstream is failing (exit status 128)`,
		`gw-pill gw-pill-warn">observe</span>`,
		`>no upstream</span>`,
		`<span class="gw-tile-value">2</span><span class="gw-tile-sub">1 accepted, 1 rejected</span>`,
		`<span class="gw-tile-value">0 / 1</span>`,
		`aria-label="Pushes per day, accepted and rejected, last 14 days"`,
		`<span class="gw-hbar-label">security/no-hardcoded-credentials</span>`,
		`Most blocked: <code>security/no-hardcoded-credentials</code>, 1 blocking finding on rejected pushes`,
		`aria-label="Pushes by weekday and hour, last 4 weeks"`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("overview missing %q", want)
		}
	}
	if strings.Contains(b, "style=\"margin") || strings.Contains(b, "<style") {
		t.Error("overview should carry no layout inline styles or style blocks")
	}
}

func TestOverview_emptyGateway(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	serveOverview(root, "", true)(rec, httptest.NewRequest("GET", "/overview/body", nil))
	b := rec.Body.String()
	if !strings.Contains(b, "No repos yet.") {
		t.Errorf("empty gateway should show the empty state:\n%s", b)
	}
	if strings.Contains(b, "gw-railitem") {
		t.Error("body fragment must not carry the shell")
	}
}

func TestOverview_escapesData(t *testing.T) {
	root := t.TempDir()
	ovSeedRepo(t, root, "api", "enabled = true\n", gateway.AuditRecord{Time: time.Now(),
		Refs:     []string{"refs/heads/<img src=x onerror=alert(1)>"},
		Findings: []gateway.Finding{{ID: "<script>x</script>", Severity: "WARN"}}, Accept: true})
	rec := httptest.NewRecorder()
	serveOverview(root, "", true)(rec, httptest.NewRequest("GET", "/overview/body", nil))
	b := rec.Body.String()
	if strings.Contains(b, "<script>x") || strings.Contains(b, "<img src=x") {
		t.Fatal("audit data reached the page unescaped")
	}
}

func TestHome_oldFeedLinksRedirect(t *testing.T) {
	rec := httptest.NewRecorder()
	serveHome(t.TempDir(), "")(rec, httptest.NewRequest("GET", "/?repo=api&rejects=1", nil))
	if rec.Code != 301 || rec.Header().Get("Location") != "/feed?repo=api&rejects=1" {
		t.Fatalf("got %d %q, want 301 to /feed?repo=api&rejects=1", rec.Code, rec.Header().Get("Location"))
	}
	rec = httptest.NewRecorder()
	serveHome(t.TempDir(), "")(rec, httptest.NewRequest("GET", "/nope", nil))
	if rec.Code != 404 {
		t.Fatalf("unknown path: got %d, want 404", rec.Code)
	}
}

func TestOverviewChecks_tiles(t *testing.T) {
	root := t.TempDir()
	ovSeedRepo(t, root, "api", "enabled = true\n")
	ovChecksCache.Lock()
	ovChecksCache.html = nil
	ovChecksCache.Unlock()
	b := string(overviewChecks(root, t.TempDir(), filepath.Join(root, "keys"), "gw.example", time.Now()))
	for _, want := range []string{`<span class="gw-tile-label">Checks</span>`, `href="/health?tab=diagnostics"`, `<span class="gw-tile-label">Relay service</span>`} {
		if !strings.Contains(b, want) {
			t.Errorf("checks fragment missing %q:\n%s", want, b)
		}
	}
	if again := string(overviewChecks(root, t.TempDir(), "", "", time.Now())); again != b {
		t.Error("second call within the TTL should reuse the cached result")
	}
}

func TestOvNiceMax(t *testing.T) {
	for _, max := range []int{0, 3, 4, 5, 23, 30, 41, 180, 9999, 123456} {
		top, step := ovNiceMax(max)
		if top < max || top == 0 || top%step != 0 || top/step > 4 {
			t.Errorf("ovNiceMax(%d) = %d/%d: scale must cover the max in at most 4 even steps", max, top, step)
		}
	}
}

func TestBuildColumns(t *testing.T) {
	days := []string{"Dec 1", "Dec 2", "Dec 3"}
	c := buildColumns(days, []int{3, 0, 10}, []int{1, 0, 2})
	if len(c.Bars) != 3 || len(c.Rows) != 3 {
		t.Fatalf("bars %d rows %d, want 3", len(c.Bars), len(c.Rows))
	}
	if c.Bars[1].S1 != "" || c.Bars[1].S2 != "" {
		t.Error("an empty day draws no marks")
	}
	if c.Bars[0].S2 == "" || c.Bars[2].Val != "12" {
		t.Errorf("stacked rejects and the top value label are missing: %+v", c.Bars[2])
	}
	if c.Bars[0].Title != "Dec 1: 3 accepted, 1 rejected" {
		t.Errorf("title = %q", c.Bars[0].Title)
	}
}

func TestBuildHeat(t *testing.T) {
	var counts [7][24]int
	counts[0][9] = 1
	counts[6][23] = 12
	h := buildHeat(counts)
	if len(h.Cells) != 7*24 {
		t.Fatalf("cells = %d, want 168", len(h.Cells))
	}
	if c := h.Cells[9]; c.Class != "gw-c1" || c.Title != "Mon 09:00-09:59: 1 push" {
		t.Errorf("Mon 09 cell = %+v", c)
	}
	if c := h.Cells[6*24+23]; c.Class != "gw-c4" {
		t.Errorf("Sun 23 cell = %+v, want the 10+ bin", c)
	}
}

// The Overview must stay quick on a gateway with a long history: it reads log
// tails and the analytics DB, never whole logs on each load.
func TestOverview_largeHistoryStaysQuick(t *testing.T) {
	if testing.Short() {
		t.Skip("writes a large audit log")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "api")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gateway.toml"), []byte("enabled = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().AddDate(0, 0, -60)
	for i := 0; i < 20000; i++ {
		line := `{"time":"` + start.Add(time.Duration(i)*4*time.Minute).UTC().Format(time.RFC3339) + `","repo":"api","refs":["refs/heads/main"],"accept":true}` + "\n"
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	collectOverview(root, "", time.Now()) // first load builds the analytics DB
	t0 := time.Now()
	d := collectOverview(root, "", time.Now())
	took := time.Since(t0)
	t.Logf("second load: %v", took)
	if d.Columns == nil {
		t.Fatal("no columns built from the history")
	}
	if took > 500*time.Millisecond {
		t.Errorf("second load took %v; the Overview must not re-read whole logs", took)
	}
}

// With more repos than fit, the Repos panel shows the five pushed most
// recently, and a recent push carries its commit link to the upstream.
func TestOverview_reposCappedByRecencyAndCommitLinks(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	sha := "0123456789abcdef0123456789abcdef01234567"
	for i := 0; i < 7; i++ {
		name := fmt.Sprintf("r%d", i)
		ovSeedRepo(t, root, name, "enabled = true\nupstream-url = \"https://github.com/acme/"+name+".git\"\n", gateway.AuditRecord{
			Time: now.Add(-time.Duration(i) * time.Hour), Repo: name, Accept: true,
			RefUpdates: []gateway.RefUpdate{{Name: "refs/heads/main", OldRev: strings.Repeat("0", 40), NewRev: sha}},
		})
	}
	d := collectOverview(root, "", now)
	if d.RepoTotal != 7 || len(d.Repos) != 5 {
		t.Fatalf("repos = %d of %d, want 5 of 7", len(d.Repos), d.RepoTotal)
	}
	for i, r := range d.Repos {
		if r.Name != fmt.Sprintf("r%d", i) {
			t.Errorf("repo %d = %s, want r%d (most recent first)", i, r.Name, i)
		}
	}
	if len(d.Recent) == 0 || d.Recent[0].Commit.ShortSHA != "0123456" || d.Recent[0].Commit.URL != "https://github.com/acme/r0/commit/"+sha {
		t.Errorf("recent push commit = %+v", d.Recent)
	}
}
