// Package home manages only dedicated, standalone plugin development containers.
// It never loads host installation credentials or runs a Compose project.
package home

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

//go:embed locales.json
var messages []byte

var catalog = func() map[string]map[string]string {
	var m map[string]map[string]string
	if json.Unmarshal(messages, &m) != nil {
		panic("RUNTIME_INVALID_LOCALES")
	}
	return m
}()

func Text(locale, key string) string {
	lang := "en"
	if strings.HasPrefix(strings.ToLower(locale), "zh") {
		lang = "zh"
	}
	return catalog[lang][key]
}

type request struct {
	action, component, entry, candidate, mode, target, confirm string
	create                                                     bool
}

const (
	backend = "backend"
	admin   = "web-admin"
)

const legacyTarget = "home"

var hashID = regexp.MustCompile(`^[0-9a-f]{64}$`)
var targetName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

func targetFile(name string) string { return "deploy/" + name + ".yaml" }

func parse(args []string) (request, error) {
	r := request{entry: "."}
	if len(args) == 0 {
		return r, errors.New("RUNTIME_USAGE")
	}
	if args[0] == "--target" && len(args) > 2 {
		args = append(append([]string{}, args[2:]...), args[0], args[1])
	}
	r.action = args[0]
	seen := false
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--target":
			i++
			if r.target != "" || i >= len(args) || !targetName.MatchString(args[i]) {
				return r, errors.New("RUNTIME_USAGE")
			}
			r.target = args[i]
		case "--check", "--apply":
			if (r.action != "configure" && r.action != "migration") || r.mode != "" {
				return r, errors.New("RUNTIME_USAGE")
			}
			r.mode = args[i]
		case "--confirm":
			i++
			if r.action != "migration" || r.confirm != "" || i >= len(args) || !hashID.MatchString(args[i]) {
				return r, errors.New("RUNTIME_USAGE")
			}
			r.confirm = args[i]
		case "--file":
			i++
			if r.action != "configure" || r.candidate != "" || i >= len(args) || strings.HasPrefix(args[i], "-") || args[i] == "" {
				return r, errors.New("RUNTIME_USAGE")
			}
			r.candidate = args[i]
		case "--create":
			if r.action != "start" || r.create {
				return r, errors.New("RUNTIME_USAGE")
			}
			r.create = true
		case "--entry":
			i++
			if seen || i >= len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				return r, errors.New("RUNTIME_USAGE")
			}
			seen = true
			r.entry = args[i]
		case backend, admin:
			if r.component != "" {
				return r, errors.New("RUNTIME_USAGE")
			}
			r.component = args[i]
		default:
			return r, errors.New("RUNTIME_USAGE")
		}
	}
	switch r.action {
	case "migration":
		if r.component != "" || r.mode == "" || (r.mode == "--apply") != (r.confirm != "") {
			return r, errors.New("RUNTIME_USAGE")
		}
	case "configure":
		if r.mode == "" || r.candidate == "" || r.component != "" {
			return r, errors.New("RUNTIME_USAGE")
		}
	case "init":
		if r.component != "" {
			return r, errors.New("RUNTIME_USAGE")
		}
	case "status", "start", "rollback":
	case "update", "sync":
		if r.component == "" {
			return r, errors.New("RUNTIME_USAGE")
		}
	default:
		return r, errors.New("RUNTIME_USAGE")
	}
	return r, nil
}

// Only stable error codes and selected fields reach the terminal. In particular,
// Docker inspect results, build environment variables and HTTP bodies stay private.
type migrationReview struct {
	Current  string   `json:"current_guard_sha256"`
	Next     string   `json:"next_guard_sha256"`
	Review   string   `json:"review_sha256,omitempty"`
	Changed  bool     `json:"changed"`
	Sections []string `json:"manifest_sections"`
	Files    []string `json:"files"`
}

type result struct {
	Migration     *migrationReview   `json:"migration,omitempty"`
	Target        string             `json:"target,omitempty"`
	CurrentConfig string             `json:"current_config_sha256,omitempty"`
	NextConfig    string             `json:"next_config_sha256,omitempty"`
	Plugin        string             `json:"plugin_id,omitempty"`
	Action        string             `json:"action,omitempty"`
	Profile       string             `json:"profile,omitempty"`
	Components    map[string]*report `json:"components,omitempty"`
	Message       string             `json:"message,omitempty"`
}
type report struct {
	Status    string   `json:"status"`
	Cause     string   `json:"cause,omitempty"`
	Container string   `json:"container_id,omitempty"`
	Image     string   `json:"image_id,omitempty"`
	PID       int      `json:"pid,omitempty"`
	StartedAt string   `json:"started_at,omitempty"`
	Pending   *release `json:"pending,omitempty"`
	Port      int      `json:"port"`
	Current   *release `json:"current,omitempty"`
	Previous  *release `json:"previous,omitempty"`
	Restarted bool     `json:"restarted"`
	Healthy   bool     `json:"healthy"`
	Readback  bool     `json:"readback"`
	Recovered bool     `json:"recovered,omitempty"`
}
type frameworkSource struct {
	Commit string `json:"commit"`
	SHA    string `json:"sha256"`
	Dirty  bool   `json:"dirty"`
}
type release struct {
	Framework *frameworkSource `json:"framework,omitempty"`

	SHA     string `json:"sha256"`
	Source  string `json:"source_sha256"`
	Version string `json:"manifest_version"`
}

func Run(ctx context.Context, args []string, out io.Writer, locale string) error {
	return runCommand(ctx, args, out, locale, false)
}
func RunLegacy(ctx context.Context, args []string, out io.Writer, locale string) error {
	return runCommand(ctx, args, out, locale, true)
}
func runCommand(ctx context.Context, args []string, out io.Writer, locale string, legacy bool) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "help" || args[0] == "-h") {
		if legacy {
			if _, err := fmt.Fprintln(out, Text(locale, "alias")); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintln(out, Text(locale, "help"))
		return err
	}
	req, err := parse(args)
	if legacy {
		if req.target != "" && req.target != legacyTarget {
			err = errors.New("RUNTIME_USAGE")
		}
		req.target = legacyTarget
	} else if req.target == "" {
		req.target = "default"
	}
	var res result
	if err == nil {
		res, err = execute(ctx, req)
		if res.Message != "" {
			res.Message = strings.ReplaceAll(Text(locale, res.Message), "<target>", req.target)
		}
		if err == nil && res.Action != "" || len(res.Components) > 0 {
			if writeErr := json.NewEncoder(out).Encode(res); err == nil {
				err = writeErr
			}
		}
	}
	if err != nil {
		code := err.Error()
		if Text(locale, code) == "" {
			code = "RUNTIME_IO"
		}
		msg := Text(locale, code)
		if targetName.MatchString(req.target) {
			msg = strings.ReplaceAll(msg, "<target>", req.target)
		}
		return fmt.Errorf("%s [%s]", msg, code)
	}
	return nil
}
