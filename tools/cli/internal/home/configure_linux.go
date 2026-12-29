package home

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
)

// Check the original registration, including mounts and rollback versions,
// before accepting a change to the development SDK selection only.
func (p *project) configure(ctx context.Context, req request, st *registration, res result) (result, error) {
	if !filepath.IsLocal(req.candidate) || filepath.Clean(req.candidate) != req.candidate || req.candidate == p.profileFile() {
		return res, errors.New("RUNTIME_CONFIG_INVALID")
	}
	candidate := filepath.Join(p.root, req.candidate)
	path := filepath.Join(p.root, p.profileFile())
	if !localFile(candidate) || !localFile(path) {
		return res, errors.New("RUNTIME_CONFIG_INVALID")
	}
	info, err := os.Stat(candidate)
	if err != nil || info.Size() > 1<<20 {
		return res, errors.New("RUNTIME_CONFIG_INVALID")
	}
	data, err := os.ReadFile(candidate)
	if err != nil {
		return res, err
	}
	next := *p
	if err = next.decode(bytes.Clone(data)); err != nil {
		return res, err
	}
	before, after := p.profile, next.profile
	before.Framework, after.Framework = nil, nil
	if !reflect.DeepEqual(before, after) {
		return res, errors.New("RUNTIME_CONFIG_SCOPE")
	}
	if st.Proposed != "" && st.Proposed != next.configSHA {
		return res, errors.New("RUNTIME_CONFIG_PENDING")
	}
	if err = p.validateSource(st); err != nil {
		return res, err
	}
	if err = p.validateRegisteredComponents(ctx, st); err != nil {
		return res, err
	}
	for name := range st.Components {
		if _, err = next.Framework.identity(ctx, name); err != nil {
			return res, err
		}
	}
	res.CurrentConfig, res.NextConfig = st.Config, next.configSHA
	res.Message = "config_checked"
	if req.mode == "--check" {
		return res, nil
	}
	if req.mode != "--apply" {
		return res, errors.New("RUNTIME_USAGE")
	}
	current := *p
	if err = current.load(); err != nil || current.configSHA != p.configSHA {
		return res, errors.New("RUNTIME_CONFIG_DRIFT")
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	// Write-ahead intent pins the only two valid hashes. On interruption,
	// replaying --apply with the same file safely finishes either half.
	if p.configSHA != next.configSHA {
		info, err = os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return res, errors.New("RUNTIME_CONFIG_INVALID")
		}
		st.Proposed = next.configSHA
		if err = p.save(st); err != nil {
			return res, err
		}
		if err = writeAtomicMode(path, data, info.Mode()); err != nil {
			return res, err
		}
	}
	if err = current.load(); err != nil || current.configSHA != next.configSHA {
		return res, errors.New("RUNTIME_CONFIG_DRIFT")
	}
	st.Config = next.configSHA
	st.Proposed = ""
	if err = p.save(st); err != nil {
		return res, err
	}
	*p = current
	res.Message = "config_applied"
	return res, nil
}

// Reconfiguration and migration review must not recover or clean up a switch.
func (p *project) validateRegisteredComponents(ctx context.Context, st *registration) error {
	for name, s := range st.Components {
		if s.Pending != nil || s.Retired != nil {
			return errors.New("RUNTIME_PENDING")
		}
		if err := p.validateInputs(name, st); err != nil {
			return err
		}
		if (s.Container == "") != (s.Current == nil) {
			return errors.New("RUNTIME_STATE")
		}
		if s.Container != "" {
			if _, err := p.inspect(ctx, name, st); err != nil {
				return err
			}
			if err := p.verify(name, s.Current, true); err != nil {
				return err
			}
			if s.Previous != nil {
				if err := p.verify(name, s.Previous, false); err != nil {
					return err
				}
			}
		} else if _, err := os.Lstat(filepath.Join(p.mount(name), "current")); !errors.Is(err, os.ErrNotExist) {
			return errors.New("RUNTIME_CONFIG_DRIFT")
		} else if empty, err := p.vacant(ctx, name); err != nil || !empty {
			return errors.New("RUNTIME_OWNERSHIP")
		}
	}
	return nil
}
