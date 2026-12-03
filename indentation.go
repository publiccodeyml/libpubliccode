package publiccode

import (
	"fmt"

	"github.com/goccy/go-yaml/token"
)

// indentationMessages are the go-yaml messages for a misindented line.
// go-yaml raises the first when the line is deeper than a key whose
// value is complete, and the second when the line is left over after
// the document, as with a line between two indentation levels. Other
// syntax errors, such as an unclosed flow collection, can also be
// raised on an indented line, and realigning that line does not fix
// them.
var indentationMessages = map[string]bool{
	"value is not allowed in this context. map key-value is pre-defined": true,
	"value is not allowed in this context":                               true,
}

// overIndentedDescription describes the syntax error at tk when tk
// starts a line indented deeper than the key above it whose value is
// already complete, or returns "" for any other syntax error. When tk
// also sits left of a key nested in that value, the line falls between
// two levels and the message names both keys.
//
// go-yaml reports this case with no distinct error type, so it is
// recognized from its message and the keys are found from the tokens.
func overIndentedDescription(message string, tk *token.Token) string {
	if !indentationMessages[message] || tk == nil || tk.Position == nil {
		return ""
	}

	prev := previousSignificant(tk)
	if prev == nil || prev.Position.Line >= tk.Position.Line {
		return ""
	}

	hasValue := false

	var child *token.Token

	// Keys inside a flow collection, such as "license" in
	// "legal: {license: MIT}", are not indentation levels.
	flowDepth := 0

	for t := prev; t != nil; t = t.Prev {
		if t.Type == token.CommentType {
			continue
		}

		if t.Type == token.MappingEndType || t.Type == token.SequenceEndType {
			flowDepth++
			hasValue = true

			continue
		}

		if t.Type == token.MappingStartType || t.Type == token.SequenceStartType {
			if flowDepth == 0 {
				return ""
			}

			flowDepth--

			continue
		}

		if flowDepth > 0 {
			continue
		}

		if t.Type != token.MappingValueType {
			hasValue = true

			continue
		}

		key := previousSignificant(t)
		if key == nil {
			continue
		}

		if key.Position.Column >= tk.Position.Column {
			if key.Position.Column > tk.Position.Column &&
				(child == nil || key.Position.Column < child.Position.Column) {
				child = key
			}

			continue
		}

		if !hasValue || key.Position.Line >= tk.Position.Line {
			return ""
		}

		if child != nil {
			return fmt.Sprintf(
				"line is indented less than key %q on line %d and deeper than key %q on line %d: "+
					"align it with one of them",
				child.Value, child.Position.Line, key.Value, key.Position.Line,
			)
		}

		return fmt.Sprintf(
			"line is indented deeper than key %q on line %d, which already has a value: "+
				"align it with the key it belongs to",
			key.Value, key.Position.Line,
		)
	}

	return ""
}

// previousSignificant returns the token before tk, skipping comments.
func previousSignificant(tk *token.Token) *token.Token {
	for t := tk.Prev; t != nil; t = t.Prev {
		if t.Type != token.CommentType {
			return t
		}
	}

	return nil
}
