package publiccode

import (
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

type positionSet map[token.Position]bool

// wrongTypeFinder tells which keys hold a value that recovery replaced
// because of its type. It compares positions in the source, since aliases
// and merge keys can bring the same value to several keys.
type wrongTypeFinder struct {
	root      ast.Node
	positions positionSet
	keys      unknownKeyFinder
}

func newWrongTypeFinder(file *ast.File, positions positionSet) *wrongTypeFinder {
	root := file.Docs[0].Body

	return &wrongTypeFinder{
		root:      root,
		positions: positions,
		keys: unknownKeyFinder{
			anchors: indexAnchors(root),
			inside:  map[ast.Node]bool{},
		},
	}
}

// covers reports whether the value of key, or one it is inside of, had the
// wrong type.
func (f *wrongTypeFinder) covers(key string) bool {
	return len(f.positions) > 0 && f.walk(f.root, key)
}

func (f *wrongTypeFinder) walk(node ast.Node, key string) bool {
	if node == nil {
		return false
	}

	if f.positions[*node.GetToken().Position] {
		return true
	}

	switch n := node.(type) {
	case *ast.TagNode:
		return f.walk(n.Value, key)
	case *ast.AnchorNode:
		return f.walk(n.Value, key)
	case *ast.AliasNode:
		anchor := f.keys.anchors.resolve(n)
		// An anchor can hold an alias of itself.
		if anchor == nil || f.keys.inside[n] {
			return false
		}

		f.keys.inside[n] = true
		defer delete(f.keys.inside, n)

		return f.walk(anchor.Value, key)
	case *ast.SequenceNode:
		index, rest, _ := strings.Cut(strings.TrimPrefix(key, "["), "]")

		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || i >= len(n.Values) {
			return false
		}

		return f.walk(n.Values[i], strings.TrimPrefix(rest, "."))
	case ast.MapNode:
		// The decoder keeps the last value of a key that is merged and
		// then set again.
		values := map[string]ast.Node{}

		f.keys.eachKey(node, func(entry *ast.MappingValueNode, name string, _ bool) {
			if _, ok := cutKey(key, name); ok {
				values[name] = entry.Value
			}
		})

		// A mapping replaced as a whole takes along the keys it would have
		// merged here, except the ones set again after it.
		merged := false

		iter := n.MapRange()
		for iter.Next() {
			if iter.Key().IsMergeKey() {
				merged = merged || f.walk(iter.Value(), key)
			} else if name, ok := f.keys.keyName(iter.Key()); ok {
				if _, ok := cutKey(key, name); ok {
					merged = false
				}
			}
		}

		if merged {
			return true
		}

		for name, value := range values {
			if rest, _ := cutKey(key, name); f.walk(value, rest) {
				return true
			}
		}
	}

	return false
}

// cutKey returns what follows name in the path key. Map keys can be in
// brackets, as in "description[en-GB].features".
func cutKey(key, name string) (string, bool) {
	rest, ok := strings.CutPrefix(key, "["+name+"]")
	if !ok {
		rest, ok = strings.CutPrefix(key, name)
	}

	if !ok || (rest != "" && rest[0] != '.' && rest[0] != '[') {
		return "", false
	}

	return strings.TrimPrefix(rest, "."), true
}
