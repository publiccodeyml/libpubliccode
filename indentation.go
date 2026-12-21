package publiccode

import (
	"fmt"
	"strings"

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

// continuedScalarMessage is the go-yaml message for a key indented
// deeper than a key with an unquoted value. go-yaml reads the value and
// the deeper line as one plain scalar spanning both lines, then fails on
// the colon after it, and reports the error at the start of the value.
const continuedScalarMessage = "mapping value is not allowed in this context"

// listItemKeyMessage is the go-yaml message for a key on the lines
// under a list item written as plain text, as with "versionMin" under
// "- Oracle". go-yaml reads the item and the key as one plain scalar
// and reports the error at the start of the item.
const listItemKeyMessage = "unexpected key name"

// overIndentedDescription describes the syntax error at tk when the
// error comes from a line indented deeper than the key above it whose
// value is already complete, and returns the line and column where that
// line starts. It returns "" for any other syntax error. When the line
// also sits left of a key nested in that value, it falls between two
// levels and the message names both keys.
//
// go-yaml reports this case with no distinct error type, so it is
// recognized from its message and the keys are found from the tokens.
func overIndentedDescription(message string, tk *token.Token) (string, int, int) {
	if tk == nil || tk.Position == nil {
		return "", 0, 0
	}

	if message == continuedScalarMessage {
		return continuedScalarDescription(tk)
	}

	if message == listItemKeyMessage {
		return listItemKeyDescription(tk)
	}

	if !indentationMessages[message] {
		return "", 0, 0
	}

	entry := tk.Type == token.SequenceEntryType

	return overIndentedLineDescription(tk.Position.Line, tk.Position.Column, previousSignificant(tk), entry),
		tk.Position.Line, tk.Position.Column
}

// continuedScalarDescription handles an unquoted value tk that go-yaml
// continued onto the next lines up to a colon: the last of those lines
// is the over-indented key.
func continuedScalarDescription(tk *token.Token) (string, int, int) {
	next := tk.Next
	if tk.Type != token.StringType || next == nil || next.Type != token.MappingValueType ||
		next.Position == nil || next.Position.Line <= tk.Position.Line {
		return "", 0, 0
	}

	lastLine := tk.Origin[strings.LastIndexByte(tk.Origin, '\n')+1:]
	line := next.Position.Line
	column := len(lastLine) - len(strings.TrimLeft(lastLine, " \t")) + 1

	description := overIndentedLineDescription(line, column, tk, false)
	if description == "" {
		return "", 0, 0
	}

	return description, line, column
}

// listItemKeyDescription handles a list item tk written as plain text
// that go-yaml continued onto the next lines up to a colon: the last of
// those lines is a key under an item that already has a value.
func listItemKeyDescription(tk *token.Token) (string, int, int) {
	next := tk.Next
	if tk.Type != token.StringType || next == nil || next.Type != token.MappingValueType ||
		next.Position == nil || next.Position.Line <= tk.Position.Line {
		return "", 0, 0
	}

	if entry := previousSignificant(tk); entry == nil || entry.Type != token.SequenceEntryType {
		return "", 0, 0
	}

	lines := strings.Split(tk.Origin, "\n")
	if len(lines) < 2 {
		return "", 0, 0
	}

	// The value of an item may start on a line after the "-".
	item := ""
	for _, l := range lines[:len(lines)-1] {
		if item = strings.TrimSpace(l); item != "" {
			break
		}
	}

	if item == "" {
		return "", 0, 0
	}

	lastLine := lines[len(lines)-1]
	column := len(lastLine) - len(strings.TrimLeft(lastLine, " \t")) + 1

	return fmt.Sprintf(
		"line is indented under list item %q on line %d, which already has a value: "+
			"align it with the key it belongs to",
		item, tk.Position.Line,
	), next.Position.Line, column
}

// overIndentedLineDescription describes the line starting at line and
// column, after the token prev, when it is indented deeper than the key
// above it whose value is already complete, or returns "". entry tells
// whether the line starts a list item: such a line can only be aligned
// with the list item above it.
func overIndentedLineDescription(line, column int, prev *token.Token, entry bool) string {
	if prev == nil || prev.Position.Line >= line {
		return ""
	}

	hasValue := false

	var child, item *token.Token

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

		// A list item counts only when no key between it and the line is
		// indented less than it: such a key starts another value.
		if t.Type == token.SequenceEntryType && t.Position.Column > column &&
			(child == nil || t.Position.Column < child.Position.Column) &&
			(item == nil || t.Position.Column < item.Position.Column) {
			item = t
		}

		if t.Type != token.MappingValueType {
			hasValue = true

			continue
		}

		key := previousSignificant(t)
		if key == nil {
			continue
		}

		if key.Position.Column >= column {
			if key.Position.Column > column &&
				(child == nil || key.Position.Column < child.Position.Column) {
				child = key
			}

			continue
		}

		if !hasValue || key.Position.Line >= line {
			return ""
		}

		if entry && item != nil {
			return fmt.Sprintf(
				"list item is indented less than the list item on line %d and deeper than key %q on line %d: "+
					"align it with the list item on line %d",
				item.Position.Line, key.Value, key.Position.Line, item.Position.Line,
			)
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

// unindentedBlockDescription recognizes text following an empty block
// scalar whose indentation does not put it under the mapping key, and
// returns the position of that text.
func unindentedBlockDescription(tk *token.Token) (string, int, int) {
	if tk == nil || tk.Position == nil {
		return "", 0, 0
	}

	// A key on its own line after the header is a new mapping entry.
	if next := nextSignificant(tk); next != nil && next.Type == token.MappingValueType {
		return "", 0, 0
	}

	text := tk
	for text != nil && text.Position != nil && (text.Type == token.CommentType || text.Value == "") {
		text = text.Next
	}

	if text == nil || text.Position == nil {
		return "", 0, 0
	}

	header := previousSignificant(tk)
	// The lexer inserts a scalar for the empty block before the text.
	if header != nil && header.Type == token.StringType && strings.TrimSpace(header.Value) == "" {
		header = previousSignificant(header)
	}

	if header == nil || (header.Type != token.FoldedType && header.Type != token.LiteralType) ||
		header.Position == nil || header.Position.Line >= tk.Position.Line {
		return "", 0, 0
	}

	colon := previousSignificant(header)
	if colon == nil || colon.Type != token.MappingValueType {
		return "", 0, 0
	}

	key := previousSignificant(colon)
	if key == nil || key.Position == nil || text.Position.Column > key.Position.Column {
		return "", 0, 0
	}

	return fmt.Sprintf(
		"multiline text must be indented deeper than key %q on line %d",
		key.Value, key.Position.Line,
	), text.Position.Line, text.Position.Column
}

// nextSignificant returns the token after tk, skipping comments.
func nextSignificant(tk *token.Token) *token.Token {
	for t := tk.Next; t != nil; t = t.Next {
		if t.Type != token.CommentType {
			return t
		}
	}

	return nil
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

// tabIndentedDescription recognizes an invalid token on a line whose
// indentation contains a tab, which YAML does not allow, and returns
// the line and column of that tab.
func tabIndentedDescription(source []byte, tk *token.Token) (string, int, int) {
	if tk == nil || tk.Type != token.InvalidType || tk.Position == nil || tk.Position.Line < 1 {
		return "", 0, 0
	}

	text := strings.ReplaceAll(string(source), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	lines := strings.SplitN(text, "\n", tk.Position.Line+1)
	if len(lines) < tk.Position.Line {
		return "", 0, 0
	}

	line := lines[tk.Position.Line-1]
	indentation := line[:len(line)-len(strings.TrimLeft(line, " \t"))]

	tab := strings.IndexByte(indentation, '\t')
	if tab < 0 {
		return "", 0, 0
	}

	return "line is indented with a tab, but YAML indentation allows only spaces: replace the tab with spaces",
		tk.Position.Line, tab + 1
}
