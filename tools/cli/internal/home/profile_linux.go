package home

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	fwmanifest "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/manifest"
	"github.com/powerx-plugin/cli/internal/manifest"
	"gopkg.in/yaml.v3"
)

// No Docker arguments or shell snippets from the installed-plugin runtime are
// inherited. The standalone profile is reviewed once and pinned by init.
type profile struct {
	MigrationSources []string              `yaml:"migration_sources,omitempty"`
	Framework        *localFramework       `yaml:"framework,omitempty"`
	Schema           int                   `yaml:"version"`
	Host             string                `yaml:"host"`
	Startup          string                `yaml:"startup"`
	Timeout          int                   `yaml:"timeout_seconds,omitempty"`
	Reserve          int                   `yaml:"reserve_mib,omitempty"`
	Components       map[string]*component `yaml:"components"`
}
type component struct {
	Image         string   `yaml:"image"`
	Port          int      `yaml:"port"`
	ContainerPort int      `yaml:"container_port"`
	Health        string   `yaml:"health,omitempty"`
	Readback      string   `yaml:"readback"`
	Expect        string   `yaml:"expect,omitempty"`
	Build         []string `yaml:"build,omitempty"`
	Resources     []string `yaml:"resources,omitempty"`
	BuildMiB      int      `yaml:"build_mib,omitempty"`
	EnvFile       bool     `yaml:"use_env_file,omitempty"`
	ConfigDir     bool     `yaml:"mount_config,omitempty"`
	entry         string
}

type project struct {
	root, state, id, version, configSHA, target string
	profile
	docker func(context.Context, ...string) (string, error)
	probe  func(context.Context, int, string, string) bool
}

func (p *project) profileFile() string { return targetFile(p.target) }

const mountPoint = "/opt/px-plugin"
const starter = `version: 1
host: ""
startup: review-required
components:
  backend:
    image: alpine:3.22
    port: 18091
    container_port: 8080
    readback: ""
  web-admin:
    image: node:22-alpine
    port: 18092
    container_port: 3000
    readback: ""
`

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func localFile(path string) bool {
	real, e := filepath.EvalSymlinks(path)
	if e != nil || real != path {
		return false
	}
	info, e := os.Stat(path)
	return e == nil && info.Mode().IsRegular()
}

func resolveTarget(entry, target string) (*project, error) {
	if !targetName.MatchString(target) {
		return nil, errors.New("RUNTIME_USAGE")
	}
	root, err := filepath.Abs(entry)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil || !localFile(filepath.Join(root, "plugin.yaml")) {
		return nil, errors.New("RUNTIME_MANIFEST")
	}
	doc, err := manifest.Load(root)
	if err != nil || fwmanifest.ValidatePluginEnvironment(doc.ID, os.Getenv) != nil {
		return nil, errors.New("RUNTIME_MANIFEST")
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		base, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		state = filepath.Join(base, ".local/state")
	}
	if !filepath.IsAbs(state) || strings.ContainsAny(state, ",\n\r:\"") {
		return nil, errors.New("RUNTIME_STATE")
	}
	dir := filepath.Join(state, "px-plugin/runtime", target, doc.ID)
	if target == legacyTarget {
		dir = filepath.Join(state, "px-plugin", target, doc.ID)
	}
	if inside(dir, root) || inside(root, dir) {
		return nil, errors.New("RUNTIME_STATE")
	}
	return &project{target: target, root: root, state: dir, id: doc.ID, version: doc.Version, docker: docker, probe: probe}, nil
}

func inside(base, name string) bool {
	rel, err := filepath.Rel(base, name)
	return err == nil && filepath.IsLocal(rel)
}

type manifestEntries struct {
	Backend  struct{ Entry, Health string }
	Frontend struct {
		Admin struct {
			Process struct {
				Entry  string
				Args   []string
				Health struct{ HTTP string }
			}
		}
	}
}

func (p *project) entries() (manifestEntries, error) {
	var spec manifestEntries
	b, err := os.ReadFile(filepath.Join(p.root, "plugin.yaml"))
	if err != nil || yaml.Unmarshal(b, &spec) != nil {
		return spec, errors.New("RUNTIME_MANIFEST")
	}
	return spec, nil
}
func (p *project) scaffold() error {
	spec, err := p.entries()
	if err != nil {
		return err
	}
	// Never invent an admin process for plugins serving static assets.
	header, components, _ := strings.Cut(starter, "  backend:")
	api, web, _ := strings.Cut(components, "  web-admin:")
	host, err := os.Hostname()
	if err != nil || host == "" {
		return errors.New("RUNTIME_HOST")
	}
	encoded, err := yaml.Marshal(host)
	if err != nil || bytes.Contains(bytes.TrimSpace(encoded), []byte("\n")) {
		return errors.New("RUNTIME_HOST")
	}
	header = strings.Replace(header, `host: ""`, "host: "+strings.TrimSpace(string(encoded)), 1)
	draft := header
	if strings.HasPrefix(strings.TrimPrefix(spec.Backend.Entry, "./"), "backend/bin/") {
		draft += "  backend:" + api
	}
	if spec.Frontend.Admin.Process.Entry == "node" && len(spec.Frontend.Admin.Process.Args) == 1 {
		draft += "  web-admin:" + web
	}
	if draft == header {
		return errors.New("RUNTIME_MANIFEST")
	}
	deploy := filepath.Join(p.root, "deploy")
	if err := os.MkdirAll(deploy, 0755); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(deploy)
	if err != nil || real != deploy {
		return errors.New("RUNTIME_CONFIG_INVALID")
	}
	f, err := os.OpenFile(filepath.Join(p.root, p.profileFile()), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(draft)
	return errors.Join(err, f.Close())
}

var imageRef = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.:@/_-]*$`)
var hashID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validPath(s string) bool {
	u, err := url.ParseRequestURI(s)
	return err == nil && u.Path == s && (path.Clean(s) == s || path.Clean(s)+"/" == s) && strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") && u.Host == "" && u.Scheme == "" && u.RawQuery == "" && u.Fragment == "" && !strings.ContainsAny(s, "?#\\\r\n")
}

func pathEqual(a, b string) bool { return path.Clean(a) == path.Clean(b) }

func (p *project) load() error {
	path := filepath.Join(p.root, p.profileFile())
	if !localFile(path) {
		return errors.New("RUNTIME_CONFIG_INVALID")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return p.decode(data)
}
func (p *project) decode(data []byte) error {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return errors.New("RUNTIME_HOST")
	}
	return p.decodeForHost(data, host)
}
func (p *project) decodeForHost(data []byte, host string) error {
	p.profile = profile{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if dec.Decode(&p.profile) != nil || dec.Decode(new(any)) != io.EOF || p.Schema != 1 || len(p.Components) == 0 {
		return errors.New("RUNTIME_CONFIG_INVALID")
	}
	if p.Startup != "code-only" {
		return errors.New("RUNTIME_MIGRATION_REVIEW_REQUIRED")
	}
	if p.Host != host || p.Host == "" {
		return errors.New("RUNTIME_HOST")
	}
	if p.Timeout == 0 {
		p.Timeout = 45
	}
	if p.Reserve == 0 {
		p.Reserve = 512
	}
	if p.Timeout < 2 || p.Timeout > 300 || p.Reserve < 128 || p.Reserve > 1<<30 {
		return errors.New("RUNTIME_CONFIG_INVALID")
	}
	// Only use the declared executable and probe paths, not plugin.yaml runtime.env.
	spec, err := p.entries()
	if err != nil {
		return err
	}
	ports := map[int]bool{}
	for name, c := range p.Components {
		if c == nil || !imageRef.MatchString(c.Image) || ports[c.Port] || c.Port < 1024 || c.Port > 65535 || c.ContainerPort < 1024 || c.ContainerPort > 65535 || !validPath(c.Readback) || len(c.Expect) > 4096 {
			return errors.New("RUNTIME_CONFIG_INVALID")
		}
		ports[c.Port] = true
		switch name {
		case backend:
			c.entry = strings.TrimPrefix(spec.Backend.Entry, "./")
			if c.entry == "backend/bin" || !strings.HasPrefix(c.entry, "backend/bin/") || filepath.Clean(c.entry) != c.entry || !filepath.IsLocal(c.entry) || forbidden(c.entry) {
				return errors.New("RUNTIME_MANIFEST")
			}
			if c.Health == "" {
				c.Health = spec.Backend.Health
			}
		case admin:
			proc := spec.Frontend.Admin.Process
			if proc.Entry != "node" || len(proc.Args) != 1 {
				return errors.New("RUNTIME_MANIFEST")
			}
			c.entry = strings.TrimPrefix(proc.Args[0], "./")
			if !strings.HasPrefix(c.entry, "web-admin/.output/") || filepath.Clean(c.entry) != c.entry || forbidden(c.entry) {
				return errors.New("RUNTIME_MANIFEST")
			}
			if c.Health == "" {
				c.Health = proc.Health.HTTP
			}
		default:
			return errors.New("RUNTIME_CONFIG_INVALID")
		}
		if c.BuildMiB == 0 {
			c.BuildMiB = 1024
		}
		if c.BuildMiB < 32 || c.BuildMiB > 1<<30 || !validPath(c.Health) || pathEqual(c.Readback, c.Health) {
			return errors.New("RUNTIME_CONFIG_INVALID")
		}
		if c.Build != nil && (len(c.Build) == 0 || c.Build[0] == "" || strings.Contains(c.Build[0], "/")) {
			return errors.New("RUNTIME_CONFIG_INVALID")
		}
		for _, r := range c.Resources {
			if !filepath.IsLocal(r) || filepath.Clean(r) != r || !strings.HasPrefix(r, name+"/") || forbidden(r) {
				return errors.New("RUNTIME_CONFIG_INVALID")
			}
		}
	}
	if err := p.validateFramework(); err != nil {
		return err
	}
	// Entry and effective probes come partly from plugin.yaml. Pin those too.
	for _, name := range []string{backend, admin} {
		if c := p.Components[name]; c != nil {
			data = append(data, []byte("\x00"+c.entry+"\x00"+c.Health)...)
		}
	}
	p.configSHA = digest(data)
	return nil
}
