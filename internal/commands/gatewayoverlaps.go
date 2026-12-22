// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"html/template"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"nimblegate/internal/gateway"
	"nimblegate/internal/gwicons"
)

// overlapHistoryLimit caps the recorded-history table; overlapTailPerRepo is how
// far back each repo's audit log is read to fill it.
const (
	overlapHistoryLimit = 100
	overlapTailPerRepo  = 500
)

// shaChip is one commit SHA on the page: a link when the upstream's commit page
// can be worked out, click-to-copy otherwise.
type shaChip struct {
	SHA string
	URL string
}

type overlapLiveRow struct {
	Repo        string
	Overlap     gateway.Overlap
	Mine, Other shaChip
}

type overlapHistRow struct {
	Repo        string
	Hour        int
	TimeAttr    string
	TimeStr     string
	Overlap     gateway.Overlap
	Mine, Other shaChip
}

type overlapsPageData struct {
	Notice     string
	Repos      []string
	Repo       string
	Checked    int // enforce-mode repos checked live
	Live       []overlapLiveRow
	LiveErrors []string
	History    []overlapHistRow
}

var overlapsTmpl = func() *template.Template {
	t := template.New("overlaps").Funcs(template.FuncMap{
		"icon":  gwicons.HTML,
		"short": func(ref string) string { return strings.TrimPrefix(ref, "refs/heads/") },
		"join":  strings.Join,
		"sha": func(s string) string {
			if len(s) > 7 {
				return s[:7]
			}
			return s
		},
	})
	template.Must(t.New("chip").Parse(`{{if .URL}} <a class="gw-sha" href="{{.URL}}" target="_blank" rel="noopener" title="open commit {{.SHA}} upstream">{{sha .SHA}}</a>{{else if .SHA}} <span class="gw-sha" data-copy="{{.SHA}}" title="commit {{.SHA}} - click to copy">{{sha .SHA}}</span>{{end}}`))
	template.Must(t.New("files").Parse(`{{range .}}<span class="gw-tag gw-ovl-file">{{.}}</span>{{end}}`))
	template.Must(t.New("content").Parse(`<div class="gw-ov-head"><h1>Overlaps</h1><span class="gw-muted">{{len .Live}} now · {{len .History}} recorded</span></div>
<p class="gw-ov-note">Open branches that change the same files, so parallel agents find out before their work collides at merge time. Enforce-mode repos only; branches with no commit in 14 days are ignored.</p>
{{if .Notice}}<div class="gw-callout gw-callout-warn gw-ov-gap">{{icon "warn"}}<div class="gw-grow">{{.Notice}}</div></div>{{end}}
<form class="gw-filterbar" method="get" action="/overlaps">
  <select class="gw-input gw-ev-repo" name="repo" data-overlaps-repo onchange="this.form.submit()" aria-label="repo">
    <option value="">all repos</option>
    {{$cur := .Repo}}{{range .Repos}}<option value="{{.}}"{{if eq . $cur}} selected{{end}}>{{.}}</option>{{end}}
  </select>
</form>
{{range .LiveErrors}}<div class="gw-callout gw-callout-warn gw-ov-gap">{{icon "warn"}}<div class="gw-grow">{{.}}</div></div>{{end}}
<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Now</h2><span class="gw-muted">open branches checked live{{if .Checked}} in {{.Checked}} enforce-mode repo(s){{end}}</span></div>
{{if .Live}}
<table class="gw-table" id="overlaps-live">
<thead><tr><th>Repo</th><th>Branches</th><th>Shared files</th></tr></thead>
<tbody>
{{range .Live}}<tr><td class="gw-name">{{.Repo}}</td><td class="gw-ovl-refs">{{short .Overlap.Ref}}{{template "chip" .Mine}} <span class="gw-faint">&harr;</span> {{short .Overlap.OtherRef}}{{template "chip" .Other}}</td><td>{{template "files" .Overlap.Files}}</td></tr>
{{end}}</tbody>
</table>
{{else}}<div class="gw-panel-body"><div class="gw-empty">{{if .Checked}}No open branches share files right now.{{else}}No enforce-mode repo to check.{{end}}</div></div>{{end}}
</div>
<div class="gw-panel gw-ov-gap"><div class="gw-panel-head"><h2>Recorded on push</h2><span class="gw-muted">what the gate saw when each push arrived</span></div>
{{if .History}}
<table class="gw-table" id="overlaps-history">
<thead><tr><th>Time</th><th>Repo</th><th>Pushed</th><th>Overlaps with</th><th>Shared files</th></tr></thead>
<tbody>
{{range .History}}<tr><td><time class="gw-ts gw-tc-{{.Hour}}" datetime="{{.TimeAttr}}">{{.TimeStr}}</time></td><td class="gw-name">{{.Repo}}</td><td class="gw-ovl-refs">{{short .Overlap.Ref}}{{template "chip" .Mine}}</td><td class="gw-ovl-refs">{{short .Overlap.OtherRef}}{{template "chip" .Other}}</td><td>{{template "files" .Overlap.Files}}</td></tr>
{{end}}</tbody>
</table>
{{else}}<div class="gw-panel-body"><div class="gw-empty">No overlaps recorded yet.</div></div>{{end}}
</div>`))
	return t
}()

// serveGatewayOverlaps shows open branches that change the same files: live
// pairs computed from the bare repos, then the overlaps recorded at push time.
// Read-only.
func serveGatewayOverlaps(policyRoot, reposRoot string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/overlaps" {
			http.NotFound(w, r)
			return
		}
		repo := r.URL.Query().Get("repo")
		if repo != "" && !validRepoName(repo) {
			repo = ""
		}
		data := overlapsPageData{Notice: policyRootNotice(policyRoot), Repos: listGatewayRepos(policyRoot), Repo: repo}

		linker := newCommitLinker(policyRoot)
		chips := func(repo string, o gateway.Overlap) (shaChip, shaChip) {
			return shaChip{SHA: o.SHA, URL: linker.URL(repo, o.SHA)}, shaChip{SHA: o.OtherSHA, URL: linker.URL(repo, o.OtherSHA)}
		}
		store := gateway.FilePolicyStore{Root: policyRoot}
		for _, name := range data.Repos {
			if repo != "" && name != repo {
				continue
			}
			pol, err := store.Load(name)
			if err != nil || !pol.Enabled || pol.Observe {
				continue
			}
			data.Checked++
			ovs, err := gateway.CurrentOverlaps(filepath.Join(reposRoot, name+".git"))
			if err != nil {
				data.LiveErrors = append(data.LiveErrors, name+": "+err.Error())
				continue
			}
			for _, o := range ovs {
				mine, other := chips(name, o)
				data.Live = append(data.Live, overlapLiveRow{Repo: name, Overlap: o, Mine: mine, Other: other})
			}
		}

		recs := gateway.ReadDecisions(policyRoot, overlapTailPerRepo)
		sort.SliceStable(recs, func(i, j int) bool { return recs[i].Time.After(recs[j].Time) })
		for _, rec := range recs {
			if repo != "" && rec.Repo != repo {
				continue
			}
			t := rec.Time.UTC()
			for _, o := range rec.Overlaps {
				mine, other := chips(rec.Repo, o)
				data.History = append(data.History, overlapHistRow{
					Mine:     mine,
					Other:    other,
					Repo:     rec.Repo,
					Hour:     t.Hour(),
					TimeAttr: t.Format("2006-01-02T15:04:05Z"),
					TimeStr:  t.Format("2006-01-02 15:04:05") + "Z",
					Overlap:  o,
				})
			}
			if len(data.History) >= overlapHistoryLimit {
				data.History = data.History[:overlapHistoryLimit]
				break
			}
		}

		var buf bytes.Buffer
		if err := overlapsTmpl.ExecuteTemplate(&buf, "content", data); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		renderGwShell(w, gwLayout{Title: "Overlaps", V2: true, Chrome: buildChrome("overlaps", repo, policyRoot), Content: template.HTML(buf.String())})
	}
}
