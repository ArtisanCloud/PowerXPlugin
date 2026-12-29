package home

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"github.com/powerx-plugin/cli/internal/buildjob"
)

func execute(ctx context.Context, req request) (result, error) {
	res := result{Action: req.action, Target: req.target, Profile: targetFile(req.target)}
	p, e := resolveTarget(req.entry, req.target)
	if e != nil {
		return res, e
	}
	if req.action == "sync" {
		res.Plugin = p.id
		if err := p.syncNow(ctx, req.component); err != nil {
			return res, err
		}
		res.Message = "report_sent"
		return res, nil
	}
	if req.action == "update" || req.create {
		need, err := buildjob.NeedsSchedule()
		if err != nil {
			return res, errors.New("RUNTIME_SCHEDULE")
		}
		if need {
			args := []string{"dev", "runtime", req.action, "--target", p.target, "--entry", p.root}
			if req.component != "" {
				args = append(args, req.component)
			}
			if req.create {
				args = append(args, "--create")
			}
			err = buildjob.Schedule(ctx, p.id, "build", os.Stdout, args...)
			// The outer process waits for the scope, not just the component lock.
			reportErr := p.flushReports(ctx, req.component)
			if err != nil {
				return res, errors.New("RUNTIME_SCHEDULE")
			}
			return res, reportErr
		}
	}
	res, e = p.apply(ctx, req, res)
	if (req.action == "rollback" || req.action == "start" || req.action == "update") && os.Getenv("XDOCKER_JOB_ID") == "" {
		if err := p.flushReports(ctx, req.component); e == nil {
			e = err
		}
	}
	return res, e
}

func (p *project) apply(ctx context.Context, req request, res result) (result, error) {
	var e error
	res.Plugin = p.id
	init := req.action == "init"
	if _, e := os.Lstat(filepath.Join(p.root, p.profileFile())); errors.Is(e, os.ErrNotExist) {
		if !init {
			return res, errors.New("RUNTIME_NOT_REGISTERED")
		}
		if e = p.scaffold(); e != nil {
			return res, e
		}
		res.Message = "review"
		return res, nil
	}
	if e = p.load(); e != nil {
		return res, e
	}
	if req.component != "" && p.Components[req.component] == nil {
		return res, errors.New("RUNTIME_COMPONENT")
	}
	if req.action == "rollback" && req.component == "" && len(p.Components) != 1 {
		return res, errors.New("RUNTIME_USAGE")
	}
	lock, e := p.lock(init, req.action == "status" || req.mode == "--check")
	if e != nil {
		return res, e
	}
	defer lock.Close()
	if req.action == "migration" {
		return p.reviewMigration(ctx, req, res)
	}
	state, e := p.readRegistration(req.action == "configure")
	fresh := init && e != nil && e.Error() == "RUNTIME_NOT_REGISTERED"
	if e != nil && !fresh {
		return res, e
	}
	if e = p.daemon(ctx); e != nil {
		return res, e
	}
	if req.action == "configure" {
		return p.configure(ctx, req, state, res)
	}
	if fresh {
		if state, e = p.register(ctx); e != nil {
			return res, e
		}
		res.Message = "registered"
	}
	res.Components = make(map[string]*report)
	var failure error
	for _, name := range []string{backend, admin} {
		if p.Components[name] == nil || req.component != "" && req.component != name {
			continue
		}
		s := state.Components[name]
		r := &report{Port: p.Components[name].Port, Image: s.Image}
		res.Components[name] = r
		changing := req.action == "update" || req.action == "rollback" || req.action == "start"
		if changing {
			if _, err := p.client(name); err != nil {
				return res, err
			}
		}
		err := p.run(ctx, req, name, state, r)
		if changing && s.Current != nil && s.Pending == nil && s.Retired == nil {
			if reportErr := p.requestSync(name); err == nil && reportErr != nil {
				err = reportErr
			}
		}
		r.Container, r.Current, r.Previous, r.Pending = s.Container, s.Current, s.Previous, s.Pending
		if err != nil {
			r.Status = err.Error()
			if Text("en", r.Status) == "" {
				r.Status = "RUNTIME_IO"
			}
			if failure == nil {
				failure = err
			}
			if req.action != "status" {
				break
			}
		}
	}
	return res, failure
}

func (p *project) register(ctx context.Context) (*registration, error) {
	token := make([]byte, 32)
	if _, e := rand.Read(token); e != nil {
		return nil, e
	}
	guards, e := p.guards()
	if e != nil {
		return nil, errors.New("RUNTIME_VALIDATION_FAILED")
	}
	st := &registration{Schema: 1, GuardVersion: 2, Target: p.target, Root: p.root, Plugin: p.id, Host: p.Host,
		Guards: guards, Token: digest(token), Config: p.configSHA, Components: map[string]*slot{}}
	if e = privateDir(filepath.Join(p.state, "private"), true); e != nil {
		return nil, e
	}
	for _, name := range []string{backend, admin} {
		c := p.Components[name]
		if c == nil {
			continue
		}
		if e = p.space(c.BuildMiB); e != nil {
			return nil, e
		}
		if empty, e := p.vacant(ctx, name); e != nil {
			return nil, e
		} else if !empty {
			return nil, errors.New("RUNTIME_OWNERSHIP")
		}
		image, e := p.pinnedImage(ctx, c.Image)
		if e != nil {
			return nil, e
		}
		private, e := p.privateInputs(name)
		if e != nil {
			return nil, e
		}
		st.Components[name] = &slot{Image: image, Private: private}
		if e = privateDir(p.versions(name), true); e != nil {
			return nil, e
		}
		if entries, e := os.ReadDir(p.versions(name)); e != nil || len(entries) > 0 {
			return nil, errors.New("RUNTIME_STATE")
		}
	}
	if err := p.save(st); err != nil {
		return nil, err
	}
	return st, nil
}

func (p *project) validateInputs(name string, st *registration) error {
	if err := privateDir(p.versions(name), false); err != nil {
		return err
	}
	private, err := p.privateInputs(name)
	if err != nil {
		return err
	}
	if private != st.Components[name].Private {
		return errors.New("RUNTIME_CONFIG_DRIFT")
	}
	return nil
}
func (p *project) run(ctx context.Context, req request, name string, st *registration, r *report) error {
	action := req.action
	s := st.Components[name]
	if e := p.validateInputs(name, st); e != nil {
		return e
	}
	if s.Pending != nil {
		if action == "init" || action == "status" {
			return errors.New("RUNTIME_PENDING")
		}
		// Service recovery takes priority over removing scratch files.
		err := p.recover(name, st, r)
		if s.Pending == nil {
			if cleanupErr := p.cleanupBuild(name, st.Token); cleanupErr != nil {
				return cleanupErr
			}
		}
		return err
	}
	if action != "status" && action != "init" {
		// Reclaim a prior interrupted build before checking the free-space budget.
		if err := p.cleanupBuild(name, st.Token); err != nil {
			return err
		}
	}
	if s.Current == nil {
		if s.Container != "" {
			return errors.New("RUNTIME_STATE")
		}
		if _, e := os.Lstat(filepath.Join(p.mount(name), "current")); !errors.Is(e, os.ErrNotExist) {
			return errors.New("RUNTIME_CONFIG_DRIFT")
		}
		empty, e := p.vacant(ctx, name)
		if e != nil {
			return e
		}
		if !empty {
			return errors.New("RUNTIME_OWNERSHIP")
		}
		switch action {
		case "init", "status":
			r.Status = "registered"
			return p.validateSource(st)
		case "start":
			if !req.create {
				return errors.New("RUNTIME_CREATE_REQUIRED")
			}
		default:
			return errors.New("RUNTIME_NOT_STARTED")
		}
	} else {
		if e := p.verify(name, s.Current, true); e != nil {
			return e
		}
		info, e := p.inspect(ctx, name, st)
		if e != nil {
			return e
		}
		if action == "init" || action == "status" || action == "start" {
			if action == "start" && !info.State.Running {
				if e = p.validateSource(st); e != nil {
					return e
				}
				if e = p.space(0); e != nil {
					return e
				}
				if e = p.launch(ctx, name, st, r); e != nil {
					return e
				}
				r.Status = "started"
				return nil
			}
			if !info.State.Running {
				return errors.New("RUNTIME_STOPPED")
			}
			if e = p.check(ctx, name, st, r, false); e != nil {
				return e
			}
			r.Status = "running"
			if s.Previous != nil {
				if e = p.verify(name, s.Previous, false); e != nil {
					return e
				}
			}
			return p.validateSource(st)
		}
		if action == "update" {
			if e = p.check(ctx, name, st, r, false); e != nil {
				return e
			}
		}
	}
	if e := p.cleanup(name, st); e != nil {
		return e
	}
	if action == "rollback" {
		if e := p.verify(name, s.Previous, false); e != nil {
			return e
		}
		return p.activate(ctx, name, st, s.Previous, "", r)
	}
	if e := p.validateSource(st); e != nil {
		return e
	}
	if _, e := p.pinnedImage(ctx, s.Image); e != nil {
		return e
	}
	return p.build(ctx, name, st.Token, func(candidate *release, staged string) error {
		if s.Current != nil && candidate.SHA == s.Current.SHA {
			r.Status = "unchanged"
			if s.Current.Source != candidate.Source {
				s.Current = candidate
				if err := p.save(st); err != nil {
					return err
				}
			}
			if e := p.verify(name, s.Current, true); e != nil {
				return e
			}
			return p.check(ctx, name, st, r, false)
		}
		return p.activate(ctx, name, st, candidate, staged, r)
	})
}
