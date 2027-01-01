package agentpanel

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

// Catalog comes from the trusted installation, not the browser. Each
// dependency is locked to this installation and a concrete version.
type Catalog struct {
	Installation string
	Skills       []Skill
}
type Skill struct {
	Installation string
	Source       Source
	Declaration  []byte
	Digest       string
	Queries      map[string]Query
	Actions      []Target
}
type Query struct {
	Installation string
	Version      string
	Permission   string
	ReadOnly     bool
	Columns      []string
}
type Target struct {
	Installation                              string
	Kind, Target, Action, Version, Permission string
	Args                                      map[string]Parameter
	Required                                  []string
}
type Parameter struct{ Type, Unit string }
type Publication struct {
	Manifest         Manifest
	Digest           string
	DependencyDigest string
	seal             string
	catalog          Catalog
	definitions      map[Source]ac.Manifest
}

func (c Catalog) lookup(src Source) *Skill {
	for i := range c.Skills {
		if c.Skills[i].Source == src {
			return &c.Skills[i]
		}
	}
	return nil
}
func (s Skill) target(a Action) *Target {
	for i, t := range s.Actions {
		if t.Kind == a.Kind && t.Action == a.Action && t.Target == a.Target {
			return &s.Actions[i]
		}
	}
	return nil
}
func validVersion(source Source, v string) bool {
	source.SkillVersion = v
	return validate("Source", source) == nil
}
func identifier(s string) bool { return ac.UUID(s) && s != "00000000-0000-0000-0000-000000000000" }

func (c Catalog) check() (map[Source]ac.Manifest, error) {
	result := map[Source]ac.Manifest{}
	if !identifier(c.Installation) {
		return nil, issue("", "installation")
	}
	for _, s := range c.Skills {
		if s.Installation != c.Installation {
			return nil, issue("", "installation")
		}
		if _, ok := result[s.Source]; ok {
			return nil, issue("", "duplicate")
		}
		if validate("Source", s.Source) != nil || !identifier(s.Source.DefinitionRevision) || DigestBytes(s.Declaration) != s.Digest {
			return nil, issue("", "revision")
		}
		var m ac.Manifest
		if json.Unmarshal(s.Declaration, &m) != nil || m.DefinitionRevision != s.Source.DefinitionRevision {
			return nil, issue("", "revision")
		}
		result[s.Source] = m
		for k, q := range s.Queries {
			if q.Installation != c.Installation {
				return nil, issue("", "installation")
			}
			if !validVersion(s.Source, q.Version) || q.Permission == "" || validate("Id", k) != nil {
				return nil, issue("", "query")
			}
		}
		keys := map[[3]string]bool{}
		for _, a := range s.Actions {
			id := [3]string{a.Kind, a.Target, a.Action}
			if keys[id] {
				return nil, issue("", "duplicate")
			}
			keys[id] = true
			if a.Installation != c.Installation {
				return nil, issue("", "installation")
			}
			if !validVersion(s.Source, a.Version) || a.Permission == "" {
				return nil, issue("", "target")
			}
		}
	}
	return result, nil
}

func definitions(m ac.Manifest) map[string]ac.Definition {
	d := make(map[string]ac.Definition, len(m.Slots))
	for _, v := range m.Slots {
		d[v.Key] = v
	}
	return d
}

// WidgetFor resolves only the closed v1 widget vocabulary.
func WidgetFor(d ac.Definition, w string) (string, bool) {
	if w == "readonly" {
		return w, true
	}
	var allowed []string
	switch d.Type {
	case "integer", "number":
		allowed = []string{"number"}
	case "boolean":
		allowed = []string{"switch"}
	case "string":
		if len(d.Options) > 0 {
			allowed = []string{"select", "radio"}
		} else {
			allowed = []string{"text", "textarea"}
		}
	default:
		return "", false
	}
	if w == "auto" {
		return allowed[0], true
	}
	return w, slices.Contains(allowed, w)
}
func claim(set map[string]bool, id, path string) error {
	if set[id] {
		return issue(path, "duplicate")
	}
	set[id] = true
	return nil
}

func checkPanel(p Panel, base string, skill *Skill, m ac.Manifest) error {
	if skill == nil {
		return issue(base+"/source", "revision")
	}
	if p.Scope == "run" && len(p.Actions) != 0 {
		return issue(base+"/actions", "snapshot")
	}
	fields := definitions(m)
	sections, binds, ids := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for j, g := range p.Sections {
		sp := fmt.Sprintf("%s/sections/%d", base, j)
		if err := claim(sections, g.ID, sp+"/id"); err != nil {
			return err
		}
		for k, f := range g.Fields {
			fp := fmt.Sprintf("%s/fields/%d", sp, k)
			if err := claim(binds, f.Bind, fp+"/bind"); err != nil {
				return err
			}
			d, ok := fields[f.Bind]
			if !ok {
				return issue(fp+"/bind", "binding")
			}
			if _, ok := WidgetFor(d, f.Widget); !ok {
				return issue(fp+"/widget", "widget")
			}
		}
	}
	for j, d := range p.Data {
		dp := fmt.Sprintf("%s/data/%d", base, j)
		if err := claim(ids, d.ID, dp+"/id"); err != nil {
			return err
		}
		q, ok := skill.Queries[d.Capability]
		if !ok || !q.ReadOnly {
			return issue(dp+"/capability", "query")
		}
		seen := map[string]bool{}
		for k, col := range d.Columns {
			cp := fmt.Sprintf("%s/columns/%d/key", dp, k)
			if err := claim(seen, col.Key, cp); err != nil {
				return err
			}
			if !slices.Contains(q.Columns, col.Key) {
				return issue(cp, "column")
			}
		}
	}
	for j, a := range p.Actions {
		ap := fmt.Sprintf("%s/actions/%d", base, j)
		if err := claim(ids, a.ID, ap+"/id"); err != nil {
			return err
		}
		t := skill.target(a)
		if t == nil {
			return issue(ap+"/target", "target")
		}
		args := map[string]bool{}
		for k, b := range a.Inputs {
			ip := fmt.Sprintf("%s/inputs/%d", ap, k)
			if err := claim(args, b.Arg, ip+"/arg"); err != nil {
				return err
			}
			d, ok := fields[b.Bind]
			arg, has := t.Args[b.Arg]
			if !ok || !has || !binds[b.Bind] || d.Type != arg.Type || d.Unit != arg.Unit {
				return issue(ip+"/bind", "mapping")
			}
		}
		for _, arg := range t.Required {
			if !args[arg] {
				return issue(ap+"/inputs", "mapping")
			}
		}
	}
	return nil
}

// Parse checks the signed bytes without canonicalizing them. The caller
// verifies the installation signature before passing its dependency catalog.
func Parse(raw []byte, c Catalog) (*Publication, error) {
	var m Manifest
	if err := Decode("Manifest", raw, &m); err != nil {
		return nil, err
	}
	pinned, err := json.Marshal(c)
	if err != nil {
		return nil, issue("", "catalog")
	}
	var copy Catalog
	if json.Unmarshal(pinned, &copy) != nil {
		return nil, issue("", "catalog")
	}
	defs, err := copy.check()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, p := range m.Panels {
		base := fmt.Sprintf("/panels/%d", i)
		if err = claim(seen, p.ID, base+"/id"); err != nil {
			return nil, err
		}
		if err = checkPanel(p, base, copy.lookup(p.Source), defs[p.Source]); err != nil {
			return nil, err
		}
	}
	p := &Publication{Manifest: m, Digest: DigestBytes(raw), DependencyDigest: DigestBytes(pinned), catalog: copy, definitions: defs}
	p.seal = p.fingerprint()
	return p, nil
}

// Import pins the publisher's agent key and guards immutable versions. A
// dependency change invalidates old views even when the manifest is unchanged.
func Import(key string, raw []byte, c Catalog, prior *Publication) (*Publication, error) {
	p, err := Parse(raw, c)
	if err != nil {
		return nil, err
	}
	if p.Manifest.AgentKey != key {
		return nil, issue("/agent_key", "agent")
	}
	if prior != nil {
		if !prior.intact() || prior.catalog.Installation != c.Installation || prior.Manifest.AgentKey != key {
			return nil, issue("/agent_key", "installation")
		}
		if prior.Manifest.Version == p.Manifest.Version && prior.Digest != p.Digest {
			return nil, issue("/version", "immutable")
		}
	}
	return p, nil
}

// Discover accepts a rooted, verified release filesystem. Missing declarations
// are distinct from unreadable or invalid declarations. Never follow links.
func Discover(root fs.FS, catalogs map[string]Catalog, previous map[string]*Publication) (map[string]*Publication, error) {
	out := map[string]*Publication{}
	top, err := fs.ReadDir(root, ".")
	if err != nil {
		return nil, err
	}
	for _, entry := range top {
		if entry.Name() != "agent-panels" {
			continue
		}
		if !entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			return nil, issue("", "path")
		}
		entries, err := fs.ReadDir(root, entry.Name())
		if err != nil {
			return nil, err
		}
		for _, f := range entries {
			key, ok := strings.CutSuffix(f.Name(), ".json")
			if !ok || !fs.ValidPath(f.Name()) || strings.Contains(f.Name(), "/") || validate("Id", key) != nil || !f.Type().IsRegular() {
				return nil, issue("", "path")
			}
			c, exists := catalogs[key]
			if !exists {
				return nil, issue("/agent_key", "agent")
			}
			if _, duplicate := out[key]; duplicate {
				return nil, issue("/agent_key", "duplicate")
			}
			file, err := root.Open(path.Join(entry.Name(), f.Name()))
			if err != nil {
				return nil, err
			}
			raw, err := io.ReadAll(io.LimitReader(file, MaxManifestBytes+1))
			closed := file.Close()
			if err != nil {
				return nil, err
			}
			if closed != nil {
				return nil, closed
			}
			p, err := Import(key, raw, c, previous[key])
			if err != nil {
				return nil, err
			}
			out[key] = p
		}
	}
	return out, nil
}

func (p *Publication) fingerprint() string {
	data, _ := json.Marshal([]any{p.Manifest, p.Digest, p.DependencyDigest})
	return DigestBytes(data)
}
func (p *Publication) intact() bool { return p.seal != "" && p.seal == p.fingerprint() }

// Legacy is only for agents whose verified release has no panel file.
// Never call this on a parser, authorization or transport error.
func Legacy(agentKey, version string, c Catalog) (*Publication, error) {
	raw, err := json.Marshal(Manifest{Contract: Contract, Version: version, AgentKey: agentKey, Panels: []Panel{}})
	if err != nil {
		return nil, err
	}
	return Parse(raw, c)
}
