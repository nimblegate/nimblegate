// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package commands

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"nimblegate/internal/gateway"
)

// sshdHardeningConf mirrors deploy/gateway/sshd-hardening.conf. Kept here so the
// command is self-contained (the binary can write it on any gateway). Disables
// password auth (brute-force surface) and, for the git user, all forwarding +
// pty (so an authorized key can ONLY run git over git-shell, never tunnel).
const sshdHardeningConf = `# nimblegate gateway: sshd hardening (written by 'nimblegate gateway harden-sshd').
#
# ⚠ KEEP YOUR CURRENT SSH SESSION OPEN. Confirm a NEW key-based login works in a
#   separate terminal BEFORE closing this one. A bad config can lock you out.

# Key-only authentication. Ensure root/admin access is key-based first.
PasswordAuthentication no
KbdInteractiveAuthentication no

%KEX%# The git user receives pushes via git-shell only: no pty, no forwarding, so a
# key cannot be used to tunnel through the gateway. (Dashboard-added keys also
# carry 'restrict'; this is defence in depth.)
Match User git
    AllowTcpForwarding no
    AllowAgentForwarding no
    AllowStreamLocalForwarding no
    X11Forwarding no
    PermitTTY no
    PermitTunnel no
`

// localKex lists the key exchanges this host's OpenSSH supports. A var so
// tests can stand in for hosts with older OpenSSH.
var localKex = func() ([]string, error) {
	out, err := exec.Command("ssh", "-Q", "kex").Output()
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

// hardeningConf is the drop-in with a KexAlgorithms line naming only the
// post-quantum exchanges this OpenSSH knows: an unknown name would stop sshd
// from starting. With none known, the line is left out and warn says why.
func hardeningConf() (conf, warn string) {
	kexBlock := ""
	avail, err := localKex()
	switch pq := gateway.SupportedPQKex(avail); {
	case err != nil:
		warn = "could not list key exchanges (ssh -Q kex): " + err.Error() + "; KexAlgorithms left out"
	case len(pq) == 0:
		warn = "this OpenSSH has no post-quantum key exchange (needs 9.0+, ML-KEM 9.9+); KexAlgorithms left out"
	default:
		kexBlock = "# Post-quantum key exchange only, so recorded sessions cannot be decrypted\n" +
			"# later. Clients need OpenSSH 9.0 or newer.\n" + gateway.KexConfigLine(pq) + "\n\n"
	}
	return strings.Replace(sshdHardeningConf, "%KEX%", kexBlock, 1), warn
}

// adminKeyFiles are the authorized_keys files that keep admin access when
// password logins go off: root's, and the sudo caller's. Vars for tests.
var (
	geteuid       = os.Geteuid
	adminKeyFiles = func() []string {
		files := []string{"/root/.ssh/authorized_keys"}
		if u := os.Getenv("SUDO_USER"); u != "" && u != "root" && !strings.ContainsAny(u, "/.") {
			files = append(files, filepath.Join("/home", u, ".ssh", "authorized_keys"))
		}
		return files
	}
)

// hasAuthorizedKey reports whether any file holds at least one key line.
func hasAuthorizedKey(files []string) bool {
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				return true
			}
		}
	}
	return false
}

// gatewayHardenSSHD writes the sshd hardening drop-in and validates it. It does
// NOT restart sshd - that's the operator's deliberate step, after confirming a
// new session works (lock-out safety). Dry-run by default.
func gatewayHardenSSHD(args []string) int {
	fs := flag.NewFlagSet("gateway harden-sshd", flag.ExitOnError)
	dir := fs.String("sshd-config-dir", "/etc/ssh/sshd_config.d", "sshd drop-in config directory")
	apply := fs.Bool("apply", false, "write the config (default: dry-run, print only)")
	allowLockout := fs.Bool("allow-password-lockout", false, "turn password logins off even when root and the sudo caller have no authorized SSH key")
	_ = fs.Parse(args)
	target := filepath.Join(*dir, "nimblegate-git.conf")
	conf, warn := hardeningConf()
	if warn != "" {
		fmt.Fprintln(os.Stderr, "WARNING: "+warn)
	}

	if !*apply {
		fmt.Print(conf)
		fmt.Fprintf(os.Stderr, "\nDRY RUN. Nothing written. Re-run with --apply to write %s\n", target)
		return 0
	}
	if geteuid() == 0 && !*allowLockout && !hasAuthorizedKey(adminKeyFiles()) {
		fmt.Fprintf(os.Stderr, "harden-sshd: refusing: this turns password logins off, and no SSH key is authorized for root or the sudo caller (%s).\n"+
			"Add your admin key first (e.g. to /root/.ssh/authorized_keys) and confirm a key login works, or pass --allow-password-lockout if admin access does not use SSH passwords.\n",
			strings.Join(adminKeyFiles(), ", "))
		return 1
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "harden-sshd: %v\n", err)
		return 1
	}
	if err := os.WriteFile(target, []byte(conf), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "harden-sshd: %v\n", err)
		return 1
	}
	// Validate only when writing to the real drop-in dir (sshd -t reads the
	// active config; a custom dir isn't included, so validating it is moot).
	if *dir == "/etc/ssh/sshd_config.d" {
		if _, err := exec.LookPath("sshd"); err == nil {
			// sshd -t needs its privilege separation dir, which systemd only
			// creates while the service runs; with socket activation it often
			// is not running.
			_ = os.MkdirAll("/run/sshd", 0o755)
			if out, err := exec.Command("sshd", "-t").CombinedOutput(); err != nil {
				_ = os.Remove(target)
				fmt.Fprintf(os.Stderr, "harden-sshd: sshd -t failed; reverted %s:\n%s\n", target, out)
				return 1
			}
			fmt.Printf("wrote %s: sshd -t OK\n", target)
		} else {
			fmt.Printf("wrote %s (sshd not found; run 'sshd -t' before reload)\n", target)
		}
	} else {
		fmt.Printf("wrote %s (custom dir; ensure it's included by sshd_config, then 'sshd -t')\n", target)
	}
	fmt.Fprintln(os.Stderr, "IMPORTANT: keep this SSH session open. Apply with: systemctl restart ssh (not reload: with socket activation, the Debian and Ubuntu default, a reloaded sshd cannot rebind port 22 and exits). Then confirm a NEW key login works in another terminal before closing this one.")
	return 0
}
