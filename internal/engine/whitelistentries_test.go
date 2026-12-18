// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nimblegate/internal/whitelist"
)

func TestWhitelistSkippedResults(t *testing.T) {
	if r := WhitelistSkippedResults(nil); r != nil {
		t.Errorf("no whitelist: want nil, got %+v", r)
	}
	path := filepath.Join(t.TempDir(), "whitelist.toml")
	body := "[[entry]]\nframe = \"app-correctness/gone\"\nreason = \"x\"\n\n[[entry]]\nframe = \"security/known\"\nreason = \"y\"\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	wl, err := whitelist.Load(path, map[string]bool{"security/known": true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r := WhitelistSkippedResults(wl)
	if len(r) != 1 || r[0].FrameID != WhitelistEntriesID || r[0].Outcome != OutcomeWarn || !strings.Contains(r[0].Reason, "app-correctness/gone") || strings.Contains(r[0].Reason, "security/known") {
		t.Errorf("results = %+v", r)
	}
}
