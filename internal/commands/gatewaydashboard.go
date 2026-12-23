// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"flag"
	"fmt"
	"html"
	"html/template"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nimblegate/internal/auth"

	"nimblegate/internal/gateway"
	"nimblegate/internal/gateway/agentapi"
	"nimblegate/internal/gateway/help"
	"nimblegate/internal/gateway/maintenance"
	"nimblegate/internal/gwicons"
)

// feedSev classifies a feed row into one bucket by its highest finding severity
// (BLOCK/ERROR → BLOCK > WARN > INFO), or "clean" if it has no findings.
func feedSev(fs []gateway.Finding) string {
	hasW, hasI := false, false
	for _, f := range fs {
		switch f.Severity {
		case "BLOCK", "ERROR":
			return "BLOCK"
		case "WARN":
			hasW = true
		case "INFO":
			hasI = true
		}
	}
	if hasW {
		return "WARN"
	}
	if hasI {
		return "INFO"
	}
	return "clean"
}

var feedFuncs = template.FuncMap{"feedSev": feedSev, "icon": gwicons.HTML, "refBreaks": refBreaks,
	"feedCount": feedCount, "feedPopID": feedPopID, "feedHasDetails": feedHasDetails, "feedGroups": feedGroups,
	"feedFirst": feedFirst, "feedMore": feedMore, "feedShortRef": feedShortRef, "feedNotif": feedNotif, "feedDecision": feedDecision}

// refBreaks lets a long ref name wrap after each "/" instead of mid-word.
func refBreaks(ref string) template.HTML {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = template.HTMLEscapeString(p)
	}
	return template.HTML(strings.Join(parts, "/<wbr>"))
}

// htmx 2.0.4, vendored (the gateway runs with no node/build).
//
//go:embed static/htmx.min.js
var htmxJS []byte

func serveHtmx(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript")
	_, _ = w.Write(htmxJS)
}

// The brand particle-orb mark (docs/brand/icon.svg), embedded so dashboard
// tabs are findable in a crowded tab strip. Served at /static/favicon.svg
// (public route) and /favicon.ico for clients that ignore the link tag.
//
//go:embed static/favicon.svg
var faviconSVG []byte

func serveFavicon(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(faviconSVG)
}

// Template set: "rows" is shared by the full page and the /feed fragment.
var gwTmpl = func() *template.Template {
	t := template.New("gwdash").Funcs(feedFuncs)
	template.Must(t.New("pill").Parse(`<span class="gw-pill {{.Class}}">{{.Text}}</span>`))
	template.Must(t.New("sha").Parse(`{{if .URL}}<a class="gw-tag gw-sha" href="{{.URL}}" target="_blank" rel="noopener" title="open commit {{.SHA}} upstream">{{.ShortSHA}}</a>{{else}}<span class="gw-tag gw-sha" data-copy="{{.SHA}}" title="commit SHA: same on dev box, gateway, and upstream - click to copy">{{.ShortSHA}}</span>{{end}}`))
	template.Must(t.New("rows").Parse(`{{if .Rows}}<div class="gw-fday">{{range .Rows}}{{$id := feedPopID .}}{{$det := feedHasDetails .}}{{$b := feedCount .Findings "block"}}{{$w := feedCount .Findings "warn"}}<div class="gw-frow" data-feedsev="{{feedSev .Findings}}">` +
		`<span class="gw-frow-t"><time class="gw-ts gw-ts-t gw-tc-{{.Time.UTC.Hour}}" datetime="{{.Time.UTC.Format "2006-01-02T15:04:05Z"}}">{{.Time.UTC.Format "15:04"}}Z</time></span>` +
		`<span class="gw-frow-where"><b>{{.Repo}}</b>{{if .RefDisplays}}<span class="gw-frow-ref">{{feedShortRef (index .RefDisplays 0).Name}}{{if gt (len .RefDisplays) 1}} <span class="gw-faint">+{{len (slice .RefDisplays 1)}}</span>{{end}}</span>{{else if .Refs}}<span class="gw-frow-ref">{{feedShortRef (index .Refs 0)}}{{if gt (len .Refs) 1}} <span class="gw-faint">+{{len (slice .Refs 1)}}</span>{{end}}</span>{{end}}</span>` +
		`<span class="gw-frow-c">{{if .RefDisplays}}{{with index .RefDisplays 0}}{{if .ShortSHA}}{{template "sha" .}}{{else}}<span class="gw-frow-none">-</span>{{end}}{{end}}{{else}}<span class="gw-frow-none">-</span>{{end}}</span>` +
		`<span class="gw-frow-c">{{if $b}}<button type="button" class="gw-cnt gw-cnt-block" popovertarget="{{$id}}" aria-label="{{$b}} block findings">{{$b}}</button>{{else}}<span class="gw-frow-none">-</span>{{end}}</span>` +
		`<span class="gw-frow-c">{{if $w}}<button type="button" class="gw-cnt gw-cnt-warn" popovertarget="{{$id}}" aria-label="{{$w}} warn findings">{{$w}}</button>{{else}}<span class="gw-frow-none">-</span>{{end}}</span>` +
		`<span class="gw-frow-f">{{if $det}}<button type="button" class="gw-findbtn" popovertarget="{{$id}}">{{with feedFirst .Findings}}<span class="gw-findbtn-first">{{.}}</span>{{end}}{{with feedMore .Findings}}<span class="gw-findbtn-more">+{{.}} more</span>{{end}}{{if not .Findings}}{{if .Suppressed}}<span class="gw-cnt">{{len .Suppressed}} suppressed</span>{{else}}<span class="gw-findbtn-more">details</span>{{end}}{{else if .Suppressed}}<span class="gw-findbtn-more">{{len .Suppressed}} suppressed</span>{{end}}</button>{{end}}` +
		`{{with .ActiveLoop}}<span class="gw-tag" title="fix loop on PR #{{.PRNumber}}">loop {{.AttemptCount}}/{{.MaxAttempts}}</span>{{end}}{{if .Overlaps}}<a class="gw-tag" href="/overlaps?repo={{.Repo}}" title="{{.OverlapTitle}}">overlap</a>{{end}}</span>` +
		`<span class="gw-frow-n">{{with .NotificationStatus}}<span title="{{.Message}}">{{template "pill" feedNotif .}}</span>{{end}}</span>` +
		`<span class="gw-frow-d">{{template "pill" feedDecision .}}</span>` +
		`{{if $det}}<div class="gw-pop" popover id="{{$id}}"><div class="gw-pop-head"><b>{{.Repo}}</b>{{range .RefDisplays}}<span class="gw-tag">{{feedShortRef .Name}}</span>{{if .ShortSHA}}{{template "sha" .}}{{end}}{{end}}<span class="gw-spacer"></span>{{template "pill" feedDecision .}}<button type="button" class="gw-btn gw-btn-sm gw-btn-ghost" popovertarget="{{$id}}" popovertargetaction="hide" aria-label="close">&times;</button></div><div class="gw-pop-body">` +
		`{{range feedGroups .Findings}}<div class="gw-pop-sec"><h4><span class="gw-cnt gw-cnt-{{if or (eq .Severity "BLOCK") (eq .Severity "ERROR")}}block{{else if eq .Severity "WARN"}}warn{{else}}info{{end}}">{{.Severity}}</span> <code>{{.ID}}</code>{{if eq .Origin "linter"}} <span class="gw-tag" title="from a linter configured in this gateway's policy, not a stdlib frame">linter</span>{{end}}</h4><ul>{{range .Items}}<li>{{if .Loc}}<code>{{.Loc}}</code> {{end}}<span class="gw-pop-msg">{{.Msg}}</span></li>{{end}}</ul></div>{{end}}` +
		`{{if .Suppressed}}<div class="gw-pop-sec"><h4>Suppressed, did not affect the decision</h4><ul>{{range .Suppressed}}<li>{{if .Severity}}<span class="gw-pop-msg">{{.Severity}}</span> {{end}}<code>{{.Frame}}</code>{{if eq .Origin "linter"}} <span class="gw-tag">linter</span>{{end}}{{if eq .Kind "marker"}} <span class="gw-tag" title="an appframes:disable marker this push added: the pusher switched this rule off there, not the gateway whitelist">marker</span>{{else}} <span class="gw-tag" title="exempted by the gateway whitelist">whitelist</span>{{end}} <span class="gw-pop-msg">{{.File}}{{if .Label}} - {{.Label}}{{end}}</span></li>{{end}}</ul></div>{{end}}` +
		`{{if and .Messages (not .Findings)}}<div class="gw-pop-sec"><h4>Gateway messages</h4><ul>{{range .Messages}}<li class="gw-pop-msg">{{.}}</li>{{end}}</ul></div>{{end}}` +
		`{{with .NotificationStatus}}<div class="gw-pop-sec"><h4>PR comment</h4><p>{{.Message}}</p></div>{{end}}` +
		`{{with .ActiveLoop}}<div class="gw-pop-sec"><h4>Fix loop</h4><p>PR #{{.PRNumber}}: attempt {{.AttemptCount}} of {{.MaxAttempts}}{{if .Exhausted}}, gave up{{else if .CurrentBot}}, waiting for {{.CurrentBot}}{{end}}.</p>{{if .ResetURL}}<form class="gw-loopresetform" method="post" action="{{.ResetURL}}" hx-post="{{.ResetURL}}" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}' hx-confirm="Reset loop state for PR #{{.PRNumber}}? This deletes the per-PR state file."><button type="submit" class="gw-btn gw-btn-sm gw-btn-danger">Reset loop</button></form>{{end}}</div>{{end}}` +
		`{{with .NotifOff}}<div class="gw-pop-sec"><h4>No PR comment</h4><p>Notifications are off for this repo, so this rejection posted no PR comment. <a href="{{.EnableURL}}">Enable</a></p></div>{{end}}` +
		`{{if .Overlaps}}<div class="gw-pop-sec"><h4>Overlaps</h4><p>{{.OverlapTitle}} <a href="/overlaps?repo={{.Repo}}">Overlaps</a></p></div>{{end}}` +
		`</div></div>{{end}}</div>{{end}}</div>{{else}}<div class="gw-empty"><b>No decisions yet.</b><br>Once you have authorized an SSH key and registered a repo, every push lands here as accept, reject or observed, within a second of the push.<br><span class="gw-faint">Setup: <a href="/ssh-keys">SSH keys</a>, then <a href="/repos">Repos</a>, then on your dev box <code>git remote set-url origin ssh://git@&lt;host&gt;:2222/~/&lt;repo&gt;.git</code> and <code>git push</code> (Docker image; on a bare-metal install: <code>ssh://git@&lt;host&gt;/srv/gateway/repos/&lt;repo&gt;.git</code>). <a href="/health">Health</a> prints the exact URL.</span></div>{{end}}`))
	template.Must(t.New("content").Parse(`{{if .Notice}}<div class="gw-callout gw-callout-block"><div class="gw-grow">{{.Notice}}</div></div>{{end}}
<div class="gw-ov-head"><h1>Feed</h1><span class="gw-muted">every push the gateway judged</span></div>
<p class="gw-pagedesc">Newest first. Click the findings of a push to see every file and line behind them, and what was suppressed. Refreshes every 5 s by default (<a href="/settings">Settings</a>).</p>
<form class="gw-filterbar">
  <select class="gw-input" name="repo" hx-get="/feed/rows" hx-target="#feed" hx-include="[name]" aria-label="repo">
    <option value="">all repos</option>
    {{$cur := .Filter.Repo}}{{range .Repos}}<option value="{{.}}"{{if eq . $cur}} selected{{end}}>{{.}}</option>{{end}}
  </select>
  <label class="gw-check"><input type="checkbox" name="rejects" value="1" hx-get="/feed/rows" hx-target="#feed" hx-include="[name]"{{if .Filter.RejectsOnly}} checked{{end}}> only rejects</label>
  <label class="gw-check"><input type="checkbox" name="last100" value="1" hx-get="/feed/rows" hx-target="#feed" hx-include="[name]"{{if .Filter.Last100}} checked{{end}}> last 100</label>
  <input type="search" id="feed-search" class="gw-input gw-feedsearch" placeholder="Search feed" aria-label="search feed"><span id="feed-count" class="gw-faint"></span>
  <span class="gw-sevchips"><button type="button" class="gw-chip gw-feedchip" data-feedsev="BLOCK" aria-pressed="true"><span class="gw-chip-dot gw-chip-block"></span>BLOCK</button><button type="button" class="gw-chip gw-feedchip" data-feedsev="WARN" aria-pressed="true"><span class="gw-chip-dot gw-chip-warn"></span>WARN</button><button type="button" class="gw-chip gw-feedchip" data-feedsev="INFO" aria-pressed="true"><span class="gw-chip-dot gw-chip-info"></span>INFO</button><button type="button" class="gw-chip gw-feedchip" data-feedsev="clean" aria-pressed="true"><span class="gw-chip-dot"></span>clean</button></span>
  <span class="gw-spacer"></span>
  <span class="gw-btn-row" title="exports every matching decision for the selected repo and only-rejects filter; the search box and status chips are not applied"><a class="gw-btn gw-btn-sm" href="/feed/export?format=csv{{if .Filter.Repo}}&repo={{.Filter.Repo | urlquery}}{{end}}{{if .Filter.RejectsOnly}}&rejects=1{{end}}" data-export-format="csv" hx-boost="false" download>Export CSV</a><a class="gw-btn gw-btn-sm gw-btn-ghost" href="/feed/export?format=jsonl{{if .Filter.Repo}}&repo={{.Filter.Repo | urlquery}}{{end}}{{if .Filter.RejectsOnly}}&rejects=1{{end}}" data-export-format="jsonl" hx-boost="false" download>JSONL</a></span>
</form>
<div class="gw-feedsum"><span><b>{{len .Rows}}</b> pushes shown</span><span><b>{{.Summary.Accepts}}</b> accepted</span><span><b>{{.Summary.Rejects}}</b> rejected</span><span>{{.Summary.Repos}} repo(s)</span></div>
<div class="gw-feedhead"><span>Time</span><span>Repo / branch</span><span>Commit</span><span>Block</span><span>Warn</span><span>Findings</span><span>PR comment</span><span class="gw-feedhead-r">Decision</span></div>
<div id="feed" hx-get="/feed/rows" hx-trigger="load, every 5s [gwFeedIdle()]" hx-include="[name]">{{template "rows" .}}</div>
<div id="feed-older">{{template "loadolder" .}}</div>`))
	template.Must(t.New("feed").Parse(`{{template "rows" .}}`))
	template.Must(t.New("loadolder").Parse(`{{if .Summary.HasMore}}<button class="gw-btn gw-loadolder" hx-get="/feed/rows?before={{.Summary.OldestTime.UTC.Format "2006-01-02T15:04:05Z07:00"}}{{if .Filter.Repo}}&repo={{.Filter.Repo | urlquery}}{{end}}{{if .Filter.RejectsOnly}}&rejects=1{{end}}{{if .Filter.Last100}}&last100=1{{end}}" hx-target="this" hx-swap="outerHTML">Load older</button>{{end}}`))
	template.Must(t.New("olderpage").Parse(`{{template "rows" .}}{{template "loadolder" .}}`))
	return t
}()

// gwPageData wraps the view model with a config notice so the dashboard page
// can render a loud banner; the embedded ViewModel keeps .Summary/.Rows/.Filter
// available to the templates unchanged. The /feed fragment does not use it.
type gwPageData struct {
	gateway.ViewModel
	Notice string
}

func renderGwPage(w http.ResponseWriter, vm gateway.ViewModel, notice string, chrome chromeData) {
	var buf bytes.Buffer
	if err := gwTmpl.ExecuteTemplate(&buf, "content", gwPageData{ViewModel: vm, Notice: notice}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderGwShell(w, gwLayout{Title: "Feed", Chrome: chrome, Content: template.HTML(buf.String()), V2: true})
}

// policyRootNotice returns a non-empty operator warning when the policy root
// looks misconfigured. The deploy failure mode this guards against is silent: a
// wrong --policy-root resolves to a default that holds no repos, and the UI then
// shows "0 repos" exactly like a normal fresh gateway. Empty string = at least
// one registered repo, all good.
func policyRootNotice(policyRoot string) string {
	if _, err := os.Stat(policyRoot); err != nil {
		return fmt.Sprintf("No gateway config directory at %s. Is --policy-root correct, and is this the gateway box?", policyRoot)
	}
	if len(listGatewayRepos(policyRoot)) == 0 {
		return "No repos registered yet. Visit /repos to register your first one (you'll need an SSH key authorized at /ssh-keys for the push side too)."
	}
	return ""
}

func renderGwFeed(w http.ResponseWriter, vm gateway.ViewModel) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := gwTmpl.ExecuteTemplate(w, "feed", vm); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func filterFromQuery(r *http.Request, limit int) gateway.Filter {
	last100 := r.URL.Query().Get("last100") == "1"
	if last100 && limit > 100 {
		limit = 100
	}
	var before time.Time
	if b := r.URL.Query().Get("before"); b != "" {
		if t, err := time.Parse(time.RFC3339, b); err == nil {
			before = t
		}
	}
	return gateway.Filter{
		Repo:        r.URL.Query().Get("repo"),
		RejectsOnly: r.URL.Query().Get("rejects") == "1",
		Last100:     last100,
		Limit:       limit,
		Before:      before,
	}
}

func randToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func gatewayDashboard(args []string) int {
	fs := flag.NewFlagSet("gateway dashboard", flag.ExitOnError)
	_ = fs.Bool("serve", false, "run the web UI (the only mode)")
	port := fs.Int("port", 7900, "port to serve on")
	addr := fs.String("addr", "127.0.0.1", "bind address (127.0.0.1 = localhost only; 0.0.0.0 = LAN)")
	policyRoot := fs.String("policy-root", "/srv/gateway/cfg", "gateway per-repo config root")
	tail := fs.Int("tail", 500, "max decisions read per repo")
	allowEdits := fs.Bool("allow-edits", false, "enable policy tuning (write controls + POST routes)")
	reposRoot := fs.String("repos-root", "/srv/gateway/repos", "dir holding the gateway's bare repos (<repo>.git); enables live check preview and staging health")
	sshKeysPath := fs.String("ssh-authorized-keys", "/srv/gateway/ssh/authorized_keys", "path to the sshd authorized_keys file the dashboard manages (set empty to hide the Keys page)")
	scopedAccess := fs.Bool("scoped-access", false, "confine each key to its ACL-granted repos. Fail-safe: REFUSES to start if any key would bypass scoping. Run 'gateway access migrate' first")
	authModeFlag := fs.String("auth", "setup-token", "auth mode: 'setup-token' (default; single-admin bcrypt auth, bootstrap via setup token) or 'off' (skip middleware, only safe when fronted by a reverse proxy that authenticates)")
	authDBPath := fs.String("auth-db", "", "path to the SQLite DB backing single-admin auth (default: <policy-root>/_auth.db)")
	authSessionTTL := fs.Duration("auth-session-ttl", 12*time.Hour, "session cookie lifetime")
	agentExcerpts := fs.Bool("agent-api-excerpts", false, "include finding excerpt text in agent API receipts (default: redacted)")
	trustedProxy := fs.String("trusted-proxy", "", "comma-separated reverse-proxy IPs/CIDRs whose X-Forwarded-For is believed for the login rate limit (default: none; the peer address is used)")
	_ = fs.Parse(args)

	proxies, err := parseTrustedProxies(*trustedProxy)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gateway dashboard: --trusted-proxy: %v\n", err)
		return 2
	}

	// Fail-safe: refuse --scoped-access while any key would bypass scoping
	// (a plain/non-forced-command key still reaches every repo via git-shell).
	// This closes the migrate footgun - you can't silently run scoped mode with
	// bypass-able keys present.
	if err := scopedAccessGuard(*scopedAccess, *sshKeysPath); err != nil {
		fmt.Fprintf(os.Stderr, "gateway dashboard: REFUSING --scoped-access: %v\n", err)
		return 1
	}

	token := ""
	if *allowEdits {
		token = randToken()
	}

	// Record a build-update event when the binary on disk differs from the
	// SHA captured at the last start - gives operators a single place to see
	// "the dashboard's running code changed at <time>" without diving into the
	// systemd journal. First start writes the marker silently; same-SHA
	// restarts are no-ops.
	emitBuildUpdateEventIfChanged(*policyRoot)

	load := func(r *http.Request) gateway.ViewModel {
		f := filterFromQuery(r, *tail)
		vm := gateway.BuildView(gateway.ReadDecisionsBefore(*policyRoot, f.Before, *tail+1), f) // +1: read one past the display limit so BuildView.HasMore can detect an older page exists
		// Enrich rows with the newest active loop per repo, so the operator
		// can spot stuck PR loops in the feed and reset them inline (spec §6.2).
		loops := loadActiveLoopsByRepo(*policyRoot)
		if !*allowEdits {
			for _, l := range loops {
				l.ResetURL = "" // the reset route exists only with --allow-edits
			}
		}
		applyActiveLoops(&vm, loops)
		vm.CSRFToken = token
		applyNotifOff(&vm, *policyRoot)
		applyCommitLinks(&vm, newCommitLinker(*policyRoot))
		return vm
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", serveHome(*policyRoot, *sshKeysPath))
	mux.HandleFunc("/overview/body", serveOverview(*policyRoot, *sshKeysPath, true))
	mux.HandleFunc("/overview/checks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(overviewChecks(*policyRoot, *reposRoot, *sshKeysPath, r.Host, time.Now()))
	})
	mux.HandleFunc("/feed", func(w http.ResponseWriter, r *http.Request) {
		repo := ""
		if q := r.URL.Query().Get("repo"); validRepoName(q) {
			// Only a valid name reaches path joins; anything else means "no repo".
			repo = q
		}
		renderGwPage(w, load(r), policyRootNotice(*policyRoot), buildChrome("feed", repo, *policyRoot))
	})
	var feedCache feedRenderCache
	mux.HandleFunc("/feed/rows", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		name := "feed"
		if r.URL.Query().Get("before") != "" {
			name = "olderpage"
		}
		// The live feed polls every few seconds: reuse the last render while
		// nothing it is built from changed.
		key := ""
		if name == "feed" {
			key = feedFingerprint(*policyRoot, r.URL.RawQuery)
			if body, ok := feedCache.get(key, time.Now()); ok {
				_, _ = w.Write(body)
				return
			}
		}
		var buf bytes.Buffer
		if err := gwTmpl.ExecuteTemplate(&buf, name, load(r)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if key != "" {
			feedCache.put(key, buf.Bytes(), time.Now())
		}
		_, _ = w.Write(buf.Bytes())
	})
	mux.HandleFunc("/feed/export", feedExportHandler(*policyRoot))
	if *allowEdits {
		mux.HandleFunc("/feed/reset-loop", feedResetLoopHandler(*policyRoot, token))
	}
	mux.HandleFunc("/health", healthHandler(*policyRoot, *reposRoot, *sshKeysPath))
	mux.HandleFunc("/auto-pr", autoPRHandler(*policyRoot, *allowEdits, func() string { return token }))
	mux.HandleFunc("/auto-pr/config", autoPRSetupHandler(*policyRoot, *allowEdits, func() string { return token }))
	mux.HandleFunc("/auto-pr/retry", autoPRRetryHandler(*policyRoot, *allowEdits, func() string { return token }))
	mux.HandleFunc("/frames", serveGatewayFrames(*policyRoot))
	mux.HandleFunc("/events", serveGatewayEvents(*policyRoot))
	mux.HandleFunc("/overlaps", serveGatewayOverlaps(*policyRoot, *reposRoot))
	mux.HandleFunc("/settings", serveSettings(*policyRoot, *reposRoot, *authModeFlag, *allowEdits, token))
	mux.HandleFunc("/help", help.Handler())
	mux.HandleFunc("/static/htmx.min.js", serveHtmx)
	mux.HandleFunc("/static/gwshell.js", serveGwShellJS)
	mux.HandleFunc("/static/gw.css", serveGwCSS)
	mux.HandleFunc("/static/favicon.svg", serveFavicon)
	mux.HandleFunc("/favicon.ico", serveFavicon)

	// Agent API (REST + MCP). Verify is wired after the auth bootstrap below:
	// a nil store (--auth=off) leaves the agent API disabled (503), since
	// bearer tokens live in the auth DB.
	agentSvc := &agentapi.Service{
		PolicyRoot:     *policyRoot,
		ExposeExcerpts: *agentExcerpts,
		ReposRoot:      *reposRoot,
	}
	mux.Handle("/api/v1/", agentSvc.RESTHandler())
	mux.Handle("/mcp", agentSvc.MCPHandler())

	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/stats" {
			http.NotFound(w, r)
			return
		}
		serveStats(w, r, *policyRoot, *allowEdits, token)
	})

	mux.HandleFunc("/reports", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/reports" {
			http.NotFound(w, r)
			return
		}
		serveReports(w, r, *policyRoot)
	})
	mux.HandleFunc("/reports/run", func(w http.ResponseWriter, r *http.Request) {
		serveReportRun(w, r, agentSvc)
	})

	var sshKeys *sshKeyHandlers
	if *sshKeysPath != "" {
		selfExe, _ := os.Executable()
		sshKeys = &sshKeyHandlers{
			keysPath:   *sshKeysPath,
			token:      token,
			scoped:     *scopedAccess,
			exe:        selfExe,
			policyRoot: *policyRoot,
			reposRoot:  *reposRoot,
			kexStatus: func() gateway.SSHKexStatus {
				return gateway.ReadGateKexStatus(publicSSHPort(), 500*time.Millisecond)
			},
		}
		mux.HandleFunc("/ssh-keys", func(w http.ResponseWriter, r *http.Request) {
			sshKeys.list(w, r, *allowEdits, *policyRoot)
		})
	}
	mux.HandleFunc("/repos", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos" {
			http.NotFound(w, r)
			return
		}
		archived := r.URL.Query().Get("archived")
		if !validRepoName(archived) {
			archived = "" // ignore anything that isn't a real repo name (no injected text)
		}
		renderReposHTTP(w, r, reposPageOpts{
			AllowEdits:     *allowEdits,
			CSRFToken:      token,
			PolicyRoot:     *policyRoot,
			ReposRoot:      *reposRoot,
			Repo:           selectedRepo(r, *policyRoot),
			Chrome:         buildChrome("repos", selectedRepo(r, *policyRoot), *policyRoot),
			ArchivedNotice: archived,
		})
	})
	mux.HandleFunc("/policy", func(w http.ResponseWriter, r *http.Request) {
		repos := listGatewayRepos(*policyRoot)
		repo := ""
		if q := r.URL.Query().Get("repo"); validRepoName(q) {
			// Only a valid name reaches path joins; anything else means "no repo".
			repo = q
		}
		if repo == "" && len(repos) > 0 {
			repo = repos[0]
		}
		justRegistered := ""
		if r.URL.Query().Get("registered") == "1" {
			justRegistered = repo
		}
		fp, _ := gateway.LoadFramePolicy(*policyRoot, repo)
		vm := buildPolicyView(*policyRoot, repo, fp.Enabled)
		authoring := template.HTML("")
		notifRail := template.HTML("")
		if repo != "" {
			lp, _ := gateway.LoadLinterPolicy(*policyRoot, repo)
			authoring = template.HTML(renderAuthoringSection(repo, lp, *allowEdits))
			// Notification rail config moved to Auto-PR · Setup. Leave a pointer
			// here so operators who land on /policy looking for it find the door.
			notifRail = template.HTML(fmt.Sprintf(
				`<section class="frame"><h3 class="gw-section-head">Notification rail · moved</h3>`+
					`<p class="sub">Auto-PR (PR comment + webhook) configuration moved to its own page so it can grow without crowding policy.</p>`+
					`<p><a href="/auto-pr/config?repo=%s" style="color:var(--gw-accent)">→ Configure notification rail for <code>%s</code> on Auto-PR · Setup</a></p>`+
					`</section>`,
				html.EscapeString(repo), html.EscapeString(repo),
			))
		}
		scanRec := loadScanRec(*policyRoot, repo)
		var nextPush *nextPushView
		var scanRecAfter *gateway.PreviewResult
		if *reposRoot != "" {
			nextPush = pendingNextPush(repo, scanRec != nil)
		}
		renderPolicyHTTP(w, vm, policyPageOpts{AllowEdits: *allowEdits, CSRFToken: token, Repos: repos, ActiveTab: r.URL.Query().Get("tab"), Authoring: authoring, NotifRail: notifRail, Notice: policyRootNotice(*policyRoot), Chrome: buildChrome("policy", repo, *policyRoot), ScanRec: scanRec, Archived: gateway.ListArchivedRepos(*policyRoot), PolicyRoot: *policyRoot, JustRegistered: justRegistered, NextPush: nextPush, ScanRecAfter: scanRecAfter})
	})
	mux.HandleFunc("/policy/preview/next", previewHandlers{policyRoot: *policyRoot, reposRoot: *reposRoot, token: token, allowEdits: *allowEdits}.previewNext)
	if *allowEdits {
		ph := policyHandlers{policyRoot: *policyRoot, token: token, reposRoot: *reposRoot}
		mux.HandleFunc("/policy/severity", ph.severity)
		mux.HandleFunc("/policy/repo", ph.repo)
		mux.HandleFunc("/policy/frames/toggle", ph.toggleFrame)
		mux.HandleFunc("/policy/kits/apply", ph.applyKit)
		pv := previewHandlers{policyRoot: *policyRoot, reposRoot: *reposRoot, token: token, allowEdits: true}
		mux.HandleFunc("/policy/kits/preview", pv.kitConfirm)
		mux.HandleFunc("/policy/kits/preview-new", pv.newFramesConfirm)
		mux.HandleFunc("/policy/kits/add-new", ph.addNewKitFrames)
		mux.HandleFunc("/policy/kits/dismiss-new", ph.dismissNewKitFrames)
		mux.HandleFunc("/policy/repo/scan-preview", pv.scanConfirm)
		mux.HandleFunc("/policy/preview/whitelist", pv.whitelistThis)
		mux.HandleFunc("/policy/kits/clear", ph.clearKit)
		mux.HandleFunc("/policy/kits/new-form", ph.userKitForm)
		mux.HandleFunc("/policy/kits/create", ph.createUserKit)
		mux.HandleFunc("/policy/kits/delete", ph.deleteUserKitHandler)
		mux.HandleFunc("/policy/userkits/clear", ph.clearCustomKit)
		mux.HandleFunc("/policy/category/clear", ph.clearCategory)
		ah := authoringHandlers{policyRoot: *policyRoot, token: token, reposRoot: *reposRoot}
		mux.HandleFunc("/policy/check/preview", ah.preview)
		mux.HandleFunc("/policy/check/add", ah.add)
		mux.HandleFunc("/policy/check/delete", ah.delete)
		mux.HandleFunc("/policy/check/severity", ah.severity)
		mux.HandleFunc("/policy/check/enabled", ah.enabled)
		wh := whitelistHandlers{policyRoot: *policyRoot, token: token}
		mux.HandleFunc("/policy/whitelist/add", wh.add)
		mux.HandleFunc("/policy/whitelist/remove", wh.remove)
		selfExe, _ := os.Executable()
		rl := repoLifecycleHandlers{
			policyRoot: *policyRoot,
			reposRoot:  *reposRoot,
			selfExe:    selfExe,
			token:      token,
		}
		mux.HandleFunc("/policy/repo/add", rl.add)
		mux.HandleFunc("/policy/repo/archive", rl.archive)
		mux.HandleFunc("/policy/repo/observe", rl.observe)
		mux.HandleFunc("/policy/repo/restore", rl.restore)
		mux.HandleFunc("/policy/repo/delete", rl.delete)
		mux.HandleFunc("/policy/repo/settings", rl.settings)
		mux.HandleFunc("/policy/repo/groups", rl.groups)
		mux.HandleFunc("/policy/repo/scan-apply", rl.scanApply)
		mux.HandleFunc("/policy/repo/scan-dismiss", rl.scanDismiss)
		mux.HandleFunc("/policy/repo/scan-rescan", rl.scanRescan)
		mux.HandleFunc("/policy/repo/credential", rl.credential)
		mux.HandleFunc("/policy/repo/repair", rl.repair)

		te := timeEstimatesHandlers{policyRoot: *policyRoot, token: token}
		mux.HandleFunc("/policy/repo/time-estimates", te.update)

		wl := webLinksHandlers{policyRoot: *policyRoot, token: token}
		mux.HandleFunc("/settings/weblinks", wl.save)

		nh := notifRailHandlers{policyRoot: *policyRoot, token: token}
		mux.HandleFunc("/policy/notification/save", nh.save)
		mux.HandleFunc("/policy/notification/generate-secret", nh.generateSecret)

		if sshKeys != nil {
			mux.HandleFunc("/ssh-keys/add", sshKeys.add)
			mux.HandleFunc("/ssh-keys/delete", sshKeys.delete)
			mux.HandleFunc("/ssh-keys/grant", sshKeys.grant)
			mux.HandleFunc("/ssh-keys/revoke", sshKeys.revoke)
		}
	}

	// --- auth bootstrap ---
	var handler http.Handler = mux
	var authStore *auth.Store // captured at outer scope so maintenance loop can use it as SessionSweeper
	mode := authMode(*authModeFlag)
	if mode != authModeSetupToken && mode != authModeOff {
		fmt.Fprintf(os.Stderr, "gateway dashboard: --auth must be 'setup-token' or 'off', got %q\n", *authModeFlag)
		return 2
	}
	authEnabledForChrome = (mode == authModeSetupToken)
	if mode == authModeSetupToken {
		dbPath := *authDBPath
		if dbPath == "" {
			dbPath = filepath.Join(*policyRoot, "_auth.db")
		}
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "gateway dashboard: auth-db dir: %v\n", err)
			return 2
		}
		store, err := auth.Open(dbPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gateway dashboard: open auth DB: %v\n", err)
			return 2
		}
		defer store.Close()
		authStore = store
		agentSvc.Verify = store.VerifyAPIToken
		_ = store.SweepExpiredSessions()
		count, err := store.UserCount()
		if err != nil {
			fmt.Fprintf(os.Stderr, "gateway dashboard: auth user count: %v\n", err)
			return 2
		}
		if count == 0 {
			tok, fresh, err := auth.EnsureSetupToken(*policyRoot)
			if err != nil {
				fmt.Fprintf(os.Stderr, "gateway dashboard: setup token: %v\n", err)
				return 2
			}
			marker := "first-run"
			if !fresh {
				marker = "still-pending"
			}
			fmt.Printf("[nbg-setup] %s setup token: %s, visit /setup to claim\n", marker, tok)
		}
		ah := &authHandlers{
			store:          store,
			policyRoot:     *policyRoot,
			sessionTTL:     *authSessionTTL,
			mode:           mode,
			csrfToken:      token,
			rateLimitHits:  map[string][]time.Time{},
			trustedProxies: proxies,
		}
		mux.HandleFunc("/login", ah.login)
		mux.HandleFunc("/logout", ah.logout)
		mux.HandleFunc("/setup", ah.setup)
		handler = ah.Middleware(mux)
	}

	if notice := policyRootNotice(*policyRoot); notice != "" {
		fmt.Fprintf(os.Stderr, "\n!! gateway dashboard config warning !!\n!! %s\n!! serving an empty view until this is resolved.\n\n", notice)
	}

	// Repair frame allowlists poisoned by the old "Apply recommended" path,
	// which wrote kit names into the frame-ID list. Those match nothing, and a
	// list of only kit names left the repo with no frames running at all, so a
	// warning would leave affected repos ungated until someone read it. Runs
	// before anything serves; a failure is reported, not fatal.
	if repaired, rerr := RepairFrameAllowlists(*policyRoot); rerr != nil {
		fmt.Fprintf(os.Stderr, "gateway dashboard: frame allowlist repair: %v\n", rerr)
	} else {
		for _, r := range repaired {
			fmt.Printf("  [repair] expanded kit names in frame allowlist: %s\n", r)
		}
	}

	// Maintenance loop - periodic git gc per bare repo. Disabled if no
	// reposRoot configured (preview/admin-only deployments). Config in
	// <policy-root>/gateway.toml [maintenance]; defaults to enabled + 168h.
	maintCfg, err := maintenance.Load(filepath.Join(*policyRoot, "gateway.toml"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gateway dashboard: maintenance config: %v\n", err)
		return 2
	}
	if *reposRoot != "" && maintCfg.Enabled {
		var sessionSweeper maintenance.SessionSweeper
		if authStore != nil {
			sessionSweeper = authStore
		}
		gwCfg, err := gateway.LoadGatewayConfig(*policyRoot)
		if err != nil {
			fmt.Printf("  [gateway] config: %v (using defaults)\n", err)
		}
		runner := maintenance.NewRunnerWithTasks(
			maintCfg, *reposRoot, *policyRoot, gateway.ResolveScanTmpDir(gwCfg.ScanTmpDir, *reposRoot),
			maintenance.ShellGC{},
			sessionSweeper,
			maintenanceEventSink{policyRoot: *policyRoot},
			maintenance.RealClock{},
		)
		go runner.Run(context.Background())
		fmt.Printf("  maintenance: gc + sessions + tmp + deadletter every %s\n", maintCfg.Interval)
		setMaintenanceStatusProvider(runner.Status)
	}

	// Notification rail: drain queued PR-comment + webhook deliveries. The
	// pre-receive hook enqueues on every rejected push; this loop delivers them.
	startNotificationDaemon(context.Background(), *policyRoot)
	fmt.Println(notifDaemonStartLine())

	if *reposRoot != "" {
		go warmPreviews(context.Background(), *policyRoot, *reposRoot, 30*time.Second)
	}

	bind := fmt.Sprintf("%s:%d", *addr, *port)
	fmt.Printf("nimblegate gateway dashboard: http://%s  (Ctrl-C to stop)\n", bind)
	fmt.Printf("  reading decisions from %s/*/audit.log\n", *policyRoot)
	printDashboardAccess(*addr, *port)
	err = newDashboardServer(bind, handler).ListenAndServe()
	fmt.Fprintf(os.Stderr, "gateway dashboard: %v\n", err)
	return 2
}

// printDashboardAccess spells out how to reach the dashboard from where the
// operator actually is. The dashboard is an admin surface, so the default
// loopback bind is deliberately not reachable from other machines - rather
// than leave a remote installer staring at an empty browser, print the on-host
// URL, the SSH-tunnel command (pinned to 127.0.0.1, since the dashboard is
// published on IPv4 and `localhost` may resolve to ::1 first and connect to
// nothing), and the deliberate LAN-exposure opt-in.
func printDashboardAccess(addr string, port int) {
	switch addr {
	case "127.0.0.1", "localhost", "::1":
		host := primaryIPv4()
		if host == "" {
			host = "<this-host>"
		}
		fmt.Printf("  reach it:\n")
		fmt.Printf("    - on this host:            http://localhost:%d\n", port)
		fmt.Printf("    - from another machine:    ssh -L %d:127.0.0.1:%d <user>@%s   then open http://localhost:%d\n", port, port, host, port)
		fmt.Printf("                               (use 127.0.0.1, not localhost - the dashboard is published on IPv4)\n")
		fmt.Printf("    - expose on a trusted LAN: set NIMBLEGATE_DASHBOARD_HOST=0.0.0.0 (admin surface - for the public internet use `nimblegate gateway tls-setup` instead)\n")
	default:
		fmt.Printf("  reachable on all interfaces at :%d - this is an admin surface; keep it on a trusted network or behind a reverse proxy with auth (`nimblegate gateway tls-setup`).\n", port)
		fmt.Printf("    (containerized? reach it via the host's published port from compose.yaml, not the container IP.)\n")
	}
}

// primaryIPv4 returns this host's first non-loopback IPv4 address, or "" if
// none is found. Used only to pre-fill the SSH-tunnel hint above - never to bind.
func primaryIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.IsLoopback() {
				continue
			}
			if v4 := ipnet.IP.To4(); v4 != nil {
				return v4.String()
			}
		}
	}
	return ""
}

// maintenanceEventSink adapts gateway.AppendEvent to the maintenance.EventSink
// interface so the loop records into the existing JSONL log without the
// maintenance package having to know about the gateway package.
type maintenanceEventSink struct{ policyRoot string }

func (m maintenanceEventSink) Append(name string, payload map[string]any) {
	_ = gateway.AppendEvent(m.policyRoot, gateway.Event{
		Event:   name,
		Payload: payload,
		OK:      true,
	})
}

// maintenanceStatusProvider lets /health read the current Runner status
// without forming a hard dependency. Set once at daemon startup.
var (
	maintenanceStatusMu sync.RWMutex
	maintenanceStatusFn func() maintenance.Status
)

func setMaintenanceStatusProvider(fn func() maintenance.Status) {
	maintenanceStatusMu.Lock()
	defer maintenanceStatusMu.Unlock()
	maintenanceStatusFn = fn
}

func getMaintenanceStatus() (maintenance.Status, bool) {
	maintenanceStatusMu.RLock()
	defer maintenanceStatusMu.RUnlock()
	if maintenanceStatusFn == nil {
		return maintenance.Status{}, false
	}
	return maintenanceStatusFn(), true
}
