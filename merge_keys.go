package publiccode

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// keyBeforeMerge is a mapping key written before a merge key that brings in
// the same key.
type keyBeforeMerge struct {
	path  string
	token *token.Token
}

// findKeysBeforeMerge returns, in source order, the keys written before a
// merge key that brings in the same key.
//
// YAML says a key of the mapping itself wins over a merged one wherever it
// is written, but go-yaml keeps whichever comes last, so such a key would
// silently get the merged value.
func findKeysBeforeMerge(node ast.Node) []keyBeforeMerge {
	finder := unknownKeyFinder{
		anchors: indexAnchors(node),
		inside:  map[ast.Node]bool{},
	}

	var keys []keyBeforeMerge

	var walk func(node ast.Node, path string)

	walk = func(node ast.Node, path string) {
		switch n := node.(type) {
		case *ast.DocumentNode:
			walk(n.Body, path)
		case *ast.TagNode:
			walk(n.Value, path)
		case *ast.AnchorNode:
			walk(n.Value, path)
		case *ast.SequenceNode:
			for i, entry := range n.Values {
				walk(entry, fmt.Sprintf("%s[%d]", path, i))
			}
		case ast.MapNode:
			set := map[string]*token.Token{}

			iter := n.MapRange()
			for iter.Next() {
				key := iter.Key()
				if !key.IsMergeKey() {
					name, ok := finder.keyName(key)
					if ok {
						set[name] = key.GetToken()
					} else {
						name = key.GetToken().Value
					}

					walk(iter.Value(), joinKey(path, name))

					continue
				}

				// A mapping merging an alias of itself brings in nothing new.
				finder.inside[node] = true
				finder.eachKey(iter.Value(), func(_ *ast.MappingValueNode, name string, isString bool) {
					if tok, ok := set[name]; ok && isString {
						keys = append(keys, keyBeforeMerge{path: joinKey(path, name), token: tok})
						delete(set, name)
					}
				})
				delete(finder.inside, node)

				walk(iter.Value(), path)
			}
		}
	}

	walk(node, "")

	// A key is found when the merge key after it is.
	slices.SortStableFunc(keys, func(a, b keyBeforeMerge) int {
		return cmp.Compare(a.token.Position.Offset, b.token.Position.Offset)
	})

	return keys
}

// keysBeforeMergeErrors reports the keys that go-yaml would give the merged
// value instead of their own.
func keysBeforeMergeErrors(node ast.Node) ValidationResults {
	keys := findKeysBeforeMerge(node)
	ve := make(ValidationResults, 0, len(keys))

	for _, key := range keys {
		ve = append(ve, ValidationError{
			Key:         key.path,
			Description: `set before a "<<" merge key that sets it too, write "<<" first`,
			Line:        key.token.Position.Line,
			Column:      key.token.Position.Column,
		})
	}

	return ve
}

// mergedAliasFinder finds the first alias under a merge key that brings in the
// value starting at tok.
type mergedAliasFinder struct {
	anchors anchorIndex
	tok     *token.Token
	inside  map[*ast.AnchorNode]bool
	found   *ast.AliasNode
}

// findMergedAlias returns the alias that merges the anchored value starting at
// tok, or nil. When that value is not a mapping the decoder reports tok, while
// the wrong value is the alias.
func findMergedAlias(root ast.Node, tok *token.Token) *ast.AliasNode {
	f := &mergedAliasFinder{
		anchors: indexAnchors(root),
		tok:     tok,
		inside:  map[*ast.AnchorNode]bool{},
	}
	ast.Walk(f, root)

	return f.found
}

//nolint:ireturn // ast.Walk needs a Visitor back.
func (f *mergedAliasFinder) Visit(node ast.Node) ast.Visitor {
	if f.found != nil {
		return nil
	}

	if entry, ok := node.(*ast.MappingValueNode); ok && entry.Key.IsMergeKey() {
		f.found = f.find(entry.Value)
	}

	return f
}

func (f *mergedAliasFinder) find(value ast.Node) *ast.AliasNode {
	switch n := value.(type) {
	case *ast.AnchorNode:
		return f.find(n.Value)
	case *ast.SequenceNode:
		for _, item := range n.Values {
			if alias := f.find(item); alias != nil {
				return alias
			}
		}
	case *ast.AliasNode:
		anchor := f.anchors.resolve(n)
		// An anchor can hold an alias of itself.
		if anchor == nil || f.inside[anchor] {
			return nil
		}

		f.inside[anchor] = true
		defer delete(f.inside, anchor)

		if anchor.Value.GetToken() == f.tok || f.find(anchor.Value) != nil {
			return n
		}
	}

	return nil
}
