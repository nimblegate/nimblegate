// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// feedCacheTTL bounds how long a rendered feed is reused even when none of
// the files it is built from changed: a source the fingerprint does not list
// can then be at most this stale.
const feedCacheTTL = 60 * time.Second

// feedRenderCache keeps the last rendered live feed. The page polls every few
// seconds; rebuilding it reads every repo's audit log and notification files,
// which on a gateway with many repos cost minutes of CPU an hour while a
// browser tab stayed open.
type feedRenderCache struct {
	mu   sync.Mutex
	key  string
	at   time.Time
	body []byte
}

func (c *feedRenderCache) get(key string, now time.Time) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == key && now.Sub(c.at) < feedCacheTTL {
		return c.body, true
	}
	return nil, false
}

func (c *feedRenderCache) put(key string, body []byte, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.body, c.at = key, body, now
}

// feedFiles are the per-repo files the feed is built from: decisions,
// notification queue, deadletter and outcomes, and the repo's config.
var feedFiles = []string{"audit.log", "pr-comment-queue.jsonl", "pr-comment-deadletter.jsonl", "pr-comment-outcomes.jsonl", "gateway.toml"}

// feedFingerprint changes whenever a file the feed reads changes size or
// modification time, or the query differs.
func feedFingerprint(policyRoot, query string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", query)
	stat := func(p string) {
		if fi, err := os.Stat(p); err == nil {
			fmt.Fprintf(h, "%s\x00%d\x00%d\x00", p, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	stat(filepath.Join(policyRoot, "gateway.toml"))
	dirs, _ := filepath.Glob(filepath.Join(policyRoot, "*"))
	for _, d := range dirs {
		for _, name := range feedFiles {
			stat(filepath.Join(d, name))
		}
		state := filepath.Join(d, "pr-comment-state")
		stat(state)
		if entries, err := os.ReadDir(state); err == nil {
			for _, e := range entries {
				stat(filepath.Join(state, e.Name()))
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
