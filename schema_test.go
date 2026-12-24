package main

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type schemaObject struct {
	AdditionalProperties any                        `json:"additionalProperties"`
	Required             []string                   `json:"required"`
	Properties           map[string]json.RawMessage `json:"properties"`
}

type configSchema struct {
	schemaObject
	Definitions struct {
		Command  schemaObject `json:"command"`
		Watch    schemaObject `json:"watch"`
		Duration struct {
			Pattern string `json:"pattern"`
		} `json:"duration"`
	} `json:"definitions"`
}

func loadSchema(t *testing.T) configSchema {
	t.Helper()
	data, err := os.ReadFile("goncurrently.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema configSchema
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	return schema
}

func TestSchemaMatchesConfig(t *testing.T) {
	schema := loadSchema(t)
	for _, tc := range []struct {
		config any
		schema schemaObject
	}{
		{Config{}, schema.schemaObject},
		{CommandConfig{}, schema.Definitions.Command},
		{WatchConfig{}, schema.Definitions.Watch},
	} {
		typ := reflect.TypeOf(tc.config)
		t.Run(typ.Name(), func(t *testing.T) {
			if tc.schema.AdditionalProperties != false {
				t.Error("schema must reject unknown fields")
			}
			for i := range typ.NumField() {
				field := typ.Field(i)
				name := field.Tag.Get("yaml")
				if _, ok := tc.schema.Properties[name]; !ok {
					t.Errorf("schema lacks %q", name)
				}
				delete(tc.schema.Properties, name)
				required := strings.HasPrefix(field.Tag.Get("validate"), "required")
				if slices.Contains(tc.schema.Required, name) != required {
					t.Errorf("schema disagrees on %q being required", name)
				}
			}
			for name := range tc.schema.Properties {
				t.Errorf("schema has unknown field %q", name)
			}
		})
	}
}

func TestSchemaDurationPattern(t *testing.T) {
	pattern := regexp.MustCompile(loadSchema(t).Definitions.Duration.Pattern)
	for _, value := range []string{"", "0", "500ms", "1.5m", "1h30m", ".5s", "1.s", "2us", "2µs", "+1s", "10", "-1s", "1x", "s", "1 s", "."} {
		_, err := parseDurationField("duration", value, "test")
		if pattern.MatchString(value) != (err == nil) {
			t.Errorf("schema and parser disagree on %q (parser error: %v)", value, err)
		}
	}
}

func TestJSONConfig(t *testing.T) {
	cfg, err := loadConfig(strings.NewReader(`{
	"killOthers": true,
	"commands": [{"cmd": "echo", "args": ["a/b \"c\""], "env": {"PORT": "3000"}, "watch": {"paths": ["."]}}]
}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := validateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.KillOthers || cfg.Commands[0].Args[0] != `a/b "c"` || cfg.Commands[0].Env["PORT"] != "3000" {
		t.Errorf("unexpected config: %+v", cfg)
	}
}
