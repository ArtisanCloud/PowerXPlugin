//go:build linux || darwin

package buildjob

import (
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScopeMustMatch(t *testing.T) {
	id := strings.Repeat("a", 32)
	scope := "0::/user.slice/xdockerwork.slice/xdjob-" + id + ".scope\n"
	if !inScope(id, scope) || inScope("bad", scope) || inScope(strings.Repeat("1", 32), scope) || inScope(id, scope[:len(scope)-2]) {
		t.Fatal("scope")
	}
}
func TestDistinctExecutionsSameSlot(t *testing.T) {
	j, err := New("test", "home-backend", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	if err = os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = j.Create(1); err != nil {
			t.Fatal(err)
		}
		defer j.Remove()
		tr, err := j.Trace(state, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = j.Remove(); err != nil {
			t.Fatal(err)
		}
		if err = tr.Finish("succeeded", false); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(state, "executions"))
	if err != nil || len(entries) != 2 {
		t.Fatal(err, len(entries))
	}
}
