package home

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/powerx-plugin/cli/internal/buildjob"
)

var errReport = errors.New("HOME_REPORT_PENDING")
var resourceID = regexp.MustCompile(`^[a-f0-9]{32}$`)

// The node administrator opts in a single registered component by granting
// its own file outside the checkout. Never inspect the contents of a grant.
func (p *project) client(name string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errReport
	}
	if name != backend && name != admin {
		return "", errReport
	}
	if p.state != filepath.Join(home, ".local/state/px-plugin/home", p.id) && p.state != filepath.Join("/data/runtime/powerx-plugin/home", p.id) {
		return "", nil
	}
	dir := filepath.Join(home, ".config/xdocker")
	path := filepath.Join(dir, "artifact-"+p.id+"-home-"+name+".json")
	key := "PX_PLUGIN_XDOCKER_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_CLIENT"
	override := os.Getenv(key)
	if override != "" {
		path = override
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && override == "" {
		return "", nil
	}
	if err != nil || filepath.Dir(path) != dir || privateDir(dir, false) != nil || !localFile(path) || info.Mode().Perm() != 0600 || info.Sys().(*syscall.Stat_t).Nlink != 1 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return "", errReport
	}
	return path, nil
}

type binding struct {
	Resource string `json:"resource_id,omitempty"`
	Job      string `json:"job_id,omitempty"`
	Tool     string `json:"tool_id,omitempty"`
	Revision string `json:"revision,omitempty"`
	Release  string `json:"release,omitempty"`
}
type artifact struct {
	binding
	Path     string `json:"path"`
	Origin   string `json:"origin"`
	Parent   string `json:"derived_from"`
	Released int64  `json:"released"`
	Removed  int64  `json:"removed"`
}
type references struct {
	Current   string   `json:"current"`
	Previous  string   `json:"previous"`
	Protected []string `json:"protected"`
}

func (r references) equal(other references) bool {
	return r.Current == other.Current && r.Previous == other.Previous && r.Protected != nil && other.Protected != nil && slices.Equal(r.Protected, other.Protected)
}

type mutation struct {
	Action     string `json:"action"`
	Request    string `json:"request_id"`
	Generation int64  `json:"generation"`
	binding
}
type response struct {
	Version    int        `json:"version"`
	Project    string     `json:"project"`
	Instance   string     `json:"instance"`
	Component  string     `json:"component"`
	Root       string     `json:"root"`
	Action     string     `json:"action"`
	Request    string     `json:"request_id"`
	Generation *int64     `json:"generation"`
	References references `json:"references"`
	Artifacts  []artifact `json:"artifacts"`
	artifact
}

type observer struct {
	p                 *project
	name, client, dir string
}

func (p *project) observer(name string) (*observer, error) {
	client, err := p.client(name)
	if err != nil || client == "" {
		return nil, err
	}
	return &observer{p, name, client, filepath.Join(p.state, name, "xdocker")}, nil
}
func (o *observer) call(ctx context.Context, action string, in any) (response, error) {
	var reply response
	if err := buildjob.Artifact(ctx, o.client, in, &reply); err != nil {
		return reply, err
	}
	if reply.Version != 1 || reply.Action != action || reply.Project != o.p.id || reply.Instance != "home" || reply.Component != o.name || reply.Generation == nil || *reply.Generation < 0 || action == "status" && reply.Root != o.p.versions(o.name) {
		return reply, errReport
	}
	return reply, nil
}

// Files are operation evidence, not a second scheduler. The command is
// persisted before sending, so ambiguous transport errors replay verbatim.
type event struct {
	Action    string     `json:"action"`
	Release   string     `json:"release,omitempty"`
	Source    string     `json:"source_sha256,omitempty"`
	Confirmed *time.Time `json:"cleanup_confirmed_at,omitempty"`
	Target    *binding   `json:"target,omitempty"`
	Request   *mutation  `json:"request,omitempty"`
}

func (e event) save(path string) error {
	b, err := json.Marshal(e)
	if err != nil || writeAtomic(path, b) != nil {
		return errReport
	}
	return nil
}

func (o *observer) enqueue(e event) (string, error) {
	if privateDir(o.dir, true) != nil {
		return "", errReport
	}
	path := filepath.Join(o.dir, e.Action+"-"+uuid.NewString()+".json")
	return path, e.save(path)
}

func (p *project) requestSync(name string) error {
	o, err := p.observer(name)
	if err != nil || o == nil {
		return err
	}
	// A concurrent change must leave a fresh intent even if an earlier
	// report is still being acknowledged.
	_, err = o.enqueue(event{Action: "sync"})
	return err
}

// Snapshot under the read lock, then release it before invoking XDocker.
// XDocker takes its own read lock and verifies the native files independently.
func (o *observer) snapshot() (references, *slot, error) {
	var refs references
	p := o.p
	lock, err := p.lock(false, true)
	if err != nil {
		return refs, nil, errReport
	}
	defer lock.Close()
	fresh := *p
	if fresh.load() != nil {
		return refs, nil, errReport
	}
	st, err := fresh.read()
	if err != nil {
		return refs, nil, errReport
	}
	s := st.Components[o.name]
	if s == nil || s.Pending != nil || s.Retired != nil || s.Current == nil || s.Container == "" {
		return refs, nil, errReport
	}
	if p.verify(o.name, s.Current, true) != nil {
		return refs, nil, errReport
	}
	refs.Current = s.Current.SHA
	if s.Previous != nil {
		if p.verify(o.name, s.Previous, false) != nil {
			return refs, nil, errReport
		}
		refs.Previous = s.Previous.SHA
	}
	entries, err := os.ReadDir(filepath.Join(p.state, o.name))
	if err != nil {
		return refs, nil, errReport
	}
	refs.Protected = []string{}
	for _, entry := range entries {
		if sha, ok := strings.CutPrefix(entry.Name(), "keep-"); ok {
			if !hashID.MatchString(sha) {
				return refs, nil, errReport
			}
			refs.Protected = append(refs.Protected, sha)
		}
	}
	return refs, s, nil
}

// Require a unique derived artifact for this release and the original
// execution evidence. A scratch resource ID can never authorize removal.
func (o *observer) lookup(ctx context.Context, sha, source string) (response, artifact, error) {
	r, err := o.call(ctx, "status", map[string]string{"action": "status", "release": sha})
	if err != nil || len(r.Artifacts) != 1 {
		return r, artifact{}, errReport
	}
	a := r.Artifacts[0]
	id, err := uuid.Parse(a.Tool)
	if err != nil || id.String() != a.Tool || a.Release != sha || a.Revision != source || !resourceID.MatchString(a.Resource) || !resourceID.MatchString(a.Job) || !resourceID.MatchString(a.Parent) || a.Resource == a.Parent || a.Released <= 0 || a.Path != filepath.Join(o.p.versions(o.name), sha) {
		return r, a, errReport
	}
	path := filepath.Join(o.p.state, "executions", a.Tool+".json")
	var t buildjob.Trace
	if readEvidence(path, &t) != nil || t.Project != o.p.id || t.Purpose != "home-"+o.name || t.Execution != a.Tool || t.Scheduled != a.Job || t.Source != source || t.Artifact != sha || t.Path != a.Origin || t.UID != os.Getuid() || t.Status != "succeeded" || t.Finished == nil || t.CleanupPending || t.CompletionPending || t.Pending != "" || t.Resource != "" && t.Resource != a.Parent {
		return r, a, errReport
	}
	return r, a, nil
}
func readEvidence(path string, v any) error {
	info, err := os.Lstat(path)
	if err != nil || !localFile(path) || info.Size() > 16384 || info.Mode().Perm()&0077 != 0 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return errReport
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, v) != nil {
		return errReport
	}
	return nil
}

func (o *observer) send(ctx context.Context, path string, e *event, refs references, s *slot) error {
	for attempt := 0; attempt < 2; attempt++ {
		var target binding
		var state response
		var err error
		if e.Action == "removed" {
			if e.Confirmed == nil || e.Confirmed.IsZero() || !hashID.MatchString(e.Release) || !hashID.MatchString(e.Source) || refs.Current == e.Release || refs.Previous == e.Release || slices.Contains(refs.Protected, e.Release) {
				return errReport
			}
			if _, err = os.Lstat(filepath.Join(o.p.versions(o.name), e.Release)); !errors.Is(err, os.ErrNotExist) {
				return errReport
			}
			var a artifact
			state, a, err = o.lookup(ctx, e.Release, e.Source)
			if err != nil || !refs.equal(state.References) {
				return errReport
			}
			// A rebuilt release can reuse the SHA. A previously attempted
			// removal must never follow it to a different derived resource.
			target = a.binding
			if e.Target != nil && *e.Target != target {
				return errReport
			}
			if a.Removed > 0 {
				return nil
			}
			e.Target = &target
		} else if e.Action == "sync" {
			state, err = o.call(ctx, "status", map[string]string{"action": "status"})
			if err != nil {
				return errReport
			}
		} else {
			return errReport
		}
		if e.Request == nil {
			e.Request = &mutation{Action: e.Action, Generation: *state.Generation, Request: uuid.NewString(), binding: target}
			if e.save(path) != nil {
				return errReport
			}
		}
		req := *e.Request
		if req.Action != e.Action || req.binding != target || req.Request == "" {
			return errReport
		}
		reply, err := o.call(ctx, e.Action, req)
		if errors.Is(err, buildjob.ErrRejected) {
			// Only a confirmed generation change permits rebuilding the request.
			next, check := o.call(ctx, "status", map[string]string{"action": "status"})
			if check != nil || *next.Generation == req.Generation {
				return errReport
			}
			updated, slot, check := o.snapshot()
			if check != nil || !refs.equal(updated) {
				return errReport
			}
			s = slot
			e.Request = nil
			if e.save(path) != nil {
				return errReport
			}
			continue
		}
		if err != nil || reply.Request != req.Request || *reply.Generation != req.Generation+1 {
			return errReport
		}
		if e.Action == "removed" {
			if reply.binding != target || reply.Removed <= 0 {
				return errReport
			}
			return nil
		}
		// A successful sync alone does not mean the job lease was returned.
		// A later retry must run a fresh sync if no unique link exists yet.
		e.Request = nil
		if e.save(path) != nil || !refs.equal(reply.References) {
			return errReport
		}
		return o.verifyLinks(ctx, refs, s)
	}
	return errReport
}

// Preserve the exact unlinked release even when future switches displace
// it from both slots. Review records never authorize a removal.
func (o *observer) verifyLinks(ctx context.Context, refs references, s *slot) error {
	var pending error
	for _, rel := range []*release{s.Current, s.Previous} {
		if rel == nil {
			continue
		}
		path := filepath.Join(o.dir, "review-"+rel.SHA+"-"+rel.Source+".json")
		now, a, err := o.lookup(ctx, rel.SHA, rel.Source)
		if err != nil || a.Removed != 0 || !refs.equal(now.References) {
			e := event{Action: "review", Release: rel.SHA, Source: rel.Source}
			if e.save(path) != nil {
				return errReport
			}
			pending = errReport
			continue
		}
		var review event
		if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if readEvidence(path, &review) != nil || review.Action != "review" || review.Release != rel.SHA || review.Source != rel.Source || os.Remove(path) != nil || syncDir(o.dir) != nil {
			return errReport
		}
	}
	return pending
}

func (o *observer) flush(ctx context.Context) error {
	if os.Getenv("XDOCKER_JOB_ID") != "" {
		return errReport
	}
	if privateDir(o.dir, false) != nil {
		return errReport
	}
	lock, err := lockBuildDir(o.dir)
	if err != nil {
		return errReport
	}
	defer lock.Close()
	files, err := os.ReadDir(o.dir)
	if err != nil {
		return errReport
	}
	refs, s, err := o.snapshot()
	if err != nil {
		return errReport
	}
	var pending error
	for _, action := range []string{"sync", "removed"} {
		for _, f := range files {
			if !strings.HasPrefix(f.Name(), action+"-") || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			var e event
			path := filepath.Join(o.dir, f.Name())
			if readEvidence(path, &e) != nil || e.Action != action || o.send(ctx, path, &e, refs, s) != nil {
				if action == "sync" {
					return errReport
				}
				// An unconfirmed or unlinked old removal cannot authorize an
				// acknowledgement, but does not invalidate unrelated evidence.
				pending = errReport
				continue
			}
			if os.Remove(path) != nil || syncDir(o.dir) != nil {
				return errReport
			}
		}
	}
	return pending
}

func (p *project) syncNow(ctx context.Context, name string) error {
	if os.Getenv("XDOCKER_JOB_ID") != "" {
		return errReport
	}
	o, err := p.observer(name)
	if err != nil || o == nil {
		return errReport
	}
	if _, _, err = o.snapshot(); err != nil {
		return errReport
	}
	files, err := os.ReadDir(o.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errReport
	}
	for _, file := range files {
		if strings.HasPrefix(file.Name(), "sync-") && strings.HasSuffix(file.Name(), ".json") {
			return o.flush(ctx)
		}
	}
	if err = p.requestSync(name); err != nil {
		return errReport
	}
	return o.flush(ctx)
}
func (p *project) flushReports(ctx context.Context, component string) error {
	var pending error
	for _, name := range []string{backend, admin} {
		if component != "" && component != name {
			continue
		}
		dir := filepath.Join(p.state, name, "xdocker")
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		o, err := p.observer(name)
		if err != nil || o == nil || o.flush(ctx) != nil {
			pending = errReport
		}
	}
	return pending
}
