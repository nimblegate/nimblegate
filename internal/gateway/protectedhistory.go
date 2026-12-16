// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"context"
	"errors"
	"os/exec"
)

// ProtectedRewriteID marks an update that drops commits from a protected
// branch (a forced push).
const ProtectedRewriteID = "gateway/protected-ref-rewrite"

// HistoryCheck is the ancestry verdict for one update to a protected ref.
type HistoryCheck struct {
	Rewritten bool  // the old tip is not in the new history
	Err       error // the check could not run
}

// checkProtectedHistory tests every update to a delete-protected ref (the
// same refs whose history the gate protects) for a rewrite: the old tip must
// be an ancestor of the new one. Creates and deletes have no old history to
// lose; deletes are Decide's protected-ref-delete case. The relay never
// forces, so an accepted rewrite would only leave the gate and the upstream
// diverged.
func checkProtectedHistory(ctx context.Context, gitDir string, p Policy, refs []RefUpdate) map[string]HistoryCheck {
	out := map[string]HistoryCheck{}
	for _, r := range refs {
		if r.IsDelete() || r.OldRev == zeroRev || !isDeleteProtected(p, r.Name) {
			continue
		}
		err := gitBareContext(ctx, gitDir, "merge-base", "--is-ancestor", "--end-of-options", r.OldRev, r.NewRev).Run()
		var exitErr *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &exitErr) && exitErr.ExitCode() == 1:
			out[r.Name] = HistoryCheck{Rewritten: true}
		default:
			out[r.Name] = HistoryCheck{Err: err}
		}
	}
	return out
}
