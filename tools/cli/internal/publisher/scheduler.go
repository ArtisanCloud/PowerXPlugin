//go:build linux || darwin

package publisher

import (
	"context"
	"errors"

	"github.com/powerx-plugin/cli/internal/buildjob"
)

const SchedulingFailed = "PUBLISHER_BUILD_SCHEDULE_FAILED"

func (e *Engine) dispatch(ctx context.Context, b *Build, p Plan) error {
	need, err := buildjob.NeedsSchedule()
	if err != nil {
		return failure(SchedulingFailed, err)
	}
	if !need {
		ctx, stop := context.WithTimeout(ctx, BuildTimeout)
		defer stop()
		return e.executeBuild(ctx, b, p)
	}
	// The parent owns build.lock through queuing and the entire worker lifetime.
	runErr := buildjob.Schedule(ctx, b.PluginID, "pack", nil, "publisher", "worker", e.root, b.BuildID)
	latest, err := e.GetBuild(b.BuildID)
	if err != nil {
		return err
	}
	*b = latest
	if active(b.Stage) {
		return failure(SchedulingFailed, runErr)
	}
	if b.Stage != "ready" {
		if b.Error != nil {
			return b.Error
		}
		return failure(BuildFailed, runErr)
	}
	if runErr != nil {
		return failure(SchedulingFailed, runErr)
	}
	return nil
}

// RunWorker only consumes an existing queued record. No build inputs are
// accepted from the scheduler beyond the pinned workspace and build ID.
func RunWorker(ctx context.Context, root, id string) error {
	if !buildjob.Admitted() || !canonicalUUID(id) {
		return failure(SchedulingFailed, buildjob.ErrSchedule)
	}
	e, err := Open(root)
	if err != nil {
		return err
	}
	defer e.Close()
	release, err := e.state.lockFile("worker.lock")
	if err != nil {
		return err
	}
	defer release()
	if unlock, err := e.state.lockFile("build.lock"); err == nil {
		unlock()
		return failure(BuildBusy, nil)
	} else if AsError(err).Code != Conflict {
		return err
	}
	b, err := e.GetBuild(id)
	if err != nil || b.Stage != "queued" {
		return failure(BuildBusy, err)
	}
	p, err := e.Get(b.ReleasePlanID)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, BuildTimeout)
	defer stop()
	err = e.executeBuild(ctx, &b, p)
	if err != nil && (active(b.Stage) || b.Stage == "ready") {
		b.PID = 0
		b.Artifact = nil
		b.Stage = "failed"
		b.Error = AsError(err)
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			b.Stage = "cancelled"
			b.Error = failure(BuildCancelled, nil)
		}
		if saveErr := e.saveBuild(&b, true); saveErr != nil {
			return saveErr
		}
	}
	return err
}
