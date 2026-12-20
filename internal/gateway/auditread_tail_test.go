// SPDX-License-Identifier: AGPL-3.0-only

package gateway

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tailLines must return exactly what reading the whole file would: the last n
// non-blank lines, whole, across chunk boundaries and long lines.
func TestTailLines(t *testing.T) {
	var all []string
	var sb strings.Builder
	for i := 0; i < 400; i++ {
		l := fmt.Sprintf("line-%03d-%s", i, strings.Repeat("x", (i*977)%9000))
		if i == 123 {
			l += strings.Repeat("y", 200*1024) // longer than one read chunk
		}
		all = append(all, l)
		sb.WriteString(l + "\n")
		if i%50 == 0 {
			sb.WriteString("\n   \n") // blank lines are skipped
		}
	}
	for _, trailing := range []bool{true, false} {
		content := sb.String()
		if !trailing {
			content = strings.TrimSuffix(content, "\n")
		}
		p := filepath.Join(t.TempDir(), "audit.log")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, n := range []int{1, 2, 7, 64, 277, 399, 400, 1000} {
			got, err := tailLines(p, n)
			if err != nil {
				t.Fatal(err)
			}
			want := all
			if len(want) > n {
				want = want[len(want)-n:]
			}
			if len(got) != len(want) {
				t.Fatalf("n=%d trailing=%v: got %d lines want %d", n, trailing, len(got), len(want))
			}
			for i := range want {
				if string(got[i]) != want[i] {
					t.Fatalf("n=%d trailing=%v: line %d differs", n, trailing, i)
				}
			}
		}
	}
	empty := filepath.Join(t.TempDir(), "empty.log")
	_ = os.WriteFile(empty, nil, 0o644)
	if got, err := tailLines(empty, 5); err != nil || len(got) != 0 {
		t.Fatalf("empty file: %v %v", got, err)
	}
}
