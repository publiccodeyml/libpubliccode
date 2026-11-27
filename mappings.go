package publiccode

import (
	"github.com/goccy/go-yaml/token"
)

// maxMappingKeys is how many keys a block mapping may have. The YAML
// parser takes time quadratic in the keys of one block mapping: 100,000
// keys in a 1 MB file took 10 s, and remote files may be 20 MiB.
// publiccode.yml mappings have a few dozen keys, a description one per
// language.
const maxMappingKeys = 1000

// blockLevel is a block collection open at an indentation column.
type blockLevel struct {
	column   int
	sequence bool
	keys     int
	// explicit is set after a "? key" until its ": value" line.
	explicit bool
}

// findMappingOverflow returns the token of the first key past
// maxMappingKeys in a block mapping, or nil. It works on the tokens,
// before the parser builds the AST.
//
// Commas separate flow entries, which the parser reads in linear time.
// Without commas, mappings inside flow collections use the block parser.
func findMappingOverflow(tokens token.Tokens) *token.Token {
	var levels []blockLevel

	var flow [][]blockLevel

	for i, tk := range tokens {
		switch tk.Type { //nolint:exhaustive // other tokens don't open block collections.
		case token.DocumentHeaderType:
			levels = levels[:0]
			flow = flow[:0]
		case token.SequenceStartType, token.MappingStartType:
			flow = append(flow, levels)
			levels = nil
		case token.SequenceEndType, token.MappingEndType:
			if len(flow) > 0 {
				levels = flow[len(flow)-1]
				flow = flow[:len(flow)-1]
			}
		case token.CollectEntryType:
			if len(flow) > 0 {
				levels = nil
			}
		case token.SequenceEntryType:
			levels = enterSequence(levels, tk.Position.Column)
		case token.MappingKeyType:
			levels = enterMapping(levels, tk.Position.Column)
			level := &levels[len(levels)-1]
			level.keys++
			level.explicit = true

			if level.keys > maxMappingKeys {
				return tk
			}
		case token.MappingValueType:
			key := tk
			if i > 0 && tokens[i-1].Position.Line == tk.Position.Line {
				keyIndex := i - 1
				// Tags and anchors belong to the key, so their column
				// determines the mapping's indentation.
			properties:
				for keyIndex > 0 && tokens[keyIndex-1].Position.Line == tk.Position.Line {
					switch {
					case tokens[keyIndex-1].Type == token.TagType:
						keyIndex--
					case keyIndex > 1 && tokens[keyIndex-2].Type == token.AnchorType:
						keyIndex -= 2
					default:
						break properties
					}
				}

				key = tokens[keyIndex]
			}

			levels = enterMapping(levels, key.Position.Column)
			level := &levels[len(levels)-1]

			// The value of a "? key" was counted with its key.
			explicitValue := level.explicit && key == tk
			level.explicit = false

			if explicitValue {
				continue
			}

			level.keys++
			if level.keys > maxMappingKeys {
				return key
			}
		}
	}

	return nil
}

// enterMapping closes the collections deeper than column, and a sequence
// at column written under a key of the mapping there, then returns levels
// with the mapping at column last.
func enterMapping(levels []blockLevel, column int) []blockLevel {
	for len(levels) > 0 {
		top := levels[len(levels)-1]
		if top.column < column || (top.column == column && !top.sequence) {
			break
		}

		levels = levels[:len(levels)-1]
	}

	if len(levels) > 0 && levels[len(levels)-1].column == column {
		return levels
	}

	return append(levels, blockLevel{column: column})
}

// enterSequence closes the collections deeper than column and returns
// levels with the sequence at column last. A sequence may sit at the
// column of the key it belongs to, above that key's mapping.
func enterSequence(levels []blockLevel, column int) []blockLevel {
	for len(levels) > 0 && levels[len(levels)-1].column > column {
		levels = levels[:len(levels)-1]
	}

	if len(levels) > 0 && levels[len(levels)-1].column == column && levels[len(levels)-1].sequence {
		return levels
	}

	return append(levels, blockLevel{column: column, sequence: true})
}
