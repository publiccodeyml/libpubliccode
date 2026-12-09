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
