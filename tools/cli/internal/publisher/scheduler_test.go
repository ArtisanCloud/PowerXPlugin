//go:build linux || darwin

package publisher

import (
	"context"
	"testing"

	"github.com/powerx-plugin/cli/internal/buildjob"
)

func TestPublisherWorkstationRejectsInvalidPolicy(t *testing.T) {
	_, e, p := buildFixture(t)
	t.Setenv("PX_PLUGIN_SCHEDULER", "invalid")
	b := runFixture(t, e, p)
	if b.Stage != "failed" || b.Error == nil || b.Error.Code != SchedulingFailed || b.Process != nil || b.Artifact != nil {
		t.Fatalf("unexpected scheduled build: %+v", b)
	}
	if err := RunWorker(context.Background(), e.root, b.BuildID); err == nil || AsError(err).Code != SchedulingFailed {
		t.Fatal(err)
	}
}

func TestPublisherScheduledWorkerOwnsWorkspace(t *testing.T) {
	_, e, p := buildFixture(t)
	release, err := e.state.lockFile("worker.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := e.StartBuild(context.Background(), p.ReleasePlanID); err == nil || AsError(err).Code != BuildBusy {
		t.Fatal(err)
	}
}

func TestPublisherWorkerRequiresQueuedBuildAndParent(t *testing.T) {
	if !buildjob.Admitted() {
		t.Skip("XDOCKER_JOB_ID")
	}
	_, e, p := buildFixture(t)
	err := RunWorker(context.Background(), e.root, p.ReleasePlanID)
	if err == nil || AsError(err).Code != BuildBusy {
		t.Fatal(err)
	}
}
