package home

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The control file lives outside the read-only mount. A pending switch is
// durable before current changes. Current and previous remain the last known
// good pair until both probes pass.
type registration struct {
	GuardVersion int              `json:"guard_version,omitempty"`
	Target       string           `json:"target,omitempty"`
	Proposed     string           `json:"proposed_profile_sha256,omitempty"`
	Schema       int              `json:"schema"`
	Plugin       string           `json:"plugin_id"`
	Root         string           `json:"root"`
	Host         string           `json:"host"`
	Config       string           `json:"profile_sha256"`
	Token        string           `json:"token"`
	Guards       string           `json:"guard_sha256"`
	Components   map[string]*slot `json:"components"`
}

type slot struct {
	Image     string   `json:"image"`
	Private   string   `json:"private_sha256"`
	Container string   `json:"container"`
	Current   *release `json:"current,omitempty"`
	Previous  *release `json:"previous,omitempty"`
	Pending   *release `json:"pending,omitempty"`
	Retired   *release `json:"retired,omitempty"`
}

func privateDir(path string, create bool) error {
	if create {
		if e := os.MkdirAll(path, 0700); e != nil {
			return e
		}
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return errors.New("RUNTIME_STATE")
	}
	f, e := os.Stat(path)
	if e != nil || !f.IsDir() || f.Mode().Perm()&0077 != 0 || f.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("RUNTIME_STATE")
	}
	return nil
}

func (p *project) lock(create, read bool) (*os.File, error) {
	if !create {
		if _, err := os.Stat(p.state); errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("RUNTIME_NOT_REGISTERED")
		}
	}
	if e := privateDir(p.state, create); e != nil {
		return nil, e
	}
	// Directory flock is shared by all components, including concurrent init calls.
	f, err := os.Open(p.state)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_EX
	if read {
		mode = syscall.LOCK_SH
	}
	if syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("RUNTIME_BUSY")
	}
	return f, nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func writeAtomic(path string, data []byte) error {
	return writeAtomicMode(path, data, 0600)
}
func writeAtomicMode(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".writing-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(mode.Perm()); e != nil {
		f.Close()
		return e
	}
	_, e = f.Write(data)
	if e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	return syncDir(dir)
}
func (p *project) save(state *registration) error {
	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(p.state, "registration.json"), append(b, '\n'))
}

func (p *project) read() (*registration, error) { return p.readRegistration(false) }
func (p *project) registrationBytes() ([]byte, error) {
	file := filepath.Join(p.state, "registration.json")
	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("RUNTIME_NOT_REGISTERED")
	}
	if !localFile(file) {
		return nil, errors.New("RUNTIME_STATE")
	}
	return os.ReadFile(file)
}

func (p *project) readRegistration(configuring bool) (*registration, error) {
	data, err := p.registrationBytes()
	if err != nil {
		return nil, err
	}
	return p.decodeRegistration(data, configuring)
}

func (p *project) decodeRegistration(data []byte, configuring bool) (*registration, error) {
	var st registration
	if json.Unmarshal(data, &st) != nil || st.Schema != 1 || (st.GuardVersion != 0 && st.GuardVersion != 2) || !hashID.MatchString(st.Guards) || !hashID.MatchString(st.Token) || !hashID.MatchString(st.Config) {
		return nil, errors.New("RUNTIME_VALIDATION_FAILED")
	}
	if st.Target == "" {
		st.Target = legacyTarget
	}
	if st.Target != p.target || st.Plugin != p.id || st.Root != p.root || st.Host != p.Host || len(st.Components) != len(p.Components) {
		return nil, errors.New("RUNTIME_CONFIG_DRIFT")
	}
	if st.Proposed != "" && (!configuring || !hashID.MatchString(st.Proposed)) {
		return nil, errors.New("RUNTIME_CONFIG_PENDING")
	}
	if st.Config != p.configSHA && (!configuring || st.Proposed != p.configSHA) {
		return nil, errors.New("RUNTIME_CONFIG_DRIFT")
	}
	for name := range p.Components {
		s := st.Components[name]
		if s == nil || !hashID.MatchString(s.Private) || !strings.HasPrefix(s.Image, "sha256:") || !hashID.MatchString(strings.TrimPrefix(s.Image, "sha256:")) || (s.Container != "" && !hashID.MatchString(s.Container)) || (s.Current != nil && s.Container == "") || (s.Previous != nil && s.Current == nil) {
			return nil, errors.New("RUNTIME_STATE")
		}
		if s.Pending != nil && s.Current != nil && s.Current.SHA == s.Pending.SHA {
			return nil, errors.New("RUNTIME_STATE")
		}
		for _, rel := range []*release{s.Current, s.Previous, s.Pending, s.Retired} {
			if rel != nil && (!hashID.MatchString(rel.SHA) || !hashID.MatchString(rel.Source) || rel.Version == "") {
				return nil, errors.New("RUNTIME_STATE")
			}
		}
	}
	return &st, nil
}

func (p *project) mount(name string) string    { return filepath.Join(p.state, name, "code") }
func (p *project) versions(name string) string { return filepath.Join(p.mount(name), "versions") }
func (p *project) versionPath(name string, rel *release) string {
	return filepath.Join(p.versions(name), rel.SHA)
}

func (p *project) link(name string, rel *release) error {
	dir := p.mount(name)
	path := filepath.Join(dir, "current")
	if rel == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		temp := filepath.Join(dir, ".next")
		if fi, e := os.Lstat(temp); e == nil {
			if fi.Mode()&os.ModeSymlink == 0 {
				return errors.New("RUNTIME_STATE")
			}
			if e = os.Remove(temp); e != nil {
				return e
			}
		}
		if err := os.Symlink("versions/"+rel.SHA, temp); err != nil {
			return err
		}
		defer os.Remove(temp)
		if e := os.Rename(temp, path); e != nil {
			return e
		}
	}
	return syncDir(dir)
}

func (p *project) verify(name string, rel *release, current bool) error {
	if e := privateDir(p.versions(name), false); e != nil {
		return e
	}
	if rel == nil {
		return errors.New("RUNTIME_NO_ROLLBACK")
	}
	if current {
		target, err := os.Readlink(filepath.Join(p.mount(name), "current"))
		if err != nil || target != "versions/"+rel.SHA {
			return errors.New("RUNTIME_CONFIG_DRIFT")
		}
	}
	path := p.versionPath(name, rel)
	if e := privateDir(path, false); e != nil {
		return errors.New("RUNTIME_INTEGRITY")
	}
	id, _, e := treeDigest(path)
	if e != nil || id != rel.SHA {
		return errors.New("RUNTIME_INTEGRITY")
	}
	return nil
}

// Only a verified, displaced release recorded by this registration is removed.
// Leave unrelated directories, prior versions and protected releases intact.
func (p *project) cleanup(name string, st *registration) error {
	s := st.Components[name]
	old := s.Retired
	if old == nil {
		return nil
	}
	for _, rel := range []*release{s.Current, s.Previous, s.Pending} {
		if rel != nil && old.SHA == rel.SHA {
			return errors.New("RUNTIME_STATE")
		}
	}
	path := p.versionPath(name, old)
	if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		if e = p.verify(name, old, false); e != nil {
			return e
		}
		if _, e = os.Lstat(filepath.Join(p.state, name, "keep-"+old.SHA)); errors.Is(e, os.ErrNotExist) {
			// Only this branch has proved ownership and the absence of a pin.
			// A missing directory during later recovery never implies removal.
			observer, err := p.observer(name)
			if err != nil {
				return err
			}
			var proof string
			ev := event{Action: "removed", Release: old.SHA, Source: old.Source}
			if observer != nil {
				proof, err = observer.enqueue(ev)
				if err != nil {
					return err
				}
			}
			if e = os.RemoveAll(path); e != nil {
				return e
			}
			if proof != "" {
				if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) || syncDir(p.versions(name)) != nil {
					return errReport
				}
				now := time.Now().UTC()
				ev.Confirmed = &now
				if err = ev.save(proof); err != nil {
					return err
				}
			}
		} else if e != nil {
			return e
		}
	}
	s.Retired = nil
	return p.save(st)
}
