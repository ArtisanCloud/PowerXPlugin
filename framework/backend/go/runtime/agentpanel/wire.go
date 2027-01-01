// Package agentpanel implements the frozen PanelHost contract. A panel is a
// projection of an authorized 034 context, never another source of facts.
package agentpanel

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	domain "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/santhosh-tekuri/jsonschema/v5"
)

//go:embed panel.schema.json
var schema []byte

const MaxManifestBytes = 256 << 10

// Issue contains a JSON Pointer and a stable reason. Never embed input values
// or server stack traces in a diagnostic returned to an importer.
type Issue struct {
	Pointer string `json:"pointer"`
	Reason  string `json:"reason"`
}

func (e *Issue) Error() string        { return "panel." + e.Reason + " " + e.Pointer }
func issue(path, reason string) error { return &Issue{path, reason} }
func (f Failure) Error() string       { return f.Code }
func failure(code string) error       { return Failure{Contract: Contract, Code: code} }

// AsFailure converts a boundary error without disclosing a forbidden resource.
func AsFailure(err error) Failure {
	var result Failure
	if errors.As(err, &result) && validate("Error", result) == nil {
		return result
	}
	var diagnostic *Issue
	if errors.As(err, &diagnostic) {
		if diagnostic.Reason == "unsupported_contract" {
			return Failure{Contract, "unsupported_contract"}
		}
		return Failure{Contract, "invalid_panel"}
	}
	var remote *Failure
	if errors.As(err, &remote) && remote != nil && validate("Error", *remote) == nil {
		return *remote
	}
	// Preserve the original 034 error for the editor. At the PanelHost
	// boundary never suggest a retry after revocation or a stale binding.
	switch domain.ReasonOf(err) {
	case domain.Forbidden, domain.Unauthenticated, domain.NotFound, domain.PolicyDenied:
		return Failure{Contract, "forbidden"}
	case domain.DefinitionChanged, domain.BindingConflict, domain.Archived:
		return Failure{Contract, "stale_view"}
	case domain.VersionConflict, domain.ImpactChanged, domain.EvidenceStale, domain.SlotLocked, domain.IdempotencyConflict, domain.Expired, domain.InvalidState, domain.ReviewRequired:
		return Failure{Contract, "conflict"}
	case domain.Unsupported:
		return Failure{Contract, "unsupported_contract"}
	case domain.InvalidValue:
		return Failure{Contract, "incomplete_input"}
	case domain.InvalidRequest:
		return Failure{Contract, "invalid_panel"}
	}
	return Failure{Contract, "unavailable"}
}

func DigestBytes(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

var validators = sync.OnceValues(func() (map[string]*jsonschema.Schema, error) {
	const origin = "https://schemas.invalid/panel.json"
	c := jsonschema.NewCompiler()
	c.Draft = jsonschema.Draft2020
	c.AssertFormat = true
	c.LoadURL = func(string) (io.ReadCloser, error) { return nil, issue("", "schema") }
	if err := c.AddResource(origin, bytes.NewReader(schema)); err != nil {
		return nil, err
	}
	rules := map[string]*jsonschema.Schema{}
	var spec struct {
		Defs map[string]any `json:"$defs"`
	}
	if err := json.Unmarshal(schema, &spec); err != nil {
		return nil, err
	}
	for k := range spec.Defs {
		s, err := c.Compile(origin + "#/$defs/" + k)
		if err != nil {
			return nil, err
		}
		rules[k] = s
	}
	return rules, nil
})

func reserved(id string) bool {
	for _, part := range strings.Split(id, ".") {
		switch part {
		case "__proto__", "prototype", "constructor":
			return true
		}
	}
	return false
}
func pointer(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1") }
func safeNames(v any, path string) error {
	switch doc := v.(type) {
	case []any:
		for i, child := range doc {
			if err := safeNames(child, fmt.Sprintf("%s/%d", path, i)); err != nil {
				return err
			}
		}
	case map[string]any:
		for key, child := range doc {
			p := path + "/" + pointer(key)
			if reserved(key) {
				return issue(p, "reserved")
			}
			if err := safeNames(child, p); err != nil {
				return err
			}
		}
	}
	return nil
}

// Schema errors about a missing or unknown property refer to its parent.
// Recover the actual JSON Pointer from the schema, not from error text.
func propertyIssue(rule *jsonschema.Schema, v any, path string) error {
	if rule == nil {
		return nil
	}
	if rule.Ref != nil {
		return propertyIssue(rule.Ref, v, path)
	}
	switch obj := v.(type) {
	case map[string]any:
		for _, option := range rule.OneOf {
			if layer := option.Properties["layer"]; layer != nil && layer.Validate(obj["layer"]) == nil {
				return propertyIssue(option, obj, path)
			}
		}
		for _, k := range rule.Required {
			if _, ok := obj[k]; !ok {
				return issue(path+"/"+pointer(k), "schema")
			}
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			loc := path + "/" + pointer(k)
			child, exists := rule.Properties[k]
			if !exists && rule.AdditionalProperties == false {
				return issue(loc, "schema")
			}
			if err := propertyIssue(child, obj[k], loc); err != nil {
				return err
			}
		}
	case []any:
		for i, item := range obj {
			if err := propertyIssue(rule.Items2020, item, fmt.Sprintf("%s/%d", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// encoding/json substitutes U+FFFD for a lone UTF-16 escape. Do not
// silently sign one string and bind another. StrictJSON checked the grammar.
func unicodeOK(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) || raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		r, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if r < 0xd800 || r > 0xdfff {
			continue
		}
		if r > 0xdbff || i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}

func invalidSchema(err error) error {
	var e *jsonschema.ValidationError
	if !errors.As(err, &e) {
		return issue("", "schema")
	}
	for len(e.Causes) > 0 {
		best := e.Causes[0]
		for _, next := range e.Causes[1:] {
			if len(next.InstanceLocation) > len(best.InstanceLocation) {
				best = next
			}
		}
		e = best
	}
	return issue(e.InstanceLocation, "schema")
}

// Decode validates the exact wire document before binding it. Raw bytes
// remain authoritative for signatures. Names correspond to the frozen $defs.
func Decode(name string, raw []byte, dst any) error {
	if name == "Manifest" && len(raw) > MaxManifestBytes {
		return issue("", "size")
	}
	value, err := ac.StrictJSON(raw)
	if err != nil || !unicodeOK(raw) {
		return issue("", "json")
	}
	if err = safeNames(value, ""); err != nil {
		return err
	}
	rules, err := validators()
	if err != nil {
		return err
	}
	if rules[name] == nil {
		return issue("", "message")
	}
	if err = rules[name].Validate(value); err != nil {
		if precise := propertyIssue(rules[name], value, ""); precise != nil {
			return precise
		}
		return invalidSchema(err)
	}
	if err = checkIDs(rules[name], value, ""); err != nil {
		return err
	}
	if dst != nil && json.Unmarshal(raw, dst) != nil {
		return issue("", "schema")
	}
	return nil
}
func validate(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return issue("", "json")
	}
	return Decode(name, b, nil)
}

// Visit only ID positions. A business value, title or translation may contain
// the same characters as a reserved path but is never used as a path.
func checkIDs(rule *jsonschema.Schema, v any, path string) error {
	if rule == nil {
		return nil
	}
	if rule.Ref != nil {
		return checkIDs(rule.Ref, v, path)
	}
	if s, ok := v.(string); ok && strings.HasSuffix(rule.Location, "/$defs/Id") && reserved(s) {
		return issue(path, "reserved")
	}
	for _, option := range rule.OneOf {
		if option.Validate(v) == nil {
			return checkIDs(option, v, path)
		}
	}
	switch item := v.(type) {
	case map[string]any:
		for k, val := range item {
			if err := checkIDs(rule.Properties[k], val, path+"/"+pointer(k)); err != nil {
				return err
			}
		}
	case []any:
		for i, val := range item {
			if err := checkIDs(rule.Items2020, val, fmt.Sprintf("%s/%d", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}
