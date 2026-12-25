package codegen

import (
	"fmt"
	"go/types"
	"maps"
	"slices"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
)

// bindNamed replaces, in what discovery found for def, each field the
// explicit manifest binds as FieldNamed, and returns a refusal for each whose
// name cannot answer it. A coordinate that is not a field is newManifest's to
// refuse.
func (b *builder) bindNamed(def *ast.Definition, named *types.Named, fields map[string]FieldBinding) []error {
	if b.cfg.Manifest == nil {
		return nil
	}
	var errs []error
	for _, tb := range b.cfg.Manifest.Types {
		if tb.Name != def.Name {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(tb.Fields)) {
			fb, fd := tb.Fields[name], def.Fields.ForName(name)
			if fb.Kind != FieldNamed || fb.GoName == "" || fd == nil {
				continue
			}
			found, err := b.namedBinding(fd, named, fb.GoName)
			if err != nil {
				errs = append(errs, fmt.Errorf("codegen: field %s.%s: %w", def.Name, name, err))
				continue
			}
			fields[name] = found
		}
	}
	return errs
}

// namedBinding is the binding of fd to the field or method goName selects on
// a value of type *named. The lookup is Go's own, so it finds what the
// emitted v.Name will, a field hidden from discovery by json:"-" included:
// the author has named it.
func (b *builder) namedBinding(fd *ast.FieldDefinition, named *types.Named, goName string) (FieldBinding, error) {
	expected := b.goType(fd.Type, "", false)
	byValue := b.valueElements(fd.Type, expected)
	typ := types.TypeString(named, b.goQualifier)
	// answer is how a Go type found there answers fd, if it does.
	answer := func(actual types.Type) (convert, value, ok bool) {
		if conv, usable := reconcile(actual, expected, b.goQualifier); usable {
			return conv, false, true
		}
		if conv, usable := reconcileValue(actual, expected, b.goQualifier); usable {
			return conv, true, true
		}
		return false, true, types.TypeString(actual, b.goQualifier) == byValue
	}

	obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(named), true, named.Obj().Pkg(), goName)
	switch obj := obj.(type) {
	case *types.Var:
		if len(fd.Arguments) > 0 {
			return FieldBinding{}, fmt.Errorf("the field takes arguments, and %s.%s is a struct field", typ, goName)
		}
		conv, value, ok := answer(obj.Type())
		if !ok {
			// Go may still assign it: a named slice, a type to an interface.
			// The compiler judges, as it does with no type read.
			return FieldBinding{Kind: FieldStruct, GoName: goName}, nil
		}
		return FieldBinding{Kind: FieldStruct, GoName: goName, Convert: conv, Value: value}, nil
	case *types.Func:
		m := describe(goName, obj.Signature())
		if !m.fits(fd.Arguments, b.goType, b.goQualifier) {
			return FieldBinding{}, fmt.Errorf("%s.%s cannot be called for it: a method takes an optional context and then the field's arguments, and returns a value or a value and an error; it is %s",
				typ, goName, strings.TrimPrefix(types.TypeString(obj.Signature(), b.goQualifier), "func"))
		}
		conv, value, ok := answer(m.result)
		if !ok && b.mayAssign(m.result, fd.Type, expected) {
			conv, value, ok = false, false, true
		}
		if !ok {
			return FieldBinding{}, fmt.Errorf("%s.%s returns %s, and the field needs %s", typ, goName, types.TypeString(m.result, b.goQualifier), expected)
		}
		return FieldBinding{Kind: FieldMethod, GoName: goName, Context: m.context, Error: m.errors, Convert: conv, Value: value}, nil
	}
	return FieldBinding{}, fmt.Errorf("%s has no field or method %s", typ, goName)
}

// mayAssign reports whether Go could assign a value of type actual where
// expected is declared though the two are spelled apart: a named type over
// expected itself, or any type at an interface or union, whose Go side is an
// interface.
func (b *builder) mayAssign(actual types.Type, t *ast.Type, expected string) bool {
	if types.TypeString(types.Unalias(actual).Underlying(), b.goQualifier) == expected {
		return true
	}
	def := b.schema.Types[t.Name()]
	return t.Elem == nil && def != nil && (def.Kind == ast.Interface || def.Kind == ast.Union)
}
