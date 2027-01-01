// Package contract implements the closed, offline PowerX 034 v1 wire contract.
// The embedded schemas are byte-for-byte copies of the pinned Core artifacts.
package contract

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	js "github.com/santhosh-tekuri/jsonschema/v5"
)

// Version stays stable on the wire. SchemaVersion identifies the frozen validators.
const Version = "powerx.agent-context/v1"
const SchemaVersion = "1.0.2"
const SourceCommit = "1b8b25d91a06dc44d2c05bb44cfccd9e68eac439"
const ManifestSHA256 = "c91b0b4f238de3ad283e6af1019ec1c5c77c19b1011a3ceafd5dd762ef804638"
const MaxInteger = 9007199254740991
const base = "https://agent-context.invalid/"

var ErrInvalid = errors.New("INVALID_REQUEST")
var uuidPattern = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

func UUID(s string) bool { return uuidPattern.MatchString(s) }

//go:embed schemas/*.json
var schemas embed.FS

type Method struct {
	Endpoint      string `json:"endpoint"`
	Method        string `json:"method"`
	Capability    string `json:"capability"`
	Principal     string `json:"principal"`
	Binding       string `json:"binding"`
	Grant         string `json:"grant"`
	APIKey        bool   `json:"api_key"`
	HumanRequired bool   `json:"human_required"`
}

type catalog struct {
	methods map[string]Method
	rules   map[string]*js.Schema
}

var load = sync.OnceValues(func() (*catalog, error) {
	c := js.NewCompiler()
	c.Draft = js.Draft2020
	c.AssertFormat = true
	c.LoadURL = func(string) (io.ReadCloser, error) { return nil, ErrInvalid }
	index := &catalog{map[string]Method{}, map[string]*js.Schema{}}
	refs := map[string]string{}
	files, err := schemas.ReadDir("schemas")
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		b, err := schemas.ReadFile("schemas/" + f.Name())
		if err != nil {
			return nil, err
		}
		url := base + f.Name()
		if err = c.AddResource(url, bytes.NewReader(b)); err != nil {
			return nil, err
		}
		var doc struct {
			Defs       map[string]json.RawMessage `json:"$defs"`
			Bindings   map[string]Method          `json:"bindings"`
			Operations map[string]Method          `json:"operations"`
		}
		if err = json.Unmarshal(b, &doc); err != nil {
			return nil, err
		}
		if strings.HasSuffix(f.Name(), ".schema.json") {
			name := strings.TrimSuffix(f.Name(), ".schema.json")
			refs[name] = url
			for def := range doc.Defs {
				refs[name+"."+def] = url + "#/$defs/" + def
			}
		}
		for section, methods := range map[string]map[string]Method{"bindings": doc.Bindings, "operations": doc.Operations} {
			for op, m := range methods {
				prefix := "provider:"
				if section == "bindings" {
					prefix = "service:"
				}
				index.methods[prefix+op] = m
				refs[prefix+op] = url + "#/" + section + "/" + op + "/input"
				refs[prefix+op+".output"] = url + "#/" + section + "/" + op + "/output"
			}
		}
	}
	for name, ref := range refs {
		rule, err := c.Compile(ref)
		if err != nil {
			return nil, err
		}
		index.rules[name] = rule
	}
	return index, nil
})

func Lookup(name string) (Method, bool) {
	c, err := load()
	if err != nil {
		return Method{}, false
	}
	m, ok := c.methods[name]
	return m, ok
}

// StrictJSON rejects duplicate (including escaped) keys before any typed decode.
// Keep numeric tokens intact for schema validation.
func StrictJSON(raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, err := read(d, 0)
	if err != nil {
		return nil, ErrInvalid
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, ErrInvalid
	}
	return v, nil
}

func read(d *json.Decoder, depth int) (any, error) {
	if depth > 64 {
		return nil, ErrInvalid
	}
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch val := t.(type) {
	case json.Delim:
		if val == '{' {
			m := map[string]any{}
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return nil, err
				}
				name, ok := key.(string)
				if !ok {
					return nil, ErrInvalid
				}
				if _, exists := m[name]; exists {
					return nil, ErrInvalid
				}
				m[name], err = read(d, depth+1)
				if err != nil {
					return nil, err
				}
			}
			if end, err := d.Token(); err != nil || end != json.Delim('}') {
				return nil, ErrInvalid
			}
			return m, nil
		}
		if val != '[' {
			return nil, ErrInvalid
		}
		list := []any{}
		for d.More() {
			child, err := read(d, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, child)
		}
		if end, err := d.Token(); err != nil || end != json.Delim(']') {
			return nil, ErrInvalid
		}
		return list, nil
	case json.Number:
		n, err := val.Float64()
		if err != nil || math.Abs(n) > MaxInteger {
			return nil, ErrInvalid
		}
	}
	return t, nil
}

// Decode validates the original document, including mandatory zero and false
// fields. Validation errors never contain untrusted values or private evidence.
func Decode(rule string, raw []byte, dst any) error {
	c, err := load()
	if err != nil {
		return err
	}
	s := c.rules[rule]
	if s == nil {
		return ErrInvalid
	}
	v, err := StrictJSON(raw)
	if err != nil || s.Validate(v) != nil {
		return ErrInvalid
	}
	if dst != nil {
		if err = json.Unmarshal(raw, dst); err != nil {
			return ErrInvalid
		}
	}
	return nil
}

func Validate(rule string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return ErrInvalid
	}
	return Decode(rule, b, nil)
}
