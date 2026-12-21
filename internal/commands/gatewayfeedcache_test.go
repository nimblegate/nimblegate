// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFeedFingerprint(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "r")
	if err := os.MkdirAll(filepath.Join(repo, "pr-comment-state"), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(repo, "audit.log")
	_ = os.WriteFile(log, []byte("{}\n"), 0o644)
	a := feedFingerprint(root, "repo=r")
	if feedFingerprint(root, "repo=r") != a {
		t.Fatal("unchanged files must give the same fingerprint")
	}
	if feedFingerprint(root, "repo=x") == a {
		t.Fatal("another query must give another fingerprint")
	}
	f, _ := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString("{}\n")
	_ = f.Close()
	b := feedFingerprint(root, "repo=r")
	if b == a {
		t.Fatal("a new audit record must change the fingerprint")
	}
	_ = os.WriteFile(filepath.Join(repo, "pr-comment-state", "7.json"), []byte("{}"), 0o644)
	if feedFingerprint(root, "repo=r") == b {
		t.Fatal("a new PR loop state must change the fingerprint")
	}
}

func TestFeedRenderCache(t *testing.T) {
	var c feedRenderCache
	now := time.Now()
	if _, ok := c.get("k", now); ok {
		t.Fatal("empty cache hit")
	}
	c.put("k", []byte("body"), now)
	if b, ok := c.get("k", now.Add(5*time.Second)); !ok || string(b) != "body" {
		t.Fatal("want a hit for the same key")
	}
	if _, ok := c.get("other", now); ok {
		t.Fatal("another key must miss")
	}
	if _, ok := c.get("k", now.Add(feedCacheTTL)); ok {
		t.Fatal("an entry past the TTL must miss")
	}
}
