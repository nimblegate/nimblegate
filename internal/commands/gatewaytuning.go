// SPDX-License-Identifier: AGPL-3.0-only

// NOTE: dashboard /policy renderer is being rewritten in T9-T11.
// T9 = new policyVM shape. T10 = renderer (this file). T11 = htmx endpoints.

package commands

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"nimblegate/internal/config"
	"nimblegate/internal/engine"
	"nimblegate/internal/frames"
	"nimblegate/internal/gateway"
	"nimblegate/internal/gateway/analytics"
	"nimblegate/internal/gateway/roi"
	"nimblegate/internal/gwicons"
	"nimblegate/internal/kits"
	"nimblegate/internal/linters"
	"nimblegate/internal/paths"
	"nimblegate/internal/stdlib"
	"nimblegate/internal/whitelist"
)

// csrfOK validates a mutating request: X-CSRF-Token must match the per-process
// token (constant-time) and the request must not be cross-site. Absent
// Sec-Fetch-Site (older clients) is allowed - the secret token is the defense.
func csrfOK(r *http.Request, token string) bool {
	got := r.Header.Get("X-CSRF-Token")
	if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		return false
	}
	return true
}

// policyVM is the view model for the /policy page category-tree browse.
// Categories lists the canonical taxonomy in order, with empty categories omitted.
// BuiltinKits is the Quick-start row of pre-defined starter kits.
type policyVM struct {
	ReadOnly     bool // dashboard without --allow-edits: edit-only views do not exist
	Repo         string
	Enabled      []string        // flat list, source of truth
	AppliedKits  []string        // built-in kit names currently applied
	UserKits     []policyUserKit // user-defined custom kits
	Categories   []policyCategory
	BuiltinKits  []policyKitInfo // for the Quick-start row
	NewKitFrames []kitNewFrames  // applied kits that gained frames since this repo applied them
	Hits         map[string]int  // findings per frame on this repo, last 30 days; nil = not loaded
}

type policyCategory struct {
	ID            string // canonical lowercase, e.g. "security"
	Display       string // Title Case, e.g. "Security"
	Subcategories []policySubcategory
}

type policySubcategory struct {
	Name     string // e.g. "credentials"
	Display  string // e.g. "Credentials"
	Frames   []policyFrameRef
	Children []policySubcategory // optional nested sub-sub-buckets (e.g., Platform > Cloudflare > Cf-Pages)
}

type policyFrameRef struct {
	ID       string // e.g. "security/no-hardcoded-credentials"
	Enabled  bool
	Severity string // effective severity: the repo's override if set, else the frame's own
	Default  string // the frame's own severity when the repo overrides it, else ""
	Tier     int
	Summary  string // first line of the frame's body: what it catches
}

type policyUserKit struct {
	Name   string
	Frames []policyFrameRef
}

type policyKitInfo struct {
	Name         string
	Display      string
	Description  string
	FrameCount   int
	FullyApplied bool // every frame already in Enabled
}

// policyPageOpts carries per-request context for the /policy page renderer.
type policyPageOpts struct {
	AllowEdits     bool
	CSRFToken      string
	Repos          []string
	ActiveTab      string        // "frames" (default) | "linters" | "whitelist"
	Authoring      template.HTML // pre-rendered authored-checks section (step 3)
	NotifRail      template.HTML // pre-rendered notification rail section (spec §7.4)
	Notice         string        // loud config warning (empty = none)
	Chrome         chromeData
	ScanRec        *ScanRecommendation    // banner shown when non-nil and !Dismissed
	Archived       []string               // lib entries without an active symlink
	PolicyRoot     string                 // gateway policy root - used to resolve per-tier time-estimates for the editor
	JustRegistered string                 // non-empty repo name: show success banner at page top
	NextPush       *nextPushView          // next-push preview under the stored policy; nil = not computed
	ScanRecAfter   *gateway.PreviewResult // preview with the scan recommendation applied
}

// groupToggle + groupToggleSets are retained for the add-repo form (T10 will migrate them).
type groupToggle struct {
	Name    string
	Checked bool
}

// groupToggleSets holds the two-axis toggles rendered on /policy + add-repo.
type groupToggleSets struct {
	Coverage []groupToggle
	Stack    []groupToggle
	Other    []groupToggle
}

// coverageGroups + stackGroups retained for the add-repo form until T10 rewrites it.
var coverageGroups = []string{"@tier-1", "@tier-6", "@security-strict"}
var stackGroups = []string{"@web", "@cf-pages", "@cloudflare", "@migrations"}

// buildGroupToggleSets returns one toggle per canonical group plus one per
// any extra-already-enabled group not in either canonical list. Order:
// canonical first (Coverage, then Stack), then the extras (Other) in
// enabled-order.
func buildGroupToggleSets(enabled []string) groupToggleSets {
	enabledSet := make(map[string]bool, len(enabled))
	for _, g := range enabled {
		enabledSet[g] = true
	}
	seen := make(map[string]bool, len(coverageGroups)+len(stackGroups))
	cov := make([]groupToggle, 0, len(coverageGroups))
	for _, g := range coverageGroups {
		cov = append(cov, groupToggle{Name: g, Checked: enabledSet[g]})
		seen[g] = true
	}
	stk := make([]groupToggle, 0, len(stackGroups))
	for _, g := range stackGroups {
		stk = append(stk, groupToggle{Name: g, Checked: enabledSet[g]})
		seen[g] = true
	}
	var oth []groupToggle
	for _, g := range enabled {
		if !seen[g] {
			oth = append(oth, groupToggle{Name: g, Checked: true})
			seen[g] = true
		}
	}
	return groupToggleSets{Coverage: cov, Stack: stk, Other: oth}
}

// buildPolicyView constructs the new category-tree policyVM.
// policyRoot is the gateway policy root dir; repo is the repo slug; enabled is the
// flat list of active frame IDs (already expanded by the caller).
func buildPolicyView(policyRoot, repo string, enabled []string) policyVM {
	allFrames, _ := stdlib.Load()
	ks, _ := kits.LoadStdlib()

	enabledSet := map[string]bool{}
	for _, id := range enabled {
		enabledSet[id] = true
	}

	// v2 axis grouping: each frame classifies to exactly one of Core /
	// Framework / Platform / Domain via classifyFrameAxis. Platform is the
	// only axis that gets a vendor > sub-bucket nested tree (built later
	// via buildNestedPlatformSubs from the per-frame platform bucket).
	coreBuckets := map[string][]policyFrameRef{}      // core sub-bucket (git/commands) → frames
	frameworkBuckets := map[string][]policyFrameRef{} // framework name (svelte/astro/...) → frames
	platformCross := map[string][]policyFrameRef{}    // platform leaf (vendor or sub-bucket) → frames
	domainBuckets := map[string][]policyFrameRef{}    // domain sub-bucket (security/html/...) → frames
	displayBySub := map[string]string{}               // sub-bucket id → display label (for relabels like web→HTML)

	var overrides map[string]string
	if fp, err := gateway.LoadFramePolicy(policyRoot, repo); err == nil {
		overrides = fp.Severity
	}
	for _, f := range allFrames {
		ref := policyFrameRef{
			ID:       f.ID(),
			Enabled:  enabledSet[f.ID()],
			Severity: string(f.Frontmatter.Severity),
			Tier:     f.Frontmatter.EffectiveTier(),
			Summary:  firstLineOfBody(f.Body),
		}
		if ov := overrides[f.ID()]; validSeverity(ov) && ov != ref.Severity {
			ref.Default, ref.Severity = ref.Severity, ov
		}
		cl := classifyFrameAxis(f)
		switch cl.Axis {
		case v2AxisCore:
			coreBuckets[cl.Sub] = append(coreBuckets[cl.Sub], ref)
			displayBySub["core/"+cl.Sub] = cl.Display
		case v2AxisFramework:
			frameworkBuckets[cl.Sub] = append(frameworkBuckets[cl.Sub], ref)
			displayBySub["framework/"+cl.Sub] = cl.Display
		case v2AxisPlatform:
			// Honor the effectivePlatforms dedup: a frame with both vendor
			// and sub-bucket tags goes ONLY into the sub-bucket bucket. The
			// nested tree builder later reconstructs vendor > sub layout.
			for _, p := range effectivePlatforms(f.Frontmatter.Platform) {
				platformCross[p] = append(platformCross[p], ref)
			}
		case v2AxisDomain:
			domainBuckets[cl.Sub] = append(domainBuckets[cl.Sub], ref)
			displayBySub["domain/"+cl.Sub] = cl.Display
		}
	}

	var cats []policyCategory
	for _, ax := range v2AxisOrder {
		switch ax.id {
		case v2AxisCore:
			subs := buildFlatBuckets(coreBuckets, "core/", displayBySub)
			// Core is always shown so operators see the universal floor.
			cats = append(cats, policyCategory{ID: string(ax.id), Display: ax.display, Subcategories: subs})
		case v2AxisFramework:
			subs := buildFlatBuckets(frameworkBuckets, "framework/", displayBySub)
			if len(subs) > 0 {
				cats = append(cats, policyCategory{ID: string(ax.id), Display: ax.display, Subcategories: subs})
			}
		case v2AxisPlatform:
			subs := buildNestedPlatformSubs(platformCross)
			sortPolicySubsByDisplay(subs)
			for i := range subs {
				sortPolicyFramesByID(subs[i].Frames)
			}
			if len(subs) > 0 {
				cats = append(cats, policyCategory{ID: string(ax.id), Display: ax.display, Subcategories: subs})
			}
		case v2AxisDomain:
			subs := buildFlatBuckets(domainBuckets, "domain/", displayBySub)
			if len(subs) > 0 {
				cats = append(cats, policyCategory{ID: string(ax.id), Display: ax.display, Subcategories: subs})
			}
		}
	}

	var builtins []policyKitInfo
	for _, name := range []string{"core", "web-app", "cf-pages-project", "cf-workers-project", "security-strict", "encoding-strict", "agent-shortcuts"} {
		k, ok := ks.Get(name)
		if !ok {
			continue
		}
		fully := true
		for _, fid := range k.Frames {
			if !enabledSet[fid] {
				fully = false
				break
			}
		}
		builtins = append(builtins, policyKitInfo{
			Name: k.Name, Display: k.Display, Description: k.Description,
			FrameCount: len(k.Frames), FullyApplied: fully,
		})
	}

	return policyVM{
		Repo:         repo,
		Enabled:      enabled,
		AppliedKits:  readAppliedKits(policyRoot, repo),
		UserKits:     readUserKits(policyRoot, repo, enabledSet),
		Categories:   cats,
		BuiltinKits:  builtins,
		NewKitFrames: newKitFrames(policyRoot, repo),
	}
}

func sortedMapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func titleCase(s string) string {
	parts := strings.Split(s, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// vendorOf maps platform sub-buckets to their parent vendor. Sourced from the
// v2 stdlib layout (internal/stdlib/v2/platform/<vendor>/<sub-bucket>/). When a
// frame's frontmatter lists both the vendor and a sub-bucket (e.g.,
// platform: [cloudflare, cf-pages]), the dashboard's platform tree would
// surface the frame twice - once under "Cloudflare", once under "Cf Pages".
// effectivePlatforms drops the vendor entry when a sub-bucket of that vendor
// is also present, so each frame appears exactly once in the platform tree.
var vendorOf = map[string]string{
	"cf-pages":   "cloudflare",
	"cf-workers": "cloudflare",
	"cf-d1":      "cloudflare",
	"cf-kv":      "cloudflare",
}

// buildFlatBuckets converts a sub-bucket-keyed frames map into a sorted
// flat policySubcategory list. Used for Core / Framework / Domain axes
// where no further nesting applies. displayBySub supplies labels for the
// keys (e.g., "web" → "HTML") when an override exists; otherwise the
// key passes through titleCase. Output is sorted by Display label so
// relabeled entries land in alphabetical position (HTML between
// Filesystem and Network, not at the end as "web").
func buildFlatBuckets(buckets map[string][]policyFrameRef, displayKeyPrefix string, displayBySub map[string]string) []policySubcategory {
	out := make([]policySubcategory, 0, len(buckets))
	for k, frames := range buckets {
		display := titleCase(k)
		if d, ok := displayBySub[displayKeyPrefix+k]; ok && d != "" {
			display = d
		}
		sortPolicyFramesByID(frames)
		out = append(out, policySubcategory{
			Name: k, Display: display, Frames: frames,
		})
	}
	sortPolicySubsByDisplay(out)
	return out
}

// sortPolicyFramesByID orders policy frames alphabetically by their ID
// (the visible label on the /policy page is the ID itself - no separate
// summary field - so by-ID is the user-visible alphabetical order here).
func sortPolicyFramesByID(list []policyFrameRef) {
	sort.SliceStable(list, func(i, j int) bool {
		return strings.ToLower(list[i].ID) < strings.ToLower(list[j].ID)
	})
}

// sortPolicySubsByDisplay sorts subcategory entries by Display label
// (case-insensitive), recursing into Children for the platform tree.
func sortPolicySubsByDisplay(subs []policySubcategory) {
	sort.SliceStable(subs, func(i, j int) bool {
		return strings.ToLower(subs[i].Display) < strings.ToLower(subs[j].Display)
	})
	for i := range subs {
		if len(subs[i].Children) > 0 {
			sortPolicySubsByDisplay(subs[i].Children)
		}
	}
}

// buildNestedPlatformSubs converts a flat tag→frames map into the nested
// Platform > Vendor > Sub-bucket tree the dashboard renders. Frames tagged
// with only a vendor (e.g., "cloudflare") sit on the vendor's Frames slice;
// frames tagged with a sub-bucket (e.g., "cf-pages") nest into the vendor's
// Children. Unrelated platform tags (aws, vercel) become flat vendor entries
// with no children. Output is alphabetically sorted at each level for diff
// stability.
func buildNestedPlatformSubs(platformCross map[string][]policyFrameRef) []policySubcategory {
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

	allKeys := sortedMapKeys(platformCross)
	rendered := map[string]bool{}

	var out []policySubcategory
	for _, key := range allKeys {
		if rendered[key] {
			continue
		}
		if parent, isSub := subBucketParent[key]; isSub {
			if _, hasParent := platformCross[parent]; !hasParent {
				out = append(out, policySubcategory{
					Name: key, Display: titleCase(key), Frames: platformCross[key],
				})
				rendered[key] = true
			}
			continue
		}
		node := policySubcategory{
			Name: key, Display: titleCase(key), Frames: platformCross[key],
		}
		if vendorSet[key] {
			for _, sub := range subBucketsByVendor[key] {
				if frames, ok := platformCross[sub]; ok {
					node.Children = append(node.Children, policySubcategory{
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

// effectivePlatforms returns the platform tags a frame should be displayed
// under. Vendor tags are dropped when a sub-bucket of the same vendor is
// also tagged; sub-bucket tags are always kept; unrelated platform tags
// pass through unchanged. Pure.
func effectivePlatforms(tags []string) []string {
	if len(tags) <= 1 {
		return tags
	}
	has := make(map[string]bool, len(tags))
	for _, t := range tags {
		has[t] = true
	}
	suppress := make(map[string]bool)
	for sub, vendor := range vendorOf {
		if has[sub] && has[vendor] {
			suppress[vendor] = true
		}
	}
	if len(suppress) == 0 {
		return tags
	}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if !suppress[t] {
			out = append(out, t)
		}
	}
	return out
}

// readAppliedKits reads the applied_kits list from <policyRoot>/<repo>/appframes.toml.
func readAppliedKits(policyRoot, repo string) []string {
	if repo == "" {
		return nil
	}
	cfg, err := readFullConfig(filepath.Join(policyRoot, repo, "appframes.toml"))
	if err != nil {
		return nil
	}
	return cfg.UI.AppliedKits
}

// userKitTOML mirrors one [[ui.user_kits]] table in appframes.toml.
type userKitTOML struct {
	Name   string   `toml:"name"`
	Frames []string `toml:"frames"`
}

// configFile is the full in-memory representation of appframes.toml.
// Used by readFullConfig / writeFullConfig for whole-file mutations.
type configFile struct {
	Frames struct {
		Enabled []string `toml:"enabled"`
	} `toml:"frames"`
	UI struct {
		AppliedKits []string      `toml:"applied_kits"`
		SeenFrames  []string      `toml:"seen_frames"`
		UserKits    []userKitTOML `toml:"user_kits"`
	} `toml:"ui"`
}

func readFullConfig(path string) (*configFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := &configFile{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func writeFullConfig(path string, cfg *configFile) error {
	var b strings.Builder
	b.WriteString("[frames]\nenabled = [\n")
	for _, id := range cfg.Frames.Enabled {
		fmt.Fprintf(&b, "    %q,\n", id)
	}
	b.WriteString("]\n\n[ui]\napplied_kits = [")
	for i, n := range cfg.UI.AppliedKits {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", n)
	}
	b.WriteString("]\n")
	if len(cfg.UI.SeenFrames) > 0 {
		b.WriteString("seen_frames = [")
		for i, id := range cfg.UI.SeenFrames {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%q", id)
		}
		b.WriteString("]\n")
	}
	for _, uk := range cfg.UI.UserKits {
		fmt.Fprintf(&b, "\n[[ui.user_kits]]\nname = %q\nframes = [\n", uk.Name)
		for _, f := range uk.Frames {
			fmt.Fprintf(&b, "    %q,\n", f)
		}
		b.WriteString("]\n")
	}
	// Keep severity overrides, custom linters, time estimates and anything
	// else this writer does not own.
	if old, err := os.ReadFile(path); err == nil {
		if extra := gateway.ForeignTOMLBlocks(string(old), func(t string) bool {
			return t == "frames" || t == "ui" || strings.HasPrefix(t, "ui.")
		}); extra != "" {
			b.WriteString("\n")
			b.WriteString(strings.TrimLeft(extra, "\n"))
		}
	}
	return atomicWriteFile(path, []byte(b.String()))
}

// readUserKits reads [[ui.user_kits]] from <policyRoot>/<repo>/appframes.toml and
// maps each kit to a []policyFrameRef using the supplied enabled set.
func readUserKits(policyRoot, repo string, enabled map[string]bool) []policyUserKit {
	if repo == "" {
		return nil
	}
	cfg, err := readFullConfig(filepath.Join(policyRoot, repo, "appframes.toml"))
	if err != nil {
		return nil
	}
	var out []policyUserKit
	for _, uk := range cfg.UI.UserKits {
		var refs []policyFrameRef
		for _, fid := range uk.Frames {
			refs = append(refs, policyFrameRef{ID: fid, Enabled: enabled[fid]})
		}
		out = append(out, policyUserKit{Name: uk.Name, Frames: refs})
	}
	return out
}

// addUserKit appends a new [[ui.user_kits]] entry to cfgPath and also ticks
// every frame in frames into [frames].enabled. Returns an error if a kit with
// the same name already exists.
func addUserKit(cfgPath, name string, frames []string) error {
	cfg, err := readFullConfig(cfgPath)
	if err != nil {
		return err
	}
	for _, uk := range cfg.UI.UserKits {
		if uk.Name == name {
			return fmt.Errorf("user kit %q already exists", name)
		}
	}
	cfg.UI.UserKits = append(cfg.UI.UserKits, userKitTOML{Name: name, Frames: frames})
	for _, f := range frames {
		if !containsStr(cfg.Frames.Enabled, f) {
			cfg.Frames.Enabled = append(cfg.Frames.Enabled, f)
		}
	}
	return writeFullConfig(cfgPath, cfg)
}

// deleteUserKit removes the named [[ui.user_kits]] entry from cfgPath.
// Deliberately does NOT untick any frames - the operator clears those via the
// chip × or individual frame unticks.
func deleteUserKit(cfgPath, name string) error {
	cfg, err := readFullConfig(cfgPath)
	if err != nil {
		return err
	}
	out := cfg.UI.UserKits[:0]
	for _, uk := range cfg.UI.UserKits {
		if uk.Name != name {
			out = append(out, uk)
		}
	}
	cfg.UI.UserKits = out
	return writeFullConfig(cfgPath, cfg)
}

func enabledMatch(id string, expanded []string) bool {
	for _, pat := range expanded {
		if pat == id {
			return true
		}
		if strings.HasSuffix(pat, "/*") && strings.HasPrefix(id, strings.TrimSuffix(pat, "*")) {
			return true
		}
	}
	return false
}

// loadScanRec reads <policyRoot>/<repo>/scan-recommendation.json. Returns nil
// on any of: file absent, parse failure, or rec.Dismissed == true - the banner
// is a hint, not a guarantee, so all errors are silent (best-effort).
func loadScanRec(policyRoot, repo string) *ScanRecommendation {
	if repo == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(policyRoot, repo, "scan-recommendation.json"))
	if err != nil {
		return nil
	}
	var rec ScanRecommendation
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil
	}
	if rec.Dismissed {
		return nil
	}
	return &rec
}

// listGatewayRepos returns the registered repo names (dirs under policyRoot
// containing gateway.toml), sorted. Used by the /policy repo picker.
func listGatewayRepos(policyRoot string) []string {
	matches, _ := filepath.Glob(filepath.Join(policyRoot, "*", "gateway.toml"))
	var out []string
	for _, m := range matches {
		out = append(out, filepath.Base(filepath.Dir(m)))
	}
	sort.Strings(out)
	return out
}

// policyTmpl renders the peripheral sections of /policy that are NOT part of the
// category-tree rewrite (T9-T11). The add-repo form, scan banner, archived panel,
// credential section, time-estimates editor, and archive/restore actions all live
// here. The category-tree body is stubbed with a placeholder until T10 ships the
// real renderer.
var policyTmpl = func() *template.Template {
	t := template.New("policy").Funcs(template.FuncMap{"icon": gwicons.HTML, "scanPreviewOf": func(after *gateway.PreviewResult, now *nextPushView) scanPreviewView {
		if now != nil && now.Pending {
			now = nil
		}
		return scanPreviewView{After: after, Now: now}
	}})
	template.Must(t.New("addRepoForm").Parse(`{{if .AllowEdits}}<details class="frame gw-add-repo"{{if not .Repos}} open{{end}}><summary class="gw-section-head">+ Add new repo to gateway</summary><form hx-post="/policy/repo/add" hx-headers='{"X-CSRF-Token":"{{.CSRFToken}}"}' hx-encoding="application/x-www-form-urlencoded" hx-target="body" hx-swap="outerHTML"><label>Name <input type="text" name="name" required pattern="[a-z0-9][a-z0-9._\-]*" placeholder="my-repo" title="Lowercase letters, numbers, dots (.), hyphens (-) and underscores (_). Must start with a letter or number. No spaces, no uppercase."></label><p class="sub">Lowercase letters, numbers, dots, hyphens, underscores. Must start with a letter or number.</p><label>Upstream URL <input type="text" name="upstream" required pattern="\s*(?![A-Za-z0-9+.\-]+::)[^\-\s].*" title="an https://, ssh://, git@host:path or local path URL; must not start with - or use a helper:: prefix" placeholder="https://github.com/owner/repo.git"></label><p class="sub">The repo's <b>HTTPS</b> clone URL (e.g. <code>https://github.com/owner/repo.git</code>) - not the <code>git@…</code> SSH form. The token below authenticates it; works for private repos too.</p><label>Upstream credential <input type="password" name="upstream_credential" autocomplete="new-password" placeholder="PAT / deploy token (optional, stored mode 0640, never logged)"></label><label>Protected refs <input type="text" name="protected_refs" value="refs/heads/*" placeholder="refs/heads/* refs/heads/main refs/heads/release/*" title="space-separated full ref names; bare branch names like &#34;main&#34; are auto-prefixed with refs/heads/. A trailing /* is recursive: &#34;refs/heads/*&#34; gates every branch at any depth, including agent/x and feature/x."></label><p class="sub">Default <code>refs/heads/*</code> gates <b>every</b> branch (required for the auto-PR loop). Gates push content only; branch deletion is separate, so main stays protected while feature branches remain deletable.</p><fieldset class="gw-status-fieldset"><legend>Status</legend><label><input type="checkbox" name="enabled" value="1" checked> enabled</label><label><input type="checkbox" name="observe" value="1"> observe-only</label></fieldset><p class="gw-add-note">The <b>Core</b> kit (21 catastrophic-prevention frames) is applied automatically. After registering, refine it on the repo&#39;s Policy page: apply additional kits (Web app, CF Pages, CF Workers, Security strict) or tick individual frames.</p><button type="submit">Register repo</button><p class="sub">First push will auto-scan and recommend more.</p></form></details>{{end}}`))
	// credentialSection is kept defined here so /repos can reuse the same form shape
	// by invoking it with a data value that carries Repo, AllowEdits, and CSRFToken.
	template.Must(t.New("credentialSection").Parse(`{{if and .AllowEdits .Repo}}<details class="frame gw-credential"><summary class="gw-section-head">Add or rotate upstream credential</summary><form class="gw-credform" hx-post="/policy/repo/credential" hx-headers='{"X-CSRF-Token":"{{.CSRFToken}}"}' hx-encoding="application/x-www-form-urlencoded"><input type="hidden" name="repo" value="{{.Repo}}"><label>New credential<input type="password" name="upstream_credential" autocomplete="new-password" placeholder="PAT / deploy token: overwrites the current credential"></label><button type="submit">Update credential</button><p class="gw-credform-note">Stored at <code>&lt;policy-root&gt;/{{.Repo}}/credential</code> with mode 0640. The previous value is gone after submit; no audit-log surface beyond a "credential-update" event with no payload.</p></form></details>{{end}}`))
	template.Must(t.New("timeEstimatesSection").Parse(`{{if and .AllowEdits .Repo}}<section class="gw-time-estimates"><div class="gw-sec-head"><h2>Time-prevented estimates</h2></div><p class="gw-muted gw-te-note">Hours of debugging saved per blocking finding, by frame tier. They weight the "time saved" figure on <a href="/stats">Stats</a> only and do not affect gating.</p><form class="gw-panel gw-panel-body" hx-post="/policy/repo/time-estimates" hx-headers='{"X-CSRF-Token":"{{.CSRFToken}}"}' hx-encoding="application/x-www-form-urlencoded"><input type="hidden" name="repo" value="{{.Repo}}"><div class="gw-te2">{{range .TimeEstimates}}<label class="gw-te2-row"><span>Tier {{.Tier}}</span><input type="number" class="gw-input" step="0.05" min="0" name="tier-{{.Tier}}" value="{{printf "%g" .Value}}"><span class="gw-faint">{{if .IsDefault}}default{{else}}override{{end}}</span></label>{{end}}</div><button type="submit" class="gw-btn gw-btn-primary">Save estimates</button></form></section>{{end}}`))
	template.Must(t.New("scanBanner").Parse(`{{with .ScanRec}}{{if not .Dismissed}}<div class="frame gw-scan-banner"><h2>Scan recommendation</h2><div class="sub">scanned {{.ScannedAt}}</div><div>recommended: {{range .RecommendedGroups}}<span class="gw-group">{{.Name}}</span> {{end}}</div>{{template "scanPreview" (scanPreviewOf $.ScanRecAfter $.NextPush)}}{{if $.AllowEdits}}<div class="gw-scan-actions"><form method="get" action="/policy/repo/scan-preview" style="display:inline"><input type="hidden" name="name" value="{{$.Repo}}"><button type="submit">Apply recommended</button></form><button hx-post="/policy/repo/scan-dismiss" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}' hx-vals='{"name":"{{$.Repo}}"}'>Dismiss</button><button hx-post="/policy/repo/scan-rescan" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}' hx-vals='{"name":"{{$.Repo}}"}'>Rescan now</button></div>{{end}}</div>{{end}}{{end}}`))
	template.Must(t.New("archivedPanel").Parse(`{{if .Archived}}<details class="frame gw-archived"><summary>Archived repos ({{len .Archived}})</summary>{{range .Archived}}<div class="gw-archived-row"><span>{{.}}</span>{{if $.AllowEdits}}<form hx-post="/policy/repo/restore" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}'><input type="hidden" name="name" value="{{.}}"><button type="submit">Restore</button></form><form hx-post="/policy/repo/delete" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}' hx-confirm="Permanently delete {{.}}? This removes its bare repo (all git history) and policy/credential from the gateway. The upstream is untouched and other repos are unaffected. This cannot be undone."><input type="hidden" name="name" value="{{.}}"><button type="submit" class="danger">Delete permanently</button></form>{{end}}</div>{{end}}</details>{{end}}`))
	template.Must(t.New("editRepoForm").Parse(`<details class="frame gw-edit-repo"><summary class="gw-section-head">+ Edit existing repo in gateway</summary>{{if .Repos}}<form><label>Repo: <select name="repo" hx-get="/policy" hx-target="body" hx-swap="outerHTML"><option value="">(pick a repo to edit)</option>{{range .Repos}}<option value="{{.}}"{{if eq . $.Repo}} selected{{end}}>{{.}}</option>{{end}}</select></label></form>{{if .Repo}}<p class="warn">{{icon "warn"}} You&#39;re editing live config for <b>{{.Repo}}</b>. Frame toggle changes take effect on next push to this repo.</p>{{end}}{{else}}<p class="sub">No repos registered yet. Add one above.</p>{{end}}</details>`))
	template.Must(t.New("repoPicker").Parse(`<select class="gw-input gw-ctxbar-repo" name="repo" id="gw-policy-repo" aria-label="repo" data-policy-tab="{{.ActiveTab}}" onchange="if(this.value==='__repos'){window.location='/repos'}else if(this.value){var t=this.dataset.policyTab||'';var q='/policy?repo='+encodeURIComponent(this.value);if(t&&t!=='frames')q+='&tab='+encodeURIComponent(t);window.location=q}">{{if not .Repo}}<option value="" selected>pick a repo</option>{{end}}{{$cur := .Repo}}{{range .Repos}}<option value="{{.}}"{{if eq . $cur}} selected{{end}}>{{.}}</option>{{end}}<option value="__repos">Manage repos...</option></select>`))
	template.Must(t.New("justRegisteredBanner").Parse(`{{if .JustRegistered}}<div class="gw-callout gw-callout-ok gw-ov-gap">{{icon "ok"}}<div class="gw-grow"><b>{{.JustRegistered}}</b> registered. Core kit applied. Refine the selection below or go back to <a href="/repos">Repos</a>.</div></div>{{end}}`))
	template.Must(t.New("unknownEntriesBanner").Parse(`{{if .UnknownEntries}}<div class="gw-callout gw-callout-warn gw-ov-gap gw-unknown-entries">{{icon "warn"}}<div class="gw-grow">{{if .UnknownNone}}<b>This policy enables no checks.</b> Every push to a gated ref is rejected until [frames] enabled names a frame. {{end}}[frames] enabled entries that match no frame: {{range $i, $e := .UnknownEntries}}{{if $i}}, {{end}}<code>{{$e}}</code>{{end}}.{{if not .UnknownNone}} They select nothing; each push records a warning.{{end}}{{if .UnknownGroup}} The @group syntax was removed: <code>nimblegate lint</code> shows the kit to apply, or apply a kit below.{{end}}</div></div>{{end}}`))
	template.Must(t.New("pageHeader").Parse(`{{if .Notice}}<div class="gw-callout gw-callout-block"><div class="gw-grow">{{.Notice}}</div></div>{{end}}
<div class="gw-ov-head"><h1>Policy</h1><span class="gw-muted">which checks run on pushes to a repo</span></div>
{{if .Repos}}<div class="gw-ctxbar"><span class="gw-ctxbar-lbl">Repo</span>{{template "repoPicker" .}}{{if .Repo}}{{with .Mode.Text}}<span class="gw-pill {{$.Mode.Class}}">{{.}}</span><span class="gw-muted gw-ctxbar-note">{{$.ModeNote}}</span>{{end}}<span class="gw-spacer"></span>{{with .NextPush}}<span class="gw-ctxbar-lbl">Next push</span>{{template "nextPush" .}}{{end}}{{end}}</div>{{else}}<div class="gw-empty gw-ov-gap"><b>No repos registered yet.</b><br><a class="gw-btn gw-btn-primary gw-ov-gap" href="/repos">Add one in Repos</a></div>{{end}}
{{template "unknownEntriesBanner" .}}
{{template "justRegisteredBanner" .}}
{{template "scanBanner" .}}`))
	template.Must(t.New("pageTrailer").Parse(`{{if .Authoring}}<h3 class="gw-section-head">Custom linters</h3><p class="sub">Regex-based rules you authored, runs alongside the stdlib frames.</p>{{.Authoring}}{{end}}
{{if .NotifRail}}{{.NotifRail}}{{end}}
{{if .Whitelisted}}<h3 class="gw-section-head">Whitelist ({{len .Whitelisted}})</h3><table class="fr"><tr><td class="k">frame</td><td class="k">path</td><td class="k">reason</td>{{if .AllowEdits}}<td class="k"></td>{{end}}</tr>{{range .Whitelisted}}<tr><td>{{.Frame}}</td><td>{{.Path}}</td><td>{{.Reason}}</td>{{if $.AllowEdits}}<td><form style="display:inline"><input type="hidden" name="repo" value="{{$.Repo}}"><input type="hidden" name="frame" value="{{.Frame}}"><input type="hidden" name="path" value="{{.Path}}"><button type="button" hx-post="/policy/whitelist/remove" hx-include="closest form" hx-target="next .wlrm-out" hx-swap="innerHTML">Remove</button></form><div class="wlrm-out"></div></td>{{end}}</tr>{{end}}</table>{{end}}`))
	template.Must(t.New("whitelistSection").Parse(`<div class="gw-sec-head"><h2>Whitelist</h2>{{if .Whitelisted}}<span class="gw-cnt">{{len .Whitelisted}}</span>{{end}}<span class="gw-muted">a listed path skips the named frame, for the reason recorded</span></div>{{if .Whitelisted}}<div class="gw-panel"><table class="gw-table gw-wltable"><thead><tr><th>Frame</th><th>Path</th><th>Reason</th>{{if .AllowEdits}}<th></th>{{end}}</tr></thead><tbody>{{range .Whitelisted}}<tr><td><code>{{.Frame}}</code></td><td><code>{{.Path}}</code></td><td class="gw-muted">{{.Reason}}</td>{{if $.AllowEdits}}<td class="gw-actions"><form><input type="hidden" name="repo" value="{{$.Repo}}"><input type="hidden" name="frame" value="{{.Frame}}"><input type="hidden" name="path" value="{{.Path}}"><button type="button" class="gw-btn gw-btn-sm gw-btn-ghost" hx-post="/policy/whitelist/remove" hx-include="closest form" hx-target="next .wlrm-out" hx-swap="innerHTML">Remove</button></form><div class="wlrm-out"></div></td>{{end}}</tr>{{end}}</tbody></table></div>{{else}}<div class="gw-empty">Nothing whitelisted. When a frame fires on a legitimate exception, whitelist it with a reason from the Next push findings at the top of this page, or from Recurring findings on Stats.</div>{{end}}`))
	return t
}()

// policyPageData carries context for the policyTmpl peripheral sections.
// T10 replaces this with the full category-tree render data.
type policyPageData struct {
	Repo           string
	AllowEdits     bool
	CSRFToken      string
	Repos          []string
	ActiveTab      string // "frames" | "linters" | "whitelist"
	Enabled        []string
	Notice         string
	Authoring      template.HTML
	NotifRail      template.HTML // pre-rendered notification rail section (spec §7.4)
	ScanRec        *ScanRecommendation
	Archived       []string
	JustRegistered string
	Whitelisted    []whitelistRow
	UpstreamURL    string                  // current upstream, pre-fills the Edit repo settings form
	ProtectedRefs  string                  // current protected refs (space-joined), pre-fills the form
	TimeEstimates  []effectiveTimeEstimate // per-tier hours (override or default) for the editor
	NextPush       *nextPushView
	ScanRecAfter   *gateway.PreviewResult
	UnknownEntries []string // sanitised [frames] enabled entries that resolve to no frame
	UnknownNone    bool     // the non-empty list resolves to nothing: the gate rejects every push
	UnknownGroup   bool     // some entry uses the removed @group syntax
	Mode           ovPill   // enforce / observe / off, for the context bar
	ModeNote       string
}

// renderPolicyPage writes the /policy page content fragment (without shell chrome)
// to w. Layout:
//  1. Page notice + heading + just-registered banner + scan banner
//  2. Active repo section: picker + selected repo + currently enabled summary
//  3. Per-repo editing sections: custom linters, whitelist
//  4. Frame selection (kit chips + browse tree) - gated on a repo being selected
func renderPolicyPage(w io.Writer, vm policyVM, opts policyPageOpts) error {
	vm.ReadOnly = !opts.AllowEdits
	activeTab := opts.ActiveTab
	if activeTab != "linters" && activeTab != "whitelist" && !(activeTab == "estimates" && opts.AllowEdits) {
		activeTab = "frames"
	}
	data := policyPageData{
		Repo:           vm.Repo,
		AllowEdits:     opts.AllowEdits,
		CSRFToken:      opts.CSRFToken,
		Repos:          opts.Repos,
		ActiveTab:      activeTab,
		Enabled:        vm.Enabled,
		Notice:         opts.Notice,
		Authoring:      opts.Authoring,
		NotifRail:      opts.NotifRail,
		ScanRec:        opts.ScanRec,
		Archived:       opts.Archived,
		JustRegistered: opts.JustRegistered,
		NextPush:       opts.NextPush,
		ScanRecAfter:   opts.ScanRecAfter,
	}
	if vm.Repo != "" && opts.PolicyRoot != "" {
		wlPath := filepath.Join(opts.PolicyRoot, vm.Repo, ".appframes", "_canonical", "whitelist.toml")
		known := whitelistKnownIDs(opts.PolicyRoot, vm.Repo)
		wl, wlErr := whitelist.Load(wlPath, known, time.Now().UTC())
		if wlErr != nil {
			// Fail-closed must be VISIBLE: an invalid whitelist previously
			// rendered as an empty panel, which reads as "no entries" while
			// the gate is actually ignoring the whole file.
			data.Whitelisted = append(data.Whitelisted, whitelistRow{
				Frame: "(whitelist failed to load - all entries inactive)", Path: "", Reason: wlErr.Error(),
			})
		}
		if wlErr == nil && wl != nil {
			for _, ev := range wl.Entries() {
				data.Whitelisted = append(data.Whitelisted, whitelistRow{Frame: ev.Frame, Path: ev.Path, Reason: ev.Reason})
			}
			for _, sk := range wl.Skipped() {
				data.Whitelisted = append(data.Whitelisted, whitelistRow{
					Frame: sk.Frame + " (inactive: names no frame or linter)", Path: sk.Path, Reason: sk.Reason + " - " + sk.Why,
				})
			}
		}
		// Pre-fill the Edit-repo-settings form from the current policy.
		if p, err := (gateway.FilePolicyStore{Root: opts.PolicyRoot}).Load(vm.Repo); err == nil {
			data.UpstreamURL = p.UpstreamURL
			data.ProtectedRefs = strings.Join(p.ProtectedRefs, " ")
			switch {
			case !p.Enabled:
				data.Mode, data.ModeNote = ovPill{"off", "gw-pill-off"}, "pushes are relayed without a check"
			case p.Observe:
				data.Mode, data.ModeNote = ovPill{"observe", "gw-pill-warn"}, "findings are recorded, pushes are never rejected"
			default:
				data.Mode, data.ModeNote = ovPill{"enforce", "gw-pill-ok"}, "BLOCK findings reject the push"
			}
		}
		// Resolve per-tier time estimates (override or built-in default) for the editor.
		if te, err := resolveTimeEstimates(opts.PolicyRoot, vm.Repo); err == nil {
			data.TimeEstimates = te
		}
		unknown, none := engine.UnknownEnabledEntries(vm.Enabled, policyKnownIDs(opts.PolicyRoot, vm.Repo))
		data.UnknownEntries = engine.PolicyEntryLabels(unknown)
		data.UnknownNone = none
		data.UnknownGroup = engine.HasGroupEntry(unknown)
	}

	// Section 1: page notice + heading + just-registered banner + scan banner.
	var header bytes.Buffer
	if err := policyTmpl.ExecuteTemplate(&header, "pageHeader", data); err != nil {
		return err
	}
	if _, err := w.Write(header.Bytes()); err != nil {
		return err
	}

	// Section 2: tab strip (when a repo is selected) - tabs first so the
	// page's conceptual structure reads top-down (this page is about Frames /
	// Custom linters / Whitelist), then the active-repo bar appears under
	// the tabs as a "you are editing X" context line for the tab content.
	if vm.Repo != "" {
		fmt.Fprint(w, policyTabStrip(activeTab, vm.Repo, len(vm.Enabled), len(data.Whitelisted), opts.AllowEdits))
	}

	// Section 4: tab content (only the active tab).
	if vm.Repo != "" {
		switch activeTab {
		case "estimates":
			var teBuf bytes.Buffer
			if err := policyTmpl.ExecuteTemplate(&teBuf, "timeEstimatesSection", data); err != nil {
				return err
			}
			if _, err := w.Write(teBuf.Bytes()); err != nil {
				return err
			}
		case "linters":
			if data.Authoring != "" {
				fmt.Fprint(w, `<div class="gw-sec-head"><h2>Custom linters</h2><span class="gw-muted">regex rules you write; they run alongside the frames</span></div>`)
				if _, err := w.Write([]byte(data.Authoring)); err != nil {
					return err
				}
			} else {
				fmt.Fprint(w, `<div class="gw-sec-head"><h2>Custom linters</h2></div><div class="gw-empty">No custom linters. Start the dashboard with <code>--allow-edits</code> to write one.</div>`)
			}
		case "whitelist":
			var buf bytes.Buffer
			if err := policyTmpl.ExecuteTemplate(&buf, "whitelistSection", data); err != nil {
				return err
			}
			if _, err := w.Write(buf.Bytes()); err != nil {
				return err
			}
		default: // "frames"
			if opts.PolicyRoot != "" {
				vm.Hits = policyFrameHits(opts.PolicyRoot, vm.Repo, time.Now())
			}
			if err := renderFrameSelection(w, vm); err != nil {
				return err
			}
		}
	} else if len(opts.Repos) > 0 {
		if _, err := fmt.Fprint(w, `<div class="gw-empty gw-ov-gap">Pick a repo above to edit which checks run on its pushes.</div>`); err != nil {
			return err
		}
	}
	return nil
}

// policyTabStrip renders the Frames / Custom linters / Whitelist / Time
// estimates tabs. Time estimates only exists on an editable dashboard.
func policyTabStrip(activeTab, repo string, frames, whitelisted int, allowEdits bool) string {
	cls := func(t string) string {
		if t == activeTab {
			return ` class="active"`
		}
		return ""
	}
	q := "?repo=" + url.QueryEscape(repo)
	out := `<nav class="gw-tabs gw-policy-tabs">
<a href="/policy` + q + `"` + cls("frames") + `>Frames <span class="gw-faint" id="gw-tabn-frames">` + strconv.Itoa(frames) + `</span></a>
<a href="/policy` + q + `&amp;tab=linters"` + cls("linters") + `>Custom linters</a>
<a href="/policy` + q + `&amp;tab=whitelist"` + cls("whitelist") + `>Whitelist <span class="gw-faint">` + strconv.Itoa(whitelisted) + `</span></a>`
	if allowEdits {
		out += `
<a href="/policy` + q + `&amp;tab=estimates"` + cls("estimates") + `>Time estimates</a>`
	}
	return out + `
</nav>`
}

// renderFrameSelection writes the kit chips rows, quick-start row, and browse tree.
func renderFrameSelection(w io.Writer, vm policyVM) error {
	fmt.Fprint(w, `<section class="gw-policy">
  <div class="gw-sec-head"><h2>Kits</h2><span class="gw-muted">a kit switches on a set of frames; kits stack</span><span class="gw-spacer"></span>`)
	if vm.ReadOnly {
		fmt.Fprint(w, `<button type="button" class="gw-btn gw-btn-sm gw-btn-ghost gw-kit-new" disabled title="read-only dashboard: start it with --allow-edits to change policy">New custom kit</button>`)
	} else {
		fmt.Fprintf(w, `<button type="button" class="gw-btn gw-btn-sm gw-btn-ghost gw-kit-new" hx-get="/policy/kits/new-form" hx-vals='{"repo":%q}' hx-target="#gw-userkit-formslot" hx-swap="innerHTML">New custom kit</button>`, vm.Repo)
	}
	fmt.Fprint(w, `</div>
  <div class="gw-policy-kits">
    `)
	renderKitUpdateNotice(w, vm)
	renderKitCards(w, vm, false)
	fmt.Fprint(w, `
    <div id="gw-userkit-formslot"></div>
    `)
	fmt.Fprint(w, `
  </div>`)
	renderFramesTable(w, vm)
	fmt.Fprint(w, `
</section>`)
	return nil
}

// policyFrameHits is findings per frame for the repo over the last 30 days,
// from the analytics DB (caught up first, as the Stats page does).
func policyFrameHits(policyRoot, repo string, now time.Time) map[string]int {
	db, err := analytics.Open(analyticsDBPath(policyRoot))
	if err != nil {
		return nil
	}
	defer db.Close()
	_, _ = analytics.Ingest(db, policyRoot)
	hits, err := analytics.FrameCounts(db, analytics.StatsQuery{Repo: repo, Since: now.AddDate(0, 0, -30)})
	if err != nil {
		return nil
	}
	return hits
}

// policyGroupCount is how many of a category's frames are on, and how many
// it has.
func policyGroupCount(c policyCategory, enabled map[string]bool) (on, total int) {
	var walk func(sub policySubcategory)
	walk = func(sub policySubcategory) {
		for _, fr := range sub.Frames {
			total++
			if enabled[fr.ID] {
				on++
			}
		}
		for _, ch := range sub.Children {
			walk(ch)
		}
	}
	for _, sub := range c.Subcategories {
		walk(sub)
	}
	return on, total
}

func policyGroupCountSpan(w io.Writer, id string, on, total int, oob bool) {
	attr := ""
	if oob {
		attr = ` hx-swap-oob="outerHTML"`
	}
	fmt.Fprintf(w, `<span class="gw-faint" id="gw-grpn-%s"%s>%d of %d on</span>`, htmlEsc(id), attr, on, total)
}

// renderFramesTable writes every frame as one table, grouped by category
// (custom kits first): toggle, id, what it catches, severity, 30-day hits.
// The rows keep the toggle's hx-post; a toggle swaps the group counts and the
// tab count out of band.
func renderFramesTable(w io.Writer, vm policyVM) {
	enabled := map[string]bool{}
	for _, id := range vm.Enabled {
		enabled[id] = true
	}
	const readOnly = ` disabled title="read-only dashboard: start it with --allow-edits to change policy"`
	row := func(fr policyFrameRef, domID bool) {
		on, checked, dis := "0", "", ""
		if fr.Enabled {
			on, checked = "1", " checked"
		}
		if vm.ReadOnly {
			dis = readOnly
		}
		id := ""
		if domID {
			id = fmt.Sprintf(` id="fr-%s"`, frameDOMID(fr.ID))
		}
		hits := `<span class="gw-faint">-</span>`
		if n := vm.Hits[fr.ID]; n > 0 {
			hits = strconv.Itoa(n)
		}
		fmt.Fprintf(w, `
<tr class="gw-ft-row" data-on="%s"%s><td class="gw-ft-tog"><input type="checkbox" class="gw-toggle" name="enabled"%s%s hx-post="/policy/frames/toggle" hx-swap="none" hx-vals='{"id":%q,"repo":%q}' aria-label="enable %s"></td><td><code>%s</code></td><td class="gw-ft-desc">%s</td><td>%s</td><td class="gw-num">%s</td></tr>`,
			on, id, checked, dis, fr.ID, vm.Repo, htmlEsc(fr.ID), htmlEsc(fr.ID), htmlEsc(fr.Summary), frameSeverityCell(vm, fr), hits)
	}
	fmt.Fprint(w, `
<div class="gw-sec-head"><h2>Frames</h2><span class="gw-spacer"></span><input type="search" class="gw-input gw-ft-q" id="policy-frame-search" placeholder="Filter frames" aria-label="filter frames"><label class="gw-check"><input type="checkbox" id="policy-frame-on"> enabled only</label></div>
<div class="gw-panel"><table class="gw-table gw-ftable" id="policy-frames"><thead><tr><th class="gw-ft-tog"></th><th>Frame</th><th>What it catches</th><th>Severity</th><th class="gw-num">30 days</th></tr></thead><tbody>`)
	for _, uk := range vm.UserKits {
		on := 0
		for _, fr := range uk.Frames {
			if enabled[fr.ID] {
				on++
			}
		}
		del := ""
		if !vm.ReadOnly {
			confirmMsg := "Delete the custom kit '" + uk.Name + "' and remove its frames from this repo's gating policy?"
			del = fmt.Sprintf(`<button type="button" class="gw-btn gw-btn-sm gw-btn-ghost gw-userkit-delete" hx-post="/policy/userkits/clear" hx-vals='{"name":%q,"repo":%q}' hx-confirm="%s">Delete kit</button>`, uk.Name, vm.Repo, htmlEsc(confirmMsg))
		}
		fmt.Fprintf(w, `
<tr class="gw-ft-grp"><td colspan="5"><div class="gw-ft-grphead"><b>%s</b><span class="gw-tag">custom kit</span><span class="gw-faint">%d of %d on</span><span class="gw-spacer"></span>%s</div></td></tr>`, htmlEsc(uk.Name), on, len(uk.Frames), del)
		for _, fr := range uk.Frames {
			row(fr, false)
		}
	}
	for _, c := range vm.Categories {
		on, total := policyGroupCount(c, enabled)
		fmt.Fprintf(w, `
<tr class="gw-ft-grp"><td colspan="5"><div class="gw-ft-grphead"><b>%s</b>`, htmlEsc(c.Display))
		policyGroupCountSpan(w, c.ID, on, total, false)
		fmt.Fprint(w, `<span class="gw-spacer"></span>`)
		if on > 0 && !vm.ReadOnly {
			fmt.Fprintf(w, `<button type="button" class="gw-btn gw-btn-sm gw-btn-ghost" data-applied-category=%q hx-post="/policy/category/clear" hx-vals='{"category":%q,"repo":%q}' aria-label="Clear %s">Turn all off</button>`, c.ID, c.ID, vm.Repo, htmlEsc(c.Display))
		}
		fmt.Fprint(w, `</div></td></tr>`)
		var walk func(path string, sub policySubcategory)
		walk = func(path string, sub policySubcategory) {
			label := sub.Display
			if path != "" {
				label = path + " / " + sub.Display
			}
			if len(sub.Frames) > 0 {
				fmt.Fprintf(w, `
<tr class="gw-ft-sub"><td></td><td colspan="4">%s</td></tr>`, htmlEsc(label))
				for _, fr := range sub.Frames {
					row(fr, true)
				}
			}
			for _, ch := range sub.Children {
				walk(label, ch)
			}
		}
		for _, sub := range c.Subcategories {
			walk("", sub)
		}
	}
	fmt.Fprint(w, `
</tbody></table></div>
<p class="gw-ov-note gw-ov-gap">Ticking a frame shows its effect in "Next push" at the top before the next real push. The 30-day column counts this repo's findings per frame.</p>`)
}

// renderKitCards writes every kit as a card: how many of its frames are on
// for this repo, a bar for it, and its action (preview and apply, clear, or
// delete for a custom kit). The grid has a stable id so a frame toggle can
// swap it out of band and the counts follow at once.
func renderKitCards(w io.Writer, vm policyVM, oob bool) {
	enabledSet := map[string]bool{}
	for _, id := range vm.Enabled {
		enabledSet[id] = true
	}
	applied := map[string]bool{}
	for _, k := range vm.AppliedKits {
		applied[k] = true
	}
	const readOnly = ` disabled title="read-only dashboard: start it with --allow-edits to change policy"`
	oobAttr := ""
	if oob {
		oobAttr = ` hx-swap-oob="outerHTML"`
	}
	card := func(name, sub string, on, total int, actions string, cls string) {
		pct := 0.0
		if total > 0 {
			pct = float64(on) * 100 / float64(total)
		}
		fmt.Fprintf(w, `<div class="gw-kit%s"><div class="gw-kit-head"><b>%s</b><span class="gw-spacer"></span><span class="gw-faint">%d/%d</span></div><div class="gw-kit-desc" title="%s">%s</div><div class="gw-kit-bar"><i style="width:%.0f%%"></i></div><div class="gw-kit-actions">%s</div></div>`,
			cls, htmlEsc(name), on, total, htmlEsc(sub), htmlEsc(sub), pct, actions)
	}
	fmt.Fprintf(w, `<div class="gw-kits" id="gw-policy-kits"%s>`, oobAttr)
	ks, _ := kits.LoadStdlib()
	for _, k := range vm.BuiltinKits {
		var frames []string
		if kk, ok := ks.Get(k.Name); ok {
			frames = kk.Frames
		}
		on := 0
		for _, f := range frames {
			if enabledSet[f] {
				on++
			}
		}
		var act strings.Builder
		switch {
		case k.FullyApplied:
			act.WriteString(`<span class="gw-pill gw-pill-ok">applied</span>`)
		case vm.ReadOnly:
			fmt.Fprintf(&act, `<button type="button" class="gw-btn gw-btn-sm gw-kit-apply"%s>Preview and apply</button>`, readOnly)
		default:
			// A GET to the confirm view: it previews the next push with the kit
			// merged in, and only its Apply button writes.
			fmt.Fprintf(&act, `<form method="get" action="/policy/kits/preview"><input type="hidden" name="repo" value="%s"><input type="hidden" name="name" value="%s"><button type="submit" class="gw-btn gw-btn-sm gw-kit-apply">Preview and apply</button></form>`,
				htmlEsc(vm.Repo), htmlEsc(k.Name))
		}
		if applied[k.Name] && on > 0 && !vm.ReadOnly {
			fmt.Fprintf(&act, `<button type="button" class="gw-btn gw-btn-sm gw-btn-ghost gw-kit-clear" data-applied-kit=%q hx-post="/policy/kits/clear" hx-vals='{"name":%q,"repo":%q}' aria-label="Clear %s">Clear</button>`,
				k.Name, k.Name, vm.Repo, htmlEsc(k.Display))
		}
		cls := ""
		if on > 0 {
			cls = " gw-kit-on"
		}
		card(k.Display, k.Description, on, len(frames), act.String(), cls)
	}
	for _, uk := range vm.UserKits {
		on := 0
		for _, fr := range uk.Frames {
			if enabledSet[fr.ID] {
				on++
			}
		}
		act := ""
		if !vm.ReadOnly {
			// Drops the kit definition AND unticks its frames, hence the confirm.
			confirmMsg := "Delete the custom kit '" + uk.Name + "' and remove its frames from this repo's gating policy?"
			act = fmt.Sprintf(`<button type="button" class="gw-btn gw-btn-sm gw-btn-danger gw-userkit-delete" data-applied-userkit=%q hx-post="/policy/userkits/clear" hx-vals='{"name":%q,"repo":%q}' hx-confirm="%s">Delete</button>`,
				uk.Name, uk.Name, vm.Repo, htmlEsc(confirmMsg))
		}
		card(uk.Name, "custom kit", on, len(uk.Frames), act, " gw-kit-custom"+map[bool]string{true: " gw-kit-on", false: ""}[on > 0])
	}
	fmt.Fprint(w, `</div>`)
}

// renderPolicyHTTP is the HTTP entry point: renders content into a buffer, then
// wraps it in the gateway shell and sends the response.
func renderPolicyHTTP(w http.ResponseWriter, vm policyVM, opts policyPageOpts) {
	var buf bytes.Buffer
	if err := renderPolicyPage(&buf, vm, opts); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	renderGwShell(w, gwLayout{Title: "policy - " + vm.Repo, CSRFToken: opts.CSRFToken, Chrome: opts.Chrome, Content: template.HTML(buf.String()), V2: true})
}

// frameSeverityCell is the frames table's severity: a selector on an editable
// dashboard (disabled while the frame is off, since the override is kept only
// for enabled frames), a pill otherwise. A repo override is marked and its
// title names the frame's own severity.
func frameSeverityCell(vm policyVM, fr policyFrameRef) string {
	title := ""
	if fr.Default != "" {
		title = ` title="overridden for this repo; the frame's own severity is ` + htmlEsc(fr.Default) + `"`
	}
	if vm.ReadOnly || !validSeverity(fr.Severity) {
		sevCls := map[string]string{"BLOCK": "gw-pill-block", "ERROR": "gw-pill-block", "WARN": "gw-pill-warn", "INFO": "gw-pill-info"}[fr.Severity]
		mark := ""
		if fr.Default != "" {
			mark = `<span class="gw-ft-ov"` + title + `>override</span>`
		}
		return `<span class="gw-pill gw-pill-plain ` + sevCls + `"` + title + `>` + htmlEsc(fr.Severity) + `</span>` + mark
	}
	dis, cls := "", "gw-input gw-ft-sev gw-ft-sev-"+strings.ToLower(fr.Severity)
	if !fr.Enabled {
		dis = " disabled"
	}
	if fr.Default != "" {
		cls += " gw-ft-sev-ov"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<select class="%s" name="severity" hx-post="/policy/severity" hx-trigger="change" hx-swap="none" hx-vals='{"repo":%q,"frame":%q}' aria-label="severity for %s"%s%s>`,
		cls, vm.Repo, fr.ID, htmlEsc(fr.ID), title, dis)
	for _, s := range []string{"BLOCK", "WARN", "INFO"} {
		sel := ""
		if s == fr.Severity {
			sel = " selected"
		}
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, s, sel, s)
	}
	b.WriteString(`</select>`)
	return b.String()
}

// renderFrameRow renders a single frame row partial after a severity change.
func renderFrameRow(w http.ResponseWriter, repo, frameID, sev string, saved bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if saved {
		_, _ = w.Write([]byte(`<span class="ok">saved ` + string(gwicons.HTML("ok")) + ` ` + htmlEsc(frameID) + ` ` + htmlEsc(sev) + `</span>`))
	}
}

// renderRepoHeader renders the repo-header partial.
func renderRepoHeader(w http.ResponseWriter, repo string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<div id="repo-header"><h2>` + html.EscapeString(repo) + `</h2></div>`))
}

func kitDisplay(vm policyVM, name string) string {
	for _, k := range vm.BuiltinKits {
		if k.Name == name {
			return k.Display
		}
	}
	return name
}

func frameDOMID(id string) string {
	return strings.NewReplacer("/", "-").Replace(id)
}

func htmlEsc(s string) string {
	return html.EscapeString(s)
}

type policyHandlers struct {
	policyRoot string
	token      string
	reposRoot  string // "" skips the next-push preview refresh on frame toggles
}

func validSeverity(s string) bool { return s == "BLOCK" || s == "WARN" || s == "INFO" }

func (h policyHandlers) severity(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	repo, frame, sev := r.FormValue("repo"), r.FormValue("frame"), r.FormValue("severity")
	fp, err := gateway.LoadFramePolicy(h.policyRoot, repo)
	if err != nil {
		http.Error(w, "no such repo", http.StatusBadRequest)
		return
	}
	if !validSeverity(sev) {
		http.Error(w, "invalid severity", http.StatusBadRequest)
		return
	}
	// Validate that the frame exists and is in the repo's enabled list.
	if !knownFrameID(frame) || !enabledMatch(frame, fp.Enabled) {
		http.Error(w, "frame not in this repo's policy", http.StatusBadRequest)
		return
	}
	if err := fp.WithSeverity(frame, sev).Save(h.policyRoot, repo); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = gateway.AppendEvent(h.policyRoot, gateway.Event{
		Event: "frame-severity", Repo: repo, OK: true,
		Payload: map[string]any{"frame": frame, "severity": sev},
	})
	renderFrameRow(w, repo, frame, sev, true)
	// The next-push counts depend on severity: refresh them like a toggle does.
	if h.reposRoot != "" {
		v := pendingNextPush(repo, false)
		v.OOB = true
		_ = policyTmpl.ExecuteTemplate(w, "nextPush", v)
	}
}

func (h policyHandlers) repo(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	repo := r.FormValue("repo")
	enabled := r.FormValue("enabled") == "1"
	if err := (gateway.FilePolicyStore{Root: h.policyRoot}).SetEnabled(repo, enabled); err != nil {
		http.Error(w, "no such repo", http.StatusBadRequest)
		return
	}
	_ = gateway.AppendEvent(h.policyRoot, gateway.Event{
		Event: "repo-toggle", Repo: repo, OK: true,
		Payload: map[string]any{"enabled": enabled},
	})
	renderRepoHeader(w, repo)
}

func (h policyHandlers) toggleFrame(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	repo := r.PostForm.Get("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	id := r.PostForm.Get("id")
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	// The enabled list is an allowlist of frame IDs; an entry that names no
	// frame matches nothing and silently narrows coverage. Reject it here so a
	// stale ID or a kit name cannot rot in the list. A category/* pattern is
	// legitimate and passes through.
	if !strings.HasSuffix(id, "/*") && !knownFrameID(id) {
		http.Error(w, "unknown frame id: "+id, http.StatusBadRequest)
		return
	}
	cfgPath := filepath.Join(h.policyRoot, repo, "appframes.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	enabled, err := readEnabledFromConfig(cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Toggle: add if absent, remove if present.
	add := !containsStr(enabled, id)
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	updated, _, err := rewriteEnabledList(string(data), id, add)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := atomicWriteFile(cfgPath, []byte(updated)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// OOB swap: re-render both pill rows + total so counts update without a full
	// page refresh (which would close the user's open <details>).
	fp, _ := gateway.LoadFramePolicy(h.policyRoot, repo)
	vm := buildPolicyView(h.policyRoot, repo, fp.Enabled)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	// OOB 1: kit cards
	renderKitCards(w, vm, true)

	// OOB 2: each group's "n of m on" and the Frames tab count.
	enabledSet := map[string]bool{}
	for _, id := range vm.Enabled {
		enabledSet[id] = true
	}
	for _, c := range vm.Categories {
		on, total := policyGroupCount(c, enabledSet)
		policyGroupCountSpan(w, c.ID, on, total, true)
	}
	fmt.Fprintf(w, `<span class="gw-faint" id="gw-tabn-frames" hx-swap-oob="outerHTML">%d</span>`, len(vm.Enabled))

	// OOB 4: the next-push preview, so a tick shows its effect at once.
	if h.reposRoot != "" {
		v := pendingNextPush(repo, false)
		v.OOB = true
		_ = policyTmpl.ExecuteTemplate(w, "nextPush", v)
	}
}

func (h policyHandlers) applyKit(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	r.ParseForm()
	repo := r.PostForm.Get("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	name := r.PostForm.Get("name")
	ks, err := kits.LoadStdlib()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	k, ok := ks.Get(name)
	if !ok {
		http.Error(w, "unknown kit", http.StatusBadRequest)
		return
	}
	if !switchToObserveIfAsked(w, r, h.policyRoot, repo, "kit-apply") {
		return
	}
	cfgPath := filepath.Join(h.policyRoot, repo, "appframes.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	doc := string(data)
	for _, id := range k.Frames {
		doc, _, err = rewriteEnabledList(doc, id, true)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if err := atomicWriteFile(cfgPath, []byte(doc)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := addAppliedKit(cfgPath, name); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if r.PostForm.Get("confirm") == "1" {
		redirectAfterAction(w, r, "/policy?repo="+repo)
		return
	}
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusOK)
}

func (h policyHandlers) userKitForm(w http.ResponseWriter, r *http.Request) {
	repo := r.URL.Query().Get("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	allFrames, _ := stdlib.Load()
	fmt.Fprintf(w, `<form class="gw-userkit-form" hx-post="/policy/kits/create" hx-target="closest .gw-policy-kits" hx-swap="outerHTML">
  <input type="hidden" name="repo" value="%s">
  <label>Name: <input type="text" name="name" required></label>
  <div class="gw-userkit-pick"><strong>Frames:</strong>`, htmlEsc(repo))
	for _, f := range allFrames {
		fmt.Fprintf(w, `
    <label><input type="checkbox" name="frames" value=%q> <code>%s</code></label>`,
			f.ID(), htmlEsc(f.ID()))
	}
	fmt.Fprintf(w, `
  </div>
  <button type="submit">Create kit</button>
  <button type="button" onclick="document.getElementById('gw-userkit-formslot').innerHTML=''">Cancel</button>
</form>`)
}

func (h policyHandlers) createUserKit(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	r.ParseForm()
	repo := r.PostForm.Get("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostForm.Get("name"))
	frames := r.PostForm["frames"]
	if name == "" || len(frames) == 0 {
		http.Error(w, "name and at least one frame required", http.StatusBadRequest)
		return
	}
	cfgPath := filepath.Join(h.policyRoot, repo, "appframes.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := addUserKit(cfgPath, name, frames); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("HX-Refresh", "true")
}

func (h policyHandlers) deleteUserKitHandler(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	r.ParseForm()
	repo := r.PostForm.Get("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	name := r.PostForm.Get("name")
	cfgPath := filepath.Join(h.policyRoot, repo, "appframes.toml")
	if err := deleteUserKit(cfgPath, name); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("HX-Refresh", "true")
}

func (h policyHandlers) clearKit(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	r.ParseForm()
	repo := r.PostForm.Get("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	name := r.PostForm.Get("name")
	ks, _ := kits.LoadStdlib()
	k, ok := ks.Get(name)
	if !ok {
		http.Error(w, "unknown kit", http.StatusBadRequest)
		return
	}
	cfgPath := filepath.Join(h.policyRoot, repo, "appframes.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	doc := string(data)
	for _, id := range k.Frames {
		var iterErr error
		doc, _, iterErr = rewriteEnabledList(doc, id, false)
		if iterErr != nil {
			http.Error(w, iterErr.Error(), http.StatusInternalServerError)
			return
		}
	}
	if err := atomicWriteFile(cfgPath, []byte(doc)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := removeAppliedKit(cfgPath, name); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusOK)
}

// clearCustomKit unticks every frame belonging to the named custom kit and
// drops the [[ui.user_kits]] entry in a single atomic write.
func (h policyHandlers) clearCustomKit(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	r.ParseForm()
	repo := r.PostForm.Get("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	name := r.PostForm.Get("name")
	if name == "" {
		http.Error(w, "missing name", http.StatusBadRequest)
		return
	}
	cfgPath := filepath.Join(h.policyRoot, repo, "appframes.toml")
	cfg, err := readFullConfig(cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var kitFrames []string
	remaining := cfg.UI.UserKits[:0]
	for _, uk := range cfg.UI.UserKits {
		if uk.Name == name {
			kitFrames = uk.Frames
		} else {
			remaining = append(remaining, uk)
		}
	}
	if kitFrames == nil {
		http.Error(w, "unknown custom kit", http.StatusBadRequest)
		return
	}
	cfg.UI.UserKits = remaining
	dropSet := map[string]bool{}
	for _, fid := range kitFrames {
		dropSet[fid] = true
	}
	out := cfg.Frames.Enabled[:0]
	for _, fid := range cfg.Frames.Enabled {
		if !dropSet[fid] {
			out = append(out, fid)
		}
	}
	cfg.Frames.Enabled = out
	if err := writeFullConfig(cfgPath, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusOK)
}

// clearCategory unticks every enabled frame whose primary category matches catID.
func (h policyHandlers) clearCategory(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	r.ParseForm()
	repo := r.PostForm.Get("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	catID := r.PostForm.Get("category")
	if catID == "" {
		http.Error(w, "missing category", http.StatusBadRequest)
		return
	}
	cfgPath := filepath.Join(h.policyRoot, repo, "appframes.toml")
	cfg, err := readFullConfig(cfgPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	allFrames, err := stdlib.Load()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	drop := map[string]bool{}
	for _, f := range allFrames {
		if string(f.Frontmatter.Category) == catID {
			drop[f.ID()] = true
		}
	}
	out := cfg.Frames.Enabled[:0]
	for _, fid := range cfg.Frames.Enabled {
		if !drop[fid] {
			out = append(out, fid)
		}
	}
	cfg.Frames.Enabled = out
	if err := writeFullConfig(cfgPath, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusOK)
}

func readEnabledFromConfig(cfgPath string) ([]string, error) {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Frames struct {
			Enabled []string `toml:"enabled"`
		} `toml:"frames"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return cfg.Frames.Enabled, nil
}

func addAppliedKit(cfgPath, name string) error {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	var cfg struct {
		UI struct {
			AppliedKits []string `toml:"applied_kits"`
		} `toml:"ui"`
	}
	_ = toml.Unmarshal(data, &cfg)
	for _, existing := range cfg.UI.AppliedKits {
		if existing == name {
			return markKitSeen(cfgPath, name)
		}
	}
	cfg.UI.AppliedKits = append(cfg.UI.AppliedKits, name)
	if err := rewriteAppliedKits(cfgPath, cfg.UI.AppliedKits); err != nil {
		return err
	}
	return markKitSeen(cfgPath, name)
}

// markKitSeen records every frame of a built-in kit as offered to the repo,
// so the new-frames notice only lists frames a later release adds.
func markKitSeen(cfgPath, name string) error {
	ks, err := kits.LoadStdlib()
	if err != nil {
		return nil
	}
	k, ok := ks.Get(name)
	if !ok {
		return nil
	}
	return markFramesSeen(cfgPath, k.Frames)
}

func removeAppliedKit(cfgPath, name string) error {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	var cfg struct {
		UI struct {
			AppliedKits []string `toml:"applied_kits"`
		} `toml:"ui"`
	}
	_ = toml.Unmarshal(data, &cfg)
	out := cfg.UI.AppliedKits[:0]
	for _, n := range cfg.UI.AppliedKits {
		if n != name {
			out = append(out, n)
		}
	}
	return rewriteAppliedKits(cfgPath, out)
}

var appliedKitsRe = regexp.MustCompile(`(?m)^applied_kits\s*=\s*\[[^\]]*\]`)

func rewriteAppliedKits(cfgPath string, names []string) error {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("applied_kits = [")
	for i, n := range names {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", n)
	}
	b.WriteString("]")
	newLine := b.String()

	out := string(data)
	if appliedKitsRe.MatchString(out) {
		out = appliedKitsRe.ReplaceAllString(out, newLine)
	} else if strings.Contains(out, "[ui]") {
		out = strings.Replace(out, "[ui]\n", "[ui]\n"+newLine+"\n", 1)
	} else {
		out += "\n[ui]\n" + newLine + "\n"
	}
	return atomicWriteFile(cfgPath, []byte(out))
}

func atomicWriteFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func containsStr(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// whitelistKnownIDs is the valid-frame set for whitelist entries as the
// dashboard sees it: stdlib frames plus the repo's custom linter rules
// (e.g. app-correctness/todo-markers). The scan path accepts linter IDs
// (see knownIDsWithLinters); the dashboard must match or a whitelist the
// gate honors fail-closes in the UI.
func whitelistKnownIDs(policyRoot, repo string) map[string]bool {
	known := map[string]bool{}
	for id := range stdlibFrameByID() {
		known[id] = true
	}
	if cfg, err := config.LoadProject(filepath.Join(policyRoot, repo, "appframes.toml")); err == nil {
		for _, id := range linters.EnabledIDs(cfg.Linters) {
			known[id] = true
		}
	}
	return known
}

// policyKnownIDs is the catalog the gate resolves [frames] enabled against:
// whitelistKnownIDs plus the frames held in the repo's gateway policy dir,
// which the gate overlays into every scanned tree.
func policyKnownIDs(policyRoot, repo string) map[string]bool {
	known := whitelistKnownIDs(policyRoot, repo)
	projectFrames, _ := frames.LoadFromDir(paths.AppframesDir(filepath.Join(policyRoot, repo)))
	for _, f := range projectFrames {
		known[f.ID()] = true
	}
	return known
}

// knownFrameID reports whether id names a frame in the embedded stdlib. Used to
// keep unresolvable strings - stale IDs, kit names - out of [frames] enabled,
// where they match nothing and silently reduce what runs.
func knownFrameID(id string) bool {
	_, ok := roi.StdlibFrameByID()[id]
	return ok
}
