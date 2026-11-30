package publiccode

import (
	"fmt"

	"github.com/goccy/go-yaml/ast"
)

// maxAliasNodes is how many nodes the aliases of a document may add to it
// once expanded. The decoder copies the anchored value at each alias, so
// anchors that alias each other grow a small document exponentially.
// Files that reuse a few values stay far below this.
const maxAliasNodes = 10_000

// maxAliasBytes bounds the scalar content copied by aliases. Strings can
// share memory during decoding but are written in full at every YAML export.
const maxAliasBytes = 4 << 20

type aliasSize struct {
	nodes int
	bytes int
}

func (s aliasSize) add(other aliasSize) aliasSize {
	return aliasSize{
		nodes: min(s.nodes+other.nodes, maxAliasNodes+1),
		bytes: min(s.bytes+other.bytes, maxAliasBytes+1),
	}
}

type aliasOverflow struct {
	*ast.AliasNode

	description string
}

// anchorIndex maps anchor names to the anchors with that name, in source
// order, including those under keys a decode never reaches.
type anchorIndex map[string][]*ast.AnchorNode

func indexAnchors(node ast.Node) anchorIndex {
	anchors := anchorIndex{}
	ast.Walk(anchors, node)

	return anchors
}

//nolint:ireturn // ast.Walk needs a Visitor back.
func (a anchorIndex) Visit(node ast.Node) ast.Visitor {
	if anchor, ok := node.(*ast.AnchorNode); ok {
		name := anchor.Name.GetToken().Value
		a[name] = append(a[name], anchor)
	}

	return a
}

// resolve returns the last anchor named like the alias that precedes it,
// as YAML says an alias refers to the most recent anchor, or nil.
func (a anchorIndex) resolve(alias *ast.AliasNode) *ast.AnchorNode {
	tok := alias.Value.GetToken()

	var target *ast.AnchorNode

	for _, anchor := range a[tok.Value] {
		if anchor.GetToken().Position.Offset >= tok.Position.Offset {
			break
		}

		target = anchor
	}

	return target
}

// aliasExpansion counts the nodes a document has once its aliases are
// expanded, including their scalar bytes, in time linear in the document size.
type aliasExpansion struct {
	anchors anchorIndex
	sizes   map[*ast.AnchorNode]aliasSize
	inside  map[*ast.AnchorNode]bool
	added   aliasSize
	over    *aliasOverflow
}

// findAliasOverflow returns the alias that takes expansion past either
// budget, in source order, or nil.
func findAliasOverflow(node ast.Node) *aliasOverflow {
	e := aliasExpansion{
		anchors: indexAnchors(node),
		sizes:   map[*ast.AnchorNode]aliasSize{},
		inside:  map[*ast.AnchorNode]bool{},
	}
	ast.Walk(&e, node)

	return e.over
}

//nolint:ireturn // ast.Walk needs a Visitor back.
func (e *aliasExpansion) Visit(node ast.Node) ast.Visitor {
	if e.over != nil {
		return nil
	}

	alias, ok := node.(*ast.AliasNode)
	if !ok {
		return e
	}

	e.added = e.added.add(e.size(alias))
	if e.added.nodes > maxAliasNodes {
		e.over = &aliasOverflow{alias, fmt.Sprintf("YAML aliases expand to more than %d nodes", maxAliasNodes)}
	} else if e.added.bytes > maxAliasBytes {
		e.over = &aliasOverflow{alias, fmt.Sprintf("YAML aliases expand to more than %d scalar bytes", maxAliasBytes)}
	}

	return nil
}

// size returns the nodes and scalar bytes under node with aliases expanded,
// capped just past their respective limits.
func (e *aliasExpansion) size(node ast.Node) aliasSize {
	switch n := node.(type) {
	case nil:
		return aliasSize{}
	case *ast.DocumentNode:
		return e.size(n.Body)
	case *ast.TagNode:
		return e.size(n.Value)
	case *ast.AnchorNode:
		return e.anchorSize(n)
	case *ast.AliasNode:
		anchor := e.anchors.resolve(n)
		if anchor == nil {
			return aliasSize{nodes: 1}
		}

		return e.anchorSize(anchor)
	case *ast.MappingKeyNode:
		return e.size(n.Value)
	case *ast.MappingValueNode:
		return e.size(n.Key).add(e.size(n.Value))
	case *ast.MappingNode:
		total := aliasSize{nodes: 1}
		for _, value := range n.Values {
			total = total.add(e.size(value))
		}

		return total
	case *ast.SequenceNode:
		total := aliasSize{nodes: 1}
		for _, value := range n.Values {
			total = total.add(e.size(value))
		}

		return total
	case *ast.StringNode:
		return aliasSize{nodes: 1, bytes: min(len(n.Value), maxAliasBytes+1)}
	case *ast.LiteralNode:
		return e.size(n.Value)
	default:
		return aliasSize{nodes: 1, bytes: min(len(n.GetToken().Value), maxAliasBytes+1)}
	}
}

func (e *aliasExpansion) anchorSize(anchor *ast.AnchorNode) aliasSize {
	if size, ok := e.sizes[anchor]; ok {
		return size
	}

	// An anchor can hold an alias of itself, "&a [*a]", which the decoder
	// doesn't expand.
	if e.inside[anchor] {
		return aliasSize{nodes: 1}
	}

	e.inside[anchor] = true
	size := e.size(anchor.Value)
	delete(e.inside, anchor)

	e.sizes[anchor] = size

	return size
}
