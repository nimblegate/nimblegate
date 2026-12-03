// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --apply writes the hardening drop-in (to a custom dir, so sshd -t is skipped).
func TestGatewayHardenSSHD_applyWritesConfig(t *testing.T) {
	dir := t.TempDir()
	if code := gatewayHardenSSHD([]string{"--apply", "--sshd-config-dir", dir}); code != 0 {
		t.Fatalf("harden-sshd --apply returned %d", code)
	}
	b, err := os.ReadFile(filepath.Join(dir, "nimblegate-git.conf"))
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	for _, want := range []string{"PasswordAuthentication no", "Match User git", "AllowTcpForwarding no", "AllowStreamLocalForwarding no", "PermitTTY no"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("config missing %q:\n%s", want, b)
		}
	}
}

// Dry-run (no --apply) writes nothing.
func TestGatewayHardenSSHD_dryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	if code := gatewayHardenSSHD([]string{"--sshd-config-dir", dir}); code != 0 {
		t.Fatalf("dry-run returned %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "nimblegate-git.conf")); !os.IsNotExist(err) {
		t.Error("dry-run must not write the config file")
	}
}

// The drop-in names only the post-quantum exchanges the host's OpenSSH knows,
// before the Match block; with none known it leaves the line out.
func TestGatewayHardenSSHD_kexMatchesHost(t *testing.T) {
	orig := localKex
	t.Cleanup(func() { localKex = orig })
	cases := map[string]struct {
		avail []string
		want  string
	}{
		"OpenSSH 10": {[]string{"curve25519-sha256", "mlkem768x25519-sha256", "sntrup761x25519-sha512", "sntrup761x25519-sha512@openssh.com"},
			"KexAlgorithms mlkem768x25519-sha256,sntrup761x25519-sha512,sntrup761x25519-sha512@openssh.com\n"},
		"OpenSSH 9.6": {[]string{"curve25519-sha256", "sntrup761x25519-sha512@openssh.com"},
			"KexAlgorithms sntrup761x25519-sha512@openssh.com\n"},
		"OpenSSH 8.4": {[]string{"curve25519-sha256"}, ""},
	}
	for name, tc := range cases {
		localKex = func() ([]string, error) { return tc.avail, nil }
		dir := t.TempDir()
		if code := gatewayHardenSSHD([]string{"--apply", "--sshd-config-dir", dir}); code != 0 {
			t.Fatalf("%s: returned %d", name, code)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "nimblegate-git.conf"))
		conf := string(b)
		if strings.Contains(conf, "%KEX%") {
			t.Fatalf("%s: placeholder left in config", name)
		}
		if tc.want == "" {
			if strings.Contains(conf, "KexAlgorithms") {
				t.Errorf("%s: KexAlgorithms written without post-quantum support:\n%s", name, conf)
			}
			continue
		}
		i, m := strings.Index(conf, tc.want), strings.Index(conf, "Match User git")
		if i < 0 || i > m {
			t.Errorf("%s: want %q before the Match block:\n%s", name, tc.want, conf)
		}
	}
}

// Run as root with no admin key anywhere, --apply refuses instead of locking
// password-only admins out; a key, or the override flag, lets it through.
func TestGatewayHardenSSHD_refusesPasswordLockout(t *testing.T) {
	origE, origF := geteuid, adminKeyFiles
	t.Cleanup(func() { geteuid, adminKeyFiles = origE, origF })
	keys := filepath.Join(t.TempDir(), "authorized_keys")
	geteuid = func() int { return 0 }
	adminKeyFiles = func() []string { return []string{keys} }

	dir := t.TempDir()
	if code := gatewayHardenSSHD([]string{"--apply", "--sshd-config-dir", dir}); code != 1 {
		t.Fatalf("no admin key: returned %d, want 1", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "nimblegate-git.conf")); !os.IsNotExist(err) {
		t.Fatal("refused run must not write the config")
	}
	if code := gatewayHardenSSHD([]string{"--apply", "--allow-password-lockout", "--sshd-config-dir", dir}); code != 0 {
		t.Fatalf("override: returned %d", code)
	}
	_ = os.WriteFile(keys, []byte("# comment only\n"), 0o600)
	if code := gatewayHardenSSHD([]string{"--apply", "--sshd-config-dir", t.TempDir()}); code != 1 {
		t.Fatalf("comment-only keys file: returned %d, want 1", code)
	}
	_ = os.WriteFile(keys, []byte(makePubkey(t, "admin")+"\n"), 0o600)
	if code := gatewayHardenSSHD([]string{"--apply", "--sshd-config-dir", t.TempDir()}); code != 0 {
		t.Fatalf("with admin key: returned %d", code)
	}
}
