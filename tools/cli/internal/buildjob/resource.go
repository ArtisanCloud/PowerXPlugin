//go:build linux || darwin

package buildjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

var ErrCompletion = errors.New("BUILD_COMPLETION_PENDING")
var ErrRegistration = errors.New("BUILD_RESOURCE_PENDING")
var ErrRejected = errors.New("BUILD_RESOURCE_REJECTED")

// The node supplies an executable path, never a shell command or credentials.
// Do not forward application secrets, print command output or parse stderr.
func resourceCommand(ctx context.Context, cli string, args []string, input, output any) error {
	if !filepath.IsAbs(cli) || filepath.Clean(cli) != cli {
		return ErrRegistration
	}
	real, err := filepath.EvalSymlinks(cli)
	if err != nil || real != cli {
		return ErrRegistration
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, args...)
	cmd.WaitDelay = time.Second
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8"}
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil || len(data) > 65536 {
			return ErrRegistration
		}
		cmd.Stdin = bytes.NewReader(data)
	} else {
		cmd.Env = append(cmd.Env, "XDOCKER_JOB_ID="+os.Getenv("XDOCKER_JOB_ID"))
	}
	var buf bytes.Buffer
	cmd.Stdout = limitedOutput{&buf}
	if err = cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 125 {
			return ErrRejected
		}
		return ErrRegistration
	}
	if json.Unmarshal(buf.Bytes(), output) != nil {
		return ErrRegistration
	}
	return nil
}

type limitedOutput struct{ buf *bytes.Buffer }

func (o limitedOutput) Write(p []byte) (int, error) {
	if len(p) > 1<<20-o.buf.Len() {
		return 0, ErrRegistration
	}
	return o.buf.Write(p)
}

func Artifact(ctx context.Context, client string, in, out any) error {
	cli := os.Getenv("XDOCKER_RESOURCE_CLI")
	if cli == "" {
		w, err := settings()
		if err != nil {
			return ErrRegistration
		}
		cli = w.Resource
	}
	return resourceCommand(ctx, cli, []string{"artifact", "--client", client}, in, out)
}

type resourceReply struct {
	Version  int    `json:"version"`
	Action   string `json:"action"`
	Job      string `json:"job_id"`
	Resource string `json:"resource_id"`
}

func (r receipt) complete() error {
	if r.Resource == "" {
		return nil
	}
	// Only the original live scheduler job may confirm its own removal.
	if !keyPattern.MatchString(r.Resource) || !keyPattern.MatchString(r.Scheduled) || r.Scheduled != os.Getenv("XDOCKER_JOB_ID") {
		return ErrCompletion
	}
	if need, err := NeedsSchedule(); err != nil || need {
		return ErrCompletion
	}
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := os.Lstat(r.Path); !errors.Is(err, os.ErrNotExist) {
			return ErrCompletion
		}
		var reply resourceReply
		err := resourceCommand(context.Background(), os.Getenv("XDOCKER_RESOURCE_CLI"), []string{"complete-job", r.Resource}, nil, &reply)
		if errors.Is(err, ErrRejected) {
			break
		}
		if err == nil {
			if reply.Version == 1 && reply.Action == "complete-job" && reply.Job == r.Scheduled && reply.Resource == r.Resource {
				return nil
			}
			break
		}
	}
	return ErrCompletion
}

func (j Job) register(r receipt, kind, path string) error {
	if r.Scheduled == "" {
		if os.Getenv("XDOCKER_JOB_ID") != "" || r.Pending != "" {
			return ErrRegistration
		}
		return nil
	}
	if r.Scheduled != os.Getenv("XDOCKER_JOB_ID") || !keyPattern.MatchString(r.Scheduled) || r.Pending != "" && r.Pending != kind {
		return ErrRegistration
	}
	if need, err := NeedsSchedule(); err != nil || need {
		return ErrRegistration
	}
	// Write intent first. An interrupted or rejected registration must not
	// trigger ordinary cleanup or be adopted by another scheduled task.
	r.Pending = kind
	if err := j.write(r); err != nil {
		return ErrRegistration
	}
	var reply resourceReply
	cli := os.Getenv("XDOCKER_RESOURCE_CLI")
	args := []string{"register", kind, path}
	err := resourceCommand(context.Background(), cli, args, nil, &reply)
	// A lost response can be retried idempotently only in the same job
	// and against the same, still pinned, directory and marker.
	if errors.Is(err, ErrRegistration) && cli != "" {
		if current, readErr := j.read(); readErr != nil || current != r {
			return ErrRegistration
		}
		reply = resourceReply{}
		err = resourceCommand(context.Background(), cli, args, nil, &reply)
	}
	if err != nil || reply.Version != 1 || reply.Action != "register" || reply.Job != r.Scheduled || !keyPattern.MatchString(reply.Resource) {
		return ErrRegistration
	}
	dest := &r.Resource
	if kind == "cache" {
		dest = &r.Cache
	}
	if *dest != "" && *dest != reply.Resource {
		return ErrRegistration
	}
	current, err := j.read()
	if err != nil || current != r {
		return ErrRegistration
	}
	*dest = reply.Resource
	r.Pending = ""
	if j.write(r) != nil {
		return ErrRegistration
	}
	return nil
}

func (j Job) useCache(path string) error {
	r, err := j.read()
	if err != nil {
		return err
	}
	if r.Pending == "" && r.Cache != "" && r.Scheduled == os.Getenv("XDOCKER_JOB_ID") {
		return nil
	}
	return j.register(r, "cache", path)
}

// Retry only within the original execution chain. Never impersonate an old task.
func (j Job) RetryRegistration() error {
	r, err := j.read()
	if err != nil {
		return err
	}
	switch r.Pending {
	case "job":
		return j.register(r, "job", j.Path)
	case "cache":
		cache, err := GoCache()
		if err != nil {
			return err
		}
		return j.register(r, "cache", cache)
	case "":
		return nil
	default:
		return ErrUnsafe
	}
}
