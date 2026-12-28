//go:build linux || darwin

package buildjob

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestWorkstationModes(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	read := func(key string) string { return env[key] }
	save := func(path string, v any) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(home, "work")
	cfg := filepath.Join(home, ".config/px-plugin/workstation.json")
	node := filepath.Join(home, ".config/xdocker/build-node.json")
	runner := filepath.Join(home, "tools", "scripts", "workstation-run.py")
	state := filepath.Join(home, "tools/data/native-admin/workstation")
	id := strings.Repeat("b", 32)
	groups := "0::/user.slice/xdockerwork.slice/xdjob-" + id + ".scope\n"
	t.Run("standalone", func(t *testing.T) {
		env["PX_PLUGIN_BUILD_ROOT"] = root
		env["PX_PLUGIN_GO_CACHE"] = home + "/custom-go"
		env["PX_PLUGIN_NPM_CACHE"] = home + "/custom-npm"
		w, e := loadWorkstation(home, read)
		if e != nil || w.Root != root || w.Go != env["PX_PLUGIN_GO_CACHE"] || w.NPM != env["PX_PLUGIN_NPM_CACHE"] {
			t.Fatal(e)
		}
		if need, e := admission(w, "", ""); need || e != nil {
			t.Fatal(e)
		}
		if _, e := admission(w, id, ""); !errors.Is(e, ErrSchedule) {
			t.Fatal(e)
		}
		env["PX_PLUGIN_BUILD_ROOT"] = "../workspace"
		if _, e = loadWorkstation(home, read); e == nil {
			t.Fatal("relative")
		}
		clear(env)
	})
	t.Run("explicit", func(t *testing.T) {
		save(cfg, map[string]string{"scheduler": "xdocker", "build_root": root, "runner": runner})
		w, e := loadWorkstation(home, read)
		if e != nil {
			t.Fatal(e)
		}
		if _, e := admission(w, "", ""); !errors.Is(e, ErrSchedule) {
			t.Fatal("missing runner", e)
		}
		save(runner, "fixture")
		if need, e := admission(w, "", ""); !need || e != nil {
			t.Fatal(e)
		}
		if need, e := admission(w, id, groups); need || e != nil {
			t.Fatal(e)
		}
		if _, e := admission(w, "", groups); !errors.Is(e, ErrSchedule) {
			t.Fatal(e)
		}
		if _, e := admission(w, strings.Repeat("c", 32), groups); !errors.Is(e, ErrSchedule) {
			t.Fatal(e)
		}
		env["PX_PLUGIN_SCHEDULER"] = "none"
		if _, e = loadWorkstation(home, read); !errors.Is(e, ErrSchedule) {
			t.Fatal(e)
		}
		clear(env)
		if err := os.Remove(cfg); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("registered", func(t *testing.T) {
		save(node, map[string]string{"runtime": root + "-{uid}", "state": state})
		env["HOME"] = "/tmp/alternate"
		env["XDG_CONFIG_HOME"] = "/tmp/alternate"
		w, e := loadWorkstation(home, read)
		if e != nil || w.Root != root+"-"+strconv.Itoa(os.Getuid()) || w.Runner != runner || w.State != state || w.Scheduler != "xdocker" {
			t.Fatal(w, e)
		}
		if need, e := admission(w, "", ""); !need || e != nil {
			t.Fatal(e)
		}
		env["PX_PLUGIN_SCHEDULER"] = "none"
		if _, e = loadWorkstation(home, read); !errors.Is(e, ErrSchedule) {
			t.Fatal(e)
		}
		clear(env)
		save(cfg, map[string]string{"scheduler": "none"})
		if _, e = loadWorkstation(home, read); !errors.Is(e, ErrSchedule) {
			t.Fatal(e)
		}
		save(cfg, map[string]string{"scheduler": "xdocker", "unknown": "a"})
		if _, e = loadWorkstation(home, read); !errors.Is(e, ErrSchedule) {
			t.Fatal(e)
		}
	})
}
