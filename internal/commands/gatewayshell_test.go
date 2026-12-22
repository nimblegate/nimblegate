// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"net/http/httptest"
	"nimblegate/internal/gateway"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGwShellAssetServed(t *testing.T) {
	rec := httptest.NewRecorder()
	serveGwShellJS(rec, nil)
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("gwshell.js content-type = %q, want javascript", ct)
	}
	if !strings.Contains(rec.Body.String(), "data-repo-switch") {
		t.Errorf("gwshell.js body missing repo-switch handler:\n%s", rec.Body.String())
	}
}

func TestRenderGwShell_chrome(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwShell(rec, gwLayout{
		Title:   "gateway",
		Content: "<p>CONTENT-MARKER</p>",
		Chrome: chromeData{
			Build: "abc1234", Mode: "observe",
			Repos: []string{"api", "web"}, ActiveRepo: "api", ActiveSection: "feed",
		},
	})
	b := rec.Body.String()
	for _, want := range []string{
		"CONTENT-MARKER",
		`class="gw-shell"`, `class="gw-rail"`, `class="gw-top"`, "<svg",
		">Feed<", ">Stats<", ">Frames<", ">Policy<", ">Settings<", `href="/settings"`,
		`data-repo-switch`, "data-rail-open", `class="gw-backdrop"`,
		`class="modebadge"`, ">observe<",
		`data-rail="expanded"`,
		`name="viewport"`,
		`/static/gwshell.js`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("chrome missing %q\n%s", want, b)
		}
	}
}

func TestRenderGwShell_activeSectionAndRepoLinks(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwShell(rec, gwLayout{Title: "x", Content: "",
		Chrome: chromeData{ActiveRepo: "api", ActiveSection: "stats", Repos: []string{"api"}}})
	b := rec.Body.String()
	if !strings.Contains(b, `href="/stats?repo=api" class="gw-railitem active"`) {
		t.Errorf("active Stats link with repo query missing:\n%s", b)
	}
	if !strings.Contains(b, `href="/feed?repo=api"`) {
		t.Errorf("Feed link should carry repo query:\n%s", b)
	}
}

func TestPolicyPage_hasShellChrome(t *testing.T) {
	rec := httptest.NewRecorder()
	renderPolicyHTTP(rec, policyVM{Repo: "api"}, policyPageOpts{Repos: []string{"api"}, Chrome: chromeData{ActiveSection: "policy", ActiveRepo: "api", Repos: []string{"api"}}})
	b := rec.Body.String()
	for _, want := range []string{`class="gw-rail"`, `class="gw-ctxbar"`, `href="/policy?repo=api" class="gw-railitem active"`} {
		if !strings.Contains(b, want) {
			t.Errorf("policy page missing %q\n%s", want, b)
		}
	}
}

func TestGatewayMode(t *testing.T) {
	if got := gatewayMode("/does/not/matter", ""); got != "-" {
		t.Errorf("all-repos mode = %q, want -", got)
	}
	if got := gatewayMode(t.TempDir(), "missing"); got != "-" {
		t.Errorf("unreadable policy mode = %q, want -", got)
	}
	root := t.TempDir()
	if err := (gateway.FilePolicyStore{Root: root}).Save(gateway.Policy{Repo: "api", Enabled: true, Observe: true}); err != nil {
		t.Fatalf("save policy: %v", err)
	}
	if got := gatewayMode(root, "api"); got != "observe" {
		t.Errorf("observe policy mode = %q, want observe", got)
	}
	if err := (gateway.FilePolicyStore{Root: root}).Save(gateway.Policy{Repo: "ent", Enabled: true, Observe: false}); err != nil {
		t.Fatalf("save enforce policy: %v", err)
	}
	if got := gatewayMode(root, "ent"); got != "enforce" {
		t.Errorf("enforce policy mode = %q, want enforce", got)
	}
	if err := (gateway.FilePolicyStore{Root: root}).Save(gateway.Policy{Repo: "dis", Enabled: false}); err != nil {
		t.Fatalf("save off policy: %v", err)
	}
	if got := gatewayMode(root, "dis"); got != "off" {
		t.Errorf("disabled policy mode = %q, want off", got)
	}
}

func TestTopBarHasNoLicenseBadge(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwShell(rec, gwLayout{Title: "t"})
	if strings.Contains(rec.Body.String(), "gw-licbadge") || strings.Contains(rec.Body.String(), "Non-commercial") {
		t.Errorf("top bar should carry no license badge")
	}
}

// TestLocalDashboardUnaffected guards the invariant that the gateway shell CSS
// lives only in gwShellCSS (static/gw.css), never in the shared dashStyle (which the local
// `nimblegate dashboard` also renders). If a future edit moves shell CSS into
// dashStyle, this fails.
func TestLocalDashboardUnaffected(t *testing.T) {
	if strings.Contains(dashStyle, "gw-shell") || strings.Contains(dashStyle, "gw-rail") {
		t.Fatalf("gateway shell CSS leaked into the shared dashStyle: keep it in static/gw.css")
	}
	if !strings.Contains(dashStyle, "header{padding") {
		t.Errorf("dashStyle header rule unexpectedly changed")
	}
}

// A viewBox-only <svg> has no intrinsic size and renders at 300x150 when the
// page arrives without its stylesheet, so every inline mark must carry its own.
func TestInlineSVGsCarryIntrinsicSize(t *testing.T) {
	shell := httptest.NewRecorder()
	renderGwShell(shell, gwLayout{Title: "x", Chrome: chromeData{ActiveSection: "feed", Repos: []string{"api"}}})
	login := httptest.NewRecorder()
	renderAuthPage(login, authPageData{Page: "login"})
	for page, body := range map[string]string{"shell": shell.Body.String(), "login": login.Body.String()} {
		svgs := regexp.MustCompile(`<svg\b[^>]*>`).FindAllString(body, -1)
		if len(svgs) == 0 {
			t.Fatalf("%s: no inline svg rendered", page)
		}
		for _, s := range svgs {
			if !strings.Contains(s, "width=") || !strings.Contains(s, "height=") {
				t.Errorf("%s: svg without intrinsic size: %s", page, s)
			}
		}
	}
}

// The shell links the stylesheet instead of inlining it, and the stylesheet
// carries every part the pages used to inline, in that order.
func TestGwStylesheetServed(t *testing.T) {
	rec := httptest.NewRecorder()
	renderGwShell(rec, gwLayout{Title: "t"})
	page := rec.Body.String()
	if !strings.Contains(page, `<link rel="stylesheet" href="/static/gw.css">`) {
		t.Fatal("page does not link /static/gw.css")
	}
	if strings.Contains(page, ".gw-shell{") {
		t.Fatal("shell CSS is still inlined in the page")
	}
	css := string(gwStylesheet)
	iDash, iShell, iHour, iDay := strings.Index(css, "header{padding"), strings.Index(css, ".gw-shell{"), strings.Index(css, ".gw-tc-0{"), strings.Index(css, ".gw-dc-0{")
	if iDash < 0 || iShell < iDash || iHour < iShell || iDay < iHour {
		t.Fatalf("stylesheet parts missing or out of order: %d %d %d %d", iDash, iShell, iHour, iDay)
	}
	if strings.Contains(css, "<style>") || strings.Contains(css, "</style>") {
		t.Fatal("stylesheet still carries <style> tags")
	}

	rec = httptest.NewRecorder()
	serveGwCSS(rec, httptest.NewRequest("GET", "/static/gw.css", nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/css") || rec.Body.String() != css {
		t.Fatalf("serve: code %d type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	req := httptest.NewRequest("GET", "/static/gw.css", nil)
	req.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	rec = httptest.NewRecorder()
	serveGwCSS(rec, req)
	if rec.Code != 304 || rec.Body.Len() != 0 {
		t.Fatalf("revalidation: want 304 with no body, got %d", rec.Code)
	}
}

// The 0.9.0 component classes must not reuse a class the older rules style
// (an early .gw-menu did, and restyled the top bar on every page).
func TestGwComponentClassesAreNew(t *testing.T) {
	css := string(gwStylesheet)
	i := strings.Index(css, "/* ==== 0.9.0 design tokens")
	if i < 0 {
		t.Fatal("0.9.0 section missing")
	}
	re := regexp.MustCompile(`\.(gw-[\w-]+)`)
	old := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(css[:i], -1) {
		old[m[1]] = true
	}
	for _, m := range re.FindAllStringSubmatch(css[i:], -1) {
		if old[m[1]] && m[1] != "gw-content" {
			t.Errorf("new component class %q is already styled by older rules", m[1])
		}
	}
}

func TestGwRail_groupsAndBadges(t *testing.T) {
	root := t.TempDir()
	for _, r := range []string{"api", "web"} {
		if err := os.MkdirAll(filepath.Join(root, r), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, r, "gateway.toml"), []byte("mode = \"enforce\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	render := func() string {
		var b strings.Builder
		if err := gwLayoutTmpl.ExecuteTemplate(&b, "gwrail", buildChrome("feed", "", root)); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	b := render()
	cfg, ins := strings.Index(b, ">Configure<"), strings.Index(b, ">Insight<")
	if cfg < 0 || ins < cfg || strings.Index(b, ">Repos<") < cfg || strings.Index(b, ">Stats<") < ins {
		t.Errorf("rail groups missing or out of order:\n%s", b)
	}
	if !strings.Contains(b, `<span class="label">Repos</span><span class="gw-railbadge">2</span>`) {
		t.Errorf("repos badge missing")
	}
	if strings.Contains(b, "gw-railbadge-warn") {
		t.Errorf("health badge shown with no problems")
	}
	if err := gateway.WriteRelayStatus(root, "api", gateway.RelayStatus{OK: false, Error: "exit status 128"}); err != nil {
		t.Fatal(err)
	}
	if b := render(); !strings.Contains(b, `gw-railbadge-warn" title="1 problem(s): see Health">1<`) {
		t.Errorf("health badge missing for a failing relay")
	}
}
