package home

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

func probe(ctx context.Context, port int, path, expect string) bool {
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	if err != nil {
		return false
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return false
	}
	if expect == "" {
		return true
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return err == nil && bytes.Contains(b, []byte(expect))
}

func (p *project) check(ctx context.Context, name string, st *registration, r *report, wait bool) error {
	timeout := time.Duration(p.Timeout) * time.Second
	if !wait {
		timeout = 6 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := p.Components[name]
	r.Healthy, r.Readback = false, false
	for {
		info, e := p.inspect(ctx, name, st)
		if e != nil {
			return e
		}
		if !info.State.Running {
			r.PID = 0
			return errors.New("RUNTIME_STOPPED")
		}
		r.PID = info.State.PID
		r.StartedAt = info.State.StartedAt
		r.Healthy = p.probe(ctx, c.Port, c.Health, "")
		r.Readback = r.Healthy && p.probe(ctx, c.Port, c.Readback, c.Expect)
		if r.Readback {
			// A port alone cannot identify a service that exited during the probes.
			after, e := p.inspect(ctx, name, st)
			if e != nil || !after.State.Running || after.State.StartedAt != r.StartedAt {
				return errors.New("RUNTIME_STOPPED")
			}
			return nil
		}
		if !wait {
			return errors.New("RUNTIME_PROBE")
		}
		select {
		case <-ctx.Done():
			return errors.New("RUNTIME_PROBE")
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (p *project) launch(ctx context.Context, name string, st *registration, r *report) error {
	info, e := p.inspect(ctx, name, st)
	if e != nil {
		return e
	}
	if info.State.Running {
		if _, e = p.docker(ctx, "container", "restart", "--time", "5", info.ID); e != nil {
			return e
		}
		r.Restarted = true
	} else if _, e = p.docker(ctx, "container", "start", info.ID); e != nil {
		return e
	}
	return p.check(ctx, name, st, r, true)
}
