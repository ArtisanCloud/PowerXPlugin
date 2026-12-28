//go:build linux || darwin

package buildjob

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testJob(t *testing.T) Job {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	return Job{Project: "com.example.fixture", Purpose: "home-backend", ID: strings.Repeat("a", 64), Path: filepath.Join(root, "job."+strings.Repeat("a", 64))}
}

func TestResourceIndependent(t *testing.T) {
	t.Setenv("XDOCKER_JOB_ID", "")
	t.Setenv("XDOCKER_RESOURCE_CLI", "")
	j := testJob(t)
	// Exercise the receipt format in isolation, without requesting a second grant.
	if err := j.create(1); err != nil {
		t.Fatal(err)
	}
	if err := j.RecordSource(strings.Repeat("f", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Environment(nil); err != nil {
		t.Fatal(err)
	}
	r, err := j.read()
	if err != nil || r.Resource != "" || r.Cache != "" || r.Scheduled != "" {
		t.Fatal(err)
	}
}

func TestResourceRegistrationAndRetry(t *testing.T) {
	if os.Getenv("XDOCKER_JOB_ID") == "" {
		t.Skip("XDOCKER_JOB_ID")
	}
	good := os.Getenv("XDOCKER_RESOURCE_CLI")
	j := testJob(t)
	t.Setenv("XDOCKER_RESOURCE_CLI", "")
	if !errors.Is(j.Create(1), ErrRegistration) || !errors.Is(j.Remove(), ErrRegistration) {
		t.Fatal("pending_create")
	}
	t.Setenv("XDOCKER_RESOURCE_CLI", good)
	if err := j.RetryRegistration(); err != nil {
		t.Fatal(err)
	}
	r, err := j.read()
	if err != nil || r.Resource == "" || r.Source != "" || r.Cache != "" {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "bad")
	if err = os.WriteFile(other, []byte("#!/bin/sh\necho invalid\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDOCKER_RESOURCE_CLI", other)
	if !errors.Is(j.RecordSource(strings.Repeat("b", 64)), ErrRegistration) || !errors.Is(j.Remove(), ErrRegistration) {
		t.Fatal("pending_source")
	}
	t.Setenv("XDOCKER_RESOURCE_CLI", good)
	if err = j.RetryRegistration(); err != nil {
		t.Fatal(err)
	}
	env, err := j.DockerEnvironment([]string{"GOCACHE=/untrusted"})
	if err != nil || strings.Contains(strings.Join(env, "\n"), "GOCACHE=") {
		t.Fatal(err)
	}
	now, err := j.read()
	if err != nil || now.Resource != r.Resource || now.Cache != "" || now.Source != strings.Repeat("b", 64) {
		t.Fatal(err)
	}
	t.Setenv("XDOCKER_RESOURCE_CLI", other)
	if _, err = j.Environment(nil); !errors.Is(err, ErrRegistration) {
		t.Fatal(err)
	}
	if !errors.Is(j.Remove(), ErrRegistration) {
		t.Fatal("pending_cache")
	}
	t.Setenv("XDOCKER_RESOURCE_CLI", good)
	if err = j.RetryRegistration(); err != nil {
		t.Fatal(err)
	}
	now, err = j.read()
	if err != nil || now.Cache == "" || now.Cache == now.Resource || now.Pending != "" {
		t.Fatal(err)
	}
	if err = j.Remove(); err != nil {
		t.Fatal(err)
	}
}

func TestResourceCompleteAfterPhysicalRemoval(t *testing.T) {
	if os.Getenv("XDOCKER_JOB_ID") == "" {
		t.Skip("XDOCKER_JOB_ID")
	}
	for _, mode := range []string{"rejected", "lost", "foreign"} {
		t.Run(mode, func(t *testing.T) {
			j := testJob(t)
			if err := j.Create(1); err != nil {
				t.Fatal(err)
			}
			root := filepath.Dir(j.Path)
			tr, err := j.Trace(root, "")
			if err != nil {
				t.Fatal(err)
			}
			if !errors.Is(tr.receipt.complete(), ErrCompletion) {
				t.Fatal("premature_ack")
			}
			cli := filepath.Join(root, "mock")
			script := `#!/bin/sh
set -eu
cd "$(dirname "$0")"
test "$1" = complete-job
test "$2" = "` + tr.Resource + `"
test ! -e "` + filepath.Base(j.Path) + `"
echo "$2" >> calls
if test -f reject; then exit 125; fi
if test "$(wc -l < calls)" -eq 1; then exit 1; fi
printf '{"version":1,"action":"complete-job","job_id":"%s","resource_id":"%s"}\n' "$XDOCKER_JOB_ID" "$2"
`
			if err = os.WriteFile(cli, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDOCKER_RESOURCE_CLI", cli)
			if mode == "rejected" {
				if err = os.WriteFile(filepath.Join(root, "reject"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "foreign" {
				t.Setenv("XDOCKER_JOB_ID", "")
			}
			cleanErr := j.Remove()
			pending := mode != "lost"
			if pending != errors.Is(cleanErr, ErrCompletion) || !pending && cleanErr != nil {
				t.Fatal(cleanErr)
			}
			if err = tr.Finish("interrupted", cleanErr); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(tr.dir, tr.Execution+".json"))
			var saved Trace
			if err != nil || json.Unmarshal(data, &saved) != nil || saved.CleanupPending || saved.CompletionPending != pending || saved.Resource != tr.Resource {
				t.Fatal("pending_receipt", err)
			}
			if err = j.Remove(); err != nil {
				t.Fatal(err)
			}
			calls, err := os.ReadFile(filepath.Join(root, "calls"))
			want := map[string]int{"lost": 2, "rejected": 1, "foreign": 0}[mode]
			if err != nil && !(mode == "foreign" && errors.Is(err, os.ErrNotExist)) || string(calls) != strings.Repeat(tr.Resource+"\n", want) {
				t.Fatal("complete_calls", err)
			}
		})
	}
}

func TestResourceBusyDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux")
	}
	j := testJob(t)
	if err := j.Create(1); err != nil {
		t.Fatal(err)
	}
	reader := exec.Command("cat")
	reader.Dir = j.Path
	in, err := reader.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = reader.Start(); err != nil {
		t.Fatal(err)
	}
	called := 0
	busy := j.RemoveAfter(func() error { called++; return nil })
	in.Close()
	if err = reader.Wait(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(busy, ErrBusy) || called != 0 {
		t.Fatal("busy_job", busy)
	}
	if _, err = j.read(); err != nil {
		t.Fatal(err)
	}
	if err = j.RemoveAfter(func() error { called++; return nil }); err != nil || called != 1 {
		t.Fatal("idle_job", err)
	}
}
