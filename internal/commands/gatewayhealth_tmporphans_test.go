// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"errors"
	"io/fs"
	"strings"
	"syscall"
	"testing"
	"time"

	"nimblegate/internal/gateway/maintenance"
)

// The 2026-12-28 case: a power cut left a scan folder whose directory blocks
// failed their checksum, the cleanup failed with "bad message" every cycle,
// and only a quiet line on Health said so.
func TestTmpOrphansFailure_namedAndCountedInHealthBadge(t *testing.T) {
	badMsg := &fs.PathError{Op: "openat", Path: "_scan-tmp/nimblegate-preview-1/tools", Err: syscall.EBADMSG}
	if got := tmpOrphansProblem(badMsg); !strings.Contains(got, "filesystem error") || !strings.Contains(got, "e2fsck") {
		t.Errorf("bad message not named a filesystem error: %q", got)
	}
	if got := tmpOrphansProblem(errors.New("permission denied")); got != "tmp orphans: permission denied" {
		t.Errorf("other error = %q", got)
	}

	root := t.TempDir()
	setMaintenanceStatusProvider(func() maintenance.Status { return maintenance.Status{} })
	t.Cleanup(func() { setMaintenanceStatusProvider(nil) })
	base := chromeHealthIssues(root)
	setMaintenanceStatusProvider(func() maintenance.Status {
		var st maintenance.Status
		st.LastTmpOrphans = maintenance.TmpOrphansResult{Err: badMsg, Took: time.Now()}
		return st
	})
	if got := chromeHealthIssues(root); got != base+1 {
		t.Errorf("Health badge = %d, want %d (failed cleanup counted)", got, base+1)
	}
}
