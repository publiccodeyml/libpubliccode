package publiccode

import (
	"github.com/goccy/go-yaml/token"
)

// maxNestingDepth is how many collections a document may nest. The YAML
// parser uses memory quadratic in the depth, so a few hundred kilobytes
// of brackets take gigabytes before any check on the AST can run.
// publiccode.yml keys nest a handful of levels.
const maxNestingDepth = 100

// findNestingOverflow returns the token that opens a collection past
// maxNestingDepth levels, or nil. It works on the tokens, before the
// parser builds the AST.
//
// Block collections track their column and kind: an indentless sequence
// can share its column with its parent mapping. Flow collections count
// their brackets and implicit mappings inside sequences.
func findNestingOverflow(tokens token.Tokens) *token.Token {
	var block []blockCollection

	flow := 0

	var implicit []bool

	starts := implicitMappingStarts(tokens)

	for i, tk := range tokens {
		opens := false

		if starts[i] {
			implicit[len(implicit)-1] = true

			flow++
			if len(block)+flow > maxNestingDepth {
				return tk
			}
		}

		switch tk.Type { //nolint:exhaustive // other tokens don't nest.
		case token.DocumentHeaderType:
			block = block[:0]
			flow = 0
			implicit = implicit[:0]
		case token.SequenceStartType, token.MappingStartType:
			flow++

			implicit = append(implicit, false)
			opens = true
		case token.SequenceEndType, token.MappingEndType:
			if len(implicit) > 0 {
				if implicit[len(implicit)-1] {
					flow--
				}

				implicit = implicit[:len(implicit)-1]
			}

			flow = max(flow-1, 0)
		case token.CollectEntryType:
			if len(implicit) > 0 && implicit[len(implicit)-1] {
				flow--
				implicit[len(implicit)-1] = false
			}
		case token.SequenceEntryType, token.MappingKeyType:
			if flow == 0 {
				block = enterBlock(block, tk.Position.Column, tk.Type == token.SequenceEntryType)
				opens = true
			}
		case token.MappingValueType:
			if flow == 0 {
				block = enterBlock(block, keyColumn(tokens, i), false)
				opens = true
			}
		}

		if opens && len(block)+flow > maxNestingDepth {
			return tk
		}
	}

	return nil
}

// keyColumn returns the column of the key before the mapping value
// indicator at tokens[i], including alias indicators, anchors and tags.
// It returns the indicator's own column when the key isn't on its line,
// as after an explicit "? key".
func keyColumn(tokens token.Tokens, i int) int {
	value := tokens[i]
	if i > 0 && tokens[i-1].Position.Line == value.Position.Line {
		key := i - 1
		for key > 0 && tokens[key-1].Position.Line == value.Position.Line {
			switch {
			case tokens[key-1].Type == token.TagType || tokens[key-1].Type == token.AliasType:
				key--
			case key > 1 && tokens[key-2].Type == token.AnchorType &&
				tokens[key-2].Position.Line == value.Position.Line:
				key -= 2
			default:
				return tokens[key].Position.Column
			}
		}

		return tokens[key].Position.Column
	}

	return value.Position.Column
}

type blockCollection struct {
	column   int
	sequence bool
}

func enterBlock(block []blockCollection, column int, sequence bool) []blockCollection {
	for len(block) > 0 {
		parent := block[len(block)-1]
		if parent.column < column || (parent.column == column && !parent.sequence && sequence) {
			break
		}

		block = block[:len(block)-1]
	}

	return append(block, blockCollection{column: column, sequence: sequence})
}

// implicitMappingStarts marks the first token of each flow sequence item
// containing a mapping. Looking ahead also counts the mapping around a
// collection used as its key, before traversing that key.
func implicitMappingStarts(tokens token.Tokens) map[int]bool {
	type collection struct {
		sequence bool
		item     int
	}

	var stack []collection

	starts := make(map[int]bool)

	for i, tk := range tokens {
		switch tk.Type { //nolint:exhaustive // only flow delimiters and mapping indicators matter.
		case token.DocumentHeaderType:
			stack = stack[:0]
		case token.SequenceStartType, token.MappingStartType:
			stack = append(stack, collection{sequence: tk.Type == token.SequenceStartType, item: i + 1})
		case token.SequenceEndType, token.MappingEndType:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case token.CollectEntryType:
			if len(stack) > 0 {
				stack[len(stack)-1].item = i + 1
			}
		case token.MappingKeyType, token.MappingValueType:
			if len(stack) > 0 && stack[len(stack)-1].sequence {
				starts[stack[len(stack)-1].item] = true
			}
		}
	}

	return starts
}
