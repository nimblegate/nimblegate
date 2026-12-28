package commands

import (
	"fmt"
	"html/template"
	"sort"
	"strings"

	"nimblegate/internal/gwicons"
)

// healthCheck is one row of the Health checks/services/resources lists.
// Status is ok, warn, fail or off (no data); Lines are extra detail lines.
type healthCheck struct {
	Status string
	Name   string
	Detail string
	Code   string // a path shown in code style before Detail
	Lines  []string
	Links  []healthLink
	HTML   []template.HTML // maintenance summaries, already escaped upstream
}

type healthLink struct{ Href, Text string }

type healthMeter struct {
	Label, Value string
	Pct          int
	Warn         bool
}

type healthView struct {
	healthData
	Attention []string
	Checks    []healthCheck // problems first
	Services  []healthCheck
	Resources []healthCheck
	DiskMeter *healthMeter
	Meters    []healthMeter
	RelayOK   int
	RelayAll  int
	QueueSum  int
	DeadSum   int
}

var healthStatusRank = map[string]int{"fail": 0, "warn": 1, "off": 2, "ok": 3}

// buildHealthView derives the page's rows and counts from healthData; the
// template only renders them.
func buildHealthView(d healthData) healthView {
	v := healthView{healthData: d}
	st := func(s string) string {
		switch s {
		case "ok", "warn", "fail":
			return s
		}
		return "off"
	}

	if len(d.ConfigIssues) > 0 {
		v.Checks = append(v.Checks, healthCheck{Status: "warn", Name: "Gateway config", Lines: d.ConfigIssues})
	}
	if len(d.WhitelistIssues) > 0 {
		v.Checks = append(v.Checks, healthCheck{Status: "warn", Name: "Whitelist", Lines: d.WhitelistIssues})
	} else {
		v.Checks = append(v.Checks, healthCheck{Status: "ok", Name: "Whitelist", Detail: "all load"})
	}
	if d.SkeletonChecked {
		c := healthCheck{Status: "ok", Name: "Repo connection", Detail: fmt.Sprintf("all %d repo(s) connected", d.SkeletonReposTotal)}
		if d.SkeletonIssuesTotal > 0 {
			c.Status = "warn"
			c.Detail = fmt.Sprintf("%d issue(s) across %d repo(s)", d.SkeletonIssuesTotal, d.SkeletonReposIssues)
			if d.SkeletonBlocking > 0 {
				c.Detail += fmt.Sprintf(", %d blocking", d.SkeletonBlocking)
			}
			c.Links = []healthLink{{"/repos", "Fix on Repos"}}
		}
		v.Checks = append(v.Checks, c)
	}
	if d.ScanFailures24h > 0 {
		c := healthCheck{Status: "warn", Name: "Gate scans", Detail: fmt.Sprintf("%d push(es) could not be scanned in 24h", d.ScanFailures24h)}
		if d.ScanFailureLast != "" {
			c.Lines = []string{d.ScanFailureLast}
		}
		v.Checks = append(v.Checks, c)
	} else {
		v.Checks = append(v.Checks, healthCheck{Status: "ok", Name: "Gate scans", Detail: "every push in the last 24h was scanned"})
	}
	if len(d.KitUpdateRepos) > 0 {
		c := healthCheck{Status: "warn", Name: "Kit updates", Detail: fmt.Sprintf("%d repo(s) can add new kit frames", len(d.KitUpdateRepos))}
		for _, r := range d.KitUpdateRepos {
			c.Links = append(c.Links, healthLink{"/policy?repo=" + r, r})
		}
		v.Checks = append(v.Checks, c)
	}
	for _, r := range d.Repos {
		if r.RelayKnown {
			v.RelayAll++
			if r.RelayOK {
				v.RelayOK++
			} else {
				v.Checks = append(v.Checks, healthCheck{Status: "fail", Name: "Relay: " + r.Name, Detail: "relay failing: " + r.RelayError,
					Links: []healthLink{{"/feed?repo=" + r.Name, "Feed"}}})
			}
		}
		v.QueueSum += r.QueueDepth
		v.DeadSum += r.DeadletterCount
	}
	if v.DeadSum > 0 {
		v.Checks = append(v.Checks, healthCheck{Status: "warn", Name: "Deadletters", Detail: fmt.Sprintf("%d notification(s) gave up; see the queue table below", v.DeadSum)})
	}
	sort.SliceStable(v.Checks, func(i, j int) bool {
		return healthStatusRank[v.Checks[i].Status] < healthStatusRank[v.Checks[j].Status]
	})

	v.Services = []healthCheck{
		{Status: "ok", Name: "Dashboard service", Detail: fmt.Sprintf("running, PID %d, uptime %s", d.PID, d.Uptime)},
		{Status: "ok", Name: "Daemon loop", Detail: "running, last successful drain " + d.LastPollAgo},
	}
	if strings.HasPrefix(d.LastPollAgo, "no ") {
		v.Services[1].Detail = "running, " + d.LastPollAgo
	}
	if m := d.Maintenance; m != nil {
		c := healthCheck{Status: "ok", Name: "Maintenance", Detail: fmt.Sprintf("gc every %s, last sweep %s (%d repo(s)), next in %s", m.Interval, m.LastSweepAgo, m.RepoCount, m.NextSweepIn)}
		if m.ErrorCount > 0 {
			c.Status = "warn"
			c.Detail += fmt.Sprintf(", %d error(s)", m.ErrorCount)
		}
		for _, h := range []template.HTML{m.SessionSummary, m.TmpOrphansSummary, m.DeadletterSummary} {
			if h != "" {
				c.HTML = append(c.HTML, h)
			}
		}
		v.Services = append(v.Services, c)
	}

	if d.DiskKnown {
		v.DiskMeter = &healthMeter{Label: "Disk, policy root", Value: fmt.Sprintf("%d%% used, %s free", d.DiskUsedPct, d.DiskFreeBytes), Pct: d.DiskUsedPct, Warn: d.DiskFreeStatus == "warn"}
	} else {
		v.Resources = append(v.Resources, healthCheck{Status: "off", Name: "Disk free", Detail: d.DiskFreeBytes})
	}
	if d.StagingStatus != "" {
		v.Resources = append(v.Resources, healthCheck{Status: st(d.StagingStatus), Name: "Scan staging", Code: d.StagingDir, Detail: d.StagingDetail})
	}
	if d.MemPressureStatus != "" {
		v.Resources = append(v.Resources, healthCheck{Status: st(d.MemPressureStatus), Name: "Memory pressure", Detail: d.MemPressureDetail})
	}
	if d.HasActivity {
		v.Meters = []healthMeter{
			{Label: "Webhook delivery success", Value: fmt.Sprintf("%d%%", d.WebhookSuccess), Pct: d.WebhookSuccess, Warn: d.WebhookSuccess < 90},
			{Label: "PR comment success", Value: fmt.Sprintf("%d%%", d.CommentSuccess), Pct: d.CommentSuccess, Warn: d.CommentSuccess < 90},
		}
	}

	all := append(append([]healthCheck{}, v.Checks...), v.Services...)
	all = append(all, v.Resources...)
	for _, c := range all {
		if c.Status == "warn" || c.Status == "fail" {
			line := c.Name
			if c.Detail == "" && len(c.Lines) > 0 {
				line += ": " + c.Lines[0]
			} else if c.Detail != "" && !strings.HasPrefix(c.Name, "Relay: ") {
				line += ": " + c.Detail
			} else if c.Detail != "" {
				line = c.Name + " - " + c.Detail
			}
			v.Attention = append(v.Attention, line)
		}
	}
	if v.DiskMeter != nil && v.DiskMeter.Warn {
		v.Attention = append(v.Attention, "Disk: "+v.DiskMeter.Value)
	}
	return v
}

func healthIcon(status string) template.HTML {
	switch status {
	case "ok":
		return gwicons.HTML("ok")
	case "warn":
		return gwicons.HTML("warn")
	case "fail":
		return gwicons.HTML("reject")
	}
	return gwicons.HTML("pending")
}

var healthTmpl = template.Must(template.New("health").Funcs(template.FuncMap{"icon": gwicons.HTML, "hicon": healthIcon}).Parse(`
{{define "row"}}<div class="gw-hcheck gw-hcheck-{{.Status}}"><span class="gw-hcheck-ic">{{hicon .Status}}</span><span class="gw-hcheck-nm">{{.Name}}</span><span class="gw-hcheck-dt">{{if .Code}}<code>{{.Code}}</code> {{end}}{{.Detail}}{{range .Lines}}<span class="gw-hcheck-line">{{.}}</span>{{end}}{{range .HTML}}<span class="gw-hcheck-line">{{.}}</span>{{end}}</span><span class="gw-hcheck-act">{{range .Links}}<a class="gw-btn gw-btn-sm" href="{{.Href}}">{{.Text}}</a>{{end}}</span></div>{{end}}
{{define "meter"}}<div class="gw-meter{{if .Warn}} gw-meter-warn{{end}}"><div class="gw-meter-top"><span>{{.Label}}</span><span class="gw-meter-v">{{.Value}}</span></div><div class="gw-meter-track"><div class="gw-meter-fill" style="width:{{.Pct}}%"></div></div></div>{{end}}
{{if .Attention}}<div class="gw-callout gw-callout-warn gw-ov-gap"><div class="gw-grow"><b>{{len .Attention}} thing{{if gt (len .Attention) 1}}s need{{else}} needs{{end}} attention.</b>{{range .Attention}}<div class="gw-muted">{{.}}</div>{{end}}</div></div>{{else}}<div class="gw-callout gw-callout-ok gw-ov-gap"><div class="gw-grow"><b>All good.</b> <span class="gw-muted">No check needs attention.</span></div></div>{{end}}
<div class="gw-tiles gw-ov-gap">
<div class="gw-tile{{if .RelayAll}}{{if eq .RelayOK .RelayAll}} gw-tile-ok{{else}} gw-tile-block{{end}}{{end}}"><span class="gw-tile-label">Relay</span><span class="gw-tile-value">{{if .RelayAll}}{{.RelayOK}} / {{.RelayAll}}{{else}}-{{end}}</span><span class="gw-tile-sub">repos relaying upstream</span></div>
<div class="gw-tile{{if eq .DiskFreeStatus "ok"}} gw-tile-ok{{else if eq .DiskFreeStatus "warn"}} gw-tile-warn{{end}}"><span class="gw-tile-label">Disk free</span><span class="gw-tile-value">{{.DiskFreeBytes}}</span><span class="gw-tile-sub">on the policy root</span></div>
<div class="gw-tile"><span class="gw-tile-label">Queue</span><span class="gw-tile-value">{{.QueueSum}}</span><span class="gw-tile-sub">notifications waiting</span></div>
<div class="gw-tile{{if .DeadSum}} gw-tile-warn{{end}}"><span class="gw-tile-label">Deadletter</span><span class="gw-tile-value">{{.DeadSum}}</span><span class="gw-tile-sub">notifications that gave up</span></div>
</div>
<div class="gw-grid-2 gw-hgrid gw-ov-gap">
<div class="gw-panel"><div class="gw-panel-head"><h2>Checks</h2><span class="gw-spacer"></span><span class="gw-muted">problems first</span></div>{{range .Checks}}{{template "row" .}}{{end}}</div>
<div class="gw-panel"><div class="gw-panel-head"><h2>Services</h2>{{with .Maintenance}}{{if .PerRepo}}<span class="gw-spacer"></span><button type="button" class="gw-btn gw-btn-sm gw-btn-ghost" popovertarget="gw-gc-pop">per-repo gc</button>{{end}}{{end}}</div>{{range .Services}}{{template "row" .}}{{end}}</div>
</div>
{{with .Maintenance}}{{if .PerRepo}}<div class="gw-pop" popover id="gw-gc-pop"><div class="gw-pop-head"><b>Per-repo gc</b><span class="gw-spacer"></span><button type="button" class="gw-btn gw-btn-sm gw-btn-ghost" popovertarget="gw-gc-pop" popovertargetaction="hide">×</button></div><div class="gw-pop-body"><table class="gw-table"><thead><tr><th>Repo</th><th>Ago</th><th class="gw-num">Took</th><th>Status</th></tr></thead><tbody>{{range .PerRepo}}<tr><td>{{.Repo}}</td><td>{{.Ago}}</td><td class="gw-num">{{.Took}}</td><td>{{if .Err}}<span class="gw-pill gw-pill-warn">error</span> {{.Err}}{{else}}<span class="gw-pill gw-pill-ok">ok</span>{{end}}</td></tr>{{end}}</tbody></table></div></div>{{end}}{{end}}
<div class="gw-grid-2 gw-hgrid gw-ov-gap">
<div class="gw-panel"><div class="gw-panel-head"><h2>Resources</h2></div>{{with .DiskMeter}}<div class="gw-panel-body">{{template "meter" .}}</div>{{end}}{{range .Resources}}{{template "row" .}}{{end}}</div>
<div class="gw-panel"><div class="gw-panel-head"><h2>Notifications</h2><span class="gw-spacer"></span><span class="gw-muted">last 24h</span></div><div class="gw-panel-body">{{if .Meters}}<div class="gw-stack">{{range .Meters}}{{template "meter" .}}{{end}}</div>{{else}}<span class="gw-muted">No notification activity in the last 24h.</span>{{end}}</div></div>
</div>
<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Notification queue per repo</h2></div>
{{if .Repos}}<table class="gw-table gw-hqueue"><thead><tr><th>Repo</th><th class="gw-num">Queue</th><th>Last delivery</th><th class="gw-num">Deadletter</th><th>Relay</th><th></th></tr></thead><tbody>{{range .Repos}}
<tr data-repo="{{.Name}}"><td class="gw-name">{{.Name}}</td><td class="gw-num">{{.QueueDepth}}</td><td>{{.LastDrainAgo}}</td><td class="gw-num">{{if gt .DeadletterCount 0}}<span class="gw-cnt gw-cnt-block">{{.DeadletterCount}}</span>{{else}}0{{end}}</td><td>{{if .RelayKnown}}{{if .RelayOK}}<span class="gw-pill gw-pill-ok">relay ok</span>{{if gt .RelayDrifted 0}} <span class="gw-muted">was out of sync ({{.RelayDrifted}} refs re-pushed)</span>{{end}}{{else}}<span class="gw-pill gw-pill-block">failing</span> <span class="gw-muted">relay failing: {{.RelayError}}</span>{{end}}{{else}}<span class="gw-faint">-</span>{{end}}</td><td class="gw-actions">{{if gt .DeadletterCount 0}}<button type="button" class="gw-btn gw-btn-sm" hx-post="/health/investigate?repo={{.Name}}">Investigate</button>{{end}}</td></tr>{{end}}
</tbody></table>{{else}}<div class="gw-panel-body"><div class="gw-empty">No repos registered yet. Add one on <a href="/repos">Repos</a>.</div></div>{{end}}
</div>`))
