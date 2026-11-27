package publiccode

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/lexer"
)

// keyLines returns n "<indent>k<i>: 1" lines.
func keyLines(indent string, n int) string {
	var b strings.Builder

	for i := range n {
		fmt.Fprintf(&b, "%sk%d: 1\n", indent, i)
	}

	return b.String()
}

func TestFindMappingOverflow(t *testing.T) {
	explicitKeys := func(n int) string {
		var b strings.Builder

		for i := range n {
			fmt.Fprintf(&b, "? k%d\n: 1\n", i)
		}

		return b.String()
	}

	propertyKeys := func(prefix string, n int) string {
		var b strings.Builder

		for i := range n {
			fmt.Fprintf(&b, "%s%sk%d: 1\n", strings.ReplaceAll(prefix, "{i}", strconv.Itoa(i)), strings.Repeat(" ", 100-i%100), i)
		}

		return b.String()
	}

	tests := []struct {
		name string
		yaml string
		// line and column of the token reported, 0 for none
		line, column int
	}{
		{"tagged keys at the limit", propertyKeys("!!str", maxMappingKeys), 0, 0},
		{"tagged keys past the limit", propertyKeys("!!str", maxMappingKeys+1), maxMappingKeys + 1, 1},
		{"review reproduction", propertyKeys("!!str", 10000), maxMappingKeys + 1, 1},
		{"anchored keys at the limit", propertyKeys("&a{i}", maxMappingKeys), 0, 0},
		{"anchored tagged keys past the limit", propertyKeys("&a{i} !!str", maxMappingKeys+1), maxMappingKeys + 1, 1},
		{"anchored keys past the limit", propertyKeys("&a{i}", maxMappingKeys+1), maxMappingKeys + 1, 1},
		{"tagged anchored keys past the limit", propertyKeys("!!str &a{i}", maxMappingKeys+1), maxMappingKeys + 1, 1},
		{"at the limit", keyLines("", maxMappingKeys), 0, 0},
		{"past the limit", keyLines("", maxMappingKeys+1), maxMappingKeys + 1, 1},
		{"nested past the limit", "a:\n" + keyLines("  ", maxMappingKeys+1), maxMappingKeys + 2, 3},
		{
			"siblings at the limit",
			"a:\n" + keyLines("  ", maxMappingKeys) + "b:\n" + keyLines("  ", maxMappingKeys),
			0, 0,
		},
		{
			"parent past the limit after a nested mapping",
			"a:\n  b: 1\n" + keyLines("", maxMappingKeys),
			maxMappingKeys + 2, 1,
		},
		{
			"mappings in a sequence",
			strings.Repeat("- "+strings.TrimPrefix(keyLines("  ", maxMappingKeys), "  "), 2),
			0, 0,
		},
		{
			"compact sequence between keys",
			keyLines("", maxMappingKeys/2) + "s:\n- x\n- y\n" + keyLines("", maxMappingKeys/2),
			maxMappingKeys + 3, 1,
		},
		{"explicit keys at the limit", explicitKeys(maxMappingKeys), 0, 0},
		{"explicit keys past the limit", explicitKeys(maxMappingKeys + 1), 2*maxMappingKeys + 1, 1},
		{
			"explicit key without a value",
			"? a\n" + keyLines("", maxMappingKeys),
			maxMappingKeys + 1, 1,
		},
		{
			"flow mapping",
			"a: {" + strings.TrimSuffix(strings.ReplaceAll(keyLines("", maxMappingKeys+1), "\n", ", "), ", ") + "}\n",
			0, 0,
		},
		{"block mapping in flow sequence at the limit", "a: [\n" + keyLines("  ", maxMappingKeys) + "]\n", 0, 0},
		{"block mapping in flow sequence past the limit", "a: [\n" + keyLines("  ", maxMappingKeys+1) + "]\n", maxMappingKeys + 2, 3},
		{"nested flow sequence", "a: [{b: [\n" + keyLines("  ", maxMappingKeys+1) + "]}]\n", maxMappingKeys + 2, 3},
		{
			"flow sequence entries at the limit",
			"a: [\n" + keyLines("  ", maxMappingKeys) + ",\n" + keyLines("  ", maxMappingKeys) + "]\n",
			0, 0,
		},
		{
			"parent past the limit after flow value",
			"a: [b, {c: d}]\n" + keyLines("", maxMappingKeys),
			maxMappingKeys + 1, 1,
		},
		{
			"block mapping interrupted by flow values",
			"a: [\n" + strings.ReplaceAll(keyLines("  ", maxMappingKeys+1), ": 1", ": [1, {b: 2}]") + "]\n",
			maxMappingKeys + 2, 3,
		},
		{
			"documents",
			keyLines("", maxMappingKeys) + "---\n" + keyLines("", maxMappingKeys),
			0, 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tokens := lexer.Tokenize(tt.yaml)
			if tk := tokens.InvalidToken(); tk != nil {
				t.Fatalf("unexpected invalid token: %s", tk.Error)
			}

			line, column := 0, 0
			if tk := findMappingOverflow(tokens); tk != nil {
				line, column = tk.Position.Line, tk.Position.Column
			}

			if line != tt.line || column != tt.column {
				t.Errorf("got token at %d:%d, want %d:%d", line, column, tt.line, tt.column)
			}
		})
	}
}

func TestParseStreamTooManyMappingKeys(t *testing.T) {
	p, err := NewParser(ParserConfig{DisableNetwork: true})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		yaml string
	}{
		{"block", "description:\n" + keyLines("  ", maxMappingKeys+1)},
		{"flow sequence", "a: [\n" + keyLines("  ", 100000) + "]\n"},
		{"nested flow sequence", "a: {b: [\n" + keyLines("  ", maxMappingKeys+1) + "]}\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yaml := "publiccodeYmlVersion: \"0\"\n" + tt.yaml
			_, err = p.ParseStream(strings.NewReader(yaml))

			want := ValidationResults{ValidationError{
				Key:         "",
				Description: "YAML mapping has more than 1000 keys",
				Line:        maxMappingKeys + 3,
				Column:      3,
			}}
			if !reflect.DeepEqual(err, want) {
				t.Errorf("got %#v, want %#v", err, want)
			}
		})
	}
}
