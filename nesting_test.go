package publiccode

import (
	"strconv"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/lexer"
)

// blockSequences returns n block sequences, each indented under an entry
// of the one before.
func blockSequences(n int) string {
	var b strings.Builder

	for i := range n {
		b.WriteString(strings.Repeat(" ", 2*i) + "-\n")
	}

	return b.String()
}

// indentlessSequences alternates mappings and sequences at the same column.
func indentlessSequences(n int) string {
	var b strings.Builder

	for i := range n {
		indent := strings.Repeat(" ", 2*i)
		b.WriteString(indent + "a:\n" + indent + "-\n")
	}

	return b.String()
}

// propertyKeys alternates keys with and without YAML properties.
func propertyKeys(n int, property string) string {
	var b strings.Builder

	for i := range n {
		b.WriteString(strings.Repeat(" ", 2*i))
		if i%2 == 0 {
			b.WriteString(strings.ReplaceAll(property, "%d", strconv.Itoa(i)))
		}
		b.WriteString("k:\n")
	}
	b.WriteString(strings.Repeat(" ", 2*n) + "leaf\n")

	return b.String()
}

// aliasKeys alternates alias and ordinary keys with one space of indentation.
func aliasKeys(n int) string {
	var b strings.Builder

	b.WriteString("publiccodeYmlVersion: &a \"0\"\nfoo:\n")
	for i := range n {
		b.WriteString(strings.Repeat(" ", i+1))
		if i%2 == 0 {
			b.WriteString("*a :\n")
		} else {
			b.WriteString("k:\n")
		}
	}
	b.WriteString(strings.Repeat(" ", n+1) + "leaf\n")

	return b.String()
}

func TestFindNestingOverflow(t *testing.T) {
	flow := func(n int) string {
		return "a: " + strings.Repeat("[", n-1) + strings.Repeat("]", n-1) + "\n"
	}

	tests := []struct {
		name string
		yaml string
		// line and column of the token reported, 0 for none
		line, column int
	}{
		{"indentless at the limit", indentlessSequences(maxNestingDepth / 2), 0, 0},
		{"indentless past the limit", indentlessSequences(60), 101, 102},
		{
			"indentless siblings",
			"a:\n- x\n- y\nb: z\n" + blockSequences(maxNestingDepth-1),
			0, 0,
		},
		{"implicit flow mappings at the limit", strings.Repeat("[a: ", 50) + "x" + strings.Repeat("]", 50), 0, 0},
		{
			"implicit flow mappings past the limit",
			"publiccodeYmlVersion: \"0\"\nfoo: " + strings.Repeat("[a: ", 60) + "x" + strings.Repeat("]", 60),
			2, 203,
		},
		{"implicit mapping siblings", "[" + strings.Repeat("a: x, ", 120) + "a: x]", 0, 0},
		{"explicit flow mapping", "[? a: [x], b: [y]]", 0, 0},
		{"collection key past the limit", "[" + strings.Repeat("[", 99) + strings.Repeat("]", 99) + ": x]", 1, 100},
		{"alias keys at the limit", aliasKeys(99), 0, 0},
		{"alias keys past the limit", aliasKeys(120), 102, 102},
		{"anchor keys at the limit", propertyKeys(100, "&a%d "), 0, 0},
		{"anchor keys past the limit", propertyKeys(120, "&a%d "), 101, 208},
		{"tag keys at the limit", propertyKeys(100, "!!str "), 0, 0},
		{"tag keys past the limit", propertyKeys(120, "!!str "), 101, 207},
		{"anchor and tag keys", propertyKeys(100, "&a%d !!str "), 0, 0},
		{"tag and anchor keys", propertyKeys(100, "!!str &a%d "), 0, 0},
		{"flat", "a: [x, y]\nb: {c: d}\n", 0, 0},
		{"flow at the limit", flow(maxNestingDepth), 0, 0},
		{"flow past the limit", flow(maxNestingDepth + 1), 1, 4 + maxNestingDepth - 1},
		{
			"flow mappings past the limit",
			strings.Repeat("{a: ", maxNestingDepth+1) + "x" + strings.Repeat("}", maxNestingDepth+1) + "\n",
			1, 1 + 4*maxNestingDepth,
		},
		{"block at the limit", blockSequences(maxNestingDepth), 0, 0},
		{"block past the limit", blockSequences(maxNestingDepth + 1), maxNestingDepth + 1, 1 + 2*maxNestingDepth},
		{"compact sequences past the limit", strings.Repeat("- ", maxNestingDepth+1) + "x\n", 1, 1 + 2*maxNestingDepth},
		{
			"siblings",
			strings.Repeat("a: "+strings.Repeat("[", maxNestingDepth-1)+strings.Repeat("]", maxNestingDepth-1)+"\n", 3),
			0, 0,
		},
		{
			"explicit keys",
			strings.Repeat("? x\n: y\n", 3) + blockSequences(maxNestingDepth-1),
			0, 0,
		},
		{
			"flow inside block",
			"a:\n  b: " + strings.Repeat("[", maxNestingDepth-1) + strings.Repeat("]", maxNestingDepth-1) + "\n",
			2, 6 + maxNestingDepth - 2,
		},
		{
			"documents",
			blockSequences(maxNestingDepth) + "---\n" + blockSequences(maxNestingDepth),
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
			if tk := findNestingOverflow(tokens); tk != nil {
				line, column = tk.Position.Line, tk.Position.Column
			}

			if line != tt.line || column != tt.column {
				t.Errorf("got token at %d:%d, want %d:%d", line, column, tt.line, tt.column)
			}
		})
	}
}
