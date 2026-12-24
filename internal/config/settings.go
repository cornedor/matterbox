package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// This file is the config as a settings page sees it: values by their dotted
// path ("jira.base_url"), checked against the same schema an editor uses.

var updateMu sync.Mutex

// Update changes the config on disk: it loads the file, runs change and saves,
// one caller at a time. An error from change leaves the file as it is.
func Update(change func(*Config) error) (*Config, error) {
	updateMu.Lock()
	defer updateMu.Unlock()
	cfg, err := Load()
	if err != nil {
		return nil, err
	}
	if err := change(cfg); err != nil {
		return nil, err
	}
	if err := Save(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Default is the config of a fresh install.
func Default() *Config {
	c := &Config{}
	c.fillDefaults()
	return c
}

// Plain is cfg as maps, lists and scalars under the names of config.yaml.
func (c *Config) Plain() (map[string]any, error) {
	out := map[string]any{}
	return out, recode(c, &out)
}

// DaemonOptions is a fingerprint of the settings `matterbox listen` reads only
// when it starts, to tell whether a running one has the current ones.
func (c *Config) DaemonOptions() string {
	b, err := yaml.Marshal([]any{c.Telegram, c.Listen, c.Summary, c.AISearch, c.Embeddings})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// recode turns one value into another by way of YAML, whose names and custom
// decoders (a scalar where a list is meant) both sides share.
func recode(in, out any) error {
	b, err := yaml.Marshal(in)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(b, out)
}

// Set changes one setting; a nil value puts its default back. The value is
// checked against the schema, so a choice that doesn't exist is an error here
// and not a setting that is silently ignored later.
func (c *Config) Set(path string, value any) error {
	f, err := c.field(path)
	if err != nil {
		return err
	}
	if f.Kind() == reflect.Struct {
		return fmt.Errorf("%s is a group: set one of its settings", path)
	}
	if value != nil {
		if err := checkSchema(path, value); err != nil {
			return err
		}
	}
	next := reflect.New(f.Type())
	if value != nil {
		if err := recode(value, next.Interface()); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	f.Set(next.Elem())
	c.fillDefaults()
	return nil
}

func (c *Config) field(path string) (reflect.Value, error) {
	v := reflect.ValueOf(c).Elem()
next:
	for name := range strings.SplitSeq(path, ".") {
		if v.Kind() == reflect.Struct {
			for i := range v.NumField() {
				if tag, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("yaml"), ","); tag == name && tag != "" {
					v = v.Field(i)
					continue next
				}
			}
		}
		return v, fmt.Errorf("no such setting %q", path)
	}
	return v, nil
}

type schemaNode struct {
	Ref        string                `json:"$ref"`
	Type       any                   `json:"type"`
	Enum       []any                 `json:"enum"`
	Minimum    *float64              `json:"minimum"`
	Properties map[string]schemaNode `json:"properties"`
	// Definitions is set on the root only.
	Definitions map[string]schemaNode `json:"definitions"`
}

var readSchema = sync.OnceValue(func() schemaNode {
	var root schemaNode
	if err := json.Unmarshal(SchemaJSON, &root); err != nil {
		panic("config.schema.json: " + err.Error()) // embedded, and tested
	}
	return root
})

func checkSchema(path string, value any) error {
	root := readSchema()
	n := root
	for name := range strings.SplitSeq(path, ".") {
		child, ok := n.Properties[name]
		if !ok {
			return fmt.Errorf("no such setting %q", path)
		}
		if ref, ok := strings.CutPrefix(child.Ref, "#/definitions/"); ok {
			child = root.Definitions[ref]
		}
		n = child
	}
	want, _ := n.Type.(string)
	num, isNumber := value.(float64)
	ok := true
	switch want {
	case "string":
		_, ok = value.(string)
	case "boolean":
		_, ok = value.(bool)
	case "integer":
		ok = isNumber && num == float64(int64(num))
	case "number":
		ok = isNumber
	case "array":
		_, ok = value.([]any)
	case "object":
		_, ok = value.(map[string]any)
	}
	if !ok {
		return fmt.Errorf("%s wants %s", path, map[string]string{
			"string": "text", "boolean": "true or false", "integer": "a whole number", "number": "a number", "array": "a list", "object": "a group of settings",
		}[want])
	}
	if len(n.Enum) > 0 && !slices.Contains(n.Enum, value) {
		return fmt.Errorf("%s is one of %v", path, n.Enum)
	}
	if n.Minimum != nil && isNumber && num < *n.Minimum {
		return fmt.Errorf("%s is at least %v", path, *n.Minimum)
	}
	if path == "listen.quiet_hours" && value != "" && !quietHoursRe.MatchString(value.(string)) {
		return fmt.Errorf("quiet hours are written as 22:00-08:00")
	}
	return nil
}

var quietHoursRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-3]):[0-5]\d$`)

// Plain is the rule as maps, lists and scalars under the names of config.yaml.
func (r RuleConfig) Plain() (map[string]any, error) {
	out := map[string]any{}
	return out, recode(r, &out)
}

// ParseRule reads a rule from JSON or YAML and refuses a name it doesn't know:
// a misspelled condition would otherwise widen the rule in silence.
func ParseRule(b []byte) (RuleConfig, error) {
	var r RuleConfig
	d := yaml.NewDecoder(strings.NewReader(string(b)))
	d.KnownFields(true)
	err := d.Decode(&r)
	return r, err
}
