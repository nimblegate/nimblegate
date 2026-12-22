// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nimblegate/internal/gateway"
)

// startRelayForDashboard runs a relay service with the production token
// writer and points the dashboard at it.
func startRelayForDashboard(t *testing.T, policyRoot, reposRoot string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "nbgsock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "r.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	svc := &gateway.RelayService{
		Resolve:       gateway.NewRepoResolver(reposRoot, policyRoot),
		SetCredential: gateway.NewCredentialWriter(reposRoot, policyRoot),
	}
	go func() { _ = svc.Serve(ln) }()
	t.Cleanup(func() { _ = ln.Close() })
	t.Setenv("NBG_RELAY_SOCKET", sock)
	return sock
}

func postTokens(t *testing.T, h repoLifecycleHandlers, f url.Values) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.credential(w, rlPost(t, "/policy/repo/credential", f, "tok"))
	return w
}

func TestTokens_standardHardenedRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	policyRoot, reposRoot := filepath.Join(tmp, "policy"), filepath.Join(tmp, "repos")
	seedActiveRepo(t, policyRoot, reposRoot, "demo")
	h := repoLifecycleHandlers{policyRoot: policyRoot, reposRoot: reposRoot, selfExe: "/bin/true", token: "tok"}
	cred := filepath.Join(policyRoot, "demo", "credential")
	mode := func() os.FileMode {
		fi, err := os.Stat(cred)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	read := func() string { b, _ := os.ReadFile(cred); return string(b) }

	// Standard, no relay service: a token is written 0640; hardened is refused.
	t.Setenv("NBG_RELAY_SOCKET", filepath.Join(tmp, "none.sock"))
	if w := postTokens(t, h, url.Values{"repo": {"demo"}, "upstream_credential": {"tok-1"}}); w.Code != http.StatusSeeOther && w.Code != http.StatusOK {
		t.Fatalf("standard save: %d %s", w.Code, w.Body)
	}
	if mode() != 0o640 || read() != "tok-1" {
		t.Fatalf("standard: mode %o content %q", mode(), read())
	}
	if w := postTokens(t, h, url.Values{"repo": {"demo"}, "mode": {"hardened"}}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("hardened without a relay service: want 503, got %d", w.Code)
	}

	sock := startRelayForDashboard(t, policyRoot, reposRoot)

	// Switching hands the stored token over without pasting it.
	if w := postTokens(t, h, url.Values{"repo": {"demo"}, "mode": {"hardened"}}); w.Code >= 400 {
		t.Fatalf("harden: %d %s", w.Code, w.Body)
	}
	if mode() != 0o600 || read() != "tok-1" || !gateway.CredentialHeldByRelay(policyRoot, "demo", sock) {
		t.Fatalf("hardened: mode %o content %q", mode(), read())
	}
	if c, ok := gateway.NotificationCredential(policyRoot, "demo"); ok || c != "" {
		t.Errorf("hardened without a comment token: PR comments must be off, got %q %v", c, ok)
	}

	// Rotating a hardened token keeps it hardened.
	if w := postTokens(t, h, url.Values{"repo": {"demo"}, "upstream_credential": {"tok-2"}}); w.Code >= 400 {
		t.Fatalf("rotate: %d %s", w.Code, w.Body)
	}
	if mode() != 0o600 || read() != "tok-2" {
		t.Fatalf("rotated: mode %o content %q", mode(), read())
	}

	// A comment token turns PR comments back on, with that token only.
	if w := postTokens(t, h, url.Values{"repo": {"demo"}, "comment_credential": {"comment-tok"}}); w.Code >= 400 {
		t.Fatalf("comment token: %d %s", w.Code, w.Body)
	}
	if c, ok := gateway.NotificationCredential(policyRoot, "demo"); !ok || c != "comment-tok" {
		t.Errorf("comments must use the comment token, got %q %v", c, ok)
	}

	// Switching back needs the token pasted again.
	w := postTokens(t, h, url.Values{"repo": {"demo"}, "mode": {"standard"}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "paste the push token") {
		t.Fatalf("un-harden without a token: %d %s", w.Code, w.Body)
	}
	if w := postTokens(t, h, url.Values{"repo": {"demo"}, "mode": {"standard"}, "upstream_credential": {"tok-3"}, "remove_comment": {"1"}}); w.Code >= 400 {
		t.Fatalf("un-harden: %d %s", w.Code, w.Body)
	}
	if mode() != 0o640 || read() != "tok-3" || gateway.CredentialHeldByRelay(policyRoot, "demo", sock) {
		t.Fatalf("standard again: mode %o content %q", mode(), read())
	}
	if c, ok := gateway.NotificationCredential(policyRoot, "demo"); !ok || c != "tok-3" {
		t.Errorf("standard without a comment token: comments use the push token, got %q %v", c, ok)
	}

	// Events never carry a token.
	b, err := os.ReadFile(filepath.Join(policyRoot, gateway.EventsFile))
	if err != nil || !strings.Contains(string(b), "credential-update") {
		t.Fatalf("events not written: %v", err)
	}
	for _, tok := range []string{"tok-1", "tok-2", "tok-3", "comment-tok"} {
		if strings.Contains(string(b), tok) {
			t.Errorf("events.jsonl contains %s", tok)
		}
	}

	if w := postTokens(t, h, url.Values{"repo": {"demo"}, "upstream_credential": {"a\nb"}}); w.Code != http.StatusBadRequest {
		t.Errorf("a two-line token must be refused, got %d", w.Code)
	}
}

func TestReposPage_tokenPanelShowsModeNotToken(t *testing.T) {
	tmp := t.TempDir()
	policyRoot, reposRoot := filepath.Join(tmp, "policy"), filepath.Join(tmp, "repos")
	seedActiveRepo(t, policyRoot, reposRoot, "demo")
	sock := startRelayForDashboard(t, policyRoot, reposRoot)
	if err := gateway.RelaySetCredential(sock, "demo", "very-secret-token"); err != nil {
		t.Fatal(err)
	}
	body := renderReposBody(t, reposPageOpts{AllowEdits: true, CSRFToken: "tok", PolicyRoot: policyRoot})
	for _, want := range []string{"credential set (hardened)", "none: PR comments off", `<option value="hardened">hardened</option>`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "very-secret-token") {
		t.Error("the page must never show a token")
	}
}

func TestGatewayTokensCLI(t *testing.T) {
	tmp := t.TempDir()
	policyRoot, reposRoot := filepath.Join(tmp, "policy"), filepath.Join(tmp, "repos")
	seedActiveRepo(t, policyRoot, reposRoot, "demo")
	startRelayForDashboard(t, policyRoot, reposRoot)
	run := func(stdin string, args ...string) (int, string, string) {
		var out, errb strings.Builder
		code := runGatewayTokens(append([]string{"--policy-root", policyRoot}, args...), strings.NewReader(stdin), &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, out, _ := run(""); code != 0 || !strings.Contains(out, "relay service at") || !strings.Contains(out, "demo") || !strings.Contains(out, "not set") {
		t.Fatalf("status: %d\n%s", code, out)
	}
	if code, out, e := run("cli-token\n", "--push-token-stdin", "--mode", "hardened", "demo"); code != 0 || !strings.Contains(out, "hardened mode, push token stored") {
		t.Fatalf("harden: %d %s %s", code, out, e)
	}
	if code, out, _ := run(""); code != 0 || !strings.Contains(out, "hardened") {
		t.Fatalf("status after: %d\n%s", code, out)
	}
	if code, _, e := run("", "--mode", "standard", "demo"); code != 1 || !strings.Contains(e, "paste the push token") {
		t.Fatalf("un-harden without token: %d %s", code, e)
	}
	if code, _, e := run("", "ghost"); code != 1 || !strings.Contains(e, "unknown repo") {
		t.Fatalf("unknown repo: %d %s", code, e)
	}
	if code, out, e := run("cli-token\n", "demo"); strings.Contains(out+e, "cli-token") || code == 2 {
		t.Fatalf("a token must never be printed: %d %s %s", code, out, e)
	}
}

// systemd's RuntimeDirectory is owner-group 0750: the socket's group must be
// let into it, or git cannot reach a group-git socket (found on a gateway).
func TestEnsureGroupCanEnter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ensureGroupCanEnter(dir, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(dir)
	if fi.Mode().Perm()&0o010 == 0 || fi.Mode().Perm()&0o007 != 0 {
		t.Errorf("mode = %o, want group search and nothing for others", fi.Mode().Perm())
	}
}

// A hardened token the hook cannot read means the relay service is
// unreachable; the pusher must be told that, not see a bare auth failure.
func TestPostReceive_hardenedWithoutRelayServiceSaysWhy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	tmp := t.TempDir()
	policyRoot, reposRoot := filepath.Join(tmp, "policy"), filepath.Join(tmp, "repos")
	seedActiveRepo(t, policyRoot, reposRoot, "demo")
	cred := filepath.Join(policyRoot, "demo", "credential")
	if err := os.WriteFile(cred, []byte("tok"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NBG_RELAY_SOCKET", "")
	t.Setenv("GIT_DIR", filepath.Join(reposRoot, "demo.git"))
	if gateway.RelaySocketAvailable(gateway.DefaultRelaySocket) {
		t.Skip("a relay service runs on this machine")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	gatewayPostReceive([]string{"--repo", "demo", "--policy-root", policyRoot})
	os.Stderr = old
	_ = w.Close()
	b := make([]byte, 4096)
	n, _ := r.Read(b)
	if out := string(b[:n]); !strings.Contains(out, "relay FAILED for demo") || !strings.Contains(out, "hardened") || strings.Contains(out, "tok\n") {
		t.Errorf("stderr = %q", out)
	}
}

func TestReposPage_tokenPanelAboveRepoTable(t *testing.T) {
	tmp := t.TempDir()
	policyRoot, reposRoot := filepath.Join(tmp, "policy"), filepath.Join(tmp, "repos")
	seedActiveRepo(t, policyRoot, reposRoot, "demo")
	body := renderReposBody(t, reposPageOpts{AllowEdits: true, CSRFToken: "tok", PolicyRoot: policyRoot})
	tokens, table := strings.Index(body, "Upstream tokens"), strings.Index(body, `id="gw-repocards"`)
	if tokens < 0 || table < 0 || tokens > table {
		t.Errorf("Upstream tokens at %d must come before the repo cards at %d", tokens, table)
	}
}
