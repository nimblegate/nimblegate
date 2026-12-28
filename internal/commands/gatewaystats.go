// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"nimblegate/internal/gateway/analytics"
	"nimblegate/internal/gwicons"
)

type windowOpt struct{ Value, Label string }

var statsWindows = []windowOpt{
	{"24h", "24h"},
	{"7d", "7 days"},
	{"30d", "30 days"},
	{"", "all time"},
}

// windowSince maps a window dropdown value to a lower time bound; unknown/"" → zero (no bound).
func windowSince(window string) time.Time {
	switch window {
	case "24h":
		return time.Now().Add(-24 * time.Hour)
	case "7d":
		return time.Now().Add(-7 * 24 * time.Hour)
	case "30d":
		return time.Now().Add(-30 * 24 * time.Hour)
	default:
		return time.Time{}
	}
}

type statsPageData struct {
	Repo         string
	Window       string
	ActiveTab    string // "time-saved" (default) | "recurring"
	Repos        []string
	Windows      []windowOpt
	Notice       string
	Err          string
	Warn         string
	Blocks       []repoBlock
	TotDecisions int
	TotAccepts   int
	TotRejects   int
	TotActualStr string
	TotModelStr  string
	AllowEdits   bool
	CSRFToken    string

	// Page-wide figures and charts for the chosen scope (one repo or all).
	Columns   *ovColumns
	ChartDays int
	TopFrames []ovHBar
	Findings  int
	FrameN    int
}

// statsRecRow is one recurring finding with the repo it belongs to, so the
// Recurring tab can be one table across repos.
type statsRecRow struct {
	recurringRow
	Repo string
	ID   string // popover id
}

// statsTabStrip renders the Time saved / Recurring findings tabs. Tab links
// preserve the current repo + window filter so changing tab doesn't reset the
// scope the operator picked.
func statsTabStrip(activeTab, repo, window string, recurring int) template.HTML {
	cls := func(t string) string {
		if t == activeTab {
			return ` class="active"`
		}
		return ""
	}
	link := func(t string) string {
		v := url.Values{}
		v.Set("tab", t)
		if repo != "" {
			v.Set("repo", repo)
		}
		if window != "" {
			v.Set("window", window)
		}
		return "/stats?" + html.EscapeString(v.Encode())
	}
	return template.HTML(`<nav class="gw-tabs gw-stats-tabs">` +
		`<a href="` + link("time-saved") + `"` + cls("time-saved") + `>Time saved</a>` +
		`<a href="` + link("recurring") + `"` + cls("recurring") + `>Recurring findings <span class="gw-faint">` + strconv.Itoa(recurring) + `</span></a>` +
		`</nav>`)
}

// statsWindowLinks is the window choice as links that keep the tab and repo.
func statsWindowLinks(tab, repo, window string) template.HTML {
	var b strings.Builder
	b.WriteString(`<span class="gw-seg" role="group" aria-label="time window">`)
	for _, o := range statsWindows {
		v := url.Values{}
		v.Set("tab", tab)
		if repo != "" {
			v.Set("repo", repo)
		}
		if o.Value != "" {
			v.Set("window", o.Value)
		}
		cls := ""
		if o.Value == window {
			cls = ` class="active" aria-current="true"`
		}
		b.WriteString(`<a href="/stats?` + html.EscapeString(v.Encode()) + `"` + cls + `>` + html.EscapeString(o.Label) + `</a>`)
	}
	b.WriteString(`</span>`)
	return template.HTML(b.String())
}

// statsCharts fills the pushes-per-day columns and the top frames for the
// scope: a 7-day chart for the short windows, 30 days otherwise.
func statsCharts(db *analytics.DB, data *statsPageData, repo string, since, now time.Time) {
	days := 30
	if data.Window == "24h" || data.Window == "7d" {
		days = 7
	}
	data.ChartDays = days
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if pts, err := analytics.PushTimes(db, analytics.StatsQuery{Repo: repo, Since: midnight.AddDate(0, 0, -(days - 1))}); err == nil && len(pts) > 0 {
		acc, rej := make([]int, days), make([]int, days)
		for _, p := range pts {
			t := p.Time.In(now.Location())
			i := int(math.Round(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, now.Location()).Sub(midnight).Hours()/24)) + days - 1
			if i < 0 || i >= days {
				continue
			}
			if p.Accept {
				acc[i]++
			} else {
				rej[i]++
			}
		}
		labels := make([]string, days)
		for i := range labels {
			labels[i] = midnight.AddDate(0, 0, i-days+1).Format("Jan 2")
		}
		data.Columns = buildColumns(labels, acc, rej)
	}
	counts, err := analytics.FrameCounts(db, analytics.StatsQuery{Repo: repo, Since: since})
	if err != nil {
		return
	}
	order := make([]string, 0, len(counts))
	for f, n := range counts {
		order = append(order, f)
		data.Findings += n
	}
	data.FrameN = len(order)
	sort.Slice(order, func(i, j int) bool {
		if counts[order[i]] != counts[order[j]] {
			return counts[order[i]] > counts[order[j]]
		}
		return order[i] < order[j]
	})
	if len(order) > 8 {
		order = order[:8]
	}
	for _, f := range order {
		data.TopFrames = append(data.TopFrames, ovHBar{Label: f, N: counts[f], Pct: float64(counts[f]) * 85 / float64(counts[order[0]])})
	}
}

func serveStats(w http.ResponseWriter, r *http.Request, policyRoot string, allowEdits bool, csrfToken string) {
	repo := ""
	if q := r.URL.Query().Get("repo"); validRepoName(q) {
		// Only a valid name reaches path joins; anything else means "no repo".
		repo = q
	}
	window := r.URL.Query().Get("window")
	tab := r.URL.Query().Get("tab")
	if tab != "recurring" {
		tab = "time-saved"
	}

	data := statsPageData{
		Repo:      repo,
		Window:    window,
		ActiveTab: tab,
		Repos:     listGatewayRepos(policyRoot),
		Windows:   statsWindows,
		Notice:    policyRootNotice(policyRoot),
	}
	data.AllowEdits = allowEdits
	data.CSRFToken = csrfToken

	if data.Notice == "" {
		if db, err := analytics.Open(analyticsDBPath(policyRoot)); err != nil {
			data.Err = "open analytics db: " + err.Error()
		} else {
			defer db.Close()
			if _, err := analytics.Ingest(db, policyRoot); err != nil {
				data.Warn = "couldn't refresh (showing existing data): " + err.Error()
			}
			scope := data.Repos
			if repo != "" {
				scope = []string{repo}
			}
			since := windowSince(window)
			var actual, modeled float64
			for _, rp := range scope {
				b := buildRepoBlock(db, policyRoot, rp, since)
				b.AllowEdits = allowEdits
				data.Blocks = append(data.Blocks, b)
				data.TotDecisions += b.Decisions
				data.TotAccepts += b.Accepts
				data.TotRejects += b.Rejects
				actual += b.ActualHours
				modeled += b.ModeledHours
			}
			data.TotActualStr = formatHours(actual)
			data.TotModelStr = formatHours(modeled)
			statsCharts(db, &data, repo, since, time.Now())
		}
	}
	renderStatsPage(w, data, buildChrome("stats", repo, policyRoot))
}

func renderStatsPage(w http.ResponseWriter, data statsPageData, chrome chromeData) {
	if data.ActiveTab == "" {
		data.ActiveTab = "time-saved"
	}
	var rec []statsRecRow
	wl := 0
	for _, b := range data.Blocks {
		wl += len(b.Whitelisted)
		for _, r := range b.Recurring {
			rec = append(rec, statsRecRow{recurringRow: r, Repo: b.Repo, ID: fmt.Sprintf("wl%d", len(rec))})
		}
	}
	sort.SliceStable(rec, func(i, j int) bool { return rec[i].Seen > rec[j].Seen })
	var cols template.HTML
	if data.Columns != nil {
		var b bytes.Buffer
		if err := overviewTmpl.ExecuteTemplate(&b, "columns", data.Columns); err == nil {
			cols = template.HTML(b.String())
		}
	}
	tmplData := struct {
		statsPageData
		TabStrip    template.HTML
		WindowLinks template.HTML
		Recurring   []statsRecRow
		Whitelisted int
		ColumnsHTML template.HTML
	}{data, statsTabStrip(data.ActiveTab, data.Repo, data.Window, len(rec)), statsWindowLinks(data.ActiveTab, data.Repo, data.Window), rec, wl, cols}
	var buf bytes.Buffer
	if err := statsTmpl.ExecuteTemplate(&buf, "content", tmplData); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderGwShell(w, gwLayout{Title: "Stats", V2: true, CSRFToken: data.CSRFToken, Chrome: chrome, Content: template.HTML(buf.String())})
}

var tsFuncs = template.FuncMap{
	"tsAttr": func(unix int64) string { return time.Unix(unix, 0).UTC().Format("2006-01-02T15:04:05Z") },
	"tsText": func(unix int64) string { return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04:05") + "Z" },
	"tsHour": func(unix int64) int { return time.Unix(unix, 0).UTC().Hour() },
	"icon":   gwicons.HTML,
}

var statsTmpl = func() *template.Template {
	t := template.New("stats").Funcs(tsFuncs)
	template.Must(t.New("tiles").Parse(`<div class="gw-grid-2 gw-stats-top gw-ov-gap">
<div class="gw-panel"><div class="gw-panel-body">
<div class="gw-tile-label">Actually prevented</div>
<div class="gw-hero"><span class="gw-hero-num">{{.TotActualStr}}</span></div>
<p class="gw-muted gw-hero-ctx">estimated debugging, review or rollback time, from the distinct blocking findings on pushes the gate rejected.</p>
<div class="gw-hero-2"><span class="gw-tile-label">Modeled</span> <b>{{.TotModelStr}}</b> <span class="gw-muted">from blocking findings on pushes observe mode let through: what enforcing would have caught.</span></div>
<p class="gw-faint gw-hero-note">Hours per finding come from the frame's tier, or a repo's <code>[time-estimates]</code>; re-pushing the same finding does not count twice.</p></div></div>
<div class="gw-tiles gw-tiles-2">
<div class="gw-tile"><span class="gw-tile-label">Pushes</span><span class="gw-tile-value" data-stat="decisions">{{.TotDecisions}}</span><span class="gw-tile-sub">{{.TotAccepts}} accepted, {{.TotRejects}} rejected</span></div>
<div class="gw-tile{{if .TotRejects}} gw-tile-warn{{end}}"><span class="gw-tile-label">Rejected</span><span class="gw-tile-value">{{.TotRejects}}</span><span class="gw-tile-sub">pushes the gate stopped</span></div>
<div class="gw-tile"><span class="gw-tile-label">Findings</span><span class="gw-tile-value">{{.Findings}}</span><span class="gw-tile-sub">from {{.FrameN}} frame{{if ne .FrameN 1}}s{{end}}</span></div>
<div class="gw-tile"><span class="gw-tile-label">Whitelisted</span><span class="gw-tile-value">{{.Whitelisted}}</span><span class="gw-tile-sub">entries{{if .Repo}}, <a href="/policy?repo={{.Repo}}&amp;tab=whitelist">manage</a>{{end}}</span></div>
</div></div>`))
	template.Must(t.New("charts").Parse(`<div class="gw-grid-2 gw-ov-gap">
<div class="gw-panel"><div class="gw-panel-head"><h2>Pushes per day</h2><span class="gw-spacer"></span><span class="gw-muted">last {{.ChartDays}} days</span></div><div class="gw-panel-body">{{if .ColumnsHTML}}{{.ColumnsHTML}}{{else}}<p class="gw-muted">No pushes in this range.</p>{{end}}</div></div>
<div class="gw-panel"><div class="gw-panel-head"><h2>Top frames by findings</h2></div><div class="gw-panel-body">{{if .TopFrames}}<div class="gw-hbars">{{range .TopFrames}}<div class="gw-hbar" title="{{.Label}}: {{.N}} findings"><span class="gw-hbar-label">{{.Label}}</span><span class="gw-hbar-lane"><span class="gw-hbar-bar" style="width:{{printf "%.1f" .Pct}}%"></span><span class="gw-hbar-n">{{.N}}</span></span></div>{{end}}</div>{{else}}<p class="gw-muted">No findings in this range.</p>{{end}}</div></div>
</div>`))
	template.Must(t.New("repos").Parse(`<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Per repo</h2></div>
<table class="gw-table"><thead><tr><th>Repo</th><th class="gw-num">Pushes</th><th class="gw-num">Rejected</th><th class="gw-num">Prevented</th><th class="gw-num">Modeled</th><th class="gw-num">Whitelisted</th></tr></thead><tbody>
{{range .Blocks}}<tr data-repo="{{.Repo}}"><td class="gw-name">{{.Repo}}</td>{{if .HasData}}<td class="gw-num">{{.Decisions}}</td><td class="gw-num">{{.Rejects}}</td><td class="gw-num">{{.ActualHoursStr}}</td><td class="gw-num">{{.ModeledHoursStr}}</td>{{else}}<td colspan="4" class="gw-faint">No decisions recorded yet.</td>{{end}}<td class="gw-num">{{if .Whitelisted}}<a href="/policy?repo={{.Repo}}&amp;tab=whitelist">{{len .Whitelisted}}</a>{{else}}<span class="gw-faint">0</span>{{end}}</td></tr>
{{end}}</tbody></table>
<details class="gw-tableview gw-stats-frames"><summary>Per-frame breakdown</summary><table class="gw-table gw-ov-wide"><thead><tr><th>Frame</th><th class="gw-num">Rejected</th><th class="gw-num">Observed</th><th class="gw-num">hrs/hit</th><th>Source</th><th class="gw-num">Actual h</th><th class="gw-num">Modeled h</th></tr></thead><tbody>
{{range .Blocks}}{{if .TimeRows}}<tr class="gw-ft-sub"><td colspan="7">{{.Repo}}</td></tr>{{range .TimeRows}}<tr><td><a href="/frames?id={{.FrameID}}&amp;repo={{$.Repo}}">{{.FrameID}}</a></td><td class="gw-num">{{.Rejected}}</td><td class="gw-num">{{.Observed}}</td><td class="gw-num">{{printf "%.2f" .HoursPerHit}}</td><td><span class="gw-tag">{{.Source}}</span></td><td class="gw-num">{{printf "%.1f" .ActualSub}}</td><td class="gw-num">{{printf "%.1f" .ModeledSub}}</td></tr>{{end}}{{end}}{{end}}
</tbody></table></details></div>`))
	template.Must(t.New("recurring").Parse(`<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Recurring findings</h2><span class="gw-muted">each distinct finding, most often seen first</span><span class="gw-spacer"></span>{{if .Whitelisted}}{{if .Repo}}<a href="/policy?repo={{.Repo}}&amp;tab=whitelist">{{.Whitelisted}} whitelisted</a>{{else}}<span class="gw-muted">{{.Whitelisted}} whitelisted</span>{{end}}{{end}}</div>
{{if .Recurring}}<table class="gw-table"><thead><tr>{{if not .Repo}}<th>Repo</th>{{end}}<th>Severity</th><th>Frame</th><th>Where</th><th class="gw-num">Seen</th><th>Last seen</th>{{if .AllowEdits}}<th></th>{{end}}</tr></thead><tbody>
{{range .Recurring}}<tr>{{if not $.Repo}}<td class="gw-name">{{.Repo}}</td>{{end}}<td><span class="gw-pill gw-pill-plain {{if or (eq .Severity "BLOCK") (eq .Severity "ERROR")}}gw-pill-block{{else if eq .Severity "WARN"}}gw-pill-warn{{else}}gw-pill-info{{end}}">{{.Severity}}</span></td><td><a href="/frames?id={{.FrameID}}&amp;repo={{.Repo}}">{{.FrameID}}</a></td><td><code class="gw-stats-loc">{{.Message}}</code></td><td class="gw-num">{{.Seen}}×</td><td><time class="gw-ts gw-tc-{{tsHour .LastSeen}}" datetime="{{tsAttr .LastSeen}}">{{tsText .LastSeen}}</time></td>{{if $.AllowEdits}}<td class="gw-actions"><button type="button" class="gw-btn gw-btn-sm gw-btn-ghost" popovertarget="{{.ID}}">Whitelist</button><div class="gw-pop gw-wl-pop" popover id="{{.ID}}"><div class="gw-pop-head"><b>Whitelist</b> <code>{{.FrameID}}</code><span class="gw-spacer"></span><button type="button" class="gw-btn gw-btn-sm gw-btn-ghost" popovertarget="{{.ID}}" popovertargetaction="hide">×</button></div><div class="gw-pop-body"><form class="gw-stack"><input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="frame" value="{{.FrameID}}"><label class="gw-field"><span>Path</span><input class="gw-input" type="text" name="path" value="{{.Path}}" oninput="wlScope(this)"></label><span class="wlscope gw-faint">matches: this one file</span><span class="gw-faint gw-wl-hint">An exact path is that one file only; <code>*</code> or <code>**</code> is a pattern that matches many files.</span><label class="gw-field"><span>Reason (required)</span><input class="gw-input" type="text" name="reason" placeholder="Why isn't this a real finding?"></label><div><button type="button" class="gw-btn gw-btn-primary gw-btn-sm" hx-post="/policy/whitelist/add" hx-include="closest form" hx-target="next .wlout" hx-swap="innerHTML">Review</button></div></form><div class="wlout"></div></div></div></td>{{end}}</tr>
{{end}}</tbody></table>{{else}}<div class="gw-panel-body"><div class="gw-empty">{{if .TotDecisions}}No finding has repeated in this range.{{else}}No decisions recorded yet.{{end}}</div></div>{{end}}</div>`))
	template.Must(t.New("results").Parse(`{{if .Notice}}<div class="gw-callout gw-callout-warn gw-ov-gap warn">{{icon "warn"}}<div class="gw-grow">{{.Notice}}</div></div>{{else if .Err}}<div class="gw-callout gw-callout-block gw-ov-gap warn"><div class="gw-grow">stats error: {{.Err}}</div></div>{{else}}{{if .Warn}}<div class="gw-callout gw-callout-warn gw-ov-gap warn">{{icon "warn"}}<div class="gw-grow">{{.Warn}}</div></div>{{end}}{{if eq .ActiveTab "recurring"}}{{template "recurring" .}}{{else}}{{template "tiles" .}}{{template "charts" .}}{{template "repos" .}}{{end}}{{end}}`))
	template.Must(t.New("content").Parse(`<div class="gw-ov-head"><h1>Stats</h1><span class="gw-muted">what the gate caught and the time it saved{{if .Repo}}, {{.Repo}}{{else}}, all repos{{end}}</span><span class="gw-spacer"></span>{{.WindowLinks}}</div>
{{.TabStrip}}
<div id="stats-results">{{template "results" .}}</div>
<script>function wlScope(i){var s=i.closest('form').querySelector('.wlscope');var v=i.value;var p=/[*?\[]/.test(v)||v.endsWith('/');s.textContent=p?'PATTERN: matches multiple files':'matches: this one file';s.className='wlscope'+(p?' gw-warn-text':' gw-faint');}</script>`))
	return t
}()
