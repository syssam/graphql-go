package fed

import (
	"errors"
	"fmt"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/syssam/graphql-go/internal/fedlink"
)

// checkFieldSets reports a @key, @requires or @provides that selects a field
// its type does not have, or that is written in a way a field set may not be.
//
// The first composes into a router that fetches nothing from this subgraph,
// or fetches with a representation missing what a resolver reads, and the
// second does not compose at all. The SDL says so at start-up, which is when
// it should be said rather than at the first fetch that quietly returns
// null, or in the pipeline that runs composition.
//
// Whether a field @requires or @provides names is @external is left to
// composition: what may stand in for it differs between federation versions,
// and a check here that disagreed would refuse a subgraph the router accepts.
func checkFieldSets(doc *ast.SchemaDocument, names fedlink.Spellings) error {
	types := map[string]*ast.Definition{}
	index := func(defs ast.DefinitionList) {
		for _, def := range defs {
			if prev, ok := types[def.Name]; ok {
				// An extension adds to what the base declared, and a field
				// set may select a field from either.
				prev.Fields = append(prev.Fields, def.Fields...)
				continue
			}
			cp := *def
			cp.Fields = append(ast.FieldList(nil), def.Fields...)
			types[def.Name] = &cp
		}
	}
	index(doc.Definitions)
	index(doc.Extensions)

	for _, defs := range []ast.DefinitionList{doc.Definitions, doc.Extensions} {
		for _, def := range defs {
			for _, d := range def.Directives {
				if names.Is(d.Name, "key") {
					use := fieldSetUse{directive: d.Name, at: def.Name, key: true}
					if err := use.check(types, def.Name, d); err != nil {
						return err
					}
				}
			}
			for _, fd := range def.Fields {
				if err := checkFieldDirectives(types, names, def, fd); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// checkFieldDirectives checks the field sets of the @requires and @provides
// on one field. @requires selects from the type the field is on, the fields
// the router must fetch elsewhere before resolving it; @provides selects from
// the type the field returns, the fields this subgraph resolves for it.
func checkFieldDirectives(types map[string]*ast.Definition, names fedlink.Spellings, def *ast.Definition, fd *ast.FieldDefinition) error {
	at := def.Name + "." + fd.Name
	for _, d := range fd.Directives {
		switch {
		case names.Is(d.Name, "requires"):
			use := fieldSetUse{directive: d.Name, at: at, arguments: true}
			if err := use.check(types, def.Name, d); err != nil {
				return err
			}
		case names.Is(d.Name, "provides"):
			ret := fd.Type.Name()
			if inner, ok := types[ret]; !ok || !inner.IsCompositeType() {
				return fmt.Errorf("fed: @%s on %s, which returns %s: only a field returning an object, an interface or a union provides fields", d.Name, at, ret)
			}
			use := fieldSetUse{directive: d.Name, at: at}
			if err := use.check(types, ret, d); err != nil {
				return err
			}
		}
	}
	return nil
}

// fieldSetUse is one directive's field set: which directive takes it, where
// it is applied, and what that directive lets it contain.
type fieldSetUse struct {
	// directive is the directive's name as the SDL spells it, and at the
	// type or field coordinate it is applied to.
	directive, at string
	// key adds what composition refuses in a key alone: a fragment, and a
	// field that is a list, an interface or a union
	// (KEY_FIELDS_SELECT_INVALID_TYPE).
	key bool
	// arguments lets a selected field declare arguments and be passed them,
	// which @requires may do and @key and @provides may not
	// (KEY_FIELDS_HAS_ARGS, PROVIDES_FIELDS_HAS_ARGS).
	arguments bool
}

// check parses d's fields argument and checks it against typeName.
func (u fieldSetUse) check(types map[string]*ast.Definition, typeName string, d *ast.Directive) error {
	arg := d.Arguments.ForName("fields")
	if arg == nil || arg.Value == nil || (arg.Value.Kind != ast.StringValue && arg.Value.Kind != ast.BlockValue) {
		return fmt.Errorf("fed: @%s on %s has no fields argument", u.directive, u.at)
	}
	sels, err := parseFieldSet(arg.Value.Raw)
	if err != nil {
		return fmt.Errorf("fed: @%s(fields: %q) on %s: %w", u.directive, arg.Value.Raw, u.at, err)
	}
	return u.selections(types, typeName, sels)
}

// parseFieldSet reads the selection syntax a field set is written in. It is a
// selection set without a type condition, so it parses as the body of an
// anonymous query.
func parseFieldSet(fields string) (ast.SelectionSet, error) {
	doc, err := parser.ParseQuery(&ast.Source{Name: "fieldset", Input: "{" + fields + "}"})
	if err != nil {
		return nil, err
	}
	if len(doc.Operations) != 1 {
		return nil, errors.New("not a field set")
	}
	return doc.Operations[0].SelectionSet, nil
}

// selections checks the selections a field set makes into typeName, which is
// the type the directive selects from at the top and the type of a selected
// field, or a fragment's type condition, below it.
func (u fieldSetUse) selections(types map[string]*ast.Definition, typeName string, sels ast.SelectionSet) error {
	def, ok := types[typeName]
	if !ok {
		return fmt.Errorf("fed: @%s on %s selects into %s, which this subgraph does not declare", u.directive, u.at, typeName)
	}
	for _, sel := range sels {
		var err error
		switch s := sel.(type) {
		case *ast.Field:
			err = u.field(types, def, s)
		case *ast.InlineFragment:
			err = u.fragment(types, typeName, s)
		default:
			// A field set is one selection set with no document around it,
			// so a named fragment has nowhere to be defined.
			err = fmt.Errorf("fed: @%s on %s uses a named fragment, which a field set may not contain", u.directive, u.at)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// fragment checks an inline fragment, which @requires and @provides use to
// select a field of one implementation of an interface or member of a union.
func (u fieldSetUse) fragment(types map[string]*ast.Definition, typeName string, s *ast.InlineFragment) error {
	switch {
	case u.key:
		return fmt.Errorf("fed: @%s on %s uses a fragment, which a field set may not contain", u.directive, u.at)
	case len(s.Directives) > 0:
		return fmt.Errorf("fed: @%s on %s applies @%s to a fragment, which a field set may not contain", u.directive, u.at, s.Directives[0].Name)
	}
	if s.TypeCondition != "" {
		typeName = s.TypeCondition
	}
	return u.selections(types, typeName, s.SelectionSet)
}

// field checks one selected field of def.
func (u fieldSetUse) field(types map[string]*ast.Definition, def *ast.Definition, f *ast.Field) error {
	typeName := def.Name
	// A field set parses as a selection, so it parses with everything a
	// selection may carry. A field set names fields and nothing else: the
	// router sends them back under their own names, with no directive to
	// apply.
	switch {
	case f.Alias != "" && f.Alias != f.Name:
		return fmt.Errorf("fed: @%s on %s gives %s.%s the alias %q, which a field set may not contain", u.directive, u.at, typeName, f.Name, f.Alias)
	case len(f.Arguments) > 0 && !u.arguments:
		return fmt.Errorf("fed: @%s on %s passes an argument to %s.%s, which a field set may not contain", u.directive, u.at, typeName, f.Name)
	case len(f.Directives) > 0:
		return fmt.Errorf("fed: @%s on %s applies @%s to %s.%s, which a field set may not contain", u.directive, u.at, f.Directives[0].Name, typeName, f.Name)
	}
	if f.Name == "__typename" && !u.key && len(f.SelectionSet) == 0 {
		return nil
	}
	fd := def.Fields.ForName(f.Name)
	if fd == nil {
		return fmt.Errorf("fed: @%s on %s selects %s.%s, and %s has no field %q", u.directive, u.at, typeName, f.Name, typeName, f.Name)
	}
	if len(fd.Arguments) > 0 && !u.arguments {
		return fmt.Errorf("fed: @%s on %s selects %s.%s, which declares arguments, which a field set here may not contain", u.directive, u.at, typeName, f.Name)
	}
	inner, declared := types[fd.Type.Name()]
	composite := declared && inner.IsCompositeType()
	if u.key {
		// What composition refuses about a key field itself, whatever the
		// selection says.
		switch {
		case fd.Type.Elem != nil:
			return fmt.Errorf("fed: @%s on %s selects %s.%s, a list, which a key may not contain", u.directive, u.at, typeName, f.Name)
		case composite && (inner.Kind == ast.Interface || inner.Kind == ast.Union):
			return fmt.Errorf("fed: @%s on %s selects %s.%s, of %s type %s, which a key may not contain", u.directive, u.at, typeName, f.Name, strings.ToLower(string(inner.Kind)), inner.Name)
		}
	}
	switch {
	case len(f.SelectionSet) > 0 && !composite:
		return fmt.Errorf("fed: @%s on %s selects fields of %s.%s, of type %s, which has none", u.directive, u.at, typeName, f.Name, fd.Type.Name())
	case len(f.SelectionSet) > 0:
		return u.selections(types, inner.Name, f.SelectionSet)
	case composite:
		return fmt.Errorf("fed: @%s on %s selects %s.%s, of type %s, without saying which of its fields: write \"%s { ... }\"",
			u.directive, u.at, typeName, f.Name, inner.Name, f.Name)
	}
	return nil
}
