// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"time"
)

// settingsTabStrip renders the Settings page tab header. activeTab is
// "system" (default) | "display" | "links" | "about". Same CSS class as Auto-PR /
// Policy so all three tabbed pages share a consistent visual.
func settingsTabStrip(activeTab string) string {
	cls := func(t string) string {
		if t == activeTab {
			return ` class="active"`
		}
		return ""
	}
	return `<nav class="gw-tabs gw-settings-tabs">
<a href="/settings?tab=system"` + cls("system") + `>System</a>
<a href="/settings?tab=display"` + cls("display") + `>Display</a>
<a href="/settings?tab=links"` + cls("links") + `>Commit links</a>
<a href="/settings?tab=about"` + cls("about") + `>About</a>
</nav>`
}

const displayPrefsHTML = `<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Display preferences</h2><span class="gw-muted">kept in this browser only; clearing browser data resets them</span></div><div class="gw-panel-body gw-setgrid">
<label for="set-sidebar">Sidebar starts</label><select class="gw-input" id="set-sidebar" data-setting="gwrail"><option value="expanded">expanded</option><option value="collapsed">collapsed</option></select>
<label for="set-feed">Feed auto-refresh</label><select class="gw-input" id="set-feed" data-setting="gwfeedinterval"><option value="0">Off</option><option value="5">every 5s</option><option value="15">every 15s</option><option value="30">every 30s</option></select>
<label for="set-tz">Timestamp timezone</label><select class="gw-input" id="set-tz" data-setting="gwtz"><option value="local">Local</option><option value="utc">Server (UTC)</option></select>
<label for="set-color">Timestamp color</label><select class="gw-input" id="set-color" data-setting="gwtc"><option value="on">On</option><option value="off">Off</option></select>
<label for="set-day">Day grouping</label><select class="gw-input" id="set-day" data-setting="gwday"><option value="on">On</option><option value="off">Off</option></select>
</div></div>`

const aboutStaticHTML = `<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>License</h2></div><div class="gw-panel-body gw-stack">
<p class="gw-about-p">nimblegate is free and open source under the <a href="https://github.com/nimblegate/nimblegate/blob/main/LICENSE" target="_blank" rel="noopener">GNU Affero General Public License v3.0</a> (AGPL-3.0-only). <a href="https://github.com/nimblegate/nimblegate" target="_blank" rel="noopener">Source code</a>.</p>
<p class="gw-about-p gw-muted">Companies that cannot use AGPL software can ask for a commercial license: <a href="mailto:contact@nimblegate.com">contact@nimblegate.com</a>.</p>
</div></div>

<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Project</h2></div>
<table class="gw-table gw-kvtable">
<tr><th scope="row">Source + releases</th><td><a href="https://github.com/nimblegate/nimblegate" target="_blank" rel="noopener">github.com/nimblegate/nimblegate</a> · <a href="https://github.com/nimblegate/nimblegate/releases" target="_blank" rel="noopener">releases</a></td></tr>
<tr><th scope="row">Website</th><td><a href="https://nimblegate.com" target="_blank" rel="noopener">nimblegate.com</a></td></tr>
<tr><th scope="row">Support the project</th><td><a href="https://nimblegate.com/#support" target="_blank" rel="noopener">nimblegate.com/#support</a></td></tr>
<tr><th scope="row">Security disclosures</th><td><a href="mailto:security@nimblegate.com">security@nimblegate.com</a></td></tr>
<tr><th scope="row">Updates</th><td>nimblegate never phones home or checks for updates. Watch the <a href="https://github.com/nimblegate/nimblegate/releases" target="_blank" rel="noopener">releases page</a> to know when a new version is out.</td></tr>
</table></div>`

// serveSettings renders the Settings page with three tabs:
// System (default - install info), Display (browser prefs), About (license + links).
func serveSettings(policyRoot, reposRoot, authMode string, allowEdits bool, csrfToken string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		repo := r.URL.Query().Get("repo")
		if repo != "" && !validRepoName(repo) {
			repo = ""
		}
		tab := r.URL.Query().Get("tab")
		if tab != "display" && tab != "links" && tab != "about" {
			tab = "system"
		}

		var body bytes.Buffer
		fmt.Fprint(&body, `<div class="gw-ov-head"><h1>Settings</h1><span class="gw-muted">this install, this browser, commit links, license</span></div>`)
		body.WriteString(settingsTabStrip(tab))

		switch tab {
		case "display":
			body.WriteString(displayPrefsHTML)
		case "links":
			body.WriteString(renderWebLinksTab(policyRoot, allowEdits, csrfToken, r.URL.Query().Get("weblinks_err"), r.URL.Query().Get("weblinks") == "saved"))
		case "about":
			body.WriteString(aboutStaticHTML)
		default: // "system"
			info := collectSysInfo(policyRoot, reposRoot, authMode, allowEdits, dashStartTime, time.Now())
			body.WriteString(renderSysInfoSection(info))
		}
		renderGwShell(w, gwLayout{Title: "Settings", V2: true, CSRFToken: csrfToken, Chrome: buildChrome("settings", repo, policyRoot), Content: template.HTML(body.String())})
	}
}
