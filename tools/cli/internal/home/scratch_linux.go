package home

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Only the component's own slot is eligible. Never enumerate .build-* or take
// a path from a marker. A different registration gets a different slot.
func (p *project) buildDir(name, token string) string {
	return filepath.Join(p.state, ".stage-"+name+"-"+digest([]byte(p.id+"\x00"+name+"\x00"+token)))
}

// Bind the marker to this directory, not just its name. A copy from another
// registration, a replaced directory or a symlink must not authorize removal.
func buildOwner(dir string) (string, error) {
	if err := privateDir(dir, false); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("RUNTIME_STATE")
	}
	st := info.Sys().(*syscall.Stat_t)
	return digest([]byte(fmt.Sprintf("%s\x00%d:%d", dir, st.Dev, st.Ino))), nil
}

func createBuildDir(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	owner, err := buildOwner(dir)
	if err == nil {
		err = writeAtomic(filepath.Join(dir, ".owner"), []byte(owner))
	}
	if err != nil {
		// Before the marker is durable, no build files have been written.
		_ = os.Remove(dir)
	}
	return err
}

// The CLI already owns the plugin lock. The additional lock belongs to the
// compiler as well, so a surviving child of a killed CLI cannot lose its files.
func lockBuildDir(dir string) (*os.File, error) {
	if err := privateDir(dir, false); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("RUNTIME_BUSY")
	}
	return f, nil
}

func removeBuildDir(dir string) error {
	if _, err := os.Lstat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	lease, err := lockBuildDir(dir)
	if err != nil {
		return err
	}
	defer lease.Close()
	marker := filepath.Join(dir, ".owner")
	owner, err := buildOwner(dir)
	if err != nil || !localFile(marker) {
		return errors.New("RUNTIME_STATE")
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != owner {
		return errors.New("RUNTIME_STATE")
	}
	// Unexpected top-level content is not scratch data. Leave the complete
	// directory untouched for inspection, including the ownership proof.
	entries, err := lease.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, item := range entries {
		switch item.Name() {
		case ".owner":
		case "source", "tmp", "artifact":
			if !item.IsDir() {
				return errors.New("RUNTIME_STATE")
			}
		default:
			return errors.New("RUNTIME_STATE")
		}
	}
	// Keep the ownership proof until all large files have been removed.
	for _, part := range []string{"source", "tmp", "artifact"} {
		if err := os.RemoveAll(filepath.Join(dir, part)); err != nil {
			return err
		}
	}
	if err := os.Remove(marker); err != nil {
		return err
	}
	return os.Remove(dir)
}
