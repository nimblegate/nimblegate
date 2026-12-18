// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// seedPendingMarker names the per-repo flag file the add flow drops when the
// registration-time upstream mirror didn't complete (upstream unreachable, or
// an http upstream with no credential yet). Its presence drives the "Sync from
// upstream" issue in Skeleton.Verify and is removed once a sync succeeds.
const seedPendingMarker = ".seed-pending"

// SeedResult reports what SeedFromUpstream pulled into the gateway bare repo.
type SeedResult struct {
	Refs          int    // number of branch refs present after the fetch
	DefaultBranch string // upstream's default branch, mirrored onto the bare HEAD ("" if unknown)
}

// SeedFromUpstream mirrors the upstream's branches and tags into the gateway's
// bare repo, so a repo whose upstream already has history is immediately
// clone-able from the gateway - without anyone SSHing into the gateway to run
// git plumbing by hand. It is a no-op (Refs 0, no error) when the upstream is
// empty or unset, which is the normal case for a brand-new repo.
//
// cred, when non-empty and the URL is http(s), reaches git through the
// environment the same way Relay does; ssh URLs authenticate via the gateway host's key. After the
// fetch, the bare repo's HEAD is repointed at the upstream's default branch so
// `git clone` from the gateway checks out files instead of landing on a
// dangling ref. Errors never leak the credential - output is redacted the same
// way Relay's is.
func SeedFromUpstream(bareDir, upstreamURL, cred string) (SeedResult, error) {
	return seedFromUpstream(bareDir, upstreamURL, cred)
}

// seedFromUpstream is SeedFromUpstream with extra repos git may read although
// another user owns them (the relay service's staging repo).
func seedFromUpstream(bareDir, upstreamURL, cred string, safeDirs ...string) (SeedResult, error) {
	if strings.TrimSpace(upstreamURL) == "" {
		return SeedResult{}, nil
	}
	if !ValidUpstreamURL(upstreamURL) {
		return SeedResult{}, fmt.Errorf("seed: invalid upstream URL %q", redactURLUserinfo(upstreamURL))
	}
	// Mirror heads + tags into the bare. Force (+) so a re-run converges on the
	// upstream's commits rather than failing on non-fast-forward. Built inline
	// rather than via gitBare so the "--" terminator sits at the exec call with
	// the URL; GIT_ALLOW_PROTOCOL restricts transports to ones that cannot run
	// commands.
	cmd := exec.Command("git", "fetch", "--", upstreamURL,
		"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
	cmd.Dir = bareDir
	safe := [][2]string{{"safe.directory", bareDir}}
	for _, d := range safeDirs {
		safe = append(safe, [2]string{"safe.directory", d})
	}
	cmd.Env = append(upstreamGitEnv(upstreamURL, cred, safe...),
		"GIT_ALLOW_PROTOCOL=file:git:http:https:ssh")
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := redactURLUserinfo(redactCred(string(out), cred))
		return SeedResult{}, fmt.Errorf("seed from %s failed: %w\n%s",
			redactURLUserinfo(upstreamURL), err, msg)
	}

	res := SeedResult{Refs: countHeads(bareDir)}
	// Point HEAD at the upstream's default branch so clones check out cleanly.
	if b := remoteDefaultBranch(upstreamURL, cred); b != "" && headExists(bareDir, b) {
		_ = gitBare(bareDir, "symbolic-ref", "HEAD", "refs/heads/"+b).Run()
		res.DefaultBranch = b
	} else {
		res.DefaultBranch = fixDanglingHEAD(bareDir)
	}
	return res, nil
}

// gitBare builds a git command scoped to the bare repo at bareDir, with
// safe.directory set so the call succeeds even when the dashboard process
// doesn't own the git-managed bare repos (they're owned by the git user; the
// dashboard runs as a different user). Same guard gitlog.go uses. ls-remote and
// other remote-only calls don't need this and build their own command.
func gitBare(bareDir string, args ...string) *exec.Cmd {
	return gitBareContext(context.Background(), bareDir, args...)
}

// gitBareContext is gitBare bound to ctx, for callers with a time budget.
func gitBareContext(ctx context.Context, bareDir string, args ...string) *exec.Cmd {
	// Run git inside the bare repo via cmd.Dir, and pass safe.directory through
	// the environment, so the (gateway-constructed) bareDir never appears as a
	// command-line argument. Keeping user-derived data out of the argv is the
	// robust mitigation for go/command-injection - there is no arg for git to
	// misread as an option (see SECURITY.md).
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = bareDir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=safe.directory",
		"GIT_CONFIG_VALUE_0="+bareDir,
	)
	return cmd
}

// SeedAtRegistration runs SeedFromUpstream for a freshly-registered repo and
// owns the .seed-pending marker: on failure it drops the marker (so /repos
// offers a one-click "Sync from upstream") and returns the error for logging;
// on success it clears any stale marker. Registration must NOT be failed on its
// error - a transient upstream blip shouldn't block onboarding, and the Sync
// action recovers it.
func SeedAtRegistration(policyRoot, reposRoot, repo, upstreamURL, cred string) (SeedResult, error) {
	bare := filepath.Join(reposRoot, repo+".git")
	res, err := SeedFromUpstream(bare, upstreamURL, cred)
	marker := filepath.Join(policyRoot, repo, seedPendingMarker)
	if err != nil {
		_ = os.WriteFile(marker, nil, 0o644)
		return res, err
	}
	if rmErr := os.Remove(marker); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
		return res, nil // marker cleanup is best-effort; the seed itself succeeded
	}
	return res, nil
}

// countHeads returns how many branch refs the bare repo has.
func countHeads(bareDir string) int {
	out, err := gitBare(bareDir, "for-each-ref", "--format=%(refname)", "refs/heads/").Output()
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// headExists reports whether refs/heads/<branch> is present in the bare.
func headExists(bareDir, branch string) bool {
	return gitBare(bareDir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

// safeUpstreamURL reports whether u is a plausible, non-option-injecting clone
// URL. It blocks a leading "-" (which git would treat as an option) and
// requires a known transport scheme, excluding local/ext transports that can
// execute commands.
func safeUpstreamURL(u string) bool {
	if u == "" || strings.HasPrefix(u, "-") {
		return false
	}
	for _, p := range []string{"https://", "http://", "ssh://", "git://"} {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	// scp-like syntax: user@host:path (no scheme). Require an "@" and a ":".
	if strings.Contains(u, "@") && strings.Contains(u, ":") && !strings.Contains(u, "://") {
		return true
	}
	return false
}

// remoteDefaultBranch asks the upstream which branch HEAD points at, via
// ls-remote --symref. Returns "" if it can't be determined.
func remoteDefaultBranch(upstreamURL, cred string) string {
	if !safeUpstreamURL(upstreamURL) {
		return ""
	}
	cmd := exec.Command("git", "ls-remote", "--symref", "--", upstreamURL, "HEAD")
	cmd.Env = upstreamGitEnv(upstreamURL, cred)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	// Line shape: "ref: refs/heads/main\tHEAD"
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "ref:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				return strings.TrimPrefix(fields[1], "refs/heads/")
			}
		}
	}
	return ""
}

// fixDanglingHEAD ensures the bare's HEAD points at an existing branch so a
// clone checks something out. Keeps the current HEAD if it already resolves;
// otherwise prefers main, then master, then the first head. Returns the chosen
// branch ("" if the repo has no heads at all).
func fixDanglingHEAD(bareDir string) string {
	out, _ := gitBare(bareDir, "symbolic-ref", "HEAD").Output()
	cur := strings.TrimPrefix(strings.TrimSpace(string(out)), "refs/heads/")
	if cur != "" && headExists(bareDir, cur) {
		return cur
	}
	for _, b := range []string{"main", "master"} {
		if headExists(bareDir, b) {
			_ = gitBare(bareDir, "symbolic-ref", "HEAD", "refs/heads/"+b).Run()
			return b
		}
	}
	first, err := gitBare(bareDir, "for-each-ref", "--count=1", "--format=%(refname:short)", "refs/heads/").Output()
	if err == nil {
		if b := strings.TrimSpace(string(first)); b != "" {
			_ = gitBare(bareDir, "symbolic-ref", "HEAD", "refs/heads/"+b).Run()
			return b
		}
	}
	return ""
}
