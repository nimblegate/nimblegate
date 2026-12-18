// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// startHardenedRelay runs a relay service with the production credential
// writer and staging fetcher over a real socket.
func startHardenedRelay(t *testing.T, reposRoot, policyRoot string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "relay.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	fetch, done := NewStagingFetcher(reposRoot, policyRoot)
	svc := &RelayService{
		Resolve:       NewRepoResolver(reposRoot, policyRoot),
		SetCredential: NewCredentialWriter(reposRoot, policyRoot),
		Fetch:         fetch,
		FetchDone:     done,
	}
	go func() { _ = svc.Serve(ln) }()
	t.Cleanup(func() { _ = ln.Close() })
	return sock
}

func TestRelayService_pingAndUnknownOp(t *testing.T) {
	sock := startHardenedRelay(t, t.TempDir(), t.TempDir())
	if err := RelayPing(sock); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if _, err := relayCall(sock, relayRequest{Op: "steal-credential", Repo: "demo"}); err == nil || !strings.Contains(err.Error(), "unknown request") {
		t.Errorf("unknown op: %v", err)
	}
	if err := RelayPing(filepath.Join(t.TempDir(), "none.sock")); err == nil {
		t.Error("ping on a missing socket must fail")
	}
}

func TestRelayService_setCredentialMakesItOwnerOnly(t *testing.T) {
	reposRoot, policyRoot := t.TempDir(), t.TempDir()
	activateRepo(t, reposRoot, "demo")
	if err := (FilePolicyStore{Root: policyRoot}).Save(Policy{Repo: "demo", UpstreamURL: "https://git.example/o/demo.git"}); err != nil {
		t.Fatal(err)
	}
	if err := (FileCredentialStore{Root: policyRoot}).Save("demo", "old-token"); err != nil {
		t.Fatal(err)
	}
	sock := startHardenedRelay(t, reposRoot, policyRoot)
	if CredentialHeldByRelay(policyRoot, "demo", sock) {
		t.Fatal("a 0640 token written by the dashboard is not hardened")
	}

	if err := RelaySetCredential(sock, "demo", "  new-token\n"); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(policyRoot, "demo", "credential")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 0600", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(p); string(b) != "new-token" {
		t.Errorf("stored %q", b)
	}
	if !CredentialHeldByRelay(policyRoot, "demo", sock) {
		t.Error("after set-credential the token must count as held by the relay user")
	}
	if left, _ := filepath.Glob(filepath.Join(policyRoot, "demo", ".credential-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}

	for name, c := range map[string]struct{ repo, cred string }{
		"two lines": {"demo", "a\nb"},
		"empty":     {"demo", "  "},
		"unknown":   {"ghost", "secret-ghost-token"},
		"unsafe":    {"../x", "secret-unsafe-token"},
		"too long":  {"demo", strings.Repeat("x", maxCredentialLen+1)},
	} {
		err := RelaySetCredential(sock, c.repo, c.cred)
		if err == nil {
			t.Errorf("%s: want an error", name)
			continue
		}
		if strings.Contains(err.Error(), "secret-") {
			t.Errorf("%s: error repeats the token: %v", name, err)
		}
	}
	if b, _ := os.ReadFile(p); string(b) != "new-token" {
		t.Errorf("a refused request changed the token: %q", b)
	}
}

func TestSyncThroughRelay_importsWithoutTheToken(t *testing.T) {
	work := t.TempDir()
	up := filepath.Join(t.TempDir(), "up.git")
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run(work, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(work, "add", ".")
	run(work, "commit", "-qm", "c1")
	run(work, "init", "-q", "--bare", up)
	run(work, "push", "-q", up, "main")

	reposRoot, policyRoot := t.TempDir(), t.TempDir()
	bare := activateRepo(t, reposRoot, "demo")
	run(bare, "init", "-q", "--bare")
	if err := (FilePolicyStore{Root: policyRoot}).Save(Policy{Repo: "demo", UpstreamURL: up}); err != nil {
		t.Fatal(err)
	}
	sock := startHardenedRelay(t, reposRoot, policyRoot)

	res, err := SyncThroughRelay(sock, bare, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if res.Refs != 1 {
		t.Errorf("refs = %d, want 1", res.Refs)
	}
	if _, err := os.Stat(filepath.Join(policyRoot, "demo", stagingDirName)); !os.IsNotExist(err) {
		t.Errorf("staging repo must be removed after the import: %v", err)
	}
}

func TestCommentCredentialStore(t *testing.T) {
	root := t.TempDir()
	s := CommentCredentialStore{Root: root}
	if err := os.MkdirAll(filepath.Join(root, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Load("demo"); err != nil || c != "" {
		t.Fatalf("absent: %q %v", c, err)
	}
	if err := s.Save("demo", " comment-tok \n"); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Load("demo"); c != "comment-tok" {
		t.Errorf("load = %q", c)
	}
	if err := s.Save("demo", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "demo", "comment-credential")); !os.IsNotExist(err) {
		t.Error("saving an empty comment token removes it")
	}
	if err := s.Save("../x", "t"); err == nil {
		t.Error("unsafe repo name must fail")
	}
}
