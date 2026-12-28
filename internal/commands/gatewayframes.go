// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"html/template"
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"nimblegate/internal/config"
	"nimblegate/internal/frames"
	"nimblegate/internal/gwicons"
	"nimblegate/internal/linters"
	"nimblegate/internal/stdlib"
)

// serveGatewayFrames is the gateway's read-only frame-inspection surface. It
// shows the stdlib catalog grouped Category → Subcategory → Frame, matching
// the /policy browse tree layout so the operator's mental model is the same on
// both pages (Policy = the editable per-repo selection, Frames = the global
// catalog reference). Detail page reuses buildFrameDetail for full metadata.
func serveGatewayFrames(policyRoot string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		repo := ""
		if q := r.URL.Query().Get("repo"); validRepoName(q) {
			// Only a valid name reaches path joins; anything else means "no repo".
			repo = q
		}
		stdlibFrames, _ := stdlib.Load()
		var projectFrames []frames.Frame
		expanded := make([]string, 0, len(stdlibFrames))
		for _, f := range stdlibFrames {
			expanded = append(expanded, f.ID())
		}
		cfg := config.ProjectConfig{}
		if repo != "" {
			cfg, _ = config.LoadProject(filepath.Join(policyRoot, repo, "appframes.toml"))
		}

		if id := r.URL.Query().Get("id"); id != "" {
			if d, ok := buildFrameDetail(id, stdlibFrames, projectFrames, expanded, cfg); ok {
				var buf bytes.Buffer
				if err := gwFrameDetailTmpl.Execute(&buf, d); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				renderGwShell(w, gwLayout{Title: id, V2: true, Chrome: buildChrome("frames", repo, policyRoot), Content: template.HTML(buf.String())})
				return
			}
			// A linter ID (app-correctness/<name>) has no catalog entry - it
			// exists only while this repo's policy declares it - so the stats
			// page's frame link would 404 on its own linter findings.
			if li, ok := linters.ByID(id, cfg.Linters); ok {
				var buf bytes.Buffer
				if err := gwLinterDetailTmpl.Execute(&buf, li); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				renderGwShell(w, gwLayout{Title: id, V2: true, Chrome: buildChrome("frames", repo, policyRoot), Content: template.HTML(buf.String())})
				return
			}
			// A linter's findings outlive the policy that declared it - the feed
			// and stats keep linking them by ID - so say why there is nothing to
			// show rather than reading like a broken link.
			if strings.HasPrefix(id, linters.Namespace+"/") {
				var buf bytes.Buffer
				if err := gwLinterGoneTmpl.Execute(&buf, struct{ ID, Repo string }{id, repo}); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusNotFound)
				renderGwShell(w, gwLayout{Title: id, V2: true, Chrome: buildChrome("frames", repo, policyRoot), Content: template.HTML(buf.String())})
				return
			}
			http.Error(w, "no such frame or linter: "+id, http.StatusNotFound)
			return
		}
		tree := buildFramesCatalogTree(stdlibFrames)
		var buf bytes.Buffer
		if err := gwFramesListTmpl.Execute(&buf, tree); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		renderGwShell(w, gwLayout{Title: "Frames", V2: true, Chrome: buildChrome("frames", repo, policyRoot), Content: template.HTML(buf.String())})
	}
}

// framesCatalogTree is the view-model for the /frames page - the same
// Category → Subcategory → Frame shape the /policy browse tree uses, read-only.
type framesCatalogTree struct {
	Total      int
	Categories []framesCatalogCategory
}

type framesCatalogCategory struct {
	ID            string
	Display       string
	Count         int
	Subcategories []framesCatalogSubcategory
}

type framesCatalogSubcategory struct {
	Name     string
	Display  string
	Frames   []framesCatalogFrame
	Children []framesCatalogSubcategory // nested sub-buckets (Platform > Vendor > Sub)
}

type framesCatalogFrame struct {
	ID         string
	Summary    string
	Severity   string // upper-case label, e.g. BLOCK
	SeverityCl string // lower-case form for the .gw-sev-* CSS class
}

// buildFramesCatalogTree groups all stdlib frames by v2 axis (Core /
// Framework / Platform / Domain) - same shape as the /policy browse tree.
// Each frame classifies to exactly one axis via classifyFrameAxis; the
// Platform axis nests vendor > sub-bucket using buildNestedPlatformSubs.
// Empty axes are omitted EXCEPT Core (universal floor) and Framework
// (always shown so the axis is visible).
func buildFramesCatalogTree(stdlibFrames []frames.Frame) framesCatalogTree {
	core := map[string][]framesCatalogFrame{}
	framework := map[string][]framesCatalogFrame{}
	platform := map[string][]framesCatalogFrame{}
	domain := map[string][]framesCatalogFrame{}
	displayByKey := map[string]string{}

	for _, f := range stdlibFrames {
		summary := firstLineOfBody(f.Body)
		sev := string(f.Frontmatter.Severity)
		ref := framesCatalogFrame{
			ID: f.ID(), Summary: summary, Severity: sev, SeverityCl: strings.ToLower(sev),
		}
		cl := classifyFrameAxis(f)
		switch cl.Axis {
		case v2AxisCore:
			core[cl.Sub] = append(core[cl.Sub], ref)
			displayByKey["core/"+cl.Sub] = cl.Display
		case v2AxisFramework:
			framework[cl.Sub] = append(framework[cl.Sub], ref)
			displayByKey["framework/"+cl.Sub] = cl.Display
		case v2AxisPlatform:
			for _, p := range effectivePlatforms(f.Frontmatter.Platform) {
				platform[p] = append(platform[p], ref)
			}
		case v2AxisDomain:
			domain[cl.Sub] = append(domain[cl.Sub], ref)
			displayByKey["domain/"+cl.Sub] = cl.Display
		}
	}

	flatSubs := func(buckets map[string][]framesCatalogFrame, prefix string) []framesCatalogSubcategory {
		out := make([]framesCatalogSubcategory, 0, len(buckets))
		for k, list := range buckets {
			sortFramesByDisplay(list)
			display := titleCase(k)
			if d, ok := displayByKey[prefix+k]; ok && d != "" {
				display = d
			}
			out = append(out, framesCatalogSubcategory{
				Name: k, Display: display, Frames: list,
			})
		}
		sortSubsByDisplay(out)
		return out
	}

	// Unlike /policy (a selection surface, where the empty framework axis
	// shows operators where framework rules will land), this read-only
	// catalog hides axes with zero frames - an empty accordion on a browse
	// page reads as unfinished, not as roadmap.
	platformSubs := buildNestedPlatformCatalogSubs(platform)
	sortSubsByDisplay(platformSubs)
	for i := range platformSubs {
		sortFramesByDisplay(platformSubs[i].Frames)
	}

	var cats []framesCatalogCategory
	total := 0
	for _, ax := range v2AxisOrder {
		var subs []framesCatalogSubcategory
		switch ax.id {
		case v2AxisCore:
			subs = flatSubs(core, "core/")
		case v2AxisFramework:
			subs = flatSubs(framework, "framework/")
		case v2AxisPlatform:
			subs = platformSubs
		case v2AxisDomain:
			subs = flatSubs(domain, "domain/")
		}
		count := 0
		for _, s := range subs {
			count += countCatalogFrames(s)
		}
		if count == 0 && ax.id != v2AxisCore {
			continue
		}
		cats = append(cats, framesCatalogCategory{
			ID: string(ax.id), Display: ax.display, Count: count, Subcategories: subs,
		})
		total += count
	}
	return framesCatalogTree{Total: total, Categories: cats}
}

// sortFramesByDisplay orders catalog frames by their visible Summary text
// (case-insensitive), falling back to the frame ID when Summary is empty.
// Matches the "alphabetical by what the user reads" expectation, instead
// of the prior sort-by-ID which let category prefixes (a-...) override the
// summary order the user actually sees.
func sortFramesByDisplay(list []framesCatalogFrame) {
	sort.SliceStable(list, func(i, j int) bool {
		a := strings.ToLower(list[i].Summary)
		b := strings.ToLower(list[j].Summary)
		if a == "" {
			a = strings.ToLower(list[i].ID)
		}
		if b == "" {
			b = strings.ToLower(list[j].ID)
		}
		if a != b {
			return a < b
		}
		return list[i].ID < list[j].ID
	})
}

// sortSubsByDisplay sorts subcategory entries alphabetically by their
// Display label (case-insensitive). Without this, sub-buckets sort by
// their Name field which puts relabeled entries out of place (e.g.,
// Domain sub "web" displays as "HTML" but sorts at the end alphabetically
// by name; sorted by Display, HTML lands between Filesystem and Network).
// Children are sorted recursively.
func sortSubsByDisplay(subs []framesCatalogSubcategory) {
	sort.SliceStable(subs, func(i, j int) bool {
		return strings.ToLower(subs[i].Display) < strings.ToLower(subs[j].Display)
	})
	for i := range subs {
		if len(subs[i].Children) > 0 {
			sortSubsByDisplay(subs[i].Children)
		}
	}
}

// countCatalogFrames returns the count of frames at-or-under one subcategory
// (recurses into Children for nested platform sub-buckets).
func countCatalogFrames(sub framesCatalogSubcategory) int {
	n := len(sub.Frames)
	for _, c := range sub.Children {
		n += countCatalogFrames(c)
	}
	return n
}

// buildNestedPlatformCatalogSubs is the /frames-page analogue of
// buildNestedPlatformSubs in gatewaytuning.go: vendor parent with
// sub-bucket Children. Falls back to top-level placement for orphan
// sub-buckets (no vendor entry).
func buildNestedPlatformCatalogSubs(platformCross map[string][]framesCatalogFrame) []framesCatalogSubcategory {
	subBucketsByVendor := map[string][]string{}
	for sub, vendor := range vendorOf {
		subBucketsByVendor[vendor] = append(subBucketsByVendor[vendor], sub)
	}
	for _, list := range subBucketsByVendor {
		sort.Strings(list)
	}
	vendorSet := map[string]bool{}
	for _, v := range vendorOf {
		vendorSet[v] = true
	}
	subBucketParent := map[string]string{}
	for sub, vendor := range vendorOf {
		subBucketParent[sub] = vendor
	}

	allKeys := make([]string, 0, len(platformCross))
	for k := range platformCross {
		allKeys = append(allKeys, k)
	}
	sort.Strings(allKeys)

	rendered := map[string]bool{}
	var out []framesCatalogSubcategory
	for _, key := range allKeys {
		if rendered[key] {
			continue
		}
		if parent, isSub := subBucketParent[key]; isSub {
			if _, hasParent := platformCross[parent]; !hasParent {
				list := platformCross[key]
				sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
				out = append(out, framesCatalogSubcategory{
					Name: key, Display: titleCase(key), Frames: list,
				})
				rendered[key] = true
			}
			continue
		}
		list := platformCross[key]
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		node := framesCatalogSubcategory{
			Name: key, Display: titleCase(key), Frames: list,
		}
		if vendorSet[key] {
			for _, sub := range subBucketsByVendor[key] {
				if frames, ok := platformCross[sub]; ok {
					sort.Slice(frames, func(i, j int) bool { return frames[i].ID < frames[j].ID })
					node.Children = append(node.Children, framesCatalogSubcategory{
						Name: sub, Display: titleCase(sub), Frames: frames,
					})
					rendered[sub] = true
				}
			}
		}
		out = append(out, node)
		rendered[key] = true
	}
	return out
}

// firstLineOfBody returns the first non-empty markdown line of a frame body -
// used as an inline summary under each frame ID in the catalog tree. Markdown
// header markers are stripped so headings still read cleanly.
func firstLineOfBody(body string) string {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimLeft(line, "# ")
		return line
	}
	return ""
}

var gwFramesListTmpl = template.Must(template.New("gwframes").Parse(
	`<div class="gw-ov-head"><h1>Frames</h1><span class="gw-muted">{{.Total}} in the catalog</span></div>
<p class="gw-ov-note">Every check the gateway can run against pushed trees. Inspection only: switch frames on per repo on <a href="/policy">Policy</a>.</p>
<div class="gw-filterbar"><input type="search" id="frame-search" class="gw-input gw-ev-q" placeholder="Filter frames" aria-label="filter frames"><span class="gw-sevchips"><button type="button" class="gw-chip gw-frchip" data-sev="BLOCK" aria-pressed="true"><span class="gw-chip-dot gw-chip-block"></span>BLOCK</button><button type="button" class="gw-chip gw-frchip" data-sev="WARN" aria-pressed="true"><span class="gw-chip-dot gw-chip-warn"></span>WARN</button><button type="button" class="gw-chip gw-frchip" data-sev="INFO" aria-pressed="true"><span class="gw-chip-dot gw-chip-info"></span>INFO</button></span><span id="frame-count" class="gw-faint"></span></div>
{{define "gw-sub"}}{{if .Frames}}
<tr class="gw-ft-sub"><td colspan="3">{{.Display}}</td></tr>{{range .Frames}}
<tr class="gw-ft-row" data-sev="{{.Severity}}"><td><a href="/frames?id={{.ID}}"><code>{{.ID}}</code></a></td><td class="gw-ft-desc">{{.Summary}}</td><td><span class="gw-pill gw-pill-{{if eq .Severity "BLOCK" "ERROR"}}block{{else if eq .Severity "WARN"}}warn{{else}}info{{end}}">{{.Severity}}</span></td></tr>{{end}}{{end}}{{range .Children}}{{template "gw-sub" .}}{{end}}{{end}}
{{if .Categories}}<div class="gw-panel"><table class="gw-table gw-ftable" id="frames-catalog"><thead><tr><th>Frame</th><th>What it catches</th><th>Severity</th></tr></thead><tbody>
{{range .Categories}}<tr class="gw-ft-grp"><td colspan="3"><div class="gw-ft-grphead"><b>{{.Display}}</b><span class="gw-faint">{{.Count}}</span></div></td></tr>
{{range .Subcategories}}{{template "gw-sub" .}}{{end}}{{end}}
</tbody></table></div>{{else}}<div class="gw-empty">No frames loaded.</div>{{end}}`))

var gwFrameDetailTmpl = template.Must(template.New("gwframe").Funcs(template.FuncMap{"icon": gwicons.HTML}).Parse(
	`<p class="gw-crumb"><a class="gw-backlink" href="/frames"><span aria-hidden="true">&lsaquo;</span> All frames</a> · {{.Category}}</p>
<div class="gw-ov-head"><h1><code class="gw-fr-id">{{.ID}}</code></h1><span class="gw-pill gw-pill-{{if eq .Severity "BLOCK" "ERROR"}}block{{else if eq .Severity "WARN"}}warn{{else}}info{{end}}">{{.Severity}}</span><span class="gw-tag">{{.Lifecycle}}</span></div>
<div class="gw-stack gw-ov-gap gw-fr-detail">
<div class="gw-panel"><div class="gw-panel-head"><h2>Facts</h2></div><table class="gw-table gw-kvtable">
  <tr><th scope="row">Category</th><td>{{.Category}}</td></tr>
  <tr><th scope="row">Tier</th><td>T{{.Tier}}</td></tr>
  <tr><th scope="row">Severity</th><td>{{.Severity}}{{if .OverriddenFrom}} (overridden from {{.OverriddenFrom}}){{end}}</td></tr>
  <tr><th scope="row">Triggers</th><td>{{.Triggers}}</td></tr>
  {{if .Tags}}<tr><th scope="row">Tags</th><td>{{.Tags}}</td></tr>{{end}}
  <tr><th scope="row">Lifecycle</th><td>{{.Lifecycle}}</td></tr>
  <tr><th scope="row">Enabled</th><td>{{.Enabled}}{{if not .HasCheck}} <span class="gw-pill gw-pill-warn">no check function bound</span>{{end}}</td></tr>
  <tr><th scope="row">Source</th><td>{{.Source}} <span class="gw-faint">{{.SourcePath}}</span></td></tr>
</table></div>
<div class="gw-panel"><div class="gw-panel-head"><h2>What it checks</h2></div><pre class="gw-fr-body">{{.Body}}</pre></div>
</div>`))

var gwLinterDetailTmpl = template.Must(template.New("gwlinter").Funcs(template.FuncMap{"icon": gwicons.HTML}).Parse(
	`<p class="gw-crumb"><a class="gw-backlink" href="/frames"><span aria-hidden="true">&lsaquo;</span> All frames</a> · linter</p>
<div class="gw-ov-head"><h1><code class="gw-fr-id">{{.ID}}</code></h1><span class="gw-pill gw-pill-{{if eq .Severity "BLOCK" "ERROR"}}block{{else if eq .Severity "WARN"}}warn{{else}}info{{end}}">{{.Severity}}</span></div>
<div class="gw-callout gw-callout-info gw-ov-gap"><div class="gw-grow">A <b>linter</b> this repo's policy configures, not a stdlib frame. It has no catalog entry and stops existing if the policy drops it; its findings carry the synthetic frame ID above so they flow through the same audit, whitelist and gate pipeline as a frame's.</div></div>
<div class="gw-panel gw-ov-gap"><table class="gw-table gw-kvtable">
  <tr><th scope="row">Linter</th><td>{{.Name}}{{if .Builtin}} (built-in adapter){{else}} (custom){{end}}</td></tr>
  <tr><th scope="row">Severity</th><td>{{.Severity}}</td></tr>
  {{if .Dir}}<tr><th scope="row">Runs in</th><td><code>{{.Dir}}</code></td></tr>{{end}}
  {{if .Patterns}}<tr><th scope="row">Patterns</th><td>{{range $i, $p := .Patterns}}{{if $i}}, {{end}}<code>{{$p}}</code>{{end}}</td></tr>{{end}}
  {{if .Command}}<tr><th scope="row">Command</th><td><code>{{.Command}}{{range .Args}} {{.}}{{end}}</code></td></tr>{{end}}
  {{if .Disable}}<tr><th scope="row">Disabled rules</th><td>{{range $i, $d := .Disable}}{{if $i}}, {{end}}{{$d}}{{end}}</td></tr>{{end}}
</table></div>`))

var gwLinterGoneTmpl = template.Must(template.New("gwlintergone").Funcs(template.FuncMap{"icon": gwicons.HTML}).Parse(
	`<p class="gw-crumb"><a class="gw-backlink" href="/frames"><span aria-hidden="true">&lsaquo;</span> All frames</a> · not configured</p>
<div class="gw-ov-head"><h1><code class="gw-fr-id">{{.ID}}</code></h1></div>
<div class="gw-callout gw-callout-info gw-ov-gap"><div class="gw-grow"><p class="gw-about-p">This ID belongs to a <b>linter</b>, not a stdlib frame, so it has no catalog entry.{{if .Repo}} <b>{{.Repo}}</b>'s policy no longer declares a linter by this name, so there is nothing left to describe.{{else}} No repo was named in the link, and a linter only exists inside the policy that declares it - open this ID from a repo's stats page to resolve it.{{end}}</p>
<p class="gw-about-p gw-muted">Findings it produced stay in the feed and the stats tables. They record what the gate saw when it ran, which is why the ID outlives the linter itself.</p></div></div>`))
