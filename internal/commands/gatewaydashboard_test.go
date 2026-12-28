// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nimblegate/internal/engine"
	"nimblegate/internal/gateway"
)

func TestHtmxAssetServed(t *testing.T) {
	rec := httptest.NewRecorder()
	serveHtmx(rec, nil)
	if rec.Body.Len() < 1000 {
		t.Errorf("htmx asset too small (%d bytes), not vendored?", rec.Body.Len())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("htmx content-type = %q, want javascript", ct)
	}
}

func sampleVM() gateway.ViewModel {
	base := time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC)
	return gateway.BuildView([]gateway.AuditRecord{
		{Time: base.Add(1 * time.Minute), Repo: "api", Refs: []string{"refs/heads/main"}, Accept: true},
		{Time: base.Add(2 * time.Minute), Repo: "web", Refs: []string{"refs/heads/main"}, Accept: false,
			Messages: []string{"refs/heads/main: BLOCK [security/no-private-keys-in-repo] key"},
			Findings: []gateway.Finding{{ID: "security/no-private-keys-in-repo", Severity: "BLOCK"}}},
	}, gateway.Filter{})
}

func TestRenderPage(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwPage(rec, sampleVM(), "", chromeData{Build: "t", ActiveSection: "feed"})
	b := rec.Body.String()
	for _, want := range []string{
		`<title>Feed</title>`, `>nimblegate</span>`, `class="gw-repolabel"`, `data-repo-switch`, "htmx.min.js", `id="feed"`, "no-private-keys-in-repo",
		"accepted", "rejected", `class="gw-content gw-v2"`,
		`class="gw-rail"`, `class="gw-railitem active"`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("page missing %q", want)
		}
	}
	for _, want := range []string{`class="gw-feedhead"`, `<span>Time</span>`, `<span>Repo / branch</span>`, `<span>PR comment</span><span class="gw-feedhead-r">Decision</span>`, `<span class="gw-frow-n">`, `class="gw-frow"`, `gw-pill-block">reject</span>`, `name="last100"`} {
		if !strings.Contains(b, want) {
			t.Errorf("feed table missing %q\n%s", want, b)
		}
	}
}

// The 'last 100' toggle caps the view to 100 (default off), and never raises above the read cap.
func TestFilterLast100(t *testing.T) {
	on := filterFromQuery(httptest.NewRequest("GET", "/feed?last100=1", nil), 500)
	if !on.Last100 || on.Limit != 100 {
		t.Errorf("last100=1 (tail 500): Last100=%v Limit=%d, want true/100", on.Last100, on.Limit)
	}
	off := filterFromQuery(httptest.NewRequest("GET", "/feed", nil), 500)
	if off.Last100 || off.Limit != 500 {
		t.Errorf("default: Last100=%v Limit=%d, want false/500", off.Last100, off.Limit)
	}
	small := filterFromQuery(httptest.NewRequest("GET", "/feed?last100=1", nil), 50)
	if small.Limit != 50 {
		t.Errorf("last100 with tail=50: Limit=%d, want 50 (only lowers, never raises)", small.Limit)
	}
}

// Per-finding details: the detail is always rendered (hidden client-side), a
// message-bearing finding is a toggle button, a message-less finding is a plain
// chip, and the message cell stacks repo over branch.
func TestFeedPerRowDetails(t *testing.T) {
	rows := []gateway.DecisionRow{{
		Time: time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC), Repo: "demo", Refs: []string{"refs/heads/main"}, Accept: false,
		Findings: []gateway.Finding{
			{Severity: "BLOCK", ID: "security/no-private-keys-in-repo", Message: "work.txt:1 : OpenSSH private key"},
			{Severity: "INFO", ID: "style/note"},
		},
	}}
	rec := httptest.NewRecorder()
	renderGwFeed(rec, gateway.ViewModel{Rows: rows, Filter: gateway.Filter{Details: false}})
	b := rec.Body.String()

	if !strings.Contains(b, "OpenSSH private key") {
		t.Errorf("detail must always render (no server-side gate):\n%s", b)
	}
	id := feedPopID(rows[0])
	for _, want := range []string{
		`<div class="gw-pop" popover id="` + id + `">`,
		`<button type="button" class="gw-findbtn" popovertarget="` + id + `"><span class="gw-findbtn-first">security/no-private-keys-in-repo</span><span class="gw-findbtn-more">+1 more</span>`,
		`<button type="button" class="gw-cnt gw-cnt-block" popovertarget="` + id + `" aria-label="1 block findings">1</button>`,
		`<span class="gw-cnt gw-cnt-block">BLOCK</span> <code>security/no-private-keys-in-repo</code>`,
		`<code>work.txt:1</code> <span class="gw-pop-msg">OpenSSH private key</span>`,
		`<span class="gw-cnt gw-cnt-info">INFO</span> <code>style/note</code>`,
		`<span class="gw-frow-where"><b>demo</b><span class="gw-frow-ref">main</span>`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("feed row missing %q:\n%s", want, b)
		}
	}
}

func TestFeedHasNoDetailsCheckbox(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwPage(rec, sampleVM(), "", chromeData{ActiveSection: "feed"})
	if strings.Contains(rec.Body.String(), `name="details"`) {
		t.Error("the details checkbox must be removed (per-row expand replaces it)")
	}
}

func TestRenderFeed_isJustRows(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwFeed(rec, sampleVM())
	b := rec.Body.String()
	if strings.Contains(b, "<html") || strings.Contains(b, `id="feed"`) {
		t.Errorf("feed fragment must NOT be a full page:\n%s", b)
	}
	if !strings.Contains(b, "api") || !strings.Contains(b, "no-private-keys-in-repo") {
		t.Errorf("feed fragment missing rows:\n%s", b)
	}
}

func TestRenderFeed_showsNonBlockingFindings(t *testing.T) {
	base := time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC)
	vm := gateway.BuildView([]gateway.AuditRecord{
		{Time: base, Repo: "api", Refs: []string{"refs/heads/main"}, Accept: true,
			Findings: []gateway.Finding{{ID: "app-correctness/no-owner-todos", Severity: "WARN", Message: "TODO with no owner"}}},
	}, gateway.Filter{})
	rec := httptest.NewRecorder()
	renderGwFeed(rec, vm)
	b := rec.Body.String()
	if !strings.Contains(b, "accept") {
		t.Fatalf("expected the accept label, got:\n%s", b)
	}
	for _, want := range []string{"app-correctness/no-owner-todos", "WARN", `gw-cnt gw-cnt-warn`} {
		if !strings.Contains(b, want) {
			t.Errorf("accepted row missing %q (non-blocking finding not rendered):\n%s", want, b)
		}
	}
}

func TestFilterFromQuery(t *testing.T) {
	r := &http.Request{URL: &url.URL{RawQuery: "repo=api&rejects=1"}}
	f := filterFromQuery(r, 500)
	if f.Repo != "api" || !f.RejectsOnly || f.Limit != 500 {
		t.Errorf("filterFromQuery = %+v", f)
	}
}

func TestFeedTimeIsMachineReadable(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwFeed(rec, sampleVM())
	b := rec.Body.String()
	if !strings.Contains(b, `datetime="2026-05-26T12:01:00Z"`) {
		t.Errorf("feed time should be a <time> with RFC3339 UTC datetime:\n%s", b)
	}
}

func TestFeedTimeHasHourColorClass(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwFeed(rec, sampleVM()) // first record 2026-05-26T12:01:00Z → hour 12
	b := rec.Body.String()
	if !strings.Contains(b, `class="gw-ts gw-ts-t gw-tc-12"`) {
		t.Errorf("feed time should carry the hour-12 color class:\n%s", b)
	}
}

func TestFeedSev(t *testing.T) {
	cases := []struct {
		in   []gateway.Finding
		want string
	}{
		{nil, "clean"},
		{[]gateway.Finding{{Severity: "INFO"}}, "INFO"},
		{[]gateway.Finding{{Severity: "WARN"}, {Severity: "INFO"}}, "WARN"},
		{[]gateway.Finding{{Severity: "BLOCK"}, {Severity: "WARN"}}, "BLOCK"},
		{[]gateway.Finding{{Severity: "ERROR"}}, "BLOCK"},
	}
	for _, c := range cases {
		if got := feedSev(c.in); got != c.want {
			t.Errorf("feedSev(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFeedRowsHaveBucket(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwFeed(rec, sampleVM())
	if !strings.Contains(rec.Body.String(), `data-feedsev=`) {
		t.Errorf("feed rows should carry data-feedsev:\n%s", rec.Body.String())
	}
}

func TestFeedHasStatusChips(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwPage(rec, sampleVM(), "", chromeData{ActiveSection: "feed"})
	b := rec.Body.String()
	for _, w := range []string{
		`class="gw-chip gw-feedchip" data-feedsev="BLOCK"`,
		`data-feedsev="WARN"`, `data-feedsev="INFO"`, `data-feedsev="clean"`,
	} {
		if !strings.Contains(b, w) {
			t.Errorf("feed page missing chip %q\n%s", w, b)
		}
	}
}

func TestFeedStacksFindings(t *testing.T) {
	base := time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC)
	vm := gateway.BuildView([]gateway.AuditRecord{
		{Time: base, Repo: "api", Refs: []string{"refs/heads/main"}, Accept: false,
			Messages: []string{"x"},
			Findings: []gateway.Finding{
				{ID: "security/no-private-keys-in-repo", Severity: "BLOCK", Message: "key.pem:1"},
				{ID: "app-correctness/no-owner-todos", Severity: "WARN", Message: "a.go:2"},
			}},
	}, gateway.Filter{})
	rec := httptest.NewRecorder()
	renderGwFeed(rec, vm)
	b := rec.Body.String()
	for _, want := range []string{`aria-label="1 block findings">1</button>`, `aria-label="1 warn findings">1</button>`, `+1 more`, `class="gw-frow-t"`, `<code>key.pem:1</code>`} {
		if !strings.Contains(b, want) {
			t.Errorf("feed missing %q\n%s", want, b)
		}
	}
	if n := strings.Count(b, `class="gw-pop-sec"`); n != 2 {
		t.Errorf("want one popover section per rule (2), got %d\n%s", n, b)
	}
	if strings.Index(b, "security/no-private-keys-in-repo</code>") > strings.Index(b, "app-correctness/no-owner-todos</code>") {
		t.Error("the BLOCK rule must come before the WARN rule")
	}
	if strings.Contains(b, "Gateway messages") {
		t.Error("gateway messages only show when there are no findings")
	}
}

// The feed bar carries a client-side text-search input (+ a count span) inside
// the filter form, and the orphan seam comment is removed.
func TestFeedHasSearchBox(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwPage(rec, sampleVM(), "", chromeData{ActiveSection: "feed"})
	b := rec.Body.String()
	for _, w := range []string{
		`id="feed-search"`,
		`class="gw-input gw-feedsearch"`,
		`placeholder="Search feed"`,
		`id="feed-count"`,
	} {
		if !strings.Contains(b, w) {
			t.Errorf("feed page missing %q", w)
		}
	}
	if strings.Contains(b, "seam: search box attaches in the filter bar") {
		t.Error("the seam comment must be removed once the search lands")
	}
}

func TestServeFavicon(t *testing.T) {
	rec := httptest.NewRecorder()
	serveFavicon(rec, nil)
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("Content-Type = %q, want image/svg+xml", ct)
	}
	if !strings.Contains(rec.Body.String(), "<svg") {
		t.Error("favicon body is not an SVG")
	}
	if !publicRoute("/favicon.ico") || !publicRoute("/static/favicon.svg") {
		t.Error("favicon paths must be reachable without auth (login tab needs the icon too)")
	}
}

// TestLoadHasMore_requiresNPlus1Read guards the N+1 fetch pattern in the load
// closure of gatewayDashboard. BuildView.HasMore is computed as
// len(rows) > f.Limit; if ReadDecisionsBefore is called with exactly *tail
// (not *tail+1), HasMore is always false on a single-repo gateway and the
// "Load older" button never appears. This test locks in that reading
// *tail+1 records is necessary for HasMore to be true when exactly *tail+1
// records exist.
func TestLoadHasMore_requiresNPlus1Read(t *testing.T) {
	const tail = 5 // small explicit display limit
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	root := t.TempDir()
	repoDir := filepath.Join(root, "myrepo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(repoDir, "audit.log")
	// Write tail+1 records so there is exactly one record past the display limit.
	for i := 0; i < tail+1; i++ {
		if err := gateway.AppendAudit(logPath, gateway.AuditRecord{
			Time:   base.Add(time.Duration(i) * time.Minute),
			Repo:   "myrepo",
			Refs:   []string{"refs/heads/main"},
			Accept: true,
		}); err != nil {
			t.Fatal(err)
		}
	}

	f := gateway.Filter{Limit: tail}

	// With N+1 read: BuildView sees the overflow and sets HasMore = true.
	vmMore := gateway.BuildView(gateway.ReadDecisionsBefore(root, time.Time{}, tail+1), f)
	if !vmMore.Summary.HasMore {
		t.Error("HasMore should be true when ReadDecisionsBefore reads tail+1 records and Limit=tail; the Load older button would never appear without the +1")
	}

	// With N read: BuildView cannot see the overflow; HasMore is always false.
	vmNoMore := gateway.BuildView(gateway.ReadDecisionsBefore(root, time.Time{}, tail), f)
	if vmNoMore.Summary.HasMore {
		t.Error("sanity: reading only tail records should yield HasMore=false (all records fit)")
	}
}

// The pill must render as an exemption, not as a finding: an accepted push
// carrying suppressions must still read as accepted, and the row's severity
// bucket must not be driven by a hit the gate deliberately ignored.
func TestRenderFeed_showsWhitelistSuppressions(t *testing.T) {
	base := time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC)
	vm := gateway.BuildView([]gateway.AuditRecord{
		{Time: base, Repo: "api", Refs: []string{"refs/heads/main"}, Accept: true,
			Suppressed: []gateway.Suppression{{
				Frame:    "security/no-private-keys-in-repo",
				File:     "internal/stdlib/testdata/key.pem",
				Label:    "PEM RSA private key",
				Severity: "BLOCK",
			}}},
	}, gateway.Filter{})
	rec := httptest.NewRecorder()
	renderGwFeed(rec, vm)
	b := rec.Body.String()

	for _, want := range []string{
		"suppressed",
		"security/no-private-keys-in-repo",
		"internal/stdlib/testdata/key.pem",
		"PEM RSA private key",
		`<span class="gw-cnt">1 suppressed</span>`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("suppression pill missing %q:\n%s", want, b)
		}
	}
	if !strings.Contains(b, "accept") {
		t.Error("a suppressed hit must not change the rendered decision")
	}
	if strings.Contains(b, `data-feedsev="BLOCK"`) {
		t.Error("a suppressed hit must not drive the row's severity bucket")
	}
}

// The tag has to distinguish a configured linter from a stdlib frame sharing
// the same app-correctness/ namespace. Built from engine.OriginLinter so a
// rename of the constant fails here rather than silently dropping the tag.
func TestRenderFeed_tagsLinterFindings(t *testing.T) {
	base := time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC)
	vm := gateway.BuildView([]gateway.AuditRecord{
		{Time: base, Repo: "api", Refs: []string{"refs/heads/main"}, Accept: true,
			Findings: []gateway.Finding{
				{ID: "app-correctness/todo-markers", Severity: "WARN", Message: "TODO without owner", Origin: engine.OriginLinter},
				{ID: "app-correctness/dynamic-env-declared", Severity: "WARN", Message: "undeclared env var"},
			}},
	}, gateway.Filter{})
	rec := httptest.NewRecorder()
	renderGwFeed(rec, vm)
	b := rec.Body.String()

	if strings.Count(b, `>linter</span>`) != 1 {
		t.Errorf("want exactly one linter tag (the stdlib frame must not get one), got %d:\n%s",
			strings.Count(b, `>linter</span>`), b)
	}
	if !strings.Contains(b, ">linter<") {
		t.Errorf("linter tag text missing:\n%s", b)
	}
	for _, want := range []string{"app-correctness/todo-markers", "app-correctness/dynamic-env-declared"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q:\n%s", want, b)
		}
	}
}

// The case this repo actually produces: the only configured linter's hits are
// all whitelisted, so the tag has to ride on the suppression pill or it never
// appears at all.
func TestRenderFeed_tagsSuppressedLinterHits(t *testing.T) {
	base := time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC)
	vm := gateway.BuildView([]gateway.AuditRecord{
		{Time: base, Repo: "api", Refs: []string{"refs/heads/main"}, Accept: true,
			Suppressed: []gateway.Suppression{
				{Frame: "app-correctness/no-em-dash", File: "internal/checks/x_test.go", Label: "U+2014", Severity: "WARN", Origin: engine.OriginLinter},
				{Frame: "security/no-private-keys-in-repo", File: "testdata/key.pem", Label: "PEM RSA private key", Severity: "BLOCK"},
			}},
	}, gateway.Filter{})
	rec := httptest.NewRecorder()
	renderGwFeed(rec, vm)
	b := rec.Body.String()

	if strings.Count(b, `>linter</span>`) != 1 {
		t.Errorf("want exactly one linter tag on the suppressions, got %d:\n%s",
			strings.Count(b, `>linter</span>`), b)
	}
	if !strings.Contains(b, "2 suppressed") {
		t.Errorf("the list must collapse behind a count, not render one pill each:\n%s", b)
	}
	for _, want := range []string{"app-correctness/no-em-dash", "security/no-private-keys-in-repo", "WARN", "BLOCK"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q:\n%s", want, b)
		}
	}
}

func TestRenderFeed_marksAddedDisableMarkers(t *testing.T) {
	vm := gateway.BuildView([]gateway.AuditRecord{
		{Time: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC), Repo: "api", Refs: []string{"refs/heads/agent/x"}, Accept: true,
			Suppressed: []gateway.Suppression{
				{Frame: "security/no-hardcoded-credentials", File: "cfg.js", Label: "marker added at line 1 (whole file)", Kind: gateway.MarkerKind},
				{Frame: "commands/curl-pipe-shell", File: "deploy.sh", Label: "installer", Severity: "BLOCK"},
			}},
	}, gateway.Filter{})
	rec := httptest.NewRecorder()
	renderGwFeed(rec, vm)
	b := rec.Body.String()
	if !strings.Contains(b, "2 suppressed") || !strings.Contains(b, "marker added at line 1 (whole file)") {
		t.Errorf("feed must list the added marker with the whitelist hit:\n%s", b)
	}
	if strings.Count(b, `title="an appframes:disable marker`) != 1 {
		t.Errorf("exactly the marker entry carries the marker tag:\n%s", b)
	}
}
