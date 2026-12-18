// SPDX-License-Identifier: AGPL-3.0-only

package commands

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nimblegate/internal/gateway"
)

func TestFeedExportHandler_CSVDownload(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "r")
	_ = os.MkdirAll(repo, 0o755)
	_ = os.WriteFile(filepath.Join(repo, "audit.log"),
		[]byte(`{"time":"2026-06-01T00:00:00Z","repo":"r","accept":true}`+"\n"), 0o600)

	req := httptest.NewRequest(http.MethodGet, "/feed/export?format=csv", nil)
	rec := httptest.NewRecorder()
	feedExportHandler(root)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("missing attachment disposition: %q", cd)
	}
	if !strings.HasPrefix(rec.Body.String(), "time,repo,refs,accept") {
		t.Fatalf("unexpected csv body: %q", rec.Body.String())
	}
}

func TestFeedExportHandler_BadFormat400(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/feed/export?format=xml", nil)
	rec := httptest.NewRecorder()
	feedExportHandler(t.TempDir())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
}

func TestFeedExportLinks_carryActiveFilter(t *testing.T) {
	render := func(f gateway.Filter) string {
		var buf bytes.Buffer
		if err := gwTmpl.ExecuteTemplate(&buf, "content", gwPageData{ViewModel: gateway.ViewModel{Filter: f}}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	if b := render(gateway.Filter{}); !strings.Contains(b, `href="/feed/export?format=csv"`) {
		t.Errorf("unfiltered link must export everything:\n%s", b)
	}
	b := render(gateway.Filter{Repo: "my repo", RejectsOnly: true, Last100: true, Before: time.Now()})
	for _, want := range []string{`href="/feed/export?format=jsonl&repo=my&#43;repo&rejects=1"`, `href="/feed/export?format=csv&repo=my&#43;repo&rejects=1"`} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %s in:\n%s", want, b)
		}
	}
	if strings.Contains(b, "/feed/export?format=csv&repo=my&#43;repo&rejects=1&") {
		t.Error("before and last100 must stay out of the export (full matching set)")
	}
}

func TestFeedExportHandler_honoursFilter(t *testing.T) {
	root := t.TempDir()
	for repo, lines := range map[string]string{
		"a": `{"time":"2026-06-01T00:00:00Z","repo":"a","accept":true}` + "\n" + `{"time":"2026-06-02T00:00:00Z","repo":"a","accept":false}` + "\n",
		"b": `{"time":"2026-06-01T00:00:00Z","repo":"b","accept":false}` + "\n",
	} {
		_ = os.MkdirAll(filepath.Join(root, repo), 0o755)
		_ = os.WriteFile(filepath.Join(root, repo, "audit.log"), []byte(lines), 0o600)
	}
	rec := httptest.NewRecorder()
	feedExportHandler(root)(rec, httptest.NewRequest(http.MethodGet, "/feed/export?format=jsonl&repo=a&rejects=1", nil))
	if got := strings.Count(strings.TrimSpace(rec.Body.String()), "\n") + 1; got != 1 || !strings.Contains(rec.Body.String(), `"repo":"a"`) || !strings.Contains(rec.Body.String(), `"accept":false`) {
		t.Errorf("want only repo a's reject, got:\n%s", rec.Body.String())
	}
}
