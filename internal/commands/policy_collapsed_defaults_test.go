// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestPolicyPage_newLinterButtonAbsent confirms the cross-tab CTA was
// removed. Operators on the Frames tab manage frames; linter authoring
// lives on the Custom linters tab. Mixing CTAs across tabs was confusing.
func TestPolicyPage_newLinterButtonAbsent(t *testing.T) {
	root := t.TempDir()
	vm := buildPolicyView(root, "demo", nil)
	rec := httptest.NewRecorder()
	renderPolicyPage(rec, vm, policyPageOpts{
		AllowEdits: true,
		Repos:      []string{"demo"},
	})
	body := rec.Body.String()
	if strings.Contains(body, "+ New linter") {
		t.Error("Quick-start row should not surface + New linter CTA (lives on Custom linters tab)")
	}
}
