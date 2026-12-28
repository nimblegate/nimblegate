// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strings"

	"nimblegate/internal/gateway"
	"nimblegate/internal/version"
)

//go:embed static/gwshell.js
var gwShellJS []byte

func serveGwShellJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript")
	_, _ = w.Write(gwShellJS)
}

// gwStylesheet is every gateway page's CSS in one file, in the order the
// pages used to inline it: the shared dashStyle rules, the gateway shell, then
// the generated per-hour and per-day colors.
var gwStylesheet = func() []byte {
	inner := func(s string) string {
		return strings.TrimSuffix(strings.TrimPrefix(s, "<style>"), "</style>")
	}
	return []byte(inner(dashStyle) + gwShellCSS + inner(gwColorStyle) + inner(gwDayColorStyle))
}()

var gwStylesheetETag = func() string {
	sum := sha256.Sum256(gwStylesheet)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}()

// serveGwCSS serves the stylesheet with an ETag: browsers revalidate on each
// page and get a 304 until a new build changes the file.
func serveGwCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", gwStylesheetETag)
	if r.Header.Get("If-None-Match") == gwStylesheetETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(gwStylesheet)
}

// chromeData drives the shared rail + top bar. UI-only; no write surface.
type chromeData struct {
	Build         string   // version.Resolved()
	Mode          string   // off | observe | enforce | "-" (read-only badge)
	Repos         []string // for the global repo switch
	ActiveRepo    string   // "" = all repos
	ActiveSection string   // feed | stats | reports | frames | policy | ssh-keys
	AuthEnabled   bool     // true when --auth != off; toggles the Sign-out button in gwtop
	HealthIssues  int      // failing relays + low disk: the Health rail badge
}

// gwLayout is one rendered gateway page: a content fragment wrapped in the shell.
type gwLayout struct {
	Title     string
	CSRFToken string // non-empty → body gets the htmx hx-headers CSRF (allow-edits pages)
	Chrome    chromeData
	Content   template.HTML // the page body, pre-rendered by the caller
	V2        bool          // page is built from the 0.9.0 components (13px base)
}

// gwShellCSS is the GATEWAY-ONLY stylesheet, served after the shared dashStyle
// rules as /static/gw.css. It must never live in dashStyle (that const is
// shared with the local `nimblegate dashboard`, which must render unchanged).
//
//go:embed static/gw.css
var gwShellCSS string

const gwDayCount = 7

// gwDayColors: rotating per-day colors (widely-spaced hues, lightness raised to
// clear WCAG 4.5:1 on var(--gw-bg-page)). Indexed by epochDay % gwDayCount.
var gwDayColors = buildDayColors()

func buildDayColors() [gwDayCount]string {
	var out [gwDayCount]string
	for i := 0; i < gwDayCount; i++ {
		hue := float64(i) * (360.0 / gwDayCount)
		const sat = 0.6
		light := 0.55
		for light < 0.92 {
			r, g, b := hslToRGB(hue, sat, light)
			if relLuminance(r, g, b) >= 0.22 {
				break
			}
			light += 0.02
		}
		r, g, b := hslToRGB(hue, sat, light)
		out[i] = fmt.Sprintf("#%02x%02x%02x", r, g, b)
	}
	return out
}

var gwDayColorStyle = func() string {
	var b strings.Builder
	b.WriteString("<style>")
	for i, c := range gwDayColors {
		fmt.Fprintf(&b, ".gw-content .gw-dc-%d{color:%s}", i, c)
	}
	b.WriteString("</style>")
	return b.String()
}()

var gwHourColors = buildHourColors()

func buildHourColors() [24]string {
	var out [24]string
	for h := 0; h < 24; h++ {
		hue := float64(h) * 15.0
		const sat = 0.55
		light := 0.55
		for light < 0.92 {
			r, g, b := hslToRGB(hue, sat, light)
			if relLuminance(r, g, b) >= 0.22 {
				break
			}
			light += 0.02
		}
		r, g, b := hslToRGB(hue, sat, light)
		out[h] = fmt.Sprintf("#%02x%02x%02x", r, g, b)
	}
	return out
}

func hslToRGB(h, s, l float64) (int, int, int) {
	c := (1 - math.Abs(2*l-1)) * s
	hp := h / 60.0
	x := c * (1 - math.Abs(math.Mod(hp, 2)-1))
	var r1, g1, b1 float64
	switch {
	case hp < 1:
		r1, g1, b1 = c, x, 0
	case hp < 2:
		r1, g1, b1 = x, c, 0
	case hp < 3:
		r1, g1, b1 = 0, c, x
	case hp < 4:
		r1, g1, b1 = 0, x, c
	case hp < 5:
		r1, g1, b1 = x, 0, c
	default:
		r1, g1, b1 = c, 0, x
	}
	m := l - c/2
	return int(math.Round((r1 + m) * 255)), int(math.Round((g1 + m) * 255)), int(math.Round((b1 + m) * 255))
}

func relLuminance(r, g, b int) float64 {
	f := func(v int) float64 {
		c := float64(v) / 255.0
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*f(r) + 0.7152*f(g) + 0.0722*f(b)
}

var gwColorStyle = func() string {
	var b strings.Builder
	b.WriteString("<style>")
	for h, c := range gwHourColors {
		fmt.Fprintf(&b, ".gw-content .gw-tc-%d{color:%s}", h, c)
	}
	b.WriteString("</style>")
	return b.String()
}()

var gwLayoutTmpl = func() *template.Template {
	t := template.New("gwshell")
	template.Must(t.New("gwrail").Parse(`<nav class="gw-rail">
<div class="gw-railhead"><span class="ico"><svg viewBox="0 0 64 64" width="20" height="20" fill="currentColor" aria-hidden="true"><circle cx="32.00" cy="4.00" r="2.50" opacity="0.65"/><circle cx="24.47" cy="5.93" r="2.77" opacity="0.74"/><circle cx="33.24" cy="7.86" r="1.94" opacity="0.47"/><circle cx="42.38" cy="9.79" r="3.03" opacity="0.82"/><circle cx="12.98" cy="11.72" r="2.37" opacity="0.61"/><circle cx="49.85" cy="13.66" r="2.05" opacity="0.51"/><circle cx="26.11" cy="15.59" r="3.36" opacity="0.92"/><circle cx="20.96" cy="17.52" r="1.66" opacity="0.38"/><circle cx="55.51" cy="19.45" r="2.84" opacity="0.76"/><circle cx="8.05" cy="21.38" r="2.89" opacity="0.77"/><circle cx="43.28" cy="23.31" r="1.55" opacity="0.35"/><circle cx="40.13" cy="25.24" r="3.52" opacity="0.97"/><circle cx="8.14" cy="27.17" r="1.96" opacity="0.48"/><circle cx="59.20" cy="29.10" r="2.27" opacity="0.58"/><circle cx="15.91" cy="31.03" r="3.40" opacity="0.94"/><circle cx="28.40" cy="32.97" r="1.41" opacity="0.30"/><circle cx="53.30" cy="34.90" r="3.21" opacity="0.87"/><circle cx="4.44" cy="36.83" r="2.54" opacity="0.66"/><circle cx="51.26" cy="38.76" r="1.75" opacity="0.41"/><circle cx="30.77" cy="40.69" r="3.54" opacity="0.98"/><circle cx="15.40" cy="42.62" r="1.72" opacity="0.40"/><circle cx="56.81" cy="44.55" r="2.63" opacity="0.69"/><circle cx="12.33" cy="46.48" r="3.04" opacity="0.82"/><circle cx="36.98" cy="48.41" r="1.63" opacity="0.37"/><circle cx="42.52" cy="50.34" r="3.22" opacity="0.88"/><circle cx="13.60" cy="52.28" r="2.27" opacity="0.58"/><circle cx="47.48" cy="54.21" r="2.22" opacity="0.56"/><circle cx="26.52" cy="56.14" r="3.01" opacity="0.81"/><circle cx="28.54" cy="58.07" r="2.12" opacity="0.53"/><circle cx="32.00" cy="60.00" r="2.50" opacity="0.65"/></svg></span><span class="label">nimblegate</span></div>
<a href="/" class="gw-railitem{{if eq .ActiveSection "overview"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 11l9-8 9 8"/><path d="M5 10v10h14V10"/></svg></span><span class="label">Overview</span></a>
<a href="/feed{{if .ActiveRepo}}?repo={{.ActiveRepo}}{{end}}" class="gw-railitem{{if eq .ActiveSection "feed"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="8" y1="6" x2="21" y2="6"/><line x1="8" y1="12" x2="21" y2="12"/><line x1="8" y1="18" x2="21" y2="18"/><line x1="3" y1="6" x2="3.01" y2="6"/><line x1="3" y1="12" x2="3.01" y2="12"/><line x1="3" y1="18" x2="3.01" y2="18"/></svg></span><span class="label">Feed</span></a>
<div class="gw-railgroup"><span class="label">Configure</span></div>
<a href="/repos" class="gw-railitem{{if eq .ActiveSection "repos"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 3h18v4H3z"/><path d="M3 11h18v4H3z"/><path d="M3 19h18v4H3z"/><rect x="3" y="3" width="18" height="4" rx="1"/><rect x="3" y="11" width="18" height="4" rx="1"/><rect x="3" y="19" width="4" height="4" rx="1"/></svg></span><span class="label">Repos</span>{{with .Repos}}<span class="gw-railbadge">{{len .}}</span>{{end}}</a>
<a href="/policy{{if .ActiveRepo}}?repo={{.ActiveRepo}}{{end}}" class="gw-railitem{{if eq .ActiveSection "policy"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="21" y1="4" x2="14" y2="4"/><line x1="10" y1="4" x2="3" y2="4"/><line x1="21" y1="12" x2="12" y2="12"/><line x1="8" y1="12" x2="3" y2="12"/><line x1="21" y1="20" x2="16" y2="20"/><line x1="12" y1="20" x2="3" y2="20"/><line x1="14" y1="2" x2="14" y2="6"/><line x1="8" y1="10" x2="8" y2="14"/><line x1="16" y1="18" x2="16" y2="22"/></svg></span><span class="label">Policy</span></a>
<a href="/frames" class="gw-railitem{{if eq .ActiveSection "frames"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/></svg></span><span class="label">Frames</span></a>
<a href="/ssh-keys" class="gw-railitem{{if eq .ActiveSection "ssh-keys"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="7.5" cy="15.5" r="5.5"/><path d="m21 2-9.6 9.6"/><path d="m15.5 7.5 3 3L22 7l-3-3"/></svg></span><span class="label">Keys</span></a>
<div class="gw-railgroup"><span class="label">Insight</span></div>
<a href="/stats{{if .ActiveRepo}}?repo={{.ActiveRepo}}{{end}}" class="gw-railitem{{if eq .ActiveSection "stats"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="18" y1="20" x2="18" y2="10"/><line x1="12" y1="20" x2="12" y2="4"/><line x1="6" y1="20" x2="6" y2="14"/></svg></span><span class="label">Stats</span></a>
<a href="/reports" class="gw-railitem{{if eq .ActiveSection "reports"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="8" y1="13" x2="16" y2="13"/><line x1="8" y1="17" x2="16" y2="17"/></svg></span><span class="label">Reports</span></a>
<a href="/overlaps{{if .ActiveRepo}}?repo={{.ActiveRepo}}{{end}}" class="gw-railitem{{if eq .ActiveSection "overlaps"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="9" cy="12" r="6"/><circle cx="15" cy="12" r="6"/></svg></span><span class="label">Overlaps</span></a>
<a href="/auto-pr" class="gw-railitem{{if eq .ActiveSection "auto-pr"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 11.5a8.38 8.38 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.38 8.38 0 0 1-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.38 8.38 0 0 1 3.8-.9h.5a8.48 8.48 0 0 1 8 8v.5z"/></svg></span><span class="label">Auto-PR</span></a>
<a href="/events" class="gw-railitem{{if eq .ActiveSection "events"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/></svg></span><span class="label">Events</span></a>
<!-- seam: New-check entry attaches here (P2 check-authoring editor) -->
<a href="/health" class="gw-railitem gw-bottom{{if eq .ActiveSection "health"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="22 12 18 12 15 21 9 3 6 12 2 12"/></svg></span><span class="label">Health</span>{{with .HealthIssues}}<span class="gw-railbadge gw-railbadge-warn" title="{{.}} problem(s): see Health">{{.}}</span>{{end}}</a>
<a href="/settings" class="gw-railitem{{if eq .ActiveSection "settings"}} active{{end}}"><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/></svg></span><span class="label">Settings</span></a>
<button class="gw-railtoggle" data-rail-toggle><span class="ico"><svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m11 17-5-5 5-5"/><path d="m18 17-5-5 5-5"/></svg></span><span class="label">collapse</span></button>
</nav>`))
	template.Must(t.New("gwtop").Parse(`<div class="gw-top"><button class="gw-menu" data-rail-open aria-label="open menu"><svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="4" y1="6" x2="20" y2="6"/><line x1="4" y1="12" x2="20" y2="12"/><line x1="4" y1="18" x2="20" y2="18"/></svg></button><label class="gw-repolabel" for="gw-topbar-repo">Repo:</label><select id="gw-topbar-repo" data-repo-switch><option value="">all repos</option>{{$cur := .ActiveRepo}}{{range .Repos}}<option value="{{.}}"{{if eq . $cur}} selected{{end}}>{{.}}</option>{{end}}</select><span class="modebadge" title="gateway mode (read-only)">{{.Mode}}</span><span class="spacer"></span><button type="button" class="gw-help-toggle" data-help-toggle aria-label="Toggle help">?</button>{{if .AuthEnabled}}<form method="post" action="/logout" style="margin:0;display:inline"><button type="submit" style="background:none;border:1px solid var(--gw-border);color:var(--gw-text-muted);padding:4px 10px;border-radius:4px;cursor:pointer;font:inherit;font-size:12px" title="Sign out">Sign out</button></form>{{end}}</div>`))
	template.Must(t.New("layout").Parse(`<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}}</title><link rel="icon" type="image/svg+xml" href="/static/favicon.svg">` + `<link rel="stylesheet" href="/static/gw.css">
<script src="/static/htmx.min.js"></script><script src="/static/gwshell.js" defer></script></head>
<body{{if .CSRFToken}} hx-headers='{"X-CSRF-Token":"{{.CSRFToken}}"}'{{end}}>
<div class="gw-shell" data-rail="expanded">{{template "gwrail" .Chrome}}<div class="gw-backdrop" data-rail-close></div><div class="gw-main">{{template "gwtop" .Chrome}}<!-- seam: feed/paging controls -->
<div class="gw-content{{if .V2}} gw-v2{{end}}">{{.Content}}</div></div></div><aside class="gw-help" id="gw-help" hidden></aside><script>
(function(){
  var KEY="nbg-help-open";
  var aside=document.getElementById("gw-help");
  if(!aside) return;
  function pagePath(){ return location.pathname; }
  function fetchHelp(){
    var url="/help?page="+encodeURIComponent(pagePath());
    fetch(url,{credentials:"same-origin"}).then(function(r){ if(!r.ok) throw new Error("help "+r.status); return r.text(); }).then(function(html){
      aside.innerHTML=html;
      bindClose();
    }).catch(function(){
      // Say so instead of leaving the panel empty, and allow the next open to
      // retry (e.g. the dashboard was restarting when help was first opened).
      aside.innerHTML='<header class="help-head"><h1>Help</h1><button class="help-close" aria-label="Close help">×</button></header><div class="help-body"><p>Could not load help. Close this panel and open it again to retry.</p></div>';
      bindClose();
      delete aside.dataset.loaded;
    });
  }
  function bindClose(){
    var btn=aside.querySelector(".help-close");
    if(btn) btn.addEventListener("click",close);
  }
  function open(){
    if(!aside.dataset.loaded){ fetchHelp(); aside.dataset.loaded="1"; }
    aside.hidden=false;
    requestAnimationFrame(function(){ aside.setAttribute("data-open","1"); });
    try{ localStorage.setItem(KEY,"1"); }catch(e){}
  }
  function close(){
    aside.removeAttribute("data-open");
    setTimeout(function(){ aside.hidden=true; }, 200);
    try{ localStorage.setItem(KEY,"0"); }catch(e){}
  }
  function toggle(){ aside.hasAttribute("data-open")?close():open(); }
  document.addEventListener("click",function(e){
    var t=e.target.closest("[data-help-toggle]");
    if(t){ e.preventDefault(); toggle(); }
  });
  document.addEventListener("keydown",function(e){
    if(e.key==="Escape" && aside.hasAttribute("data-open")) close();
  });
  try{
    if(localStorage.getItem(KEY)==="1") open();
  }catch(e){}
})();
</script></body></html>`))
	return t
}()

func renderGwShell(w http.ResponseWriter, l gwLayout) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := gwLayoutTmpl.ExecuteTemplate(w, "layout", l); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// gatewayMode reports the read-only mode badge for a repo: off|observe|enforce,
// or "-" when viewing all repos or the policy can't be read. No write path.
func gatewayMode(policyRoot, repo string) string {
	if repo == "" {
		return "-"
	}
	p, err := (gateway.FilePolicyStore{Root: policyRoot}).Load(repo)
	if err != nil {
		return "-"
	}
	switch {
	case !p.Enabled:
		return "off"
	case p.Observe:
		return "observe"
	default:
		return "enforce"
	}
}

// buildChrome assembles the chrome view for a page. section is one of
// feed|stats|frames|policy|ssh-keys; activeRepo is the (validated) ?repo=
// value or "".
// selectedRepo is the top bar's repo filter (?repo=), or "" for all repos when
// it is absent, malformed or not a registered repo.
func selectedRepo(r *http.Request, policyRoot string) string {
	repo := r.URL.Query().Get("repo")
	if repo == "" || !validRepoName(repo) {
		return ""
	}
	for _, name := range listGatewayRepos(policyRoot) {
		if name == repo {
			return repo
		}
	}
	return ""
}

func buildChrome(section, activeRepo, policyRoot string) chromeData {
	return chromeData{
		Build:         version.Resolved(),
		Mode:          gatewayMode(policyRoot, activeRepo),
		Repos:         listGatewayRepos(policyRoot),
		ActiveRepo:    activeRepo,
		ActiveSection: section,
		AuthEnabled:   authEnabledForChrome,
		HealthIssues:  chromeHealthIssues(policyRoot),
	}
}

// chromeHealthIssues counts what the Overview attention line reports - repos
// whose relay is failing, and low disk - from status files only, so it is
// cheap enough to run on every page.
func chromeHealthIssues(policyRoot string) int {
	if policyRoot == "" {
		return 0
	}
	n := 0
	for _, name := range listGatewayRepos(policyRoot) {
		if rs, have := gateway.ReadRelayStatus(policyRoot, name); have && !rs.OK {
			n++
		}
	}
	if free, total, ok := freeSpaceNear(policyRoot); ok && spaceStatus(free, total) == "warn" {
		n++
	}
	// A failed leftover-folder cleanup usually means a damaged filesystem.
	if st, ok := getMaintenanceStatus(); ok && st.LastTmpOrphans.Err != nil {
		n++
	}
	return n
}

// authEnabledForChrome is a package-level flag set once at dashboard startup;
// the chrome render path is too widespread to thread the auth-mode flag
// through every call site, and the value is invariant for the process's
// lifetime so a package var is fine.
var authEnabledForChrome bool
