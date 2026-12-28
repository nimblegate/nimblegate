// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"nimblegate/internal/gateway"
	"nimblegate/internal/gateway/notification"
	"nimblegate/internal/gwicons"
)

// autoPRData feeds the /auto-pr template. The landing page surfaces the
// notification rail (the "watch the agent fix its own commit" headline
// feature) as a first-class navigation entry - per-repo status table,
// active loops across all repos, recent delivery activity.
//
// Each row's Edit button deep-links to /policy?repo=X (where the actual
// edit form lives - keeps the data source single).
type autoPRData struct {
	Now            time.Time
	Repos          []autoPRRepo
	ActiveLoops    []autoPRLoop
	RecentActivity []autoPREvent
	HasAny         bool
	ActiveTab      string // "dashboard" (default) | "repos" | "activity"
	AllowEdits     bool   // gates the Retry-now button
	CSRFToken      string // for the Retry-now form
}

type autoPRRepo struct {
	Name              string
	NotificationOn    bool
	WebhookConfigured bool
	WebhookURL        string // host-only display, secret never rendered
	QueueDepth        int
	DeadletterCount   int
	LastError         string // most recent delivery error (queue/deadletter), surfaced in-UI
	LastErrorHint     string // actionable one-liner derived from LastError
	Last24hSettled    int
	Last24hAttempted  int // for the success-rate denominator
	Last24hDropped    int // held by the loop cooldown, then replaced by a later update
	ActiveLoopCount   int
	EditURL           string
}

type autoPRLoop struct {
	Repo         string
	PRNumber     int
	AttemptCount int
	MaxAttempts  int
	CurrentBot   string
	StickyURL    string
	Exhausted    bool
	ResetURL     string
	PausedUntil  time.Time // loop cooldown: comments held until then
}

type autoPREvent struct {
	Time      time.Time
	Repo      string
	Ref       string
	Decision  string // "rejected" | "observed"
	Outcome   string // "settled" | "resolved" | "deadlettered" | "queued" | "dropped" | "unknown"
	Symbol    string // icon name (warn|notif|pending)
	FrameID   string // first finding's frame_id, for context
	EventLink string
}

func collectAutoPR(policyRoot string, now time.Time) autoPRData {
	d := autoPRData{Now: now}

	cutoff := now.Add(-24 * time.Hour)

	// listGatewayRepos globs */gateway.toml, which resolves the activation
	// symlinks each registered repo is (<policyRoot>/<name> -> _repos/<name>).
	// A previous os.ReadDir + DirEntry.IsDir() walk skipped every symlinked repo
	// (IsDir is Lstat-based and false for a symlink), so registered repos never
	// appeared here even though /repos listed them. Reuse the same lister /repos
	// uses so the two pages agree.
	for _, repoName := range listGatewayRepos(policyRoot) {
		row := autoPRRepo{
			Name:    repoName,
			EditURL: "/auto-pr/config?repo=" + repoName,
		}

		// Read gateway.toml to learn whether notification rail is configured.
		policy, err := gateway.FilePolicyStore{Root: policyRoot}.Load(repoName)
		if err == nil && policy.Notification != nil {
			row.NotificationOn = policy.Notification.Enabled
			if policy.Notification.WebhookURL != "" {
				row.WebhookConfigured = true
				row.WebhookURL = displayHost(policy.Notification.WebhookURL)
			}
		}

		// Queue depth + deadletter count.
		queuePath := filepath.Join(policyRoot, repoName, "pr-comment-queue.jsonl")
		queueRecs, _ := notification.ReadQueueRecords(queuePath)
		row.QueueDepth = len(queueRecs)

		dlPath := filepath.Join(policyRoot, repoName, "pr-comment-deadletter.jsonl")
		dlRecs, _ := notification.ReadQueueRecords(dlPath)
		row.DeadletterCount = len(dlRecs)

		// Surface the most recent delivery error in the dashboard so a failing
		// rail is visible here, not only in docker logs. Prefer a current queue
		// error (live), fall back to the deadletter (already exhausted).
		for _, rec := range queueRecs {
			if rec.LastError != "" {
				row.LastError = rec.LastError
			}
		}
		if row.LastError == "" {
			for _, rec := range dlRecs {
				if rec.LastError != "" {
					row.LastError = rec.LastError
				}
			}
		}
		row.LastErrorHint = deliveryErrorHint(row.LastError)

		// 24h delivery stats from audit log.
		auditPath := filepath.Join(policyRoot, repoName, "audit.log")
		row.Last24hSettled, row.Last24hAttempted, row.Last24hDropped = countRecentSettled(auditPath, cutoff)

		// Active loops (count + list).
		stateDir := filepath.Join(policyRoot, repoName, "pr-comment-state")
		loops := readActiveLoops(stateDir, repoName)
		for _, l := range loops {
			if !l.Exhausted {
				row.ActiveLoopCount++
			}
			d.ActiveLoops = append(d.ActiveLoops, l)
		}

		d.Repos = append(d.Repos, row)

		// Recent activity (rejected pushes with notification status in last 24h).
		events := readRecentNotificationEvents(auditPath, repoName, cutoff, 5)
		d.RecentActivity = append(d.RecentActivity, events...)
	}

	// Sort repos by name (stable for tests + predictable for users).
	sort.Slice(d.Repos, func(i, j int) bool { return d.Repos[i].Name < d.Repos[j].Name })
	// Sort active loops: highest attempt first (most concerning).
	sort.Slice(d.ActiveLoops, func(i, j int) bool { return d.ActiveLoops[i].AttemptCount > d.ActiveLoops[j].AttemptCount })
	// Recent activity: newest first, cap at 10.
	sort.Slice(d.RecentActivity, func(i, j int) bool { return d.RecentActivity[i].Time.After(d.RecentActivity[j].Time) })
	if len(d.RecentActivity) > 10 {
		d.RecentActivity = d.RecentActivity[:10]
	}

	d.HasAny = len(d.Repos) > 0
	return d
}

// deliveryErrorHint turns a raw upstream delivery error into an actionable
// one-liner for the Repos tab. The dominant first-time failure is a 403 because
// the token lacks the PR-comment permission - and the required scopes differ by
// host (verified against GitHub's fine-grained permission table + Gitea's OAuth2
// scopes): GitHub routes PR comments through the Issues API, so commenting needs
// Issues: write, while finding the PR needs Pull requests: read.
func deliveryErrorHint(lastError string) string {
	if lastError == "" {
		return ""
	}
	switch {
	case strings.Contains(lastError, "HTTP 403"):
		return "The upstream token can't read or post PR comments (HTTP 403). GitHub: a classic token with the repo scope, or fine-grained with Contents: Read and write + Pull requests: Read + Issues: Read and write (PR comments use the Issues API). Gitea: write:repository + write:issue (write:issue also grants reading comments). Fix the token, then click Retry now."
	case strings.Contains(lastError, "HTTP 404"):
		return "Upstream returned 404 - repo or PR not found. Check the upstream URL and that an open PR exists for the branch, then Retry now."
	case strings.Contains(lastError, "HTTP 401"):
		return "Upstream rejected the credential (HTTP 401). The token is wrong or expired - rotate it on the repo, then Retry now."
	default:
		return "Delivery to the upstream failed. Check the upstream URL + token, then click Retry now."
	}
}

// displayHost extracts host[:port] from a URL for safe display (no path, no
// credential). "https://webhook.example.com/path?token=xyz" → "webhook.example.com".
func displayHost(rawURL string) string {
	s := rawURL
	for _, prefix := range []string{"https://", "http://"} {
		if len(s) > len(prefix) && s[:len(prefix)] == prefix {
			s = s[len(prefix):]
			break
		}
	}
	for i, c := range s {
		if c == '/' || c == '?' {
			return s[:i]
		}
	}
	return s
}

// countRecentSettled scans audit.log and returns (settled, attempted) counts
// for notification-rail records within the cutoff window, plus how many of the
// unsettled ones were dropped on purpose (a held comment superseded by a later
// update), so the column does not read as a delivery failure.
//
// Settled, not delivered: the audit log is append-only and nothing writes an
// outcome back into a record, so these fields are only ever populated by
// CorrelateNotificationStatus at read time - reading the file raw counts zero
// forever, however well the rail is working. Correlation can prove a record is
// still queued or was deadlettered; anything else has left the queue, which
// covers both a comment posted and a rejection on a ref with no open PR, where
// the comment step is skipped by design. The column says what that supports.
func countRecentSettled(auditPath string, cutoff time.Time) (settled, attempted, dropped int) {
	f, err := os.Open(auditPath)
	if err != nil {
		return 0, 0, 0
	}
	defer f.Close()
	var records []gateway.AuditRecord
	dec := json.NewDecoder(f)
	for {
		var rec gateway.AuditRecord
		if err := dec.Decode(&rec); err != nil {
			break
		}
		records = append(records, rec)
	}
	gateway.CorrelateNotificationStatus(filepath.Dir(auditPath), records)
	for _, rec := range records {
		if rec.Notification == nil || rec.Time.Before(cutoff) {
			continue
		}
		attempted++
		if rec.Notification.Deadlettered {
			continue
		}
		if rec.Notification.Dropped {
			dropped++
			continue
		}
		if rec.Notification.InlineSucceeded || !rec.Notification.DeliveredAt.IsZero() {
			settled++
		}
	}
	return settled, attempted, dropped
}

// readActiveLoops walks <repo>/pr-comment-state/*.json and returns one
// autoPRLoop per state file. Exhausted loops are included (flagged) because
// resetting one is how the operator restarts a parked loop.
func readActiveLoops(stateDir, repoName string) []autoPRLoop {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return nil
	}
	out := []autoPRLoop{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(stateDir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var s notification.PRState
		if err := json.Unmarshal(b, &s); err != nil {
			continue
		}
		out = append(out, autoPRLoop{
			Repo:         repoName,
			PRNumber:     s.PRNumber,
			AttemptCount: s.Loop.AttemptCount,
			MaxAttempts:  s.Loop.MaxAttempts,
			CurrentBot:   s.Mention.CurrentBot,
			StickyURL:    s.StickyComment.URL,
			Exhausted:    s.Loop.Exhausted,
			PausedUntil:  s.Loop.CooldownUntil,
			ResetURL:     fmt.Sprintf("/feed/reset-loop?repo=%s&pr=%d", repoName, s.PRNumber),
		})
	}
	return out
}

// readRecentNotificationEvents returns the most recent N audit events that
// have notification status, within the cutoff window.
func readRecentNotificationEvents(auditPath, repoName string, cutoff time.Time, limit int) []autoPREvent {
	f, err := os.Open(auditPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	// Collect records first, then correlate their notification EventIDs against
	// the queue + deadletter files so each event shows its live outcome
	// (delivered / queued / deadlettered) - the audit record itself only stores
	// the EventID at push time.
	var records []gateway.AuditRecord
	dec := json.NewDecoder(f)
	for {
		var rec gateway.AuditRecord
		if err := dec.Decode(&rec); err != nil {
			break
		}
		records = append(records, rec)
	}
	gateway.CorrelateNotificationStatus(filepath.Dir(auditPath), records)

	out := []autoPREvent{}
	for _, rec := range records {
		if rec.Notification == nil {
			continue
		}
		if rec.Time.Before(cutoff) {
			continue
		}
		ev := autoPREvent{
			Time:    rec.Time,
			Repo:    repoName,
			FrameID: firstFrameID(rec.Findings),
		}
		if len(rec.Refs) > 0 {
			ev.Ref = rec.Refs[0]
		}
		// An accepted row carrying a notification is uniquely a resolution (a
		// closed fix-loop); rejects are the not-accepted rows.
		resolved := rec.Accept
		if resolved {
			ev.Decision = "resolved"
		} else {
			ev.Decision = "rejected"
		}
		switch {
		case rec.Notification.Deadlettered:
			ev.Outcome = "deadlettered"
			ev.Symbol = "warn"
		case !rec.Notification.DeliveredAt.IsZero() || rec.Notification.InlineSucceeded:
			if resolved {
				ev.Outcome = "resolved"
				ev.Symbol = "ok"
			} else {
				// "settled", not "delivered" - see countRecentSettled.
				ev.Outcome = "settled"
				ev.Symbol = "notif"
			}
		case rec.Notification.Dropped:
			ev.Outcome = "dropped"
			ev.Symbol = "notif"
		case rec.Notification.Unknown:
			ev.Outcome = "unknown"
			ev.Symbol = "notif"
		default:
			ev.Outcome = "queued"
			ev.Symbol = "pending"
		}
		ev.EventLink = "/feed?repo=" + repoName
		out = append(out, ev)
	}
	// Cap per-repo events (the caller aggregates + re-caps globally).
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func firstFrameID(findings []gateway.Finding) string {
	for _, f := range findings {
		if f.ID != "" {
			return f.ID
		}
	}
	return ""
}

// autoPRView adds the page's totals and per-loop display to autoPRData; the
// template only renders.
type autoPRView struct {
	autoPRData
	Loops     []autoPRLoopView
	Failing   []autoPRRepo
	Exhausted int
	Settled   int
	Attempted int
	QueueSum  int
	DeadSum   int
	DeadRepos string
}

type autoPRLoopView struct {
	autoPRLoop
	Steps []string // one per attempt slot: done, now or empty
	State string
}

func buildAutoPRView(d autoPRData) autoPRView {
	v := autoPRView{autoPRData: d}
	var dead []string
	for _, r := range d.Repos {
		v.Settled += r.Last24hSettled
		v.Attempted += r.Last24hAttempted
		v.QueueSum += r.QueueDepth
		v.DeadSum += r.DeadletterCount
		if r.DeadletterCount > 0 {
			dead = append(dead, r.Name)
		}
		if r.LastError != "" {
			v.Failing = append(v.Failing, r)
		}
	}
	v.DeadRepos = strings.Join(dead, ", ")
	for _, l := range d.ActiveLoops {
		lv := autoPRLoopView{autoPRLoop: l, State: "waiting for the agent's fix"}
		if l.Exhausted {
			v.Exhausted++
			lv.State = "exhausted, needs a person"
		} else if v.Now.Before(l.PausedUntil) {
			lv.State = "comments paused until " + l.PausedUntil.UTC().Format("15:04") + "Z (too many rejects in a row); pushes still gated"
		}
		max := l.MaxAttempts
		if max < l.AttemptCount {
			max = l.AttemptCount
		}
		for i := 1; i <= max; i++ {
			switch {
			case i < l.AttemptCount:
				lv.Steps = append(lv.Steps, "done")
			case i == l.AttemptCount:
				lv.Steps = append(lv.Steps, "now")
			default:
				lv.Steps = append(lv.Steps, "")
			}
		}
		v.Loops = append(v.Loops, lv)
	}
	return v
}

func autoPROutcomePill(outcome string) string {
	switch outcome {
	case "settled", "resolved":
		return "gw-pill-ok"
	case "deadlettered", "dropped":
		return "gw-pill-block"
	case "queued":
		return "gw-pill-warn"
	}
	return "gw-pill-off"
}

var autoPRTmpl = template.Must(template.New("autopr").Funcs(template.FuncMap{"icon": gwicons.HTML, "outcomePill": autoPROutcomePill}).Parse(`
{{if not .HasAny}}
<div class="gw-empty gw-ov-gap"><b>No repos configured yet.</b><br>Register a repo on <a href="/repos">Repos</a> and turn on its notifications under Setup; it then shows here with delivery stats and any open fix loops.</div>
{{else}}
<div class="gw-tiles gw-ov-gap">
<div class="gw-tile{{if .Exhausted}} gw-tile-warn{{end}}"><span class="gw-tile-label">Open loops</span><span class="gw-tile-value">{{len .Loops}}</span><span class="gw-tile-sub">{{if .Exhausted}}{{.Exhausted}} exhausted, waiting on a person{{else}}PRs an agent is fixing{{end}}</span></div>
<div class="gw-tile{{if .Attempted}}{{if eq .Settled .Attempted}} gw-tile-ok{{else}} gw-tile-warn{{end}}{{end}}"><span class="gw-tile-label">Comments settled</span><span class="gw-tile-value">{{if .Attempted}}{{.Settled}} / {{.Attempted}}{{else}}-{{end}}</span><span class="gw-tile-sub">last 24h</span></div>
<div class="gw-tile"><span class="gw-tile-label">Queue</span><span class="gw-tile-value">{{.QueueSum}}</span><span class="gw-tile-sub">comments waiting to deliver</span></div>
<div class="gw-tile{{if .DeadSum}} gw-tile-warn{{end}}"><span class="gw-tile-label">Deadletter</span><span class="gw-tile-value">{{.DeadSum}}</span><span class="gw-tile-sub">{{if .DeadRepos}}{{.DeadRepos}}{{else}}comments that gave up{{end}}</span></div>
</div>
{{if ne .ActiveTab "activity"}}{{range .Failing}}<div class="gw-callout gw-callout-warn gw-ov-gap">{{icon "warn"}}<div class="gw-grow"><b>{{.Name}}: comments are failing.</b> <code class="gw-apr-err">{{.LastError}}</code>{{if .LastErrorHint}}<div class="gw-muted">{{.LastErrorHint}}</div>{{end}}</div><a class="gw-btn gw-btn-sm" href="{{.EditURL}}">Setup</a></div>{{end}}{{end}}
{{if eq .ActiveTab "repos"}}
<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Repos</h2></div>
<table class="gw-table"><thead><tr><th>Repo</th><th>Status</th><th>Webhook</th><th class="gw-num">Queue</th><th class="gw-num">Deadletter</th><th class="gw-num">Loops</th><th class="gw-num">24h settled</th><th></th></tr></thead><tbody>
{{range .Repos}}<tr><td class="gw-name">{{.Name}}</td>
<td>{{if .LastError}}<span class="gw-pill gw-pill-warn">failing</span>{{else if .NotificationOn}}<span class="gw-pill gw-pill-ok">enabled</span>{{else}}<span class="gw-pill gw-pill-off">off</span>{{end}}</td>
<td>{{if .WebhookConfigured}}<code class="gw-apr-host">{{.WebhookURL}}</code>{{else}}<span class="gw-faint">-</span>{{end}}</td>
<td class="gw-num">{{if gt .QueueDepth 0}}<span class="gw-cnt gw-cnt-warn">{{.QueueDepth}}</span>{{else}}<span class="gw-faint">0</span>{{end}}</td>
<td class="gw-num">{{if gt .DeadletterCount 0}}<span class="gw-cnt gw-cnt-block">{{.DeadletterCount}}</span>{{else}}<span class="gw-faint">0</span>{{end}}</td>
<td class="gw-num">{{if gt .ActiveLoopCount 0}}{{.ActiveLoopCount}}{{else}}<span class="gw-faint">0</span>{{end}}</td>
<td class="gw-num" title="Left the delivery queue without being deadlettered. The gateway cannot confirm a comment was posted: a rejection on a ref with no open PR skips the comment step and settles the same way.">{{.Last24hSettled}}{{if gt .Last24hAttempted 0}} / {{.Last24hAttempted}}{{end}}{{if gt .Last24hDropped 0}} <span class="gw-faint" title="A comment held by the loop cooldown, then replaced by a later update before it was posted. Not a failure.">· {{.Last24hDropped}} dropped</span>{{end}}</td>
<td class="gw-actions"><a class="gw-btn gw-btn-sm gw-btn-ghost" href="{{.EditURL}}">Edit</a>{{if and $.AllowEdits (or (gt .QueueDepth 0) (gt .DeadletterCount 0))}}<form hx-post="/auto-pr/retry" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}' hx-confirm="Retry pending comment deliveries for {{.Name}}? Resets the retry backoff and re-queues any deadlettered comments so they deliver on the next poll."><input type="hidden" name="repo" value="{{.Name}}"><button type="submit" class="gw-btn gw-btn-sm" title="Reset the retry backoff and re-queue deadlettered comments">Retry now</button></form>{{end}}</td></tr>
{{end}}</tbody></table></div>
{{else if eq .ActiveTab "activity"}}
<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Recent activity</h2><span class="gw-spacer"></span><span class="gw-muted">last 24h</span></div>
{{if .RecentActivity}}<table class="gw-table"><thead><tr><th>Time</th><th>Repo</th><th>Ref</th><th>Outcome</th><th>Frame</th><th></th></tr></thead><tbody>
{{range .RecentActivity}}<tr><td><time class="gw-ts gw-ts-t" datetime="{{.Time.UTC.Format "2006-01-02T15:04:05Z"}}">{{.Time.UTC.Format "15:04"}}Z</time></td><td class="gw-name">{{.Repo}}</td><td><code>{{.Ref}}</code></td><td><span class="gw-pill gw-pill-plain {{outcomePill .Outcome}}">{{.Outcome}}</span></td><td>{{if .FrameID}}<code>{{.FrameID}}</code>{{end}}</td><td class="gw-actions"><a class="gw-btn gw-btn-sm gw-btn-ghost" href="{{.EventLink}}">View in feed</a></td></tr>
{{end}}</tbody></table>{{else}}<div class="gw-panel-body"><div class="gw-empty">No notification activity in the last 24 hours. A rejected push that fires a webhook or PR comment shows here.</div></div>{{end}}</div>
{{else}}
<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Open loops</h2><span class="gw-muted">each step is one attempt</span><span class="gw-spacer"></span>{{if .Loops}}<input type="search" class="gw-input gw-apr-q" id="autopr-loop-filter" placeholder="Filter by repo or PR #" autocomplete="off" aria-label="filter loops"><span class="gw-faint" id="autopr-loop-count">{{len .Loops}} loop{{if ne (len .Loops) 1}}s{{end}}</span>{{end}}</div>
{{if .Loops}}<table class="gw-table" id="autopr-loop-list"><thead><tr><th>Pull request</th><th>Attempt</th><th>Talking to</th><th>State</th><th></th></tr></thead><tbody>
{{range .Loops}}<tr class="gw-apr-loop" data-repo="{{.Repo}}" data-pr="{{.PRNumber}}"><td><b>{{.Repo}}</b> <span class="gw-tag">PR #{{.PRNumber}}</span></td>
<td><span class="gw-steps">{{range .Steps}}<i class="{{.}}"></i>{{end}}</span> <span class="gw-muted">{{.AttemptCount}}/{{.MaxAttempts}}</span></td>
<td>{{if .CurrentBot}}<code>{{.CurrentBot}}</code>{{else}}<span class="gw-faint">-</span>{{end}}</td>
<td>{{if .Exhausted}}<span class="gw-pill gw-pill-warn" title="No more bot mentions on this PR until it is reset">exhausted</span> {{end}}<span class="gw-muted">{{.State}}</span></td>
<td class="gw-actions">{{if .StickyURL}}<a class="gw-btn gw-btn-sm gw-btn-ghost" href="{{.StickyURL}}">View PR</a>{{end}}{{if $.AllowEdits}}<form hx-post="{{.ResetURL}}" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}' hx-confirm="Reset loop state for {{.Repo}} PR #{{.PRNumber}}? This deletes the per-PR state file."><button type="submit" class="gw-btn gw-btn-sm gw-btn-ghost">Reset</button></form>{{end}}</td></tr>
{{end}}</tbody></table>
<script>
(function(){
  var box=document.getElementById('autopr-loop-filter');
  if(!box)return;
  box.addEventListener('input',function(){
    var q=(box.value||'').toLowerCase().trim();
    var rows=document.querySelectorAll('#autopr-loop-list tr.gw-apr-loop');
    var shown=0;
    rows.forEach(function(el){
      var repo=(el.dataset.repo||'').toLowerCase(), pr=String(el.dataset.pr||'');
      var match=!q||repo.indexOf(q)!==-1||pr.indexOf(q)!==-1||('#'+pr).indexOf(q)!==-1;
      el.style.display=match?'':'none';
      if(match)shown++;
    });
    var c=document.getElementById('autopr-loop-count');
    if(c)c.textContent=shown+' of '+rows.length+' shown';
  });
})();
</script>
{{else}}<div class="gw-panel-body"><div class="gw-empty">No open fix loops. When the gateway rejects a push that has an open PR, the PR shows here while the agent works on a fix.</div></div>{{end}}</div>
{{end}}
{{end}}
`))

// renderAutoPR writes the /auto-pr body fragment into w (no shell chrome).
// Exposed for tests; the HTTP handler wraps the same render in the gateway shell.
func renderAutoPR(w *bytes.Buffer, data autoPRData) error {
	return autoPRTmpl.Execute(w, buildAutoPRView(data))
}

// autoPRTabStrip renders the four-tab header used by all Auto-PR sub-pages.
// activeTab is one of "dashboard" (active loops) | "repos" (per-repo table) |
// "activity" (recent activity feed) | "setup" (per-repo edit form). Inline
// styles keep the component self-contained (the shell embeds them with the
// page body).
// filterRepo narrows every per-repo list to the top bar's selected repo.
func (d *autoPRData) filterRepo(repo string) {
	var repos []autoPRRepo
	for _, x := range d.Repos {
		if x.Name == repo {
			repos = append(repos, x)
		}
	}
	var loops []autoPRLoop
	for _, x := range d.ActiveLoops {
		if x.Repo == repo {
			loops = append(loops, x)
		}
	}
	var events []autoPREvent
	for _, x := range d.RecentActivity {
		if x.Repo == repo {
			events = append(events, x)
		}
	}
	d.Repos, d.ActiveLoops, d.RecentActivity = repos, loops, events
}

func autoPRTabStrip(activeTab, repoQuery string, loops int) string {
	cls := func(t string) string {
		if t == activeTab {
			return ` class="active"`
		}
		return ""
	}
	setupHref, repoArg := "/auto-pr/config", ""
	if repoQuery != "" {
		setupHref += "?repo=" + repoQuery
		repoArg = "repo=" + repoQuery
	}
	link := func(tab string) string {
		switch {
		case tab == "" && repoArg == "":
			return "/auto-pr"
		case tab == "":
			return "/auto-pr?" + repoArg
		case repoArg == "":
			return "/auto-pr?tab=" + tab
		}
		return "/auto-pr?tab=" + tab + "&amp;" + repoArg
	}
	n := ""
	if loops >= 0 {
		n = ` <span class="gw-faint">` + strconv.Itoa(loops) + `</span>`
	}
	return `<div class="gw-ov-head"><h1>Auto-PR</h1><span class="gw-muted">a rejected push on a PR branch gets a comment that asks the agent to fix it</span></div>
<nav class="gw-tabs gw-apr-tabs">
<a href="` + link("") + `"` + cls("dashboard") + `>Loops` + n + `</a>
<a href="` + link("repos") + `"` + cls("repos") + `>Repos</a>
<a href="` + link("activity") + `"` + cls("activity") + `>Activity</a>
<a href="` + setupHref + `"` + cls("setup") + `>Setup</a>
</nav>`
}

// autoPRHandler is the HTTP handler for /auto-pr (Dashboard tab). Validates
// path, collects cross-repo notification data, renders body, wraps in shell.
func autoPRHandler(policyRoot string, allowEdits bool, csrfToken func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auto-pr" {
			http.NotFound(w, r)
			return
		}
		tab := r.URL.Query().Get("tab")
		if tab != "repos" && tab != "activity" {
			tab = "dashboard"
		}
		repo := selectedRepo(r, policyRoot)
		data := collectAutoPR(policyRoot, time.Now())
		if repo != "" {
			data.filterRepo(repo)
		}
		data.ActiveTab = tab
		data.AllowEdits = allowEdits
		data.CSRFToken = csrfToken()
		var body bytes.Buffer
		body.WriteString(autoPRTabStrip(tab, repo, len(data.ActiveLoops)))
		if err := renderAutoPR(&body, data); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		renderGwShell(w, gwLayout{
			Title:   "Auto-PR",
			V2:      true,
			Chrome:  buildChrome("auto-pr", repo, policyRoot),
			Content: template.HTML(body.String()),
		})
	}
}

// autoPRRetryHandler resets the comment-delivery backoff for one repo and
// re-queues any deadlettered records, so a fixed upstream token delivers on the
// next ~5s poll instead of waiting out a multi-hour backoff. This is the
// operator's server-free recovery from a wrong/missing token scope - no editing
// queue files on the box. POST + CSRF + --allow-edits.
func autoPRRetryHandler(policyRoot string, allowEdits bool, csrfToken func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auto-pr/retry" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !allowEdits {
			http.Error(w, "edits disabled", http.StatusForbidden)
			return
		}
		if !csrfOK(r, csrfToken()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		repo := r.FormValue("repo")
		if !validRepoName(repo) || repo == "_repos" {
			http.Error(w, "invalid repo", http.StatusBadRequest)
			return
		}
		queuePath := filepath.Join(policyRoot, repo, "pr-comment-queue.jsonl")
		dlPath := filepath.Join(policyRoot, repo, "pr-comment-deadletter.jsonl")
		// Requeue deadletter first (moves them into the queue), then reset the
		// whole queue's backoff so everything retries on the next poll.
		requeued, err := notification.RequeueDeadletter(queuePath, dlPath)
		if err != nil {
			http.Error(w, "requeue deadletter: "+err.Error(), http.StatusInternalServerError)
			return
		}
		reset, err := notification.ResetQueueBackoff(queuePath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = gateway.AppendEvent(policyRoot, gateway.Event{
			Event: "retry-requested", Repo: repo, OK: true,
			Payload: map[string]any{"reset": reset, "requeued": requeued},
		})
		redirectAfterAction(w, r, "/auto-pr?tab=repos")
	}
}

// autoPRSetupHandler is the HTTP handler for /auto-pr/config (Setup tab).
// Renders the per-repo notification rail edit form. With no ?repo= param,
// shows a repo picker. The form reuses renderNotificationRailSection with
// the panel embed style + return_to=/auto-pr/config so save redirects back.
func autoPRSetupHandler(policyRoot string, allowEdits bool, csrfToken func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auto-pr/config" {
			http.NotFound(w, r)
			return
		}
		repo := ""
		if q := r.URL.Query().Get("repo"); validRepoName(q) {
			repo = q
		}
		saveErr := r.URL.Query().Get("notifrail_err")
		saveOK := r.URL.Query().Get("notifrail") == "saved"

		var body bytes.Buffer
		body.WriteString(autoPRTabStrip("setup", repo, -1))

		repos := listConfiguredRepos(policyRoot)
		// Active repo dropdown - same shape as /policy. Always rendered, even
		// with no repo selected, so the operator can switch repos without
		// scrolling back up to the topbar.
		body.WriteString(renderAutoPRRepoPicker(repos, repo))

		if repo == "" {
			if len(repos) == 0 {
				body.WriteString(`<div class="gw-empty gw-ov-gap">No repos registered yet. <a href="/repos">Register a repo</a> first, then come back to set up its notifications.</div>`)
			} else {
				body.WriteString(`<div class="gw-empty gw-ov-gap">Pick a repo above to set up its notifications.</div>`)
			}
		} else {
			view := loadNotifRailView(policyRoot, repo)
			token := ""
			if csrfToken != nil {
				token = csrfToken()
			}
			renderNotificationRailSectionWith(&body, repo, view, allowEdits, token, saveErr, saveOK, notifRailRenderOpts{
				ReturnTo: "/auto-pr/config",
				Embed:    "panel",
			})
		}

		renderGwShell(w, gwLayout{
			Title:   "Auto-PR setup",
			V2:      true,
			Chrome:  buildChrome("auto-pr", repo, policyRoot),
			Content: template.HTML(body.String()),
		})
	}
}

// renderAutoPRRepoPicker emits the Active repo section used by the Setup tab.
// Same shape as the /policy page's picker (Editing: <select>), wrapped in a
// frame so it visually matches the rest of the Auto-PR tabs.
func renderAutoPRRepoPicker(repos []string, current string) string {
	var b bytes.Buffer
	b.WriteString(`<div class="gw-ctxbar gw-ov-gap"><label class="gw-ctxbar-lbl" for="gw-autopr-repo">Repo</label>`)
	if len(repos) == 0 {
		b.WriteString(`<span class="gw-muted">No repos registered. <a href="/repos">Register one on Repos</a></span>`)
	} else {
		b.WriteString(`<select class="gw-input gw-ctxbar-repo" name="repo" id="gw-autopr-repo" onchange="if(this.value===''){window.location='/auto-pr/config'}else if(this.value==='__repos'){window.location='/repos'}else{window.location='/auto-pr/config?repo='+encodeURIComponent(this.value)}">`)
		if current == "" {
			b.WriteString(`<option value="" selected>pick a repo</option>`)
		}
		for _, r := range repos {
			sel := ""
			if r == current {
				sel = " selected"
			}
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(r), sel, html.EscapeString(r))
		}
		b.WriteString(`<option value="__repos">Manage repos</option>`)
		b.WriteString(`</select>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// listConfiguredRepos returns the registered repos under policyRoot, sorted
// alphabetically. Delegates to listGatewayRepos (globs */gateway.toml) so it
// resolves the activation symlinks - a prior os.ReadDir + DirEntry.IsDir() walk
// skipped every symlinked repo, leaving the Setup tab's repo dropdown empty.
func listConfiguredRepos(policyRoot string) []string {
	return listGatewayRepos(policyRoot)
}
