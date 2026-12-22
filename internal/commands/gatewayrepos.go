// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nimblegate/internal/gateway"
)

// reposPageOpts carries per-request context for the /repos page renderer.
type reposPageOpts struct {
	Repo       string // top-bar filter; "" = all repos
	AllowEdits bool
	CSRFToken  string
	PolicyRoot string
	ReposRoot  string
	Chrome     chromeData
	// ArchivedNotice, when set, renders a "just archived" banner naming the repo
	// (set from the ?archived=<name> param after the archive action redirects
	// back here instead of jumping to /policy). Already validated by the caller.
	ArchivedNotice string
}

// repoRow is one row in the active-repos table.
type repoRow struct {
	Name          string
	UpstreamURL   string
	Enabled       bool
	Observe       bool
	CredentialSet bool
	// CredentialHardened: the push token is the relay user's alone.
	CredentialHardened bool
	CredentialUpdated  time.Time
	CommentTokenSet    bool
	ProtectedRefs      []string
	FrameCount         int
	Issues             []gateway.SkeletonIssue // skeleton verify findings; empty = fully wired
	RelayFailing       bool                    // latest relay outcome for this repo was a failure
	NewKitFrames       int                     // frames added to its applied kits since it applied them
	LastPushAgo        string                  // "" = no push recorded
}

// renderReposHTTP is the HTTP entry point for GET /repos.
func renderReposHTTP(w http.ResponseWriter, r *http.Request, opts reposPageOpts) {
	var buf bytes.Buffer
	if err := renderReposPage(&buf, opts); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderGwShell(w, gwLayout{
		Title:     "Repos",
		V2:        true,
		CSRFToken: opts.CSRFToken,
		Chrome:    opts.Chrome,
		Content:   template.HTML(buf.String()),
	})
}

// renderReposPage writes the /repos content fragment to w.
func renderReposPage(w io.Writer, opts reposPageOpts) error {
	activeRepos := listGatewayRepos(opts.PolicyRoot)
	archivedRepos := gateway.ListArchivedRepos(opts.PolicyRoot)

	// Latest live relay outcome per repo. Surfaces a silently-failing relay -
	// pushes the gateway accepted but couldn't deliver upstream.
	lastPush := gateway.LastPushRelays(opts.PolicyRoot)
	lastDecision := map[string]time.Time{}
	for _, d := range gateway.ReadDecisions(opts.PolicyRoot, 1) {
		if d.Time.After(lastDecision[d.Repo]) {
			lastDecision[d.Repo] = d.Time
		}
	}
	now := time.Now()

	var rows []repoRow
	for _, name := range activeRepos {
		if opts.Repo != "" && name != opts.Repo {
			continue
		}
		// The backstop records its own outcome: a failing pass flips the badge
		// even with no push since, and a clean pass after a failed branch push
		// clears it, since the upstream then holds what that push carried.
		rs, haveStatus := gateway.ReadRelayStatus(opts.PolicyRoot, name)
		push, havePush := lastPush[name]
		row := repoRow{Name: name, RelayFailing: (haveStatus && !rs.OK) || (havePush && !push.OK && !push.Recovered(rs, haveStatus))}
		p, err := (gateway.FilePolicyStore{Root: opts.PolicyRoot}).Load(name)
		if err == nil {
			row.UpstreamURL = p.UpstreamURL
			row.Enabled = p.Enabled
			row.Observe = p.Observe
			row.ProtectedRefs = p.ProtectedRefs
		}
		row.CredentialSet = fileExists(filepath.Join(opts.PolicyRoot, name, "credential"))
		row.CredentialHardened = row.CredentialSet && gateway.CredentialHeldByRelay(opts.PolicyRoot, name, gateway.RelaySocketPath())
		if fi, ok := gateway.CredentialUpdatedAt(opts.PolicyRoot, name); ok {
			row.CredentialUpdated = fi.ModTime()
		}
		row.CommentTokenSet = fileExists(filepath.Join(opts.PolicyRoot, name, "comment-credential"))
		cfg, err := readFullConfig(filepath.Join(opts.PolicyRoot, name, "appframes.toml"))
		if err == nil {
			row.FrameCount = len(cfg.Frames.Enabled)
		}
		fp, err := gateway.LoadFramePolicy(opts.PolicyRoot, name)
		if err == nil {
			row.FrameCount = len(fp.Enabled)
		}
		row.NewKitFrames = countNewKitFrames(newKitFrames(opts.PolicyRoot, name))
		if t, ok := lastDecision[name]; ok {
			row.LastPushAgo = formatAgo(now.Sub(t))
		}
		if opts.ReposRoot != "" {
			issues, _ := (gateway.Skeleton{PolicyRoot: opts.PolicyRoot, ReposRoot: opts.ReposRoot}).Verify(name)
			row.Issues = issues
		}
		rows = append(rows, row)
	}

	fmt.Fprintf(w, `<div class="gw-ov-head"><h1>Repos</h1><span class="gw-muted">%d registered</span></div>`, len(activeRepos))
	if opts.AllowEdits {
		fmt.Fprint(w, `<p class="gw-ov-note">Each repo the gateway guards. Its settings are under its card; rarely used actions are in the <b>···</b> menu.</p>`)
	} else {
		fmt.Fprint(w, `<p class="gw-ov-note">Each repo the gateway guards. Read-only: start the dashboard with <code>--allow-edits</code> to add or change repos.</p>`)
	}

	if opts.ArchivedNotice != "" {
		fmt.Fprintf(w, `<div class="gw-callout gw-callout-ok gw-ov-gap gw-justregistered"><div class="gw-grow"><b>%s</b> archived. Find it under <b>Archived repos</b> below to restore it or delete it permanently.</div></div>`, htmlEsc(opts.ArchivedNotice))
	}

	// Toolbar: Add repo and Upstream tokens open their forms below it; the
	// filter hides cards by name.
	fmt.Fprint(w, `<div class="gw-repos-bar gw-ov-gap">`)
	if opts.AllowEdits {
		expanded := "false"
		if len(activeRepos) == 0 {
			expanded = "true"
		}
		fmt.Fprintf(w, `<button type="button" class="gw-btn gw-btn-primary" data-gw-toggle="gw-repos-add" aria-expanded="%s">+ Add repo</button>`, expanded)
		if len(rows) > 0 {
			fmt.Fprint(w, `<button type="button" class="gw-btn" data-gw-toggle="gw-repos-tokens" aria-expanded="false">Upstream tokens</button>`)
		}
	}
	fmt.Fprint(w, `<span class="gw-spacer"></span>`)
	if len(rows) > 1 {
		fmt.Fprint(w, `<input type="search" class="gw-input gw-repos-q" id="gw-repos-filter" placeholder="Filter repos" aria-label="filter repos" autocomplete="off">`)
	}
	fmt.Fprint(w, `</div>`)
	if opts.AllowEdits {
		hidden := " hidden"
		if len(activeRepos) == 0 {
			hidden = ""
		}
		fmt.Fprintf(w, `<div class="gw-panel gw-ov-gap gw-add-repo" id="gw-repos-add"%s><div class="gw-panel-head"><h2>Add a repo</h2></div><div class="gw-panel-body">%s</div></div>`, hidden, reposAddFormInner(opts))
		if len(rows) > 0 {
			fmt.Fprint(w, `<div class="gw-panel gw-ov-gap" id="gw-repos-tokens" hidden>`)
			renderTokenSection(w, rows, opts)
			fmt.Fprint(w, `</div>`)
		}
	}

	renderRepoIssuesBanner(w, rows, opts)

	if len(rows) > 0 {
		renderRepoTable(w, rows, opts)
	}

	if len(archivedRepos) > 0 {
		fmt.Fprintf(w, `<details class="gw-panel gw-ov-gap gw-archived"><summary class="gw-archived-sum">Archived repos <span class="gw-faint">%d</span></summary>`, len(archivedRepos))
		for _, name := range archivedRepos {
			fmt.Fprintf(w, `<div class="gw-arch-row"><span class="gw-name">%s</span><span class="gw-spacer"></span>`, htmlEsc(name))
			if opts.AllowEdits {
				fmt.Fprintf(w, `<form hx-post="/policy/repo/restore" hx-headers='{"X-CSRF-Token":"%s"}'><input type="hidden" name="name" value="%s"><button type="submit" class="gw-btn gw-btn-sm">Restore</button></form>`,
					htmlEsc(opts.CSRFToken), htmlEsc(name))
				fmt.Fprintf(w, `<form hx-post="/policy/repo/delete" hx-headers='{"X-CSRF-Token":"%s"}' hx-confirm="Permanently delete %s? This removes its bare repo (all git history) and policy/credential from the gateway. The upstream is untouched and other repos are unaffected. This cannot be undone."><input type="hidden" name="name" value="%s"><button type="submit" class="gw-btn gw-btn-sm gw-btn-danger">Delete permanently</button></form>`,
					htmlEsc(opts.CSRFToken), htmlEsc(name), htmlEsc(name))
			}
			fmt.Fprint(w, `</div>`)
		}
		fmt.Fprint(w, `</details>`)
	}

	if len(rows) == 0 && len(archivedRepos) == 0 {
		msg := "No repos registered yet. Add one with the form above."
		if !opts.AllowEdits {
			msg = "No repos registered yet. Start the dashboard with --allow-edits to add one."
		}
		fmt.Fprintf(w, `<div class="gw-empty gw-ov-gap">%s</div>`, msg)
	}
	return nil
}

// reposAddFormInner returns the inner <form> HTML for adding a repo, matching
// the addRepoForm template shape but without the outer <details> wrapper (since
// the /repos page supplies its own collapsible wrapper).
func reposAddFormInner(opts reposPageOpts) string {
	return fmt.Sprintf(`<form hx-post="/policy/repo/add" hx-headers='{"X-CSRF-Token":"%s"}' hx-encoding="application/x-www-form-urlencoded" hx-target="body" hx-swap="outerHTML"><label>Name <input type="text" name="name" required pattern="[a-z0-9][a-z0-9._\-]*" placeholder="my-repo" title="Lowercase letters, numbers, dots (.), hyphens (-) and underscores (_). Must start with a letter or number. No spaces, no uppercase."></label><p class="sub">Lowercase letters, numbers, dots, hyphens, underscores. Must start with a letter or number.</p><label>Upstream URL <input type="text" name="upstream" required pattern="\s*(?![A-Za-z0-9+.\-]+::)[^\-\s].*" title="an https://, ssh://, git@host:path or local path URL; must not start with - or use a helper:: prefix" placeholder="https://github.com/owner/repo.git"></label><p class="sub">The repo's <b>HTTPS</b> clone URL (e.g. <code>https://github.com/owner/repo.git</code>) - not the <code>git@…</code> SSH form. The token below authenticates it; works for private repos too.</p><label>Upstream credential <input type="password" name="upstream_credential" autocomplete="new-password" placeholder="PAT / deploy token (optional, stored mode 0640, never logged)"></label><label>Protected refs <input type="text" name="protected_refs" value="refs/heads/*" placeholder="refs/heads/* refs/heads/main refs/heads/release/*" title="space-separated full ref names; bare branch names like &#34;main&#34; are auto-prefixed with refs/heads/. A trailing /* is recursive: &#34;refs/heads/*&#34; gates every branch at any depth, including agent/x and feature/x."></label><p class="sub">Default <code>refs/heads/*</code> gates <b>every</b> branch (required for the auto-PR loop). Gates push content only; branch deletion is separate, so main stays protected while feature branches remain deletable.</p><fieldset class="gw-status-fieldset"><legend>Status</legend><label><input type="checkbox" name="enabled" value="1" checked> enabled</label><label><input type="checkbox" name="observe" value="1"> observe-only</label></fieldset><p class="gw-add-note">The <b>Core</b> kit (21 catastrophic-prevention frames) is applied automatically. After registering, refine it on the repo&#39;s Policy page: apply additional kits (Web app, CF Pages, CF Workers, Security strict) or tick individual frames.</p><button type="submit">Register repo</button><p class="sub">First push will auto-scan and recommend more.</p></form>`,
		htmlEsc(opts.CSRFToken))
}

// renderRepoTable writes one card per active repo: name and upstream, its
// state as pills and facts, a Policy button, the rarely used actions in a
// menu, and its settings form in a fold.
func renderRepoTable(w io.Writer, rows []repoRow, opts reposPageOpts) {
	fmt.Fprint(w, `<div class="gw-repocards gw-ov-gap" id="gw-repocards">`)
	for _, row := range rows {
		fmt.Fprintf(w, `<div class="gw-panel gw-repocard" data-repo="%s"><div class="gw-repocard-row">`, htmlEsc(row.Name))
		fmt.Fprintf(w, `<div class="gw-repocard-title"><a class="gw-repocard-name" href="/policy?repo=%s">%s</a><span class="gw-repocard-url">%s</span></div>`,
			htmlEsc(row.Name), htmlEsc(row.Name), htmlEsc(row.UpstreamURL))

		fmt.Fprint(w, `<div class="gw-repocard-facts">`)
		switch {
		case !row.Enabled:
			fmt.Fprint(w, `<span class="gw-pill gw-pill-off">off</span>`)
		case row.Observe:
			fmt.Fprint(w, `<span class="gw-pill gw-pill-warn" title="Findings are recorded; pushes are never rejected">observe</span>`)
		default:
			fmt.Fprint(w, `<span class="gw-pill gw-pill-ok" title="BLOCK findings reject the push">enforce</span>`)
		}
		if row.RelayFailing {
			fmt.Fprint(w, `<span class="gw-pill gw-pill-block" title="The gateway accepted pushes but the most recent relay to the upstream FAILED - pushes are not reaching your real host. Run nimblegate gateway doctor for the cause.">relay failing</span>`)
		}
		switch {
		case row.CredentialHardened:
			fmt.Fprint(w, `<span class="gw-pill gw-pill-info" title="Hardened: only the relay user can read the push token">credential set (hardened)</span>`)
		case row.CredentialSet:
			fmt.Fprint(w, `<span class="gw-pill gw-pill-plain">credential set</span>`)
		case isSSHUpstream(row.UpstreamURL):
			fmt.Fprint(w, `<span class="gw-pill gw-pill-off" title="SSH relay: uses the gateway's SSH identity, no per-repo credential needed">credential n/a (SSH)</span>`)
		case gateway.IsLocalUpstream(row.UpstreamURL):
			fmt.Fprint(w, `<span class="gw-pill gw-pill-off" title="Local path: the relay pushes to a repository on this machine, no credential needed">credential n/a (local)</span>`)
		default:
			fmt.Fprint(w, `<span class="gw-pill gw-pill-warn" title="No push token: the relay cannot authenticate to an HTTPS upstream">credential unset</span>`)
		}
		if row.NewKitFrames > 0 {
			fmt.Fprintf(w, `<a class="gw-pill gw-pill-warn" href="/policy?repo=%s" title="Kits this repo applied gained frames in a newer version. Open its policy to review them; nothing is enabled until you add them.">%d new kit %s</a>`,
				url.QueryEscape(row.Name), row.NewKitFrames, plural(row.NewKitFrames, "frame", "frames"))
		}
		fmt.Fprintf(w, `<span class="gw-kv"><b>%d</b> frames</span>`, row.FrameCount)
		if len(row.ProtectedRefs) > 0 {
			fmt.Fprintf(w, `<span class="gw-kv">gates <b>%s</b></span>`, htmlEsc(strings.Join(row.ProtectedRefs, " ")))
		}
		if row.LastPushAgo != "" {
			fmt.Fprintf(w, `<span class="gw-kv">last push <b>%s</b></span>`, htmlEsc(row.LastPushAgo))
		} else {
			fmt.Fprint(w, `<span class="gw-kv gw-faint">no pushes yet</span>`)
		}
		fmt.Fprint(w, `</div>`)

		fmt.Fprintf(w, `<div class="gw-repocard-actions"><a class="gw-btn gw-btn-sm" href="/policy?repo=%s">Policy</a>`, htmlEsc(row.Name))
		if opts.AllowEdits {
			fmt.Fprint(w, `<details class="gw-dropdown"><summary class="gw-btn gw-btn-sm gw-btn-ghost" aria-label="more actions">···</summary><div class="gw-dropdown-items">`)
			if row.UpstreamURL != "" {
				fmt.Fprintf(w, `<form hx-post="/policy/repo/repair" hx-headers='{"X-CSRF-Token":"%s"}' hx-encoding="application/x-www-form-urlencoded" hx-confirm="Mirror %s's branches + tags from the upstream into the gateway? Existing pushes are unaffected."><input type="hidden" name="repo" value="%s"><input type="hidden" name="operation" value="sync-from-upstream"><button type="submit" class="gw-dropdown-item">Sync from upstream</button></form>`,
					htmlEsc(opts.CSRFToken), htmlEsc(row.Name), htmlEsc(row.Name))
			}
			if row.Observe {
				fmt.Fprintf(w, `<form hx-post="/policy/repo/observe" hx-headers='{"X-CSRF-Token":"%s"}' hx-encoding="application/x-www-form-urlencoded" hx-confirm="Switch %s to ENFORCE? Pushes with a policy violation will be rejected."><input type="hidden" name="name" value="%s"><input type="hidden" name="observe" value="0"><button type="submit" class="gw-dropdown-item" title="Currently observe-only (advisory), switch to enforcing">Switch to enforce</button></form>`,
					htmlEsc(opts.CSRFToken), htmlEsc(row.Name), htmlEsc(row.Name))
			} else {
				fmt.Fprintf(w, `<form hx-post="/policy/repo/observe" hx-headers='{"X-CSRF-Token":"%s"}' hx-encoding="application/x-www-form-urlencoded" hx-confirm="Switch %s to OBSERVE-only? Would-blocks are recorded but the push is relayed anyway."><input type="hidden" name="name" value="%s"><input type="hidden" name="observe" value="1"><button type="submit" class="gw-dropdown-item" title="Currently enforcing, switch to observe-only (advisory)">Switch to observe</button></form>`,
					htmlEsc(opts.CSRFToken), htmlEsc(row.Name), htmlEsc(row.Name))
			}
			fmt.Fprintf(w, `<div class="gw-dropdown-sep"></div><form hx-post="/policy/repo/archive" hx-headers='{"X-CSRF-Token":"%s"}' hx-confirm="Archive %s? Files preserved in _repos/; pushes will fail until restored."><input type="hidden" name="name" value="%s"><button type="submit" class="gw-dropdown-item gw-dropdown-danger">Archive</button></form>`,
				htmlEsc(opts.CSRFToken), htmlEsc(row.Name), htmlEsc(row.Name))
			fmt.Fprint(w, `</div></details>`)
		}
		fmt.Fprint(w, `</div></div>`)
		if opts.AllowEdits {
			fmt.Fprint(w, repoSettingsForm(row, opts.CSRFToken))
		}
		fmt.Fprint(w, `</div>`)
	}
	fmt.Fprint(w, `</div>`)
}

// repoSettingsForm renders the collapsible Edit-repo-settings form for one repo.
// Posts to /policy/repo/settings (the handler is shared; only the render moved).
func repoSettingsForm(row repoRow, csrf string) string {
	refs := strings.Join(row.ProtectedRefs, " ")
	return fmt.Sprintf(`<details class="gw-edit-settings"><summary class="gw-section-head">Edit settings for <strong>%s</strong></summary><form hx-post="/policy/repo/settings" hx-headers='{"X-CSRF-Token":"%s"}' hx-encoding="application/x-www-form-urlencoded" hx-target="body" hx-swap="outerHTML"><input type="hidden" name="repo" value="%s"><label>Upstream URL <input type="text" name="upstream" required pattern="\s*(?![A-Za-z0-9+.\-]+::)[^\-\s].*" title="an https://, ssh://, git@host:path or local path URL; must not start with - or use a helper:: prefix" value="%s" placeholder="https://github.com/owner/repo.git"></label><p class="sub">The repo's <b>HTTPS</b> clone URL (not the <code>git@</code> SSH form). Change the token separately via the rotate-credential section below.</p><label>Protected refs <input type="text" name="protected_refs" value="%s" placeholder="refs/heads/main refs/heads/release/*" title="space-separated; bare names like main are auto-prefixed refs/heads/. Use refs/heads/* to gate every branch."></label><p class="sub">Space-separated. Use <code>refs/heads/*</code> to gate <b>every</b> branch (required for the auto-PR loop). This gates push content only; branch deletion is separate, so main stays protected while feature branches remain deletable.</p><button type="submit">Save settings</button></form></details>`,
		htmlEsc(row.Name), htmlEsc(csrf), htmlEsc(row.Name), htmlEsc(row.UpstreamURL), htmlEsc(refs))
}

// renderRepoIssuesBanner emits a "Issues to address" section listing every
// skeleton-verify finding across all rows, with a one-click Repair button
// for each auto-repairable finding. Renders nothing when all rows are clean
// - answering the user's ask "if click does nothing, tell me what's missing"
// at the page level rather than per-handler.
func renderRepoIssuesBanner(w io.Writer, rows []repoRow, opts reposPageOpts) {
	var total int
	for _, r := range rows {
		total += len(r.Issues)
	}
	if total == 0 {
		return
	}
	fmt.Fprintf(w, `<div class="gw-callout gw-callout-warn gw-ov-gap"><div class="gw-grow"><b>Issues to address (%d).</b> <span class="gw-muted">Each is a file the gateway expected and did not find. Repair reseeds defaults; a missing bare repo or credential needs you.</span></div></div>`, total)
	fmt.Fprint(w, `<div class="gw-panel gw-ov-gap gw-repo-issues"><table class="gw-table"><thead><tr><th>Repo</th><th>File</th><th>Severity</th><th>Issue</th><th></th></tr></thead><tbody>`)
	for _, row := range rows {
		for _, iss := range row.Issues {
			fmt.Fprint(w, `<tr>`)
			fmt.Fprintf(w, `<td class="gw-name">%s</td>`, htmlEsc(row.Name))
			fmt.Fprintf(w, `<td><code>%s</code></td>`, htmlEsc(iss.File))
			sevClass := "gw-pill-warn"
			if iss.Severity == gateway.IssueBlocking {
				sevClass = "gw-pill-block"
			}
			fmt.Fprintf(w, `<td><span class="gw-pill gw-pill-plain %s">%s</span></td>`, sevClass, htmlEsc(string(iss.Severity)))
			fmt.Fprintf(w, `<td>%s<div class="gw-muted">%s</div></td>`, htmlEsc(iss.What), htmlEsc(iss.Why))
			fmt.Fprint(w, `<td class="gw-actions">`)
			if iss.Repair != "" && opts.AllowEdits {
				btn := "Repair"
				if iss.Repair == "sync-from-upstream" {
					btn = "Sync"
				}
				fmt.Fprintf(w,
					`<form hx-post="/policy/repo/repair" hx-headers='{"X-CSRF-Token":"%s"}' hx-encoding="application/x-www-form-urlencoded"><input type="hidden" name="repo" value="%s"><input type="hidden" name="operation" value="%s"><button type="submit" class="gw-btn gw-btn-sm">%s</button></form>`,
					htmlEsc(opts.CSRFToken), htmlEsc(row.Name), htmlEsc(iss.Repair), btn)
			} else {
				fmt.Fprint(w, `<span class="gw-faint">operator action</span>`)
			}
			fmt.Fprint(w, `</td></tr>`)
		}
	}
	fmt.Fprint(w, `</tbody></table></div>`)
}

// fileExists reports whether path exists (used for credential detection).
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// isSSHUpstream is a package-local thunk over gateway.IsSSHUpstream so the
// dashboard code reads the same way as before the helper was promoted up
// into the gateway package (where the skeleton verifier also needs it).
func isSSHUpstream(url string) bool { return gateway.IsSSHUpstream(url) }

// renderTokenSection writes the Upstream tokens panel: per-repo token state
// (never a token value) and the form to set, rotate, harden or un-harden.
func renderTokenSection(w io.Writer, rows []repoRow, opts reposPageOpts) {
	relayUp := gateway.RelayPing(gateway.RelaySocketPath()) == nil
	fmt.Fprint(w, `<div class="gw-panel-head"><h2>Upstream tokens</h2></div><div class="gw-panel-body gw-rotate-credential"><p class="gw-muted gw-ov-note">Set or replace a repo&#39;s push token. <b>Standard</b>: the dashboard and relay read the token from a file. <b>Hardened</b>: the token goes to the relay service, and only the relay user can read it; the dashboard shows only when it was set. A hardened repo posts PR comments only with its own <b>comment token</b>, one that can comment but not push (on GitHub: a fine-grained token with only Pull requests: write).</p>`)
	fmt.Fprint(w, `<table class="gw-table gw-tokens-table"><thead><tr><th>Repo</th><th>Push token</th><th>Mode</th><th>Comment token</th></tr></thead><tbody>`)
	for _, r := range rows {
		push, mode := "not set", "-"
		switch {
		case isSSHUpstream(r.UpstreamURL):
			push = "n/a (SSH)"
		case gateway.IsLocalUpstream(r.UpstreamURL):
			push = "n/a (local)"
		case r.CredentialSet:
			push = "set, updated " + r.CredentialUpdated.UTC().Format("2006-01-02 15:04") + "Z"
			mode = "standard"
			if r.CredentialHardened {
				mode = "hardened"
			}
		}
		comment := "-"
		switch {
		case r.CommentTokenSet:
			comment = "set"
		case r.CredentialHardened:
			comment = "none: PR comments off"
		}
		fmt.Fprintf(w, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`, htmlEsc(r.Name), htmlEsc(push), mode, htmlEsc(comment))
	}
	fmt.Fprint(w, `</tbody></table>`)
	fmt.Fprintf(w, `<form class="gw-credform" hx-post="/policy/repo/credential" hx-headers='{"X-CSRF-Token":"%s"}' hx-encoding="application/x-www-form-urlencoded"><label>Repo <select name="repo" required>`, htmlEsc(opts.CSRFToken))
	for _, r := range rows {
		fmt.Fprintf(w, `<option value="%s">%s</option>`, htmlEsc(r.Name), htmlEsc(r.Name))
	}
	hardenedOpt := `<option value="hardened">hardened</option>`
	if !relayUp {
		hardenedOpt = `<option value="hardened" disabled>hardened (relay service not running)</option>`
	}
	fmt.Fprintf(w, `</select></label><label>Push token <input type="password" name="upstream_credential" autocomplete="new-password" placeholder="PAT / deploy token: replaces the current one"></label><label>Mode <select name="mode"><option value="">keep current</option><option value="standard">standard</option>%s</select></label><label>Comment token <input type="password" name="comment_credential" autocomplete="new-password" placeholder="optional: can comment on PRs, cannot push"></label><label><input type="checkbox" name="remove_comment" value="1"> remove comment token</label><button type="submit">Save tokens</button><p class="gw-credform-note">Switching to hardened hands the stored token to the relay service; switching back needs the token pasted again. Tokens are never shown, logged or put in events.</p></form></div>`, hardenedOpt)
}
