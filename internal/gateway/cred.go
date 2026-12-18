// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CredentialStore holds the upstream push credential per repo. Never logged
// or surfaced to the dev.
type CredentialStore interface {
	Load(repo string) (string, error) // "" means no credential (e.g. file:// upstream)
	Save(repo, cred string) error
}

// FileCredentialStore stores the credential at <Root>/<repo>/credential (0640:
// the relay user reads it through the shared gateway group).
type FileCredentialStore struct{ Root string }

func (s FileCredentialStore) file(repo string) string {
	return filepath.Join(s.Root, repo, "credential")
}

func (s FileCredentialStore) Save(repo, cred string) error {
	if !safeRepoName(repo) {
		return fmt.Errorf("gateway: invalid repo name %q", repo)
	}
	if err := os.MkdirAll(filepath.Dir(s.file(repo)), 0o755); err != nil {
		return err
	}
	// Write and rename rather than rewrite in place: a hardened token is the
	// relay user's 0600 file, which the dashboard cannot open but may replace
	// when switching the repo back to standard.
	f, err := os.CreateTemp(filepath.Dir(s.file(repo)), ".credential-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if err := f.Chmod(0o640); err != nil {
		return errors.Join(err, f.Close(), os.Remove(tmp))
	}
	if _, err := f.WriteString(cred); err != nil {
		return errors.Join(err, f.Close(), os.Remove(tmp))
	}
	if err := f.Close(); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	if err := os.Rename(tmp, s.file(repo)); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

func (s FileCredentialStore) Load(repo string) (string, error) {
	if !safeRepoName(repo) {
		return "", fmt.Errorf("gateway: invalid repo name %q", repo)
	}
	b, err := os.ReadFile(s.file(repo))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}
