// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nimblegate/internal/gateway"
	"nimblegate/internal/gateway/analytics"
	"nimblegate/internal/version"
)

// The Overview (home view, "/") shows the whole gateway on one screen and
// links each item to the page where it is acted on. It only reads data the
// other pages already keep, and only the cheap way: audit log tails, one small
// JSON file per repo, the analytics DB. The doctor checks load after the page
// (/overview/checks) so the page never waits on them.

type ovTile struct {
	Class, Label, Value, Sub, Href string
}

type ovPill struct {
	Text, Class string
}

type ovRepo struct {
	Name   string
	lastAt time.Time
	Relay  ovPill
	Token  ovPill
	Mode   ovPill
}

type ovPush struct {
	Ago, Repo, Branch string
	Pill              ovPill
	Suppressed        int
	Commit            gateway.RefDisplay // first pushed commit; URL empty when no upstream page can be worked out
}

type ovLoop struct {
	Repo               string
	PR, Attempt, Max   int
	Exhausted, Waiting bool
}

type ovHBar struct {
	Label string
	Pct   float64
	N     int
}

type ovMeter struct {
	Class, Value string
	Pct          float64
}

type overviewData struct {
	Notice     string
	NoRepos    bool
	Attention  []string
	Today      ovTile
	Relay      ovTile
	Repos      []ovRepo // the ovRepoN most recently pushed
	RepoTotal  int
	Recent     []ovPush
	Columns    *ovColumns
	TopFrames  []ovHBar
	MostBlock  string
	MostBlockN int
	Heat       *ovHeat
	ChartErr   string
	Loops      []ovLoop
	Disk       *ovMeter
	Version    string
	Keys       string
	Maint      string
}

const (
	ovRecentN   = 5
	ovRepoN     = 5
	ovDays      = 14
	ovHeatWeeks = 4
	ovTopFrames = 6
)

func collectOverview(policyRoot, keysPath string, now time.Time) overviewData {
	d := overviewData{Notice: policyRootNotice(policyRoot), Version: version.Resolved()}
	repos := listGatewayRepos(policyRoot)
	d.NoRepos = len(repos) == 0

	recs := gateway.ReadDecisions(policyRoot, ovRecentN)
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].Time.After(recs[j].Time) })
	last := map[string]gateway.AuditRecord{}
	for _, r := range recs {
		if _, ok := last[r.Repo]; !ok {
			last[r.Repo] = r
		}
	}
	linker := newCommitLinker(policyRoot)
	for i, r := range recs {
		if i == ovRecentN {
			break
		}
		p := ovPush{
			Ago: formatAgo(now.Sub(r.Time)), Repo: r.Repo, Branch: ovBranch(r),
			Pill: ovDecisionPill(r), Suppressed: len(r.Suppressed),
		}
		for _, u := range r.RefUpdates {
			if !u.IsDelete() && len(u.NewRev) >= 7 {
				p.Commit = gateway.RefDisplay{Name: u.Name, ShortSHA: u.NewRev[:7], SHA: u.NewRev, URL: linker.URL(r.Repo, u.NewRev)}
				break
			}
		}
		d.Recent = append(d.Recent, p)
	}

	delivering, withUpstream := 0, 0
	for _, name := range repos {
		row := ovRepo{Name: name}
		if r, ok := last[name]; ok {
			row.lastAt = r.Time
		}
		row.Mode = ovPill{"enforce", "gw-pill-plain"}
		row.Relay = ovPill{"no upstream", "gw-pill-off"}
		if p, err := (gateway.FilePolicyStore{Root: policyRoot}).Load(name); err == nil {
			switch {
			case !p.Enabled:
				row.Mode = ovPill{"off", "gw-pill-off"}
			case p.Observe:
				row.Mode = ovPill{"observe", "gw-pill-warn"}
			}
			if p.UpstreamURL != "" {
				withUpstream++
				rs, have := gateway.ReadRelayStatus(policyRoot, name)
				switch {
				case !have:
					row.Relay = ovPill{"not checked yet", "gw-pill-plain"}
				case rs.OK:
					row.Relay = ovPill{"ok", "gw-pill-ok"}
					delivering++
				default:
					row.Relay = ovPill{"failing", "gw-pill-block"}
					msg := name + ": relay to the upstream is failing"
					if !rs.LastSuccess.IsZero() {
						msg += ", last delivered " + formatAgo(now.Sub(rs.LastSuccess))
					}
					if rs.Error != "" {
						msg += " (" + ovClip(rs.Error, 160) + ")"
					}
					d.Attention = append(d.Attention, msg)
				}
			}
		}
		row.Token = ovPill{"none", "gw-pill-off"}
		if fileExists(filepath.Join(policyRoot, name, "credential")) {
			row.Token = ovPill{"standard", "gw-pill-plain"}
			if gateway.CredentialHeldByRelay(policyRoot, name, gateway.RelaySocketPath()) {
				row.Token = ovPill{"hardened", "gw-pill-info"}
			}
		}
		d.Repos = append(d.Repos, row)

		for _, l := range readActiveLoops(filepath.Join(policyRoot, name, "pr-comment-state"), name) {
			d.Loops = append(d.Loops, ovLoop{Repo: l.Repo, PR: l.PRNumber, Attempt: l.AttemptCount, Max: l.MaxAttempts, Exhausted: l.Exhausted})
		}
	}
	sort.SliceStable(d.Loops, func(i, j int) bool { return d.Loops[i].Attempt > d.Loops[j].Attempt })
	d.RepoTotal = len(d.Repos)
	sort.SliceStable(d.Repos, func(i, j int) bool { return d.Repos[i].lastAt.After(d.Repos[j].lastAt) })
	if len(d.Repos) > ovRepoN {
		d.Repos = d.Repos[:ovRepoN]
	}

	d.Relay = ovTile{Label: "Relay", Href: "/repos", Value: fmt.Sprintf("%d / %d", delivering, withUpstream), Sub: "repos delivering upstream"}
	switch {
	case withUpstream == 0:
		d.Relay.Value, d.Relay.Sub = "-", "no repo has an upstream"
	case len(d.Attention) > 0:
		d.Relay.Class = "gw-tile-block"
	case delivering == withUpstream:
		d.Relay.Class = "gw-tile-ok"
	}

	if free, total, ok := freeSpaceNear(policyRoot); ok && total > 0 {
		used := total - free
		m := &ovMeter{Pct: float64(used) * 100 / float64(total)}
		m.Value = fmt.Sprintf("%.0f%% · %s of %s", m.Pct, formatBytes(used), formatBytes(total))
		if spaceStatus(free, total) == "warn" {
			m.Class = "gw-meter-crit"
			d.Attention = append(d.Attention, "disk: only "+formatBytes(free)+" free on the gateway")
		}
		d.Disk = m
	}
	if st, ok := getMaintenanceStatus(); ok && !st.LastSweepAt.IsZero() {
		d.Maint = "maintenance ran " + formatAgo(now.Sub(st.LastSweepAt))
	}
	if keysPath == "" {
		keysPath = defaultAuthorizedKeysPath()
	}
	if keys, err := (&sshKeyHandlers{keysPath: keysPath}).listKeys(); err == nil {
		d.Keys = fmt.Sprintf("%d %s", len(keys), plural(len(keys), "SSH key", "SSH keys"))
	}

	d.Today = ovTile{Label: "Pushes today", Href: "/feed", Value: "0", Sub: "none yet today"}
	if d.Notice == "" {
		ovCharts(&d, policyRoot, now)
	}
	return d
}

// ovCharts fills the counts over time from the analytics DB, after catching it
// up with new audit lines the way the Stats page does.
func ovCharts(d *overviewData, policyRoot string, now time.Time) {
	db, err := analytics.Open(analyticsDBPath(policyRoot))
	if err != nil {
		d.ChartErr = "open analytics db: " + err.Error()
		return
	}
	defer db.Close()
	if _, err := analytics.Ingest(db, policyRoot); err != nil {
		d.ChartErr = "couldn't refresh (showing existing data): " + err.Error()
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	heatStart := midnight.AddDate(0, 0, -(ovHeatWeeks*7 - 1))
	pts, err := analytics.PushTimes(db, analytics.StatsQuery{Since: heatStart})
	if err != nil {
		d.ChartErr = "read push times: " + err.Error()
		return
	}
	acc, rej := make([]int, ovDays), make([]int, ovDays)
	var heat [7][24]int
	for _, p := range pts {
		t := p.Time.In(now.Location())
		heat[(int(t.Weekday())+6)%7][t.Hour()]++
		day := int(math.Round(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location()).Sub(midnight).Hours()/24)) + ovDays - 1
		if day < 0 || day >= ovDays {
			continue
		}
		if p.Accept {
			acc[day]++
		} else {
			rej[day]++
		}
	}
	if a, r := acc[ovDays-1], rej[ovDays-1]; a+r > 0 {
		d.Today.Value = fmt.Sprint(a + r)
		d.Today.Sub = fmt.Sprintf("%d accepted, %d rejected", a, r)
		d.Today.Class = "gw-tile-ok"
	}
	if len(pts) > 0 {
		labels := make([]string, ovDays)
		for i := range labels {
			labels[i] = midnight.AddDate(0, 0, i-ovDays+1).Format("Jan 2")
		}
		d.Columns = buildColumns(labels, acc, rej)
		d.Heat = buildHeat(heat)
	}
	if pb, err := analytics.PreventedBreakdown(db, analytics.StatsQuery{Since: now.AddDate(0, 0, -30)}); err == nil {
		for _, p := range pb {
			if p.Rejected > d.MostBlockN || (p.Rejected == d.MostBlockN && p.Rejected > 0 && p.FrameID < d.MostBlock) {
				d.MostBlock, d.MostBlockN = p.FrameID, p.Rejected
			}
		}
	}
	st, err := analytics.Stats(db, analytics.StatsQuery{Since: now.AddDate(0, 0, -30)})
	if err != nil {
		return
	}
	byFrame := map[string]int{}
	var order []string
	for _, f := range st.TopFrames {
		if _, ok := byFrame[f.FrameID]; !ok {
			order = append(order, f.FrameID)
		}
		byFrame[f.FrameID] += f.Count
	}
	sort.SliceStable(order, func(i, j int) bool { return byFrame[order[i]] > byFrame[order[j]] })
	if len(order) > ovTopFrames {
		order = order[:ovTopFrames]
	}
	for _, f := range order {
		d.TopFrames = append(d.TopFrames, ovHBar{Label: f, N: byFrame[f], Pct: float64(byFrame[f]) * 85 / float64(byFrame[order[0]])})
	}
}

func ovDecisionPill(r gateway.AuditRecord) ovPill {
	block, warn := 0, 0
	for _, f := range r.Findings {
		switch f.Severity {
		case "BLOCK", "ERROR":
			block++
		case "WARN":
			warn++
		}
	}
	switch {
	case r.Observed:
		return ovPill{"observed", "gw-pill-warn"}
	case !r.Accept && block > 0:
		return ovPill{fmt.Sprintf("BLOCK %d", block), "gw-pill-block"}
	case !r.Accept:
		return ovPill{"reject", "gw-pill-block"}
	case warn > 0:
		return ovPill{fmt.Sprintf("WARN %d", warn), "gw-pill-warn"}
	}
	return ovPill{"accept", "gw-pill-ok"}
}

func ovBranch(r gateway.AuditRecord) string {
	ref := ""
	if len(r.RefUpdates) > 0 {
		ref = r.RefUpdates[0].Name
	} else if len(r.Refs) > 0 {
		ref = r.Refs[0]
	}
	ref = strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/tags/")
	if n := len(r.RefUpdates) + len(r.Refs); len(r.RefUpdates) > 1 || (len(r.RefUpdates) == 0 && n > 1) {
		ref += " +more"
	}
	return ref
}

func ovClip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// The doctor result is kept for a short while: the page refreshes every
// minute and the checks change far less often than that.
var ovChecksCache struct {
	sync.Mutex
	at   time.Time
	html []byte
}

const ovChecksTTL = 2 * time.Minute

type ovChecksData struct {
	Checks, Service ovTile
}

func overviewChecks(policyRoot, reposRoot, keysPath, host string, now time.Time) []byte {
	ovChecksCache.Lock()
	defer ovChecksCache.Unlock()
	if ovChecksCache.html != nil && now.Sub(ovChecksCache.at) < ovChecksTTL {
		return ovChecksCache.html
	}
	if keysPath == "" {
		keysPath = defaultAuthorizedKeysPath()
	}
	rep := gateway.RunDoctor(gateway.DoctorConfig{
		PolicyRoot: policyRoot, ReposRoot: reposRoot, AuthorizedKeysPath: keysPath,
		Host: hostNoPort(host), Version: version.Resolved(), Offline: true, PushPort: publicSSHPort(),
	})
	warn, fail := 0, 0
	for _, c := range rep.Checks {
		switch c.Status {
		case gateway.DoctorWarn:
			warn++
		case gateway.DoctorFail:
			fail++
		}
	}
	v := ovChecksData{Checks: ovTile{Label: "Checks", Href: "/health?tab=diagnostics", Value: "all ok", Sub: "gateway doctor", Class: "gw-tile-ok"}}
	switch {
	case fail > 0:
		v.Checks.Value, v.Checks.Class = fmt.Sprintf("%d failing", fail), "gw-tile-block"
		v.Checks.Sub = fmt.Sprintf("gateway doctor, %d warn", warn)
	case warn > 0:
		v.Checks.Value, v.Checks.Class = fmt.Sprintf("%d warn", warn), "gw-tile-warn"
		v.Checks.Sub = "gateway doctor, 0 failing"
	}

	hardened := false
	for _, name := range listGatewayRepos(policyRoot) {
		if fileExists(filepath.Join(policyRoot, name, "credential")) && gateway.CredentialHeldByRelay(policyRoot, name, gateway.RelaySocketPath()) {
			hardened = true
			break
		}
	}
	v.Service = ovTile{Label: "Relay service", Href: "/settings", Value: "not in use", Sub: "no hardened tokens"}
	switch {
	case gateway.RelayPing(gateway.RelaySocketPath()) == nil:
		v.Service.Value, v.Service.Class, v.Service.Sub = "running", "gw-tile-ok", "holds hardened tokens"
		if !hardened {
			v.Service.Sub = "no repo uses it yet"
		}
	case hardened:
		v.Service.Value, v.Service.Class, v.Service.Sub = "not responding", "gw-tile-block", "hardened repos cannot relay"
	}

	var buf bytes.Buffer
	if err := overviewTmpl.ExecuteTemplate(&buf, "checks", v); err != nil {
		return []byte(template.HTMLEscapeString(err.Error()))
	}
	ovChecksCache.at, ovChecksCache.html = now, buf.Bytes()
	return ovChecksCache.html
}

// serveHome serves the Overview at "/". The Feed lived there before 0.9.0, so
// an old link with a query (?repo=, ?rejects=) goes to the Feed instead.
func serveHome(policyRoot, keysPath string) http.HandlerFunc {
	overview := serveOverview(policyRoot, keysPath, false)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.URL.RawQuery != "" {
			http.Redirect(w, r, "/feed?"+r.URL.RawQuery, http.StatusMovedPermanently)
			return
		}
		overview(w, r)
	}
}

func serveOverview(policyRoot, keysPath string, body bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d := collectOverview(policyRoot, keysPath, time.Now())
		var buf bytes.Buffer
		if err := overviewTmpl.ExecuteTemplate(&buf, "body", d); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if body {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(buf.Bytes())
			return
		}
		var page bytes.Buffer
		if err := overviewTmpl.ExecuteTemplate(&page, "page", template.HTML(buf.String())); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		renderGwShell(w, gwLayout{Title: "Overview", Chrome: buildChrome("overview", "", policyRoot), Content: template.HTML(page.String()), V2: true})
	}
}

var overviewTmpl = template.Must(template.New("overview").Parse(`
{{define "page"}}<div class="gw-ov-head"><h1>Overview</h1><span class="gw-spacer"></span><time class="gw-clock" data-gw-clock></time></div>
<p class="gw-pagedesc">Everything the gateway is doing, on one screen. Each item links to the page where you act on it.</p>
<div id="gw-ov" hx-get="/overview/body" hx-trigger="every 60s" hx-swap="innerHTML">{{.}}</div>{{end}}

{{define "tile"}}<a class="gw-tile {{.Class}}" href="{{.Href}}"><span class="gw-tile-label">{{.Label}}</span><span class="gw-tile-value">{{.Value}}</span><span class="gw-tile-sub">{{.Sub}}</span></a>{{end}}

{{define "pill"}}<span class="gw-pill {{.Class}}">{{.Text}}</span>{{end}}

{{define "checks"}}{{template "tile" .Checks}}{{template "tile" .Service}}{{end}}

{{define "body"}}{{if .Notice}}<div class="gw-callout gw-callout-block"><div class="gw-grow">{{.Notice}}</div></div>{{end}}
{{if .Attention}}<div class="gw-callout gw-callout-warn gw-ov-gap"><div class="gw-grow"><b>{{len .Attention}} thing{{if gt (len .Attention) 1}}s need{{else}} needs{{end}} attention.</b>{{range .Attention}}<div class="gw-muted">{{.}}</div>{{end}}</div><a class="gw-btn gw-btn-sm" href="/health">Open Health</a></div>{{end}}
<div class="gw-tiles gw-ov-gap">{{template "tile" .Today}}{{template "tile" .Relay}}<span class="gw-ov-checks" hx-get="/overview/checks" hx-trigger="load" hx-swap="outerHTML"><span class="gw-tile"><span class="gw-tile-label">Checks</span><span class="gw-tile-value gw-faint">...</span><span class="gw-tile-sub">gateway doctor</span></span><span class="gw-tile"><span class="gw-tile-label">Relay service</span><span class="gw-tile-value gw-faint">...</span><span class="gw-tile-sub">checking</span></span></span></div>
{{if .NoRepos}}<div class="gw-empty gw-ov-gap"><b>No repos yet.</b><br>Add an SSH key and a repo, then push from your dev machine.<div class="gw-btn-row gw-ov-center"><a class="gw-btn gw-btn-primary" href="/repos">Add repo</a><a class="gw-btn" href="/ssh-keys">SSH keys</a></div></div>{{else}}
<div class="gw-grid-2 gw-ov-split gw-ov-gap">
<div class="gw-panel"><div class="gw-panel-head"><h2>Repos</h2><span class="gw-muted">{{if gt .RepoTotal (len .Repos)}}{{len .Repos}} of {{.RepoTotal}}, most recently pushed{{else}}{{.RepoTotal}}{{end}}</span><span class="gw-spacer"></span><a href="/repos">All repos</a></div>
<table class="gw-table"><thead><tr><th>Repo</th><th>Relay</th><th>Token</th><th>Mode</th></tr></thead><tbody>
{{range .Repos}}<tr><td class="gw-name"><a href="/feed?repo={{.Name}}">{{.Name}}</a></td><td>{{template "pill" .Relay}}</td><td>{{template "pill" .Token}}</td><td>{{template "pill" .Mode}}</td></tr>
{{end}}</tbody></table></div>
<div class="gw-panel"><div class="gw-panel-head"><h2>Recent pushes</h2><span class="gw-spacer"></span><a href="/feed">Feed</a></div>
<div class="gw-panel-body gw-ov-list">{{if .Recent}}<ul class="gw-activity gw-recent">{{range .Recent}}<li><span class="gw-activity-when">{{.Ago}}</span><span class="gw-activity-what"><b>{{.Repo}}</b> <span class="gw-muted">{{.Branch}}</span>{{if .Suppressed}} <span class="gw-tag">{{.Suppressed}} suppressed</span>{{end}}</span>{{with .Commit}}{{if .ShortSHA}}{{if .URL}}<a class="gw-tag gw-sha gw-activity-sha" href="{{.URL}}" target="_blank" rel="noopener" title="open commit {{.SHA}} upstream">{{.ShortSHA}}</a>{{else}}<span class="gw-tag gw-sha gw-activity-sha" data-copy="{{.SHA}}" title="commit {{.SHA}} - click to copy">{{.ShortSHA}}</span>{{end}}{{else}}<span></span>{{end}}{{else}}<span></span>{{end}}<span class="gw-recent-d">{{template "pill" .Pill}}</span></li>{{end}}</ul>{{else}}<p class="gw-muted">No pushes recorded yet.</p>{{end}}</div></div>
</div>
{{if .ChartErr}}<div class="gw-callout gw-callout-warn gw-ov-gap"><div class="gw-grow">Charts: {{.ChartErr}}</div></div>{{end}}
<div class="gw-grid-2 gw-ov-gap">
<div class="gw-panel"><div class="gw-panel-head"><h2>Pushes per day</h2><span class="gw-spacer"></span><span class="gw-muted">last 14 days</span></div><div class="gw-panel-body">{{with .Columns}}{{template "columns" .}}{{else}}<p class="gw-muted">No pushes in the last 4 weeks.</p>{{end}}</div></div>
<div class="gw-panel"><div class="gw-panel-head"><h2>Top frames by findings</h2><span class="gw-spacer"></span><span class="gw-muted">last 30 days</span></div><div class="gw-panel-body">{{if .MostBlock}}<p class="gw-ov-note">Most blocked: <code>{{.MostBlock}}</code>, {{.MostBlockN}} blocking finding{{if ne .MostBlockN 1}}s{{end}} on rejected pushes</p>{{end}}{{if .TopFrames}}<div class="gw-hbars">{{range .TopFrames}}<div class="gw-hbar" title="{{.Label}}: {{.N}} findings"><span class="gw-hbar-label">{{.Label}}</span><span class="gw-hbar-lane"><span class="gw-hbar-bar" style="width:{{printf "%.1f" .Pct}}%"></span><span class="gw-hbar-n">{{.N}}</span></span></div>{{end}}</div><p class="gw-ov-more"><a href="/stats">Stats</a></p>{{else}}<p class="gw-muted">No findings in the last 30 days.</p>{{end}}</div></div>
</div>
<div class="gw-grid-2 gw-ov-gap">
<div class="gw-panel"><div class="gw-panel-head"><h2>Open auto-PR loops</h2><span class="gw-spacer"></span><a href="/auto-pr">Auto-PR</a></div><div class="gw-panel-body gw-ov-list">{{if .Loops}}<ul class="gw-activity">{{range .Loops}}<li><span class="gw-activity-when">PR #{{.PR}}</span><span class="gw-activity-what"><b>{{.Repo}}</b> <span class="gw-muted">attempt {{.Attempt}} of {{.Max}}</span></span>{{if .Exhausted}}<span class="gw-pill gw-pill-block">gave up</span>{{else}}<span class="gw-pill gw-pill-info">open</span>{{end}}</li>{{end}}</ul>{{else}}<p class="gw-muted">No open loops.</p>{{end}}</div></div>
<div class="gw-panel"><div class="gw-panel-head"><h2>Gateway</h2><span class="gw-spacer"></span><a href="/health">Health</a></div><div class="gw-panel-body gw-stack">
{{with .Disk}}<div class="gw-meter {{.Class}}"><div class="gw-meter-top"><span>Disk</span><span class="gw-meter-v">{{.Value}}</span></div><div class="gw-meter-track"><div class="gw-meter-fill" style="width:{{printf "%.1f" .Pct}}%"></div></div></div>{{end}}
<div class="gw-muted">nimblegate <code>{{.Version}}</code>{{if .Keys}} · {{.Keys}}{{end}}{{if .Maint}} · {{.Maint}}{{end}}</div>
</div></div>
</div>
{{with .Heat}}<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>When pushes happen</h2><span class="gw-spacer"></span><span class="gw-muted">weekday and hour, last 4 weeks, gateway time</span></div><div class="gw-panel-body">{{template "heat" .}}</div></div>{{end}}
{{end}}{{end}}

{{define "columns"}}<div class="gw-legend"><span class="gw-legend-key"><span class="gw-legend-sw gw-sw-1"></span>accepted</span><span class="gw-legend-key"><span class="gw-legend-sw gw-sw-2"></span>rejected</span></div>
<svg class="gw-chart" viewBox="0 0 {{.W}} {{.H}}" role="img" aria-label="Pushes per day, accepted and rejected, last 14 days">
<g class="gw-grid">{{range .Grid}}<line x1="{{$.L}}" x2="{{$.R}}" y1="{{.Y}}" y2="{{.Y}}"/>{{end}}</g>
<g class="gw-axis">{{range .Grid}}<text x="{{$.AxisX}}" y="{{.LabelY}}" text-anchor="end">{{.Label}}</text>{{end}}</g>
{{range .Bars}}<g class="gw-col"><title>{{.Title}}</title><rect class="gw-hit" x="{{.HitX}}" y="{{$.T}}" width="{{.SlotW}}" height="{{$.PH}}"/>{{if .S1}}<path class="gw-s1" d="{{.S1}}"/>{{end}}{{if .S2}}<path class="gw-s2" d="{{.S2}}"/>{{end}}{{if .Val}}<text class="gw-val" x="{{.CX}}" y="{{.ValY}}" text-anchor="middle">{{.Val}}</text>{{end}}{{if .Tick}}<text class="gw-tick" x="{{.CX}}" y="{{$.TickY}}" text-anchor="middle">{{.Tick}}</text>{{end}}</g>{{end}}
</svg>
<details class="gw-tableview"><summary>Show as table</summary><table class="gw-table"><thead><tr><th>Day</th><th class="gw-num">Accepted</th><th class="gw-num">Rejected</th></tr></thead><tbody>{{range .Rows}}<tr><td>{{.Day}}</td><td class="gw-num">{{.Accepted}}</td><td class="gw-num">{{.Rejected}}</td></tr>{{end}}</tbody></table></details>{{end}}

{{define "heat"}}<svg class="gw-chart gw-heat" viewBox="0 0 {{.W}} {{.H}}" role="img" aria-label="Pushes by weekday and hour, last 4 weeks">
{{range .Rows}}<text class="gw-tick" x="{{$.AxisX}}" y="{{.LabelY}}" text-anchor="end">{{.Label}}</text>{{end}}
{{range .Cells}}<g class="gw-cell"><title>{{.Title}}</title><rect class="{{.Class}}" x="{{.X}}" y="{{.Y}}" width="{{$.CW}}" height="{{$.CW}}" rx="3"/></g>{{end}}
{{range .Ticks}}<text class="gw-tick" x="{{.X}}" y="{{$.TickY}}" text-anchor="middle">{{.Label}}</text>{{end}}
</svg>
<div class="gw-heatkey"><span>pushes per hour:</span>{{range .Key}}<span class="gw-heatkey-sw {{.Class}}"></span><span class="gw-heatkey-lab">{{.Label}}</span>{{end}}</div>
<details class="gw-tableview"><summary>Show as table</summary><div class="gw-ov-scroll"><table class="gw-table gw-ov-wide"><thead><tr><th></th>{{range .Hours}}<th class="gw-num">{{.}}</th>{{end}}</tr></thead><tbody>{{range .Rows}}<tr><td>{{.Label}}</td>{{range .Counts}}<td class="gw-num">{{.}}</td>{{end}}</tr>{{end}}</tbody></table></div></details>{{end}}
`))
