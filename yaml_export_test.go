package publiccode

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

func TestToYAMLPreservesSpecialFloatText(t *testing.T) {
	input, err := os.ReadFile("testdata/v0/valid/valid.minimal.yml")
	if err != nil {
		t.Fatal(err)
	}
	parser, err := NewParser(ParserConfig{DisableExternalChecks: true})
	if err != nil {
		t.Fatal(err)
	}

	for _, value := range []string{
		".nan", ".NaN", ".NAN", ".inf", ".Inf", ".INF",
		"-.inf", "-.Inf", "-.INF", "+.inf", "+.Inf", "+.INF",
		"NaN", "+Inf", "-Inf", "true", "null", "1.0",
	} {
		t.Run(value, func(t *testing.T) {
			quoted, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			source := strings.ReplaceAll(string(input), "Medusa", string(quoted))
			source = strings.ReplaceAll(source, "Just one feature", string(quoted))
			before, err := parser.ParseStream(strings.NewReader(source))
			if err != nil {
				t.Fatal(err)
			}
			parsed, ok := before.(PublicCodeV0)
			if !ok {
				t.Fatalf("parsed type = %T, want PublicCodeV0", before)
			}
			if parsed.Name != value {
				t.Fatalf("parsed name = %q, want %q", parsed.Name, value)
			}
			exported, err := before.ToYAML()
			if err != nil {
				t.Fatal(err)
			}
			after, err := parser.ParseStream(bytes.NewReader(exported))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Errorf("document changed after YAML export:\nbefore: %#v\nafter: %#v", before, after)
			}

			// Version 1 is not supported by ParseStream yet, but has its own exporter.
			v1 := PublicCodeV1{
				Name: value,
				Description: map[string]DescV1{
					"en": {LocalisedName: &value, Features: &[]string{value}, LongDescription: "First line\nsecond line\n"},
				},
			}
			exported, err = v1.ToYAML()
			if err != nil {
				t.Fatal(err)
			}
			var reread PublicCodeV1
			if err := yaml.Unmarshal(exported, &reread); err != nil {
				t.Fatal(err)
			}
			if reread.Name != value || reread.Description["en"].LocalisedName == nil ||
				*reread.Description["en"].LocalisedName != value ||
				reread.Description["en"].Features == nil ||
				!reflect.DeepEqual(*reread.Description["en"].Features, []string{value}) ||
				reread.Description["en"].LongDescription != v1.Description["en"].LongDescription {
				t.Errorf("version 1 document changed after YAML export: %s", exported)
			}
		})
	}
}
