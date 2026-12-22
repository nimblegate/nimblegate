// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"nimblegate/internal/gwicons"
)

// renderNotificationRailSection writes the collapsible Notification rail
// editor into w. Per spec §7.4 it maps 1:1 to the [notification.*] TOML
// section. The view is initially collapsed because most users on single-bot
// defaults won't expand it.
//
// view is the parsed-and-defaulted state loaded from gateway.toml. saveErr is
// non-empty when a POST failed validation (we re-render with errors inline
// instead of overwriting). If the form has just been saved, saveOK = true and
// we surface a small "Saved." banner above the inputs.
// notifRailRenderOpts customizes where the form posts back to + which page
// the save handler redirects to after success. Both default to /policy when
// zero-valued (backwards-compat with the original /policy embedding).
type notifRailRenderOpts struct {
	ReturnTo string // URL path to redirect to after save (e.g. "/auto-pr/config" or "/policy")
	Embed    string // "details" = wrap in <details><summary> (legacy Policy), "panel" = bare panel (new Auto-PR Setup tab)
}

func renderNotificationRailSection(w io.Writer, repo string, view notifRailView, allowEdits bool, csrfToken, saveErr string, saveOK bool) {
	renderNotificationRailSectionWith(w, repo, view, allowEdits, csrfToken, saveErr, saveOK, notifRailRenderOpts{})
}

func renderNotificationRailSectionWith(w io.Writer, repo string, view notifRailView, allowEdits bool, csrfToken, saveErr string, saveOK bool, opts notifRailRenderOpts) {
	if repo == "" {
		return
	}
	returnTo := opts.ReturnTo
	if returnTo == "" {
		returnTo = "/policy"
	}
	asPanel := opts.Embed == "panel"

	open := saveErr != "" // expand the section when an error needs the operator's eye
	openAttr := ""
	if open || asPanel {
		openAttr = " open"
	}

	if asPanel {
		fmt.Fprint(w, `<div class="gw-panel gw-notifrail gw-ov-gap"><div class="gw-panel-head"><h2>Notifications</h2>`)
		if view.Enabled {
			fmt.Fprint(w, `<span class="gw-pill gw-pill-ok">enabled</span>`)
		} else {
			fmt.Fprint(w, `<span class="gw-pill gw-pill-off">off</span>`)
		}
		fmt.Fprint(w, `<span class="gw-spacer"></span><span class="gw-muted">webhook and PR comment for rejected pushes</span></div><div class="gw-panel-body gw-stack">`)
	} else {
		fmt.Fprintf(w, `<details class="frame gw-notifrail"%s><summary class="gw-section-head">Notification rail</summary>`, openAttr)
		fmt.Fprint(w, `<p class="sub">Webhook + PR-comment delivery for rejected pushes. Leave at defaults if you're happy with the single-bot defaults.</p>`)
	}
	closeWrap := func() {
		if asPanel {
			fmt.Fprint(w, `</div></div>`)
		} else {
			fmt.Fprint(w, `</details>`)
		}
	}

	if saveErr != "" {
		fmt.Fprintf(w, `<div class="gw-callout gw-callout-block" data-notifrail-error="1">%s <div class="gw-grow">%s</div></div>`, gwicons.HTML("warn"), html.EscapeString(saveErr))
	} else if saveOK {
		fmt.Fprintf(w, `<div class="gw-callout gw-callout-ok" data-notifrail-saved="1">%s <div class="gw-grow">Saved.</div></div>`, gwicons.HTML("ok"))
	}

	if !allowEdits {
		fmt.Fprint(w, `<div class="gw-empty">Read-only mode. Start the dashboard with <code>--allow-edits</code> to enable changes.</div>`)
		closeWrap()
		return
	}

	field := func(label, input string) {
		fmt.Fprintf(w, `<label class="gw-field"><span>%s</span>%s</label>`, label, input)
	}
	check := func(name string, on bool, label string) {
		fmt.Fprintf(w, `<label class="gw-nr-check"><input type="checkbox" name="%s" value="1"%s> %s</label>`, name, checked(on), label)
	}

	// hx-post (not native method/action): csrfOK checks the X-CSRF-Token header,
	// which hx-headers only attaches to htmx-driven requests. A native submit
	// dropped the header and every save 403'd with "csrf".
	fmt.Fprintf(w, `<form class="gw-nr-form gw-stack" hx-post="/policy/notification/save" hx-headers='{"X-CSRF-Token":"%s"}'>`, html.EscapeString(csrfToken))
	fmt.Fprintf(w, `<input type="hidden" name="repo" value="%s">`, html.EscapeString(repo))
	fmt.Fprintf(w, `<input type="hidden" name="return_to" value="%s">`, html.EscapeString(returnTo))

	fmt.Fprint(w, `<div class="gw-nr-checks">`)
	check("enabled", view.Enabled, "Enable notifications for this repo")
	check("observe_pr_comments", view.ObservePRComments, "Also send notifications in observe mode")
	fmt.Fprint(w, `</div>`)

	fmt.Fprint(w, `<h3 class="gw-nr-h">Webhook</h3>`)
	field("Webhook URL", fmt.Sprintf(`<input class="gw-input" type="text" name="webhook_url" value="%s" placeholder="https://hooks.example.com/…">`, html.EscapeString(view.WebhookURL)))
	check("overlap_events", view.OverlapEvents, `Also send overlap events <span class="gw-faint">(needs a webhook URL; the receiver must check the <code>event</code> field, since these are not rejections)</span>`)
	fmt.Fprint(w, `<fieldset class="gw-nr-radios"><legend>Auth mode</legend>`)
	for _, mode := range []struct{ value, label string }{
		{"hmac", "HMAC (recommended)"},
		{"bearer", "Bearer"},
		{"none", "None"},
	} {
		sel := ""
		if view.AuthMode == mode.value {
			sel = " checked"
		}
		fmt.Fprintf(w, `<label><input type="radio" name="auth_mode" value="%s"%s> %s</label>`, mode.value, sel, mode.label)
	}
	fmt.Fprint(w, `</fieldset>`)

	// Secret is masked by default; Reveal toggles the input type client-side.
	// Generate posts to the random-secret endpoint, which swaps a freshly
	// generated 32-byte hex secret into the input.
	maskedSecret := ""
	if view.HasSecret {
		maskedSecret = strings.Repeat("•", 16)
	}
	fmt.Fprint(w, `<div class="gw-form-grid">`)
	field("Secret", fmt.Sprintf(`<span class="gw-nr-secret"><input class="gw-input" type="password" name="secret" id="notifrail-secret" value="%s" placeholder="HMAC signing key or Bearer token"><button type="button" class="gw-btn gw-btn-sm" data-notifrail-reveal>Reveal</button><button type="button" class="gw-btn gw-btn-sm" hx-post="/policy/notification/generate-secret" hx-headers='{"X-CSRF-Token":"%s"}' hx-vals='{"repo":"%s"}' hx-target="#notifrail-secret" hx-swap="outerHTML">Generate random</button></span>`,
		html.EscapeString(maskedSecret), html.EscapeString(csrfToken), html.EscapeString(repo)))
	field("Auth header", fmt.Sprintf(`<input class="gw-input" type="text" name="auth_header" value="%s" placeholder="optional override (default: X-Hub-Signature-256 or Authorization)">`, html.EscapeString(view.AuthHeader)))
	fmt.Fprint(w, `</div>`)

	fmt.Fprint(w, `<h3 class="gw-nr-h">PR comment</h3>`)
	field("Default mention", fmt.Sprintf(`<input class="gw-input gw-nr-short" type="text" name="mention_default" value="%s" placeholder="@nimblegate-bot">`, html.EscapeString(view.MentionDefault)))
	check("auto_tag_assignees", view.AutoTagAssignees, "Auto-tag PR assignees + reviewers")

	rotationOpen := ""
	if len(view.RotationBots) > 1 {
		rotationOpen = " open"
	}
	fmt.Fprintf(w, `<details class="gw-nr-fold"%s><summary>Multi-bot rotation (opt-in)</summary><div class="gw-stack">`, rotationOpen)
	field("Bots (ordered, one per line)", fmt.Sprintf(`<textarea class="gw-input gw-nr-area" name="rotation_bots" rows="3" placeholder="@nimblegate-bot&#10;@nimblegate-bot-2">%s</textarea>`, html.EscapeString(strings.Join(view.RotationBots, "\n"))))
	fmt.Fprint(w, `<div class="gw-form-grid">`)
	field("Attempts per bot", fmt.Sprintf(`<input class="gw-input" type="number" name="attempts_per_bot" min="1" value="%d">`, view.AttemptsPerBot))
	field("Fallback human", fmt.Sprintf(`<input class="gw-input" type="text" name="fallback_human" value="%s" placeholder="@operator">`, html.EscapeString(view.FallbackHuman)))
	fmt.Fprint(w, `</div>`)
	check("rotate_on_repeat_finding", view.RotateOnRepeatFinding, "Rotate immediately on same finding")
	fmt.Fprint(w, `</div></details>`)

	fmt.Fprint(w, `<details class="gw-nr-fold"><summary>Loop guardrails (defaults, usually leave alone)</summary><div class="gw-form-grid">`)
	field("Max attempts", fmt.Sprintf(`<input class="gw-input" type="number" name="loop_max_attempts" min="1" value="%d">`, view.LoopMaxAttempts))
	field("Cooldown threshold count", fmt.Sprintf(`<input class="gw-input" type="number" name="cooldown_threshold_count" min="1" value="%d">`, view.CooldownThresholdCount))
	field("Cooldown threshold window", fmt.Sprintf(`<input class="gw-input" type="text" name="cooldown_threshold_window" value="%s" placeholder="5m">`, html.EscapeString(view.CooldownThresholdWindow)))
	field("Cooldown duration", fmt.Sprintf(`<input class="gw-input" type="text" name="cooldown_duration" value="%s" placeholder="10m">`, html.EscapeString(view.CooldownDuration)))
	fmt.Fprint(w, `</div></details>`)

	fmt.Fprint(w, `<details class="gw-nr-fold"><summary>Delivery (defaults)</summary><div class="gw-form-grid">`)
	field("Max attempts", fmt.Sprintf(`<input class="gw-input" type="number" name="delivery_max_attempts" min="1" value="%d">`, view.DeliveryMaxAttempts))
	field("Backoff schedule (comma-separated)", fmt.Sprintf(`<input class="gw-input" type="text" name="backoff_schedule" value="%s" placeholder="1m, 5m, 30m, 2h">`, html.EscapeString(strings.Join(view.BackoffSchedule, ", "))))
	fmt.Fprint(w, `</div></details>`)

	fmt.Fprint(w, `<div class="gw-nr-actions"><button type="submit" class="gw-btn gw-btn-primary">Save</button><button type="submit" class="gw-btn gw-btn-ghost" name="reset" value="1">Reset section to defaults</button></div>`)
	fmt.Fprint(w, `</form>`)
	closeWrap()
}

func checked(b bool) string {
	if b {
		return " checked"
	}
	return ""
}

// notifRailView is the form-side view of the [notification.*] section. All
// fields are strings or ints because that's how a form serializes them.
// loadNotifRailView reads the gateway.toml and projects to this shape; save
// goes the other way.
type notifRailView struct {
	Enabled                 bool
	ObservePRComments       bool
	WebhookURL              string
	AuthMode                string
	HasSecret               bool // true if a secret is on file (don't echo it back)
	AuthHeader              string
	OverlapEvents           bool
	MentionDefault          string
	AutoTagAssignees        bool
	RotationBots            []string
	AttemptsPerBot          int
	RotateOnRepeatFinding   bool
	FallbackHuman           string
	LoopMaxAttempts         int
	CooldownThresholdCount  int
	CooldownThresholdWindow string
	CooldownDuration        string
	DeliveryMaxAttempts     int
	BackoffSchedule         []string
}

// defaultNotifRailView returns the defaults projected into the form view shape.
// Used both when a repo has no [notification] section yet and when the operator
// clicks "Reset section to defaults."
//
// Enabled and ObservePRComments default on: someone opening this rail is here to
// turn notifications on, and observe mode is the recommended way to onboard a
// repo - silent there means evaluating the gateway with the auto-PR loop invisible.
// Nothing is delivered until the form is saved; an unsaved repo still has the
// section absent from gateway.toml and the rail inactive.
func defaultNotifRailView() notifRailView {
	return notifRailView{
		Enabled:                 true,
		ObservePRComments:       true,
		AuthMode:                "hmac",
		MentionDefault:          "@nimblegate-bot",
		AutoTagAssignees:        true,
		AttemptsPerBot:          2,
		LoopMaxAttempts:         5,
		CooldownThresholdCount:  3,
		CooldownThresholdWindow: "5m",
		CooldownDuration:        "10m",
		DeliveryMaxAttempts:     20,
		BackoffSchedule:         []string{"1m", "5m", "30m", "2h"},
	}
}

// loadNotifRailView reads gateway.toml for repo and projects the
// [notification] section onto the form-side view. Missing section = defaults.
// Errors fall through to defaults rather than blocking the page render.
func loadNotifRailView(policyRoot, repo string) notifRailView {
	view := defaultNotifRailView()
	if !validRepoName(repo) {
		return view
	}
	path := filepath.Join(policyRoot, repo, "gateway.toml")
	var raw struct {
		Notification *struct {
			Enabled           bool `toml:"enabled"`
			ObservePRComments bool `toml:"observe-pr-comments"`
			Webhook           *struct {
				URL           string `toml:"url"`
				AuthMode      string `toml:"auth-mode"`
				Secret        string `toml:"secret"`
				AuthHeader    string `toml:"auth-header"`
				OverlapEvents bool   `toml:"overlap-events"`
			} `toml:"webhook"`
			Mention *struct {
				Default            string `toml:"default"`
				IncludePRAssignees *bool  `toml:"include-pr-assignees"`
				Rotation           *struct {
					Bots                  []string `toml:"bots"`
					AttemptsPerBot        int      `toml:"attempts-per-bot"`
					RotateOnRepeatFinding bool     `toml:"rotate-on-repeat-finding"`
					FallbackHuman         string   `toml:"fallback-human"`
				} `toml:"rotation"`
			} `toml:"mention"`
			Loop *struct {
				MaxAttempts             int    `toml:"max-attempts"`
				CooldownThresholdCount  int    `toml:"cooldown-threshold-count"`
				CooldownThresholdWindow string `toml:"cooldown-threshold-window"`
				CooldownDuration        string `toml:"cooldown-duration"`
			} `toml:"loop"`
			Delivery *struct {
				MaxAttempts     int      `toml:"max-attempts"`
				BackoffSchedule []string `toml:"backoff-schedule"`
			} `toml:"delivery"`
		} `toml:"notification"`
	}
	if _, err := toml.DecodeFile(path, &raw); err != nil || raw.Notification == nil {
		return view
	}
	n := raw.Notification
	view.Enabled = n.Enabled
	view.ObservePRComments = n.ObservePRComments
	if n.Webhook != nil {
		view.WebhookURL = n.Webhook.URL
		if n.Webhook.AuthMode != "" {
			view.AuthMode = n.Webhook.AuthMode
		}
		view.HasSecret = n.Webhook.Secret != ""
		view.AuthHeader = n.Webhook.AuthHeader
		view.OverlapEvents = n.Webhook.OverlapEvents
	}
	if n.Mention != nil {
		if n.Mention.Default != "" {
			view.MentionDefault = n.Mention.Default
		}
		if n.Mention.IncludePRAssignees != nil {
			view.AutoTagAssignees = *n.Mention.IncludePRAssignees
		}
		if n.Mention.Rotation != nil {
			view.RotationBots = n.Mention.Rotation.Bots
			if n.Mention.Rotation.AttemptsPerBot > 0 {
				view.AttemptsPerBot = n.Mention.Rotation.AttemptsPerBot
			}
			view.RotateOnRepeatFinding = n.Mention.Rotation.RotateOnRepeatFinding
			view.FallbackHuman = n.Mention.Rotation.FallbackHuman
		}
	}
	if n.Loop != nil {
		if n.Loop.MaxAttempts > 0 {
			view.LoopMaxAttempts = n.Loop.MaxAttempts
		}
		if n.Loop.CooldownThresholdCount > 0 {
			view.CooldownThresholdCount = n.Loop.CooldownThresholdCount
		}
		if n.Loop.CooldownThresholdWindow != "" {
			view.CooldownThresholdWindow = n.Loop.CooldownThresholdWindow
		}
		if n.Loop.CooldownDuration != "" {
			view.CooldownDuration = n.Loop.CooldownDuration
		}
	}
	if n.Delivery != nil {
		if n.Delivery.MaxAttempts > 0 {
			view.DeliveryMaxAttempts = n.Delivery.MaxAttempts
		}
		if len(n.Delivery.BackoffSchedule) > 0 {
			view.BackoffSchedule = n.Delivery.BackoffSchedule
		}
	}
	return view
}

// notifRailHandlers groups the POST endpoints. CSRF + repo validation gate
// every write; failures return inline errors (rendered back into the section)
// rather than overwriting a partial-form save.
type notifRailHandlers struct {
	policyRoot string
	token      string
}

func (h notifRailHandlers) save(w http.ResponseWriter, r *http.Request) {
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

	// Reset-to-defaults short-circuits validation by writing the spec defaults.
	if r.PostForm.Get("reset") == "1" {
		view := defaultNotifRailView()
		if err := writeNotifRailTOML(h.policyRoot, repo, view, ""); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		redirectAfterAction(w, r, safeReturn(r.PostForm.Get("return_to"), repo)+"&notifrail=saved")
		return
	}

	view, secret, errMsg := parseNotifRailForm(r.PostForm)
	if errMsg != "" {
		redirectAfterAction(w, r, safeReturn(r.PostForm.Get("return_to"), repo)+"&notifrail_err="+httpURLEncode(errMsg))
		return
	}
	if err := writeNotifRailTOML(h.policyRoot, repo, view, secret); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	redirectAfterAction(w, r, safeReturn(r.PostForm.Get("return_to"), repo)+"&notifrail=saved")
}

// safeReturn validates a posted return_to URL against an allowlist and appends
// ?repo=<repo>. Rejects anything outside the known notification-rail edit
// pages - protects against open-redirect via crafted form input.
func safeReturn(returnTo, repo string) string {
	switch returnTo {
	case "/auto-pr/config":
		return "/auto-pr/config?repo=" + repo
	case "/policy", "":
		return "/policy?repo=" + repo
	default:
		return "/policy?repo=" + repo
	}
}

func (h notifRailHandlers) generateSecret(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "csrf", http.StatusForbidden)
		return
	}
	repo := r.FormValue("repo")
	if repo == "" || !validRepoName(repo) {
		http.Error(w, "missing or invalid repo", http.StatusBadRequest)
		return
	}
	secret := newHMACSecret()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Return the actual secret in the response - operator copies it out
	// from this single response, then a regular Save with the secret in
	// the form persists it. We don't GET-echo it again on later page loads.
	fmt.Fprintf(w, `<input class="gw-input" type="password" name="secret" id="notifrail-secret" value="%s">`, html.EscapeString(secret))
}

// parseNotifRailForm pulls form values into a notifRailView + extracts the
// secret string (kept separate so callers can decide whether to persist it
// when the field is blank - blank means "leave existing on file untouched").
// Returns a non-empty errMsg on validation failure.
func parseNotifRailForm(form map[string][]string) (notifRailView, string, string) {
	get := func(k string) string {
		if v, ok := form[k]; ok && len(v) > 0 {
			return v[0]
		}
		return ""
	}
	getInt := func(k string, def int) int {
		s := get(k)
		if s == "" {
			return def
		}
		n := 0
		if _, err := fmt.Sscanf(s, "%d", &n); err != nil || n <= 0 {
			return def
		}
		return n
	}
	view := defaultNotifRailView()
	view.Enabled = get("enabled") == "1"
	view.ObservePRComments = get("observe_pr_comments") == "1"
	view.WebhookURL = strings.TrimSpace(get("webhook_url"))
	if m := get("auth_mode"); m != "" {
		view.AuthMode = m
	}
	view.AuthHeader = strings.TrimSpace(get("auth_header"))
	view.OverlapEvents = get("overlap_events") == "1"
	if d := get("mention_default"); d != "" {
		view.MentionDefault = d
	}
	view.AutoTagAssignees = get("auto_tag_assignees") == "1"
	if bots := get("rotation_bots"); bots != "" {
		var out []string
		for _, line := range strings.Split(bots, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				out = append(out, line)
			}
		}
		view.RotationBots = out
	}
	view.AttemptsPerBot = getInt("attempts_per_bot", view.AttemptsPerBot)
	view.RotateOnRepeatFinding = get("rotate_on_repeat_finding") == "1"
	view.FallbackHuman = strings.TrimSpace(get("fallback_human"))
	view.LoopMaxAttempts = getInt("loop_max_attempts", view.LoopMaxAttempts)
	view.CooldownThresholdCount = getInt("cooldown_threshold_count", view.CooldownThresholdCount)
	if v := get("cooldown_threshold_window"); v != "" {
		view.CooldownThresholdWindow = v
	}
	if v := get("cooldown_duration"); v != "" {
		view.CooldownDuration = v
	}
	view.DeliveryMaxAttempts = getInt("delivery_max_attempts", view.DeliveryMaxAttempts)
	if sched := get("backoff_schedule"); sched != "" {
		var out []string
		for _, item := range strings.Split(sched, ",") {
			if it := strings.TrimSpace(item); it != "" {
				out = append(out, it)
			}
		}
		view.BackoffSchedule = out
	}

	secret := get("secret")
	// HMAC + no secret in form is OK at parse time - writeNotifRailTOML
	// preserves the on-file secret. The hard validation error fires only
	// when the on-file secret is also empty.
	_ = secret

	// Light syntactic validation we can catch here: durations must parse.
	if _, err := time.ParseDuration(view.CooldownThresholdWindow); err != nil {
		return view, secret, "cooldown threshold window must be a duration (e.g. '5m'): " + err.Error()
	}
	if _, err := time.ParseDuration(view.CooldownDuration); err != nil {
		return view, secret, "cooldown duration must be a duration (e.g. '10m'): " + err.Error()
	}
	for i, s := range view.BackoffSchedule {
		if _, err := time.ParseDuration(s); err != nil {
			return view, secret, fmt.Sprintf("backoff schedule item %d (%q) must be a duration: %s", i+1, s, err.Error())
		}
	}

	return view, secret, ""
}

// httpURLEncode escapes errMsg for use in a redirect query string. We don't
// import net/url at the top of the file just for this; a tiny inline escape
// is enough for our human-readable error messages.
func httpURLEncode(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == ' ':
			b.WriteByte('+')
		case (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, "%%%02X", r)
		}
	}
	return b.String()
}

// writeNotifRailTOML re-renders gateway.toml with the new [notification]
// section, preserving non-notification keys. Atomic: temp + rename. secret
// is only written when non-empty so an unchanged input keeps the prior value.
//
// Note: every other key in the existing gateway.toml is carried over
// untouched, via a generic map, so policy keys this form does not know about
// survive a save. We do NOT round-trip through the FilePolicyStore Load+Save
// path because that would surface hard-error validation failures from the
// loader before the operator gets to fix them.
func writeNotifRailTOML(policyRoot, repo string, view notifRailView, secret string) error {
	path := filepath.Join(policyRoot, repo, "gateway.toml")

	type webhookT struct {
		URL           string `toml:"url"`
		AuthMode      string `toml:"auth-mode"`
		Secret        string `toml:"secret"`
		AuthHeader    string `toml:"auth-header"`
		OverlapEvents bool   `toml:"overlap-events,omitempty"`
	}
	type rotationT struct {
		Bots                  []string `toml:"bots"`
		AttemptsPerBot        int      `toml:"attempts-per-bot"`
		RotateOnRepeatFinding bool     `toml:"rotate-on-repeat-finding"`
		FallbackHuman         string   `toml:"fallback-human"`
	}
	type mentionT struct {
		Default            string     `toml:"default"`
		IncludePRAssignees bool       `toml:"include-pr-assignees"`
		Rotation           *rotationT `toml:"rotation,omitempty"`
	}
	type loopT struct {
		MaxAttempts             int    `toml:"max-attempts"`
		CooldownThresholdCount  int    `toml:"cooldown-threshold-count"`
		CooldownThresholdWindow string `toml:"cooldown-threshold-window"`
		CooldownDuration        string `toml:"cooldown-duration"`
	}
	type deliveryT struct {
		MaxAttempts     int      `toml:"max-attempts"`
		BackoffSchedule []string `toml:"backoff-schedule"`
	}
	type notificationT struct {
		Enabled           bool       `toml:"enabled"`
		ObservePRComments bool       `toml:"observe-pr-comments"`
		Webhook           *webhookT  `toml:"webhook,omitempty"`
		Mention           *mentionT  `toml:"mention,omitempty"`
		Loop              *loopT     `toml:"loop,omitempty"`
		Delivery          *deliveryT `toml:"delivery,omitempty"`
	}

	prior := map[string]any{}
	if _, err := toml.DecodeFile(path, &prior); err != nil && !os.IsNotExist(err) {
		return err
	}

	// Decide whether to write a secret. Empty = keep existing on file.
	secretToPersist := secret
	if secretToPersist == "" {
		var rawPrev struct {
			Notification *struct {
				Webhook *struct {
					Secret string `toml:"secret"`
				} `toml:"webhook"`
			} `toml:"notification"`
		}
		if _, err := toml.DecodeFile(path, &rawPrev); err == nil && rawPrev.Notification != nil && rawPrev.Notification.Webhook != nil {
			secretToPersist = rawPrev.Notification.Webhook.Secret
		}
	}

	prior["notification"] = &notificationT{
		Enabled:           view.Enabled,
		ObservePRComments: view.ObservePRComments,
		Webhook: &webhookT{
			URL:           view.WebhookURL,
			AuthMode:      view.AuthMode,
			Secret:        secretToPersist,
			AuthHeader:    view.AuthHeader,
			OverlapEvents: view.OverlapEvents,
		},
		Mention: &mentionT{
			Default:            view.MentionDefault,
			IncludePRAssignees: view.AutoTagAssignees,
			Rotation: &rotationT{
				Bots:                  view.RotationBots,
				AttemptsPerBot:        view.AttemptsPerBot,
				RotateOnRepeatFinding: view.RotateOnRepeatFinding,
				FallbackHuman:         view.FallbackHuman,
			},
		},
		Loop: &loopT{
			MaxAttempts:             view.LoopMaxAttempts,
			CooldownThresholdCount:  view.CooldownThresholdCount,
			CooldownThresholdWindow: view.CooldownThresholdWindow,
			CooldownDuration:        view.CooldownDuration,
		},
		Delivery: &deliveryT{
			MaxAttempts:     view.DeliveryMaxAttempts,
			BackoffSchedule: view.BackoffSchedule,
		},
	}

	// Hard-error case: HMAC mode requires a non-empty secret. Mirror
	// spec §7.6 / policy.go Validate so the save round-trip refuses to
	// land a config that would block the rail at next pre-receive.
	if view.WebhookURL != "" && view.AuthMode == "hmac" && secretToPersist == "" {
		return fmt.Errorf("HMAC auth-mode requires a non-empty secret: pick another mode or click Generate random")
	}

	// Atomic write: temp + rename, so an interrupted write doesn't corrupt
	// gateway.toml (which would brick the repo's pre-receive on next push).
	// 0640 like writeGatewayTOML: the file can carry the webhook secret.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o640); err != nil {
		err = errors.Join(err, f.Close())
		os.Remove(tmp)
		return err
	}
	if err := toml.NewEncoder(f).Encode(prior); err != nil {
		err = errors.Join(err, f.Close())
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// newHMACSecret returns a 32-byte random hex string used as the HMAC signing
// key when the operator clicks Generate. Long enough to clear the SHA-256
// keyspace; short enough to fit on one terminal line.
func newHMACSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
