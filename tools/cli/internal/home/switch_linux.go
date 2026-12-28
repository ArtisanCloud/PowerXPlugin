package home

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

func (p *project) activate(ctx context.Context, name string, st *registration, candidate *release, staged string, r *report) error {
	s := st.Components[name]
	// Recheck after a potentially long build, before changing a running service.
	if e := p.validateInputs(name, st); e != nil {
		return e
	}
	fresh, err := resolveTarget(p.root, p.target)
	if err != nil || fresh.id != p.id || fresh.load() != nil || fresh.configSHA != st.Config {
		return errors.New("RUNTIME_CONFIG_DRIFT")
	}
	if staged != "" {
		if e := p.validateSource(st); e != nil {
			return e
		}
	}
	if err = p.space(0); err != nil {
		return err
	}
	dest := p.versionPath(name, candidate)
	_, statErr := os.Lstat(dest)
	publish := staged != "" && errors.Is(statErr, os.ErrNotExist)
	if !publish {
		if err = p.verify(name, candidate, false); err != nil {
			return err
		}
	}
	if s.Current != nil {
		if err = p.verify(name, s.Current, true); err != nil {
			return err
		}
		info, e := p.inspect(ctx, name, st)
		if e != nil {
			return e
		}
		if staged != "" && (!info.State.Running || info.State.StartedAt != r.StartedAt) {
			return errors.New("RUNTIME_CONFIG_DRIFT")
		}
	} else if empty, e := p.vacant(ctx, name); e != nil || !empty {
		return errors.New("RUNTIME_OWNERSHIP")
	}
	if e := ctx.Err(); e != nil {
		return e
	}

	s.Pending = candidate
	if e := p.save(st); e != nil {
		return e
	}
	if publish {
		err = os.Rename(staged, dest)
		if err == nil {
			err = syncDir(p.versions(name))
		}
		if err == nil {
			err = p.verify(name, candidate, false)
		}
	}
	if err == nil {
		err = p.link(name, candidate)
	}
	if err == nil && s.Current == nil {
		s.Container, err = p.create(ctx, name, st)
		if err == nil {
			err = p.save(st)
		}
	}
	if err == nil {
		err = p.launch(ctx, name, st, r)
	}
	if err == nil {
		err = p.verify(name, candidate, true)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		r.Cause = err.Error()
		if Text("en", r.Cause) == "" {
			r.Cause = "RUNTIME_IO"
		}
		return p.recover(name, st, r)
	}
	old := s.Previous
	if old != nil && old.SHA != candidate.SHA {
		s.Retired = old
	}
	s.Previous, s.Current, s.Pending = s.Current, candidate, nil
	if s.Previous == nil {
		r.Status = "started"
	} else if old != nil && candidate.SHA == old.SHA {
		r.Status = "restored"
	} else {
		r.Status = "updated"
	}
	if err = p.save(st); err != nil {
		return errors.New("RUNTIME_PENDING")
	}
	return p.cleanup(name, st)
}

// Recovery uses a bounded independent context even after SIGINT. A crash
// leaves the journal for the next mutating command. Status never recovers.
func (p *project) recover(name string, st *registration, r *report) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(p.Timeout+90)*time.Second)
	defer cancel()
	s := st.Components[name]
	path := filepath.Join(p.mount(name), "current")
	target, e := os.Readlink(path)
	old := ""
	if s.Current != nil {
		old = "versions/" + s.Current.SHA
	}
	if e != nil && (!errors.Is(e, os.ErrNotExist) || old != "") || target != old && target != "versions/"+s.Pending.SHA {
		return errors.New("RUNTIME_CONFIG_DRIFT")
	}
	if s.Current == nil {
		// The very first start has no old version. Remove only a container
		// matching this registration, even if create was interrupted before save.
		empty, e := p.vacant(ctx, name)
		if e != nil {
			return e
		}
		if !empty {
			info, e := p.inspect(ctx, name, st)
			if e != nil {
				return e
			}
			if _, e = p.docker(ctx, "container", "rm", "--force", info.ID); e != nil {
				return errors.New("RUNTIME_RECOVERY")
			}
		}
		if e = p.link(name, nil); e != nil {
			return e
		}
		s.Container = ""
		r.PID, r.Healthy, r.Readback, r.StartedAt = 0, false, false, ""
	} else {
		if err := p.verify(name, s.Current, false); err != nil {
			return err
		}
		if _, err := p.inspect(ctx, name, st); err != nil {
			return err
		}
		// The symlink may already point back to the old directory after a crash
		// between restoring the link and restarting the candidate process.
		if err := p.link(name, s.Current); err != nil {
			return err
		}
		if err := p.launch(ctx, name, st, r); err != nil {
			return errors.New("RUNTIME_RECOVERY")
		}
		if err := p.verify(name, s.Current, true); err != nil {
			return err
		}
		r.Recovered = true
	}
	if s.Previous == nil || s.Previous.SHA != s.Pending.SHA {
		s.Retired = s.Pending
	}
	s.Pending = nil
	if e = p.save(st); e != nil {
		return errors.New("RUNTIME_PENDING")
	}
	if e = p.cleanup(name, st); e != nil {
		return e
	}
	if s.Current == nil {
		return errors.New("RUNTIME_START_FAILED")
	}
	return errors.New("RUNTIME_RESTORED")
}
