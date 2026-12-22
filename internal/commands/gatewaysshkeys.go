// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"crypto/rsa"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"nimblegate/internal/gateway"
	"nimblegate/internal/gwicons"

	"golang.org/x/crypto/ssh"
)

// sshKey is a parsed SSH public key ready for the dashboard.
type sshKey struct {
	Type        string // "ssh-ed25519", "ssh-rsa", etc.
	Fingerprint string // SHA256:… form
	Comment     string // human-friendly trailing label (or "")
	Raw         string // original authorized_keys line (preserves options)
	Weak        string // why this key type is weak today, "" if it is not
}

// weakKeyReason flags key types that are weak against today's attacks. No
// post-quantum SSH key type exists yet, so ed25519 and large RSA pass.
func weakKeyReason(pk ssh.PublicKey) string {
	switch pk.Type() {
	case ssh.KeyAlgoDSA:
		return "DSA keys are broken and refused by OpenSSH 9.8+"
	case ssh.KeyAlgoRSA:
		if cpk, ok := pk.(ssh.CryptoPublicKey); ok {
			if r, ok := cpk.CryptoPublicKey().(*rsa.PublicKey); ok && r.N.BitLen() < 3072 {
				return fmt.Sprintf("RSA %d-bit is below the 3072-bit minimum", r.N.BitLen())
			}
		}
	}
	return ""
}

// sshKeyHandlers serves the /ssh-keys page + its write endpoints.
//
// Concurrency: a single mutex serializes all writes so concurrent add/delete
// don't tear the authorized_keys file. Reads are fine without locking because
// os.ReadFile() is atomic at the syscall layer for small files.
type sshKeyHandlers struct {
	keysPath string // path to the authorized_keys file (volume-mounted)
	// kexStatus reads the SSH gate's key-exchange state for the page header;
	// nil leaves the header out.
	kexStatus func() gateway.SSHKexStatus
	token     string // CSRF token (empty when --allow-edits is off)
	mu        sync.Mutex

	// Scoped access: when scoped is true, each added key is written with a
	// forced command (`command="<exe> gateway shell --key <fp> …",restrict`) so
	// sshd routes it through the gateway shell, which enforces the per-key ACL.
	// exe/policyRoot/reposRoot parameterize that forced command.
	scoped     bool
	exe        string
	policyRoot string
	reposRoot  string
}

// forcedCommandLine builds the scoped-access authorized_keys line: a forced
// command pinned to the key's fingerprint, plus restrict, in front of the
// canonical key. sshd runs ONLY this command and passes the client's git
// command in $SSH_ORIGINAL_COMMAND; gateway shell then enforces the ACL.
func forcedCommandLine(exe, policyRoot, reposRoot, fingerprint, canonicalKey string, scoped bool) string {
	cmd := fmt.Sprintf("%s gateway shell --key %s --policy-root %s --repos-root %s",
		exe, fingerprint, policyRoot, reposRoot)
	if scoped {
		// Only scoped mode enforces the per-key ACL; without --scoped the shell
		// routes the request (so the clean ssh:// URL resolves) but allows any
		// authorized key - the single-tenant default.
		cmd += " --scoped"
	}
	return fmt.Sprintf("command=%q,restrict %s", cmd, canonicalKey)
}

// listKeys parses every line of authorized_keys. Malformed lines are silently
// skipped (the file may have been hand-edited; we never refuse to render).
func (h *sshKeyHandlers) listKeys() ([]sshKey, error) {
	data, err := os.ReadFile(h.keysPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var keys []sshKey
	rest := data
	for len(bytes.TrimSpace(rest)) > 0 {
		pk, comment, _, rem, err := ssh.ParseAuthorizedKey(rest)
		if err != nil {
			// Skip this line, advance to next newline. Hand-edited files may
			// have malformed entries we don't want to crash on.
			if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
				rest = rest[idx+1:]
				continue
			}
			break
		}
		// The parsed "rem" tells us how much of "rest" was consumed; the rest
		// minus rem is the original line (with trailing newline).
		consumed := len(rest) - len(rem)
		raw := strings.TrimRight(string(rest[:consumed]), "\r\n")
		keys = append(keys, sshKey{
			Type:        pk.Type(),
			Fingerprint: ssh.FingerprintSHA256(pk),
			Comment:     comment,
			Raw:         raw,
			Weak:        weakKeyReason(pk),
		})
		rest = rem
	}
	return keys, nil
}

// addKey validates and appends a new pubkey line. Returns the parsed sshKey on
// success or an error suitable for display to the user (NOT a 500).
func (h *sshKeyHandlers) addKey(line string) (_ sshKey, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	line = strings.TrimSpace(line)
	if line == "" {
		return sshKey{}, errors.New("paste a public key line (e.g. starting with ssh-ed25519 …)")
	}
	pk, comment, options, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return sshKey{}, fmt.Errorf("not a valid SSH public key: %v", err)
	}
	fp := ssh.FingerprintSHA256(pk)

	// We control the line's restrictions; any pasted options are dropped.
	_ = options
	canonical := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
	if comment != "" {
		canonical += " " + comment
	}
	if h.scoped {
		// Scoped (multi-tenant) mode: a forced command routes every request through
		// `gateway shell`, which enforces the per-key ACL. This REQUIRES the git
		// user's login shell to be a normal shell (e.g. /bin/sh) so sshd can run the
		// forced command - git-shell rejects it. So scoped mode is an advanced
		// non-container deployment, not the default.
		line = forcedCommandLine(h.exe, h.policyRoot, h.reposRoot, fp, canonical, h.scoped)
	} else {
		// Default (single-tenant): a plain key hardened with `restrict` - the
		// canonical OpenSSH shorthand for no-port-forwarding + no-agent-forwarding +
		// no-X11-forwarding + no-pty + no-user-rc (and future restrictions). The git
		// user's login shell is git-shell, which already caps the session to git
		// transfer verbs; `restrict` closes the SSH-channel vectors git-shell
		// doesn't (forwarding/pty). The clean `ssh://host/repo.git` URL is
		// intentionally NOT supported - push via the repo's full path,
		// `ssh://host:2222/srv/gateway/repos/<repo>.git`. The `~/<repo>.git`
		// shorthand routes only where the git user's home IS the repos root: the
		// image symlinks it there, a bare-metal install leaves it at /home/git.
		line = "restrict " + canonical
	}

	// Duplicate check: keys are unique by fingerprint, not by comment.
	existing, _ := h.listKeys()
	for _, k := range existing {
		if k.Fingerprint == fp {
			return sshKey{}, fmt.Errorf("key already authorized (%s)", fp)
		}
	}

	if err := h.ensureFile(); err != nil {
		return sshKey{}, err
	}
	f, err := os.OpenFile(h.keysPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return sshKey{}, err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	if _, err = f.WriteString(line + "\n"); err != nil {
		return sshKey{}, err
	}
	return sshKey{Type: pk.Type(), Fingerprint: fp, Comment: comment, Raw: line}, nil
}

// removeKey rewrites authorized_keys without the line matching the given
// fingerprint. Returns true if a key was removed.
func (h *sshKeyHandlers) removeKey(fingerprint string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return false, errors.New("fingerprint required")
	}
	data, err := os.ReadFile(h.keysPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}

	var out bytes.Buffer
	removed := false
	rest := data
	for len(rest) > 0 {
		idx := bytes.IndexByte(rest, '\n')
		var line []byte
		if idx >= 0 {
			line = rest[:idx+1]
			rest = rest[idx+1:]
		} else {
			line = rest
			rest = nil
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			out.Write(line)
			continue
		}
		pk, _, _, _, err := ssh.ParseAuthorizedKey(trimmed)
		if err != nil {
			// Preserve malformed lines verbatim.
			out.Write(line)
			continue
		}
		if ssh.FingerprintSHA256(pk) == fingerprint {
			removed = true
			continue // drop this line
		}
		out.Write(line)
	}
	if !removed {
		return false, nil
	}
	// Atomic replace: write to a tmp file then rename.
	dir := filepath.Dir(h.keysPath)
	tmp, err := os.CreateTemp(dir, ".authorized_keys.*")
	if err != nil {
		return false, err
	}
	if _, err := tmp.Write(out.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return false, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return false, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return false, err
	}
	if err := os.Rename(tmp.Name(), h.keysPath); err != nil {
		_ = os.Remove(tmp.Name())
		return false, err
	}
	return true, nil
}

// ensureFile creates the authorized_keys file (mode 0600) and its parent dir
// (mode 0755) if they don't already exist.
func (h *sshKeyHandlers) ensureFile() error {
	if _, err := os.Stat(h.keysPath); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(h.keysPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(h.keysPath, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// --- HTTP handlers ---

// list is GET /ssh-keys. Available regardless of --allow-edits; when edits are
// off, the page renders the key list without the add form / delete buttons.
func (h *sshKeyHandlers) list(w http.ResponseWriter, r *http.Request, allowEdits bool, policyRoot string) {
	if r.URL.Path != "/ssh-keys" {
		http.NotFound(w, r)
		return
	}
	keys, err := h.listKeys()
	if err != nil {
		http.Error(w, "could not read authorized_keys: "+err.Error(), http.StatusInternalServerError)
		return
	}
	errMsg := strings.TrimSpace(r.URL.Query().Get("err"))
	data := sshKeysPageData{
		Keys:       keys,
		AllowEdits: allowEdits,
		Scoped:     h.scoped,
		CSRFToken:  h.token,
		Error:      errMsg,
		Chrome:     buildChrome("ssh-keys", selectedRepo(r, policyRoot), policyRoot),
	}
	if h.kexStatus != nil {
		data.Kex = h.kexStatus()
		data.KexFix = gateway.SSHKexFix(gateway.ResolveInstallProfile())
	}
	if h.scoped {
		data.Repos = listGatewayRepos(h.policyRoot)
		acl := gateway.AccessStore{PolicyRoot: h.policyRoot}
		for _, repo := range data.Repos {
			al, _ := acl.Load(repo)
			for _, g := range al.Grants {
				data.Grants = append(data.Grants, grantRow{KeyFP: g.Fingerprint, KeyComment: g.Comment, Repo: repo, Access: g.Access})
			}
		}
	}
	renderSshKeysPage(w, data)
}

// add is POST /ssh-keys/add. On parse/validation error, redirects back to
// /ssh-keys?err=<msg> so the page re-renders with the error inline (NOT a 500).
func (h *sshKeyHandlers) add(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	line := r.FormValue("pubkey")
	if _, err := h.addKey(line); err != nil {
		// Surface validation error to the user by round-tripping through the
		// list page's `err` query string; the renderer shows it inline.
		http.Redirect(w, r, "/ssh-keys?err="+escapeQuery(err.Error()), http.StatusSeeOther)
		return
	}
	_ = gateway.AppendEvent(gatewayCfgRootFromKeysPath(h.keysPath), gateway.Event{
		Event: "ssh-key-add",
		OK:    true,
	})
	redirectAfterAction(w, r, "/ssh-keys")
}

// delete is POST /ssh-keys/delete. fingerprint=SHA256:… in the form body.
func (h *sshKeyHandlers) delete(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	fp := r.FormValue("fingerprint")
	if _, err := h.removeKey(fp); err != nil {
		http.Redirect(w, r, "/ssh-keys?err="+escapeQuery(err.Error()), http.StatusSeeOther)
		return
	}
	_ = gateway.AppendEvent(gatewayCfgRootFromKeysPath(h.keysPath), gateway.Event{
		Event: "ssh-key-remove",
		OK:    true,
	})
	redirectAfterAction(w, r, "/ssh-keys")
}

// grant is POST /ssh-keys/grant - authorize a key (fingerprint) on a repo at
// read/write. Scoped-access only; writes the per-repo ACL.
func (h *sshKeyHandlers) grant(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	repo, fp, access := r.FormValue("repo"), r.FormValue("fingerprint"), r.FormValue("access")
	if access == "" {
		access = "write"
	}
	if repo == "" || fp == "" {
		http.Redirect(w, r, "/ssh-keys?err="+escapeQuery("grant needs a repo and a key"), http.StatusSeeOther)
		return
	}
	if err := (gateway.AccessStore{PolicyRoot: h.policyRoot}).Grant(repo, fp, access, ""); err != nil {
		http.Redirect(w, r, "/ssh-keys?err="+escapeQuery(err.Error()), http.StatusSeeOther)
		return
	}
	redirectAfterAction(w, r, "/ssh-keys")
}

// revoke is POST /ssh-keys/revoke - remove a key's grant on a repo.
func (h *sshKeyHandlers) revoke(w http.ResponseWriter, r *http.Request) {
	if !csrfOK(r, h.token) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	repo, fp := r.FormValue("repo"), r.FormValue("fingerprint")
	if err := (gateway.AccessStore{PolicyRoot: h.policyRoot}).Revoke(repo, fp); err != nil {
		http.Redirect(w, r, "/ssh-keys?err="+escapeQuery(err.Error()), http.StatusSeeOther)
		return
	}
	redirectAfterAction(w, r, "/ssh-keys")
}

// escapeQuery is a small wrapper that hides the url.QueryEscape import while
// keeping the redirect URLs human-readable in logs.
func escapeQuery(s string) string {
	// Replace just the characters that would break the query string. The full
	// url.QueryEscape would over-encode; this keeps error messages readable.
	r := strings.NewReplacer(
		"&", "%26",
		"#", "%23",
		"?", "%3F",
		"\n", " ",
	)
	return r.Replace(s)
}

// gatewayCfgRootFromKeysPath is best-effort: the event log lives at the gateway
// policy root. When keys live at /srv/gateway/ssh/authorized_keys the policy
// root is typically /srv/gateway/cfg. Resolve sibling cfg/ dir; on container
// deploys this is correct, on others the event simply gets dropped (the helper
// returns "" and AppendEvent treats empty root as a no-op).
func gatewayCfgRootFromKeysPath(keysPath string) string {
	// /srv/gateway/ssh/authorized_keys → /srv/gateway/cfg
	ssh := filepath.Dir(keysPath) // /srv/gateway/ssh
	parent := filepath.Dir(ssh)   // /srv/gateway
	cfg := filepath.Join(parent, "cfg")
	if st, err := os.Stat(cfg); err == nil && st.IsDir() {
		return cfg
	}
	return ""
}

// --- Rendering ---

// grantRow is one (key → repo) authorization, flattened for the page.
type grantRow struct {
	KeyFP      string
	KeyComment string
	Repo       string
	Access     string
}

type sshKeysPageData struct {
	Keys       []sshKey
	AllowEdits bool
	Scoped     bool       // scoped-access on → show the grant/revoke UI
	Repos      []string   // registered repos, for the grant picker
	Grants     []grantRow // current (key → repo) grants
	CSRFToken  string
	Error      string
	Chrome     chromeData
	Kex        gateway.SSHKexStatus
	KexFix     string
}

func renderSshKeysPage(w http.ResponseWriter, d sshKeysPageData) {
	var body strings.Builder
	if err := sshKeysContentTmpl.ExecuteTemplate(&body, "content", d); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderGwShell(w, gwLayout{
		Title:     "SSH keys",
		V2:        true,
		CSRFToken: d.CSRFToken,
		Chrome:    d.Chrome,
		Content:   template.HTML(body.String()),
	})
}

var sshKeysContentTmpl = func() *template.Template {
	t := template.New("sshkeys").Funcs(template.FuncMap{"icon": gwicons.HTML})
	template.Must(t.New("content").Parse(`
<div class="gw-ov-head"><h1>SSH keys</h1>{{with .Keys}}<span class="gw-muted">{{len .}} authorized</span>{{end}}</div>
<p class="gw-ov-note">Keys authorized to push to the gateway over SSH: <code>ssh://git@&lt;host&gt;:2222/~/&lt;repo&gt;.git</code> on the Docker image, <code>ssh://git@&lt;host&gt;/srv/gateway/repos/&lt;repo&gt;.git</code> on a bare-metal install. sshd reads the key file directly, so removing a key takes effect at once.</p>

{{if .Kex.Probed}}{{if .Kex.PQOnly}}<div class="gw-callout gw-callout-ok gw-ov-gap gw-kex-ok">{{icon "accept"}}<div class="gw-grow">Connections use post-quantum key exchange only ({{index .Kex.PQ 0}}).</div></div>{{else}}<div class="gw-callout gw-callout-warn gw-ov-gap gw-kex-warn">{{icon "warn"}}<div class="gw-grow">{{if .Kex.PQ}}Old SSH clients can still connect without post-quantum key exchange ({{range $i, $k := .Kex.Classic}}{{if $i}}, {{end}}{{$k}}{{end}}).{{else}}This sshd has no post-quantum key exchange: recorded push sessions could be decrypted later.{{end}} <span class="gw-muted">Fix: {{.KexFix}}.</span></div></div>{{end}}{{end}}

{{if .Error}}<div class="gw-callout gw-callout-block gw-ov-gap gw-sshkey-error">{{icon "warn"}}<div class="gw-grow">{{.Error}}</div></div>{{end}}

{{if .Keys}}
<div class="gw-panel gw-ov-gap"><table class="gw-table gw-keytable">
  <thead><tr><th>Type</th><th>Fingerprint (SHA256)</th><th>Comment</th>{{if .AllowEdits}}<th></th>{{end}}</tr></thead>
  <tbody>
  {{range .Keys}}
    <tr>
      <td><span class="gw-tag">{{.Type}}</span>{{if .Weak}}<div class="gw-key-weak">{{icon "warn"}} {{.Weak}}: replace it with <code>ssh-keygen -t ed25519</code></div>{{end}}</td>
      <td><code class="gw-keyfp">{{.Fingerprint}}</code></td>
      <td>{{if .Comment}}{{.Comment}}{{else}}<span class="gw-faint">-</span>{{end}}</td>
      {{if $.AllowEdits}}<td class="gw-actions">
        <form hx-post="/ssh-keys/delete" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}' hx-encoding="application/x-www-form-urlencoded" hx-confirm="Remove this key? Devs using it will lose push access.">
          <input type="hidden" name="fingerprint" value="{{.Fingerprint}}">
          <button type="submit" class="gw-btn gw-btn-sm gw-btn-danger">Remove</button>
        </form>
      </td>{{end}}
    </tr>
  {{end}}
  </tbody>
</table></div>
{{else}}
<div class="gw-empty gw-ov-gap">No SSH keys authorized yet. {{if .AllowEdits}}Paste a public key below to start accepting git pushes.{{else}}Restart the dashboard with <code>--allow-edits</code> to add keys here.{{end}}</div>
{{end}}

{{if .AllowEdits}}
<div class="gw-panel gw-ov-gap gw-add-key"><div class="gw-panel-head"><h2>Add a public key</h2></div><div class="gw-panel-body">
  <form class="gw-stack" hx-post="/ssh-keys/add" hx-headers='{"X-CSRF-Token":"{{.CSRFToken}}"}' hx-encoding="application/x-www-form-urlencoded" hx-target="body" hx-swap="outerHTML">
    <label class="gw-field"><span>Paste a public key: one line, like <code>ssh-ed25519 AAAA… name@host</code></span>
      <textarea class="gw-input gw-keyarea" name="pubkey" rows="3" required placeholder="ssh-ed25519 AAAAC3Nz… alice@laptop"></textarea></label>
    <div><button type="submit" class="gw-btn gw-btn-primary">Authorize key</button></div>
    <p class="gw-faint gw-keynote">The key is stored in plain text on the ssh volume; sshd reads it on every connection attempt.</p>
    <p class="gw-faint gw-keynote gw-key-pqnote">ed25519 is the recommended key type. OpenSSH has no post-quantum key type yet; the session itself is protected by the key exchange above. When a post-quantum key type ships, this page will flag older keys.</p>
    <details class="gw-nr-fold"><summary>Don&#39;t have an SSH key yet? Run these on your machine.</summary><pre class="gw-keypre"><code>ssh-keygen -t ed25519 -C &quot;you@example.com&quot;
cat ~/.ssh/id_ed25519.pub</code></pre><p class="gw-muted gw-keynote">Press Enter at each prompt to accept the defaults; pick a passphrase or leave blank. Paste the <code>cat</code> output above. The private half (<code>~/.ssh/id_ed25519</code>, no <code>.pub</code>) stays on your machine. Never paste it anywhere.</p></details>
  </form>
</div></div>
{{end}}

{{if .Scoped}}
<div class="gw-panel gw-ov-gap gw-scoped-access"><div class="gw-panel-head"><h2>Repo access (scoped)</h2><span class="gw-muted">each key reaches only the repos granted here; a key with no grant reaches nothing</span></div>
  {{if .Grants}}
  <table class="gw-table">
    <thead><tr><th>Repo</th><th>Key</th><th>Access</th>{{if .AllowEdits}}<th></th>{{end}}</tr></thead>
    <tbody>
    {{range .Grants}}
      <tr><td class="gw-name">{{.Repo}}</td><td>{{if .KeyComment}}{{.KeyComment}} {{end}}<code class="gw-keyfp">{{.KeyFP}}</code></td><td><span class="gw-tag">{{.Access}}</span></td>
        {{if $.AllowEdits}}<td class="gw-actions">
          <form hx-post="/ssh-keys/revoke" hx-headers='{"X-CSRF-Token":"{{$.CSRFToken}}"}' hx-encoding="application/x-www-form-urlencoded">
            <input type="hidden" name="repo" value="{{.Repo}}"><input type="hidden" name="fingerprint" value="{{.KeyFP}}">
            <button type="submit" class="gw-btn gw-btn-sm gw-btn-danger">Revoke</button>
          </form>
        </td>{{end}}
      </tr>
    {{end}}
    </tbody>
  </table>
  {{else}}<div class="gw-panel-body"><div class="gw-empty">No grants yet. No key can reach any repo. Grant access below.</div></div>{{end}}
  {{if .AllowEdits}}
  <div class="gw-panel-body gw-grant">
  <form class="gw-grant-form" hx-post="/ssh-keys/grant" hx-headers='{"X-CSRF-Token":"{{.CSRFToken}}"}' hx-encoding="application/x-www-form-urlencoded">
    <label class="gw-field"><span>Key</span><select class="gw-input" name="fingerprint" required>{{range .Keys}}<option value="{{.Fingerprint}}">{{if .Comment}}{{.Comment}} - {{end}}{{.Fingerprint}}</option>{{end}}</select></label>
    <label class="gw-field"><span>Repo</span><select class="gw-input" name="repo" required>{{range .Repos}}<option value="{{.}}">{{.}}</option>{{end}}</select></label>
    <label class="gw-field"><span>Access</span><select class="gw-input" name="access"><option value="write">write (push+fetch)</option><option value="read">read (fetch)</option></select></label>
    <button type="submit" class="gw-btn gw-btn-primary">Grant</button>
  </form>
  </div>
  {{end}}
</div>
{{end}}
`))
	return t
}()
