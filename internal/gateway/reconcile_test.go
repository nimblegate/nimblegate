// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// activateBareWithCommit creates a real bare repo at <reposRoot>/_repos/<name>.git
// seeded with one commit on refs/heads/main, plus the activation symlink so
// resolveRepoBare (and thus ReconcileAll) finds it.
func activateBareWithCommit(t *testing.T, reposRoot, name string) {
	t.Helper()
	real := filepath.Join(reposRoot, "_repos", name+".git")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, ".", "init", "--bare", "-q", real)
	work := t.TempDir()
	mustGit(t, work, "init", "-q")
	if err := os.WriteFile(filepath.Join(work, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, work, "add", ".")
	mustGit(t, work, "commit", "-qm", "first")
	mustGit(t, work, "push", "-q", real, "HEAD:refs/heads/main")
	if err := os.Symlink(filepath.Join("_repos", name+".git"), filepath.Join(reposRoot, name+".git")); err != nil {
		t.Fatal(err)
	}
}

// ReconcileAll records a RelayStatus per repo and returns one ReconcileResult
// per repo: a repo whose reconcile succeeds is OK with LastSuccess set; a repo
// whose reconcile fails is OK=false with its prior LastSuccess preserved.
func TestReconcileAll_recordsPerRepoStatus(t *testing.T) {
	reposRoot := t.TempDir()
	policyRoot := t.TempDir()

	// okrepo: gated bare has a commit, upstream is empty -> drift -> reconciled.
	activateBareWithCommit(t, reposRoot, "okrepo")
	upstream := t.TempDir()
	mustGit(t, ".", "init", "--bare", "-q", upstream)
	if err := (FilePolicyStore{Root: policyRoot}).Save(Policy{Repo: "okrepo", UpstreamURL: "file://" + upstream, Enabled: true}); err != nil {
		t.Fatalf("save okrepo policy: %v", err)
	}

	// failrepo: upstream path does not exist -> ls-remote fails fast (offline).
	activateBareWithCommit(t, reposRoot, "failrepo")
	if err := (FilePolicyStore{Root: policyRoot}).Save(Policy{Repo: "failrepo", UpstreamURL: "file:///nonexistent/upstream.git", Enabled: true}); err != nil {
		t.Fatalf("save failrepo policy: %v", err)
	}
	prevSuccess := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	if err := WriteRelayStatus(policyRoot, "failrepo", RelayStatus{LastSuccess: prevSuccess, OK: true}); err != nil {
		t.Fatal(err)
	}

	results, err := ReconcileAll(reposRoot, policyRoot)
	if err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	byRepo := map[string]ReconcileResult{}
	for _, r := range results {
		byRepo[r.Repo] = r
	}
	if len(byRepo) != 2 {
		t.Fatalf("want 2 results, got %d (%+v)", len(byRepo), results)
	}

	ok := byRepo["okrepo"]
	if ok.Err != nil || ok.Drifted != 1 {
		t.Fatalf("okrepo result: %+v, want Drifted=1 Err=nil", ok)
	}
	okStatus, found := ReadRelayStatus(policyRoot, "okrepo")
	if !found || !okStatus.OK || okStatus.DriftedRefs != 1 || okStatus.LastSuccess.IsZero() {
		t.Fatalf("okrepo status: %+v found=%v, want OK with LastSuccess set", okStatus, found)
	}

	fail := byRepo["failrepo"]
	if fail.Err == nil {
		t.Fatalf("failrepo should have errored, got %+v", fail)
	}
	failStatus, found := ReadRelayStatus(policyRoot, "failrepo")
	if !found || failStatus.OK || failStatus.Error == "" {
		t.Fatalf("failrepo status: %+v found=%v, want OK=false with an error", failStatus, found)
	}
	if !failStatus.LastSuccess.Equal(prevSuccess) {
		t.Fatalf("failrepo LastSuccess = %v, want preserved %v", failStatus.LastSuccess, prevSuccess)
	}
}

// A repo the backstop cannot resolve is reported, not skipped in silence. The
// live case: the relay user cannot read a git-owned 0600 policy file, so every
// repo is passed over and the service looks like it has nothing to do.
func TestReconcileAll_reportsUnresolvableRepo(t *testing.T) {
	reposRoot := t.TempDir()
	policyRoot := t.TempDir()

	activateBareWithCommit(t, reposRoot, "broken")
	if err := (FilePolicyStore{Root: policyRoot}).Save(Policy{Repo: "broken", UpstreamURL: "file:///nonexistent/upstream.git", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Corrupt the policy so Load fails the way an unreadable one does.
	if err := os.WriteFile(filepath.Join(policyRoot, "broken", "gateway.toml"), []byte("this is not toml = = =\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	results, err := ReconcileAll(reposRoot, policyRoot)
	if err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("want the unresolvable repo reported, got %+v", results)
	}
	r := results[0]
	if r.Repo != "broken" || !r.Skipped || r.Err == nil {
		t.Fatalf("got %+v, want broken reported as skipped with an error", r)
	}
}

// A status record that cannot be written is reported: without it the backstop
// runs, delivers, and still looks to the dashboard and doctor like it never ran.
func TestReconcileAll_reportsStatusWriteFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory mode this test relies on")
	}
	reposRoot := t.TempDir()
	policyRoot := t.TempDir()

	activateBareWithCommit(t, reposRoot, "okrepo")
	upstream := t.TempDir()
	mustGit(t, ".", "init", "--bare", "-q", upstream)
	if err := (FilePolicyStore{Root: policyRoot}).Save(Policy{Repo: "okrepo", UpstreamURL: "file://" + upstream, Enabled: true}); err != nil {
		t.Fatal(err)
	}

	repoDir := filepath.Join(policyRoot, "okrepo")
	if err := os.Chmod(repoDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(repoDir, 0o700) })

	results, err := ReconcileAll(reposRoot, policyRoot)
	if err != nil {
		t.Fatalf("ReconcileAll: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("want one result, got %+v", results)
	}
	if results[0].StatusErr == nil {
		t.Fatalf("got %+v, want the failed status write reported", results[0])
	}
	if results[0].Err != nil {
		t.Fatalf("the relay itself succeeded; only the record failed: %+v", results[0])
	}
}

// reconcileRepo re-pushes refs whose gated-repo value the upstream is missing or
// behind - the recovery path for a push the gate accepted but the relay never
// delivered (e.g. the relay service was down). It must be forward-only and
// idempotent.
func TestReconcileRepo_repushesDriftThenIdempotent(t *testing.T) {
	bare, sha := makeBareWithCommit(t) // bare main = sha
	upstream := t.TempDir()
	mustGit(t, ".", "init", "--bare", "-q", upstream) // upstream empty: drift

	n, err := reconcileRepo(bare, "file://"+upstream, "")
	if err != nil {
		t.Fatalf("reconcileRepo: %v", err)
	}
	if n != 1 {
		t.Fatalf("reconciled %d refs, want 1", n)
	}
	got := strings.TrimSpace(mustGit(t, ".", "--git-dir", upstream, "rev-parse", "refs/heads/main"))
	if got != sha {
		t.Fatalf("upstream main = %s, want re-pushed %s", got, sha)
	}
	// Second run: upstream now matches, so no drift.
	n2, err := reconcileRepo(bare, "file://"+upstream, "")
	if err != nil {
		t.Fatal(err)
	}
	if n2 != 0 {
		t.Fatalf("second reconcile found %d drift, want 0", n2)
	}
}

// listActiveRepos returns logical names of ACTIVE repos (activation symlink
// present), skipping the internal _repos store and dotfiles. Symlink-aware.
func TestListActiveRepos(t *testing.T) {
	root := t.TempDir()
	activateRepo(t, root, "alpha")
	activateRepo(t, root, "beta")
	// a real bare in _repos/ without activation must NOT be listed
	mustGit(t, ".", "init", "--bare", "-q", root+"/_repos/dormant.git")

	got, err := listActiveRepos(root)
	if err != nil {
		t.Fatalf("listActiveRepos: %v", err)
	}
	set := map[string]bool{}
	for _, n := range got {
		set[n] = true
	}
	if !set["alpha"] || !set["beta"] {
		t.Fatalf("want alpha+beta active, got %v", got)
	}
	if set["dormant"] || set["_repos"] {
		t.Fatalf("listed an inactive/internal repo: %v", got)
	}
}

// A failed ls-remote carries git's own message, not only "exit status 128".
func TestReconcileRepo_errorCarriesGitMessage(t *testing.T) {
	reposRoot := t.TempDir()
	activateBareWithCommit(t, reposRoot, "r")
	bare := filepath.Join(reposRoot, "_repos", "r.git")
	if _, err := os.Stat(bare); err != nil {
		bare = filepath.Join(reposRoot, "r.git")
	}
	_, err := reconcileRepo(bare, "file:///nonexistent/upstream.git", "")
	if err == nil {
		t.Fatal("want an error for a missing upstream")
	}
	if !strings.Contains(err.Error(), "exit status 128: ") || !strings.Contains(err.Error(), "does not appear to be a git repository") {
		t.Fatalf("error lacks git's message: %v", err)
	}
}

func TestWithGitStderr(t *testing.T) {
	_, err := exec.Command("sh", "-c", `echo "hint: ignore me" >&2; echo "remote: Repository not found." >&2; echo "fatal: repository 'https://x/y.git/' not found" >&2; echo "Please make sure you have the correct access rights" >&2; exit 128`).Output()
	got := withGitStderr(err).Error()
	if got != "exit status 128: remote: Repository not found.; fatal: repository 'https://x/y.git/' not found" {
		t.Fatalf("got %q", got)
	}
	plain := errors.New("plain")
	if withGitStderr(plain) != plain {
		t.Fatal("a non-exec error should pass through")
	}
}
