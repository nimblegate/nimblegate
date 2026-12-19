// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// reconcileRepo re-pushes any head whose value in the gated bare repo differs
// from (or is absent at) the upstream - the recovery path for pushes the gate
// accepted but the relay never delivered (e.g. the relay service was down).
//
// Forward-only: it never deletes upstream refs (a missing-locally ref is left
// alone, since deletion is destructive and could clobber refs that exist
// upstream for other reasons). It reuses Relay, so the no-bypass guard still
// applies - it only ever pushes the bare repo's own current ref values.
// Returns the number of refs re-pushed.
func reconcileRepo(bareDir, upstreamURL, cred string) (int, error) {
	local, err := localHeads(bareDir)
	if err != nil {
		return 0, fmt.Errorf("read gated repo heads: %w", err)
	}
	remote, err := remoteHeads(upstreamURL, cred)
	if err != nil {
		return 0, fmt.Errorf("read upstream heads: %s", redactURLUserinfo(redactCred(err.Error(), cred)))
	}
	var drift []RefUpdate
	for ref, sha := range local {
		if remote[ref] != sha {
			drift = append(drift, RefUpdate{Name: ref, OldRev: zeroRev, NewRev: sha})
		}
	}
	if len(drift) == 0 {
		return 0, nil
	}
	if err := Relay(upstreamURL, cred, bareDir, drift); err != nil {
		return 0, err
	}
	return len(drift), nil
}

// localHeads maps refs/heads/* -> sha in a bare repo.
func localHeads(gitDir string) (map[string]string, error) {
	out, err := exec.Command("git", "--git-dir", gitDir, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/").Output()
	if err != nil {
		return nil, err
	}
	return parseRefMap(string(out)), nil
}

// remoteHeads maps refs/heads/* -> sha at a remote via ls-remote.
func remoteHeads(upstreamURL, cred string) (map[string]string, error) {
	cmd := exec.Command("git", "ls-remote", "--heads", "--", upstreamURL)
	cmd.Env = upstreamGitEnv(upstreamURL, cred)
	out, err := cmd.Output()
	if err != nil {
		return nil, withGitStderr(err)
	}
	return parseRefMap(string(out)), nil
}

// withGitStderr adds the end of git's own message to a failed command's
// error: "exit status 128" alone cannot tell an expired token from a missing
// repo or an unknown host key. Callers redact the result before logging it.
func withGitStderr(err error) error {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	// git's own "fatal:" / "error:" / "remote:" lines say what went wrong;
	// the trailing "Please make sure you have the correct access rights"
	// boilerplate and "hint:" lines do not.
	var keep, other []string
	for _, l := range strings.Split(string(ee.Stderr), "\n") {
		l = strings.TrimSpace(l)
		switch {
		case l == "" || strings.HasPrefix(l, "hint:"):
		case strings.HasPrefix(l, "fatal:"), strings.HasPrefix(l, "error:"), strings.HasPrefix(l, "remote:"):
			keep = append(keep, l)
		default:
			other = append(other, l)
		}
	}
	if len(keep) == 0 && len(other) > 0 {
		keep = other[len(other)-1:]
	}
	if len(keep) == 0 {
		return err
	}
	if len(keep) > 2 {
		keep = keep[len(keep)-2:]
	}
	msg := strings.Join(keep, "; ")
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	return fmt.Errorf("%w: %s", err, msg)
}

// parseRefMap parses "sha<ws>refname" lines (both for-each-ref's space and
// ls-remote's tab) into refname -> sha.
func parseRefMap(s string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			m[f[1]] = f[0]
		}
	}
	return m
}

// ReconcileResult is one repo's outcome from a ReconcileAll pass. Err is the
// repo's reconcile error (already redacted in the persisted RelayStatus);
// Drifted is the number of refs re-pushed.
type ReconcileResult struct {
	Repo    string
	Drifted int
	Err     error

	// Skipped marks a repo that was never reconciled because it could not be
	// resolved - an unreadable policy file, a missing bare repo. Distinct from
	// a reconcile that ran and failed, and reported differently: the repo is
	// not failing to relay, it is invisible to the backstop.
	Skipped bool

	// StatusErr is a failure to record the outcome. The dashboard and doctor
	// read that record, so a backstop that cannot write it looks like one that
	// never ran - which is exactly how a misprovisioned relay user presents.
	StatusErr error
}

// ReconcileAll reconciles every ACTIVE repo under reposRoot against its
// upstream and records each repo's outcome as a RelayStatus. Best-effort per
// repo: an unresolvable repo is skipped; a failed reconcile is recorded, not
// fatal. The returned error is only for a listing/setup failure - per-repo
// failures travel in the results.
func ReconcileAll(reposRoot, policyRoot string) ([]ReconcileResult, error) {
	names, err := listActiveRepos(reposRoot)
	if err != nil {
		return nil, err
	}
	resolve := NewRepoResolver(reposRoot, policyRoot)
	var results []ReconcileResult
	for _, name := range names {
		bare, url, cred, err := resolve(name)
		if err != nil {
			// Not silent: reading the policy can fail for a reason the operator
			// must act on (the relay user cannot read a git-owned 0600 file),
			// and swallowing it makes a backstop that reconciles nothing
			// indistinguishable from one with nothing to do.
			results = append(results, ReconcileResult{Repo: name, Err: err, Skipped: true})
			continue
		}
		if url == "" {
			continue // no upstream configured; nothing to relay
		}
		if IsLocalUpstream(url) && relaySocketFromHook(bare) == "" &&
			errors.Is(syscall.Access(LocalUpstreamPath(url), 2 /* W_OK */), syscall.EACCES) {
			// A local-path upstream relays inline as the hook's user, who owns
			// it; a relay user that may not write it has nothing to retry.
			continue
		}
		n, rerr := reconcileRepo(bare, url, cred)
		now := time.Now()
		prev, _ := ReadRelayStatus(policyRoot, name)
		s := RelayStatus{
			LastAttempt: now,
			LastSuccess: prev.LastSuccess,
			OK:          rerr == nil,
			DriftedRefs: n,
		}
		if rerr == nil {
			s.LastSuccess = now
		} else {
			s.Error = redactURLUserinfo(redactCred(rerr.Error(), cred))
		}
		results = append(results, ReconcileResult{
			Repo:      name,
			Drifted:   n,
			Err:       rerr,
			StatusErr: WriteRelayStatus(policyRoot, name, s),
		})
	}
	return results, nil
}

// listActiveRepos returns the logical names of active repos under reposRoot:
// entries named <name>.git whose activation symlink resolves to a directory.
// Skips the internal _repos store and dotfiles. Symlink-aware (os.Stat, not the
// Lstat-based DirEntry.IsDir).
func listActiveRepos(reposRoot string) ([]string, error) {
	entries, err := os.ReadDir(reposRoot)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".git") || strings.HasPrefix(n, "_") || strings.HasPrefix(n, ".") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(reposRoot, n)); err != nil || !fi.IsDir() {
			continue
		}
		names = append(names, strings.TrimSuffix(n, ".git"))
	}
	return names, nil
}
