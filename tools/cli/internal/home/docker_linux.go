package home

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	fwmanifest "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/manifest"
)

const (
	privateMount = "/run/px-config"
)

// A remote Docker context would make bind paths and port checks ambiguous.
// Always address the local socket and never forward the caller's context.
func docker(ctx context.Context, args ...string) (string, error) {
	if os.Geteuid() == 0 {
		return "", errors.New("RUNTIME_HOST")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", append([]string{"--host", "unix:///var/run/docker.sock"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	data, e := cmd.Output()
	if e != nil {
		return "", errors.New("RUNTIME_DOCKER")
	}
	return strings.TrimSpace(string(data)), nil
}

func (p *project) daemon(ctx context.Context) error {
	name, e := p.docker(ctx, "info", "--format", "{{.Name}}")
	if e != nil {
		return e
	}
	if name != p.Host {
		return errors.New("RUNTIME_HOST")
	}
	return nil
}

func (p *project) pinnedImage(ctx context.Context, image string) (string, error) {
	id, e := p.docker(ctx, "image", "inspect", "--format", `{{if not (index .Config "Volumes")}}{{.Id}}{{end}}`, image)
	if e != nil || !strings.HasPrefix(id, "sha256:") || !hashID.MatchString(id[7:]) {
		return "", errors.New("RUNTIME_IMAGE")
	}
	return id, nil
}

func (p *project) labelPrefix() string {
	if p.target == legacyTarget {
		return "io.powerx.home."
	}
	return "io.powerx.runtime."
}
func (p *project) name(name string) string    { return "px-" + p.target + "-" + p.id + "-" + name }
func userID() string                          { return fmt.Sprintf("%d:%d", os.Geteuid(), os.Getegid()) }
func (p *project) private(name string) string { return filepath.Join(p.state, "private", name) }
func (p *project) runtimeArgs(name string) []string {
	entry := p.Components[name].entry
	if name == admin {
		return []string{"node", entry}
	}
	return []string{mountPoint + "/current/" + entry}
}

func (p *project) privateInputs(name string) (string, error) {
	c := p.Components[name]
	combined := ""
	if c.EnvFile {
		path := p.private(name) + ".env"
		info, e := os.Stat(path)
		if e != nil || !localFile(path) || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return "", errors.New("RUNTIME_PRIVATE")
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return "", errors.New("RUNTIME_PRIVATE")
		}
		env := map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, value, ok := strings.Cut(line, "=")
			if _, exists := env[key]; !ok || exists || key == "" || strings.TrimSpace(key) != key {
				return "", errors.New("RUNTIME_PRIVATE")
			}
			switch strings.ToUpper(key) {
			case "POWERX_PLUGIN_REGISTRATION_MODE", "POWERX_PROXY", "PORT", "NITRO_PORT", "NITRO_HOST", "POWERX_BIND_ADDR":
				return "", errors.New("RUNTIME_PRIVATE")
			case "DEPLOYMENT_ENV", "APP_ENV", "POWERX_ENV":
				if v := strings.ToLower(strings.Trim(value, " \t\"'")); v == "prod" || v == "production" {
					return "", errors.New("RUNTIME_PRIVATE")
				}
			}
			env[key] = value
		}
		if fwmanifest.ValidatePluginEnvironment(p.id, func(k string) string { return env[k] }) != nil {
			return "", errors.New("RUNTIME_PRIVATE")
		}
		combined += digest(data)
	}
	if c.ConfigDir {
		path := p.private(name)
		if privateDir(path, false) != nil {
			return "", errors.New("RUNTIME_PRIVATE")
		}
		hash, _, e := treeDigest(path)
		if e != nil {
			return "", errors.New("RUNTIME_PRIVATE")
		}
		combined += hash
	}
	return digest([]byte(combined)), nil
}

func (p *project) create(ctx context.Context, name string, st *registration) (string, error) {
	c := p.Components[name]
	args := []string{"container", "create", "--pull=never", "--name", p.name(name),
		"--label", p.labelPrefix() + "plugin=" + p.id, "--label", p.labelPrefix() + "component=" + name,
		"--label", p.labelPrefix() + "token=" + st.Token, "--user", userID(),
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only",
		"--tmpfs", "/tmp:rw,nosuid,nodev,size=128m", "--restart=no", "--no-healthcheck",
		"--log-driver", "local", "--log-opt", "max-size=10m", "--log-opt", "max-file=2",
		"--mount", "type=bind,src=" + p.mount(name) + ",dst=" + mountPoint + ",readonly",
		"--workdir", mountPoint + "/current",
		"--publish", fmt.Sprintf("127.0.0.1:%d:%d", c.Port, c.ContainerPort)}
	if c.EnvFile {
		args = append(args, "--env-file", p.private(name)+".env")
	}
	if c.ConfigDir {
		args = append(args, "--mount", "type=bind,src="+p.private(name)+",dst="+privateMount+",readonly")
	}
	port := strconv.Itoa(c.ContainerPort)
	args = append(args, "--env", "PORT="+port)
	if name == admin {
		args = append(args, "--env", "NITRO_HOST=0.0.0.0", "--env", "NITRO_PORT="+port)
	} else {
		args = append(args, "--env", "POWERX_BIND_ADDR=:"+port)
	}
	entry := p.runtimeArgs(name)
	args = append(args, "--entrypoint", entry[0], st.Components[name].Image)
	id, e := p.docker(ctx, append(args, entry[1:]...)...)
	if e != nil || !hashID.MatchString(id) {
		return "", errors.New("RUNTIME_CREATE")
	}
	return id, nil
}

type containerInfo struct {
	ID, Name, Image, Path string
	Args                  []string
	State                 struct {
		Running   bool
		PID       int
		StartedAt string
	}
	Config struct {
		Labels           map[string]string
		User, WorkingDir string
	}
	HostConfig struct {
		ReadonlyRootfs bool
		PortBindings   map[string][]struct{ HostIP, HostPort string }
	}
	Mounts []struct {
		Source, Destination, Type string
		RW                        bool
	}
}

// A name or label alone never authorizes a restart.
func (p *project) owned(info *containerInfo, name string, st *registration) bool {
	s, c := st.Components[name], p.Components[name]
	labels := info.Config.Labels
	if !hashID.MatchString(info.ID) || s.Container != "" && s.Container != info.ID || info.Name != "/"+p.name(name) || info.Image != s.Image ||
		labels[p.labelPrefix()+"plugin"] != p.id || labels[p.labelPrefix()+"component"] != name || labels[p.labelPrefix()+"token"] != st.Token ||
		info.Config.User != userID() || info.Config.WorkingDir != mountPoint+"/current" || !info.HostConfig.ReadonlyRootfs {
		return false
	}
	if strings.Join(append([]string{info.Path}, info.Args...), "\x00") != strings.Join(p.runtimeArgs(name), "\x00") {
		return false
	}
	ports := info.HostConfig.PortBindings
	bindings := ports[fmt.Sprintf("%d/tcp", c.ContainerPort)]
	if len(ports) != 1 || len(bindings) != 1 || bindings[0].HostIP != "127.0.0.1" || bindings[0].HostPort != strconv.Itoa(c.Port) {
		return false
	}
	wanted := map[string]string{mountPoint: p.mount(name)}
	if c.ConfigDir {
		wanted[privateMount] = p.private(name)
	}
	for _, m := range info.Mounts {
		if m.Type != "bind" || m.RW || wanted[m.Destination] != m.Source || m.Source == "" {
			return false
		}
		delete(wanted, m.Destination)
	}
	return len(wanted) == 0
}

func (p *project) inspect(ctx context.Context, name string, st *registration) (*containerInfo, error) {
	id := st.Components[name].Container
	if id == "" {
		id = p.name(name)
	}
	raw, e := p.docker(ctx, "container", "inspect", "--format", "{{json .}}", id)
	var info containerInfo
	if e != nil || json.Unmarshal([]byte(raw), &info) != nil || !p.owned(&info, name, st) {
		return nil, errors.New("RUNTIME_OWNERSHIP")
	}
	return &info, nil
}

func (p *project) vacant(ctx context.Context, name string) (bool, error) {
	names, e := p.docker(ctx, "container", "ls", "--all", "--format", "{{.Names}}")
	if e != nil {
		return false, e
	}
	for _, existing := range strings.Split(names, "\n") {
		if existing == p.name(name) {
			return false, nil
		}
	}
	return true, nil
}
