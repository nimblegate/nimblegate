// SPDX-License-Identifier: AGPL-3.0-only

package upstream

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestClassifyGitHubHTTP_keepsMessageAndNeededPermissions(t *testing.T) {
	h := http.Header{}
	h.Set("X-Accepted-GitHub-Permissions", "issues=write; pull_requests=write")
	err := classifyGitHubHTTP(403, h, []byte(`{"message":"Resource not accessible by personal access token","documentation_url":"x"}`))
	if !errors.Is(err, ErrPermanent) {
		t.Fatalf("not permanent: %v", err)
	}
	want := "HTTP 403: Resource not accessible by personal access token (needs: issues=write; pull_requests=write)"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to contain %q", err, want)
	}
	if err := classifyGitHubHTTP(404, http.Header{}, []byte("not json")); err.Error() != "upstream: permanent error: HTTP 404" {
		t.Errorf("no-detail err = %q", err)
	}
}

func TestClassifyHTTP_giteaMessage(t *testing.T) {
	err := classifyHTTP(403, []byte(`{"message":"token does not have at least one of required scope(s): [write:issue]","url":"u"}`))
	if !strings.Contains(err.Error(), "HTTP 403: token does not have at least one of required scope(s): [write:issue]") {
		t.Errorf("err = %q", err)
	}
}

func TestErrDetail_flattensAndCaps(t *testing.T) {
	got := errDetail([]byte(`{"message":"line one\nline\ttwo\u0007 `+strings.Repeat("x", 300)+`"}`), "")
	if strings.ContainsAny(got, "\n\t\a") || !strings.HasPrefix(got, ": line one line two ") || !strings.HasSuffix(got, "...") || len([]rune(got)) > maxErrDetail+10 {
		t.Errorf("detail = %q", got)
	}
}

func TestIsStatus_ignoresCodesInUpstreamText(t *testing.T) {
	err := classifyHTTP(403, []byte(`{"message":"upstream said HTTP 404 somewhere"}`))
	if isStatus(err, 404) || !isStatus(err, 403) {
		t.Errorf("isStatus misread %q", err)
	}
}
