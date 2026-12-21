//go:build linux || darwin

package buildjob

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

// The deterministic slot locates interrupted work. The execution ID never
// repeats and is the only variable part of the durable receipt filename.
type Trace struct {
	receipt
	BuildID           string     `json:"build_id,omitempty"`
	Status            string     `json:"status"`
	Commit            string     `json:"commit,omitempty"`
	Artifact          string     `json:"artifact_sha256,omitempty"`
	Estimated         uint64     `json:"estimated_bytes,omitempty"`
	Finished          *time.Time `json:"finished_at,omitempty"`
	CompletionPending bool       `json:"xdocker_completion_pending,omitempty"`
	CleanupPending    bool       `json:"cleanup_pending"`
	dir               string
}

func (j Job) Trace(state, build string) (*Trace, error) {
	r, err := j.read()
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(r.Execution)
	if err != nil || id.String() != r.Execution {
		return nil, ErrUnsafe
	}
	if _, err = private(state); err != nil {
		return nil, err
	}
	dir := filepath.Join(state, "executions")
	if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if _, err = private(dir); err != nil {
		return nil, err
	}
	t := &Trace{receipt: r, BuildID: build, Status: "running", CleanupPending: true, dir: dir}
	return t, t.Save()
}
func (t *Trace) Save() error {
	if _, err := private(t.dir); err != nil {
		return err
	}
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(t.dir, ".writing-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(t.dir, t.Execution+".json")); err != nil {
		return err
	}
	d, err := os.Open(t.dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Capture IDs registered after the initial trace before scratch disappears.
func (t *Trace) Refresh() error {
	r, err := t.Job.read()
	if err != nil || r.Execution != t.Execution || r.Identity != t.Identity {
		return ErrUnsafe
	}
	t.receipt = r
	return t.Save()
}
func (t *Trace) Finish(status string, cleanupErr error) error {
	t.CompletionPending = errors.Is(cleanupErr, ErrCompletion)
	pending := cleanupErr != nil && !t.CompletionPending
	at := time.Now().UTC()
	t.Status, t.CleanupPending, t.Finished = status, pending, &at
	return t.Save()
}

// Recover only the authenticated slot passed by the caller. Do not infer
// ownership or a removal path from the persistent record.
func (j Job) Recover(state, build string, check func() error) error {
	if _, err := os.Lstat(j.Path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := j.RetryRegistration(); err != nil {
		return err
	}
	var t *Trace
	err := j.RemoveAfter(func() error {
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
		var err error
		t, err = j.Trace(state, build)
		return err
	})
	if t != nil {
		return errors.Join(err, t.Finish("interrupted", err))
	}
	return err
}
