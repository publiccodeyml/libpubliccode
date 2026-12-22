package publiccode

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
)

// dropWrongTypeAliases checks each alias against the type at its use site.
// go-yaml can report the anchor's token instead, which would make recovery
// replace a different field. Only direct type failures are handled here:
// failures inside the anchored value still need the full decoder context.
func dropWrongTypeAliases(
	root ast.Node, typ reflect.Type, file *ast.File, budget int,
) (ValidationResults, positionSet) {
	f := unknownKeyFinder{
		anchors: indexAnchors(root),
		inside:  map[ast.Node]bool{},
	}
	visited := map[visit]bool{}
	wrongTypes := positionSet{}

	var (
		results ValidationResults
		walk    func(*ast.Node, reflect.Type, string)
	)

	walk = func(slot *ast.Node, typ reflect.Type, path string) {
		if *slot == nil {
			return
		}

		for typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}

		if alias, ok := (*slot).(*ast.AliasNode); ok {
			anchor := f.anchors.resolve(alias)
			if anchor == nil || budget <= 0 {
				return
			}

			budget--

			err := decodeNode(anchor.Value, reflect.New(typ).Interface())

			var (
				yamlErr     yaml.Error
				typeErr     *yaml.TypeError
				nodeErr     *yaml.UnexpectedNodeTypeError
				overflowErr *yaml.OverflowError
			)
			if (errors.As(err, &typeErr) || errors.As(err, &nodeErr) || errors.As(err, &overflowErr)) &&
				errors.As(err, &yamlErr) && yamlErr.GetToken() == anchor.Value.GetToken() {
				results = append(results, decodeError(file, path, alias.GetToken(), wrongTypeDescription(yamlErr)))
				wrongTypes[*alias.GetToken().Position] = true

				nullify(root, slot)
			}

			return
		}

		v := visit{node: *slot, typ: typ}
		if visited[v] {
			return
		}

		visited[v] = true

		switch n := (*slot).(type) {
		case *ast.AnchorNode:
			walk(&n.Value, typ, path)

			return
		case *ast.TagNode:
			walk(&n.Value, typ, path)

			return
		}

		if hasCustomUnmarshaler(typ) {
			return
		}

		switch typ.Kind() { //nolint:exhaustive // only containers have child values
		case reflect.Struct:
			fields := structFields(typ)

			f.eachKey(*slot, func(entry *ast.MappingValueNode, name string, isString bool) {
				if field, ok := fields[name]; ok && isString {
					walk(&entry.Value, field, joinKey(path, name))
				}
			})
		case reflect.Map:
			f.eachKey(*slot, func(entry *ast.MappingValueNode, name string, isString bool) {
				if isString {
					walk(&entry.Value, typ.Elem(), joinKey(path, name))
				}
			})
		case reflect.Slice, reflect.Array:
			if seq, ok := (*slot).(*ast.SequenceNode); ok {
				for i := range seq.Values {
					walk(&seq.Values[i], typ.Elem(), fmt.Sprintf("%s[%d]", path, i))
				}
			}
		}
	}
	walk(&root, typ, "")

	return results, wrongTypes
}
