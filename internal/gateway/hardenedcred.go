// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Hardened token mode: a repo's push token is stored by the relay service,
// owner-only as the relay user, so the git user that pushes land as (and the
// dashboard running as git) cannot read it. The mode is not a setting: it is
// the credential file being the relay user's alone, so it cannot drift from
// what the file system actually enforces.

// DefaultRelaySocket is where the relay service listens unless told otherwise;
// hooks and the dashboard fall back to it when no socket is configured.
const DefaultRelaySocket = "/run/nimblegate/relay.sock"

// RelaySocketPath is the relay socket the dashboard and hooks use:
// NBG_RELAY_SOCKET when set, else DefaultRelaySocket.
func RelaySocketPath() string {
	if p := os.Getenv("NBG_RELAY_SOCKET"); p != "" {
		return p
	}
	return DefaultRelaySocket
}

// NotificationCredential is the token PR comments use: the comment-only token
// when one is stored; otherwise the push token, unless the repo is hardened,
// where the dashboard cannot read it and comments stay off (ok = false).
func NotificationCredential(policyRoot, repo string) (cred string, ok bool) {
	if c, err := (CommentCredentialStore{Root: policyRoot}).Load(repo); err == nil && c != "" {
		return c, true
	}
	if CredentialHeldByRelay(policyRoot, repo, RelaySocketPath()) {
		return "", false
	}
	c, err := (FileCredentialStore{Root: policyRoot}).Load(repo)
	return c, err == nil
}

// stagingDirName is the relay service's mirror of the upstream for Sync.
const stagingDirName = ".sync-staging.git"

const maxCredentialLen = 8192

// RelaySocketAvailable reports whether a Unix socket exists at path.
func RelaySocketAvailable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode()&fs.ModeSocket != 0
}

// CredentialHeldByRelay reports whether the repo's push token belongs to the
// relay user listening at socket, with no group or world access: hardened.
func CredentialHeldByRelay(policyRoot, repo, socket string) bool {
	if !safeRepoName(repo) || !RelaySocketAvailable(socket) {
		return false
	}
	fi, err := os.Stat(filepath.Join(policyRoot, repo, "credential"))
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	id, err := relayUserFromSocket(socket)
	return err == nil && st.Uid == id.uid && fi.Mode().Perm()&0o077 == 0
}

// CredentialUpdatedAt is when the push token was last stored, from the file's
// metadata: the dashboard shows it instead of the token.
func CredentialUpdatedAt(policyRoot, repo string) (os.FileInfo, bool) {
	if !safeRepoName(repo) {
		return nil, false
	}
	fi, err := os.Stat(filepath.Join(policyRoot, repo, "credential"))
	return fi, err == nil
}

// NewCredentialWriter is the relay service's SetCredential: it writes the
// token owner-only through a rename, which also takes over a file the
// dashboard wrote, so switching a repo to hardened needs no root.
func NewCredentialWriter(reposRoot, policyRoot string) func(repo, cred string) error {
	return func(repo, cred string) (err error) {
		if !safeRepoName(repo) {
			return fmt.Errorf("invalid repo name %q", repo)
		}
		if _, err := resolveRepoBare(reposRoot, repo); err != nil {
			return fmt.Errorf("repo %q is not registered", repo)
		}
		cred = strings.TrimSpace(cred)
		if cred == "" || len(cred) > maxCredentialLen || strings.ContainsAny(cred, "\r\n") {
			return errors.New("the token must be one non-empty line")
		}
		dir := filepath.Join(policyRoot, repo)
		f, err := os.CreateTemp(dir, ".credential-*")
		if err != nil {
			return fmt.Errorf("the relay user cannot write %s (run `nimblegate gateway doctor`): %w", dir, err)
		}
		tmp := f.Name()
		defer func() {
			if err != nil {
				_ = os.Remove(tmp)
			}
		}()
		if err := f.Chmod(0o600); err != nil {
			return errors.Join(err, f.Close())
		}
		if _, err := f.WriteString(cred); err != nil {
			return errors.Join(err, f.Close())
		}
		if err := f.Close(); err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(dir, "credential"))
	}
}

// NewStagingFetcher is the relay service's Fetch and FetchDone: it mirrors the
// upstream into <policy-root>/<repo>/.sync-staging.git, group-readable, so
// the dashboard imports from it without ever holding the token.
func NewStagingFetcher(reposRoot, policyRoot string) (fetch func(string) (string, error), done func(string) error) {
	resolve := NewRepoResolver(reposRoot, policyRoot)
	staging := func(repo string) (string, error) {
		if !safeRepoName(repo) {
			return "", fmt.Errorf("invalid repo name %q", repo)
		}
		return filepath.Join(policyRoot, repo, stagingDirName), nil
	}
	fetch = func(repo string) (string, error) {
		_, url, cred, err := resolve(repo)
		if err != nil {
			return "", fmt.Errorf("relay: cannot resolve repo %q", repo)
		}
		dir, err := staging(repo)
		if err != nil {
			return "", err
		}
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
		if out, err := exec.Command("git", "init", "-q", "--bare", "--shared=0640", dir).CombinedOutput(); err != nil {
			return "", fmt.Errorf("staging init: %v: %s", err, out)
		}
		if _, err := SeedFromUpstream(dir, url, cred); err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
		return dir, nil
	}
	done = func(repo string) error {
		dir, err := staging(repo)
		if err != nil {
			return err
		}
		return os.RemoveAll(dir)
	}
	return fetch, done
}

// SyncThroughRelay is Sync from upstream in hardened mode: the relay service
// fetches into staging, and the bare repo imports from there.
func SyncThroughRelay(socket, bareDir, repo string) (SeedResult, error) {
	dir, err := RelayFetch(socket, repo)
	if err != nil {
		return SeedResult{}, err
	}
	res, err := seedFromUpstream(bareDir, dir, "", dir)
	return res, errors.Join(err, RelayFetchDone(socket, repo))
}

// CommentCredentialStore holds the optional comment-only token hardened repos
// use for PR comments: <Root>/<repo>/comment-credential, 0640, readable by
// the dashboard by design. It can comment, not push.
type CommentCredentialStore struct{ Root string }

func (s CommentCredentialStore) path(repo string) (string, error) {
	if !safeRepoName(repo) {
		return "", fmt.Errorf("gateway: invalid repo name %q", repo)
	}
	return filepath.Join(s.Root, repo, "comment-credential"), nil
}

func (s CommentCredentialStore) Save(repo, cred string) error {
	p, err := s.path(repo)
	if err != nil {
		return err
	}
	cred = strings.TrimSpace(cred)
	if cred == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.WriteFile(p, []byte(cred), 0o640); err != nil {
		return err
	}
	return os.Chmod(p, 0o640)
}

func (s CommentCredentialStore) Load(repo string) (string, error) {
	p, err := s.path(repo)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}
