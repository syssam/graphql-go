package codegen

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/vektah/gqlparser/v2/ast"
)

// checkTagDirectives refuses a tag directive the struct-tag syntax cannot carry. The
// generated field would otherwise be a tag that does not parse (reflect drops the whole
// tag silently) or one that means something else, so the run fails instead.
func (b *builder) checkTagDirectives() error {
	if b.cfg.TagDirective.IsZero() {
		return nil
	}
	// A generated object model's fields carry the tags too, so they are
	// refused the same way; a mapped or root type has no struct of ours to
	// write them on, and its directives stay unread as before.
	var structs []string
	for _, name := range b.typeNames(ast.Object) {
		if b.declaresModel(name) {
			structs = append(structs, name)
		}
	}
	for _, name := range append(b.typeNames(ast.InputObject), structs...) {
		for _, fd := range b.schema.Types[name].Fields {
			if _, err := b.tagsFor(fd.Directives); err != nil {
				return b.diag(fd.Position, name+"."+fd.Name, "codegen: %s.%s: %v", name, fd.Name, err)
			}
		}
	}
	// An argument's directive is written onto its Args struct field, so the
	// same refusals apply. Without this a tag on an argument was read by no
	// one: the directive passed SDL validation when declared on
	// ARGUMENT_DEFINITION and then changed nothing.
	for _, kind := range []ast.DefinitionKind{ast.Object, ast.Interface} {
		for _, name := range b.typeNames(kind) {
			for _, fd := range b.schema.Types[name].Fields {
				for _, arg := range fd.Arguments {
					if _, err := b.tagsFor(arg.Directives); err != nil {
						coord := name + "." + fd.Name + "(" + arg.Name + ")"
						return b.diag(arg.Position, coord, "codegen: %s: %v", coord, err)
					}
				}
			}
		}
	}
	return nil
}

func isStringValue(v *ast.Value) bool {
	return v != nil && (v.Kind == ast.StringValue || v.Kind == ast.BlockValue)
}

// jsonTag renders the json struct tag Config.JSONTags asks for, as ` json:"name"` (with
// ",omitempty" for a nullable field) and empty when the option is off. It is empty too
// for a field whose Config.TagDirective writes a json tag of its own: reflect answers a
// repeated key with the first, so the generated tag would silently win over the one the
// author spelled out.
func (b *builder) jsonTag(fd *ast.FieldDefinition) string {
	if !b.cfg.JSONTags || fd == nil {
		return ""
	}
	if td := b.cfg.TagDirective; !td.IsZero() {
		for _, d := range fd.Directives.ForNames(td.Name) {
			if k := d.Arguments.ForName(td.KeyArg); k != nil && k.Value != nil && k.Value.Raw == "json" {
				return ""
			}
		}
	}
	if fd.Type != nil && fd.Type.NonNull {
		return " json:\"" + fd.Name + "\""
	}
	return " json:\"" + fd.Name + ",omitempty\""
}

// tagsFor renders the extra struct tags the Config.TagDirective directives in dirs ask for,
// each as ` key:"value"`, in directive order. It is empty when no directive is configured
// or none is in dirs.
func (b *builder) tagsFor(dirs ast.DirectiveList) (string, error) {
	td := b.cfg.TagDirective
	if td.IsZero() {
		return "", nil
	}
	var out strings.Builder
	seen := map[string]bool{}
	for _, d := range dirs.ForNames(td.Name) {
		k, v := d.Arguments.ForName(td.KeyArg), d.Arguments.ForName(td.ValueArg)
		if k == nil || v == nil {
			return "", fmt.Errorf("@%s needs both %q and %q", td.Name, td.KeyArg, td.ValueArg)
		}
		// Anything but a string was written into the tag as its source text,
		// so `value: null` became the tag "null".
		if !isStringValue(k.Value) || !isStringValue(v.Value) {
			return "", fmt.Errorf("@%s needs string values for %q and %q", td.Name, td.KeyArg, td.ValueArg)
		}
		key, val := k.Value.Raw, v.Value.Raw
		switch {
		// reflect.StructTag ends a key at a space, a quote, a colon or a
		// control character, and gives up on the rest of the tag there: a
		// control character in one key silently hid every tag after it.
		case key == "" || strings.ContainsAny(key, " \"`:") || strings.ContainsFunc(key, unicode.IsControl):
			return "", fmt.Errorf("@%s key %q cannot be a struct-tag key", td.Name, key)
		case key == "graphql":
			return "", fmt.Errorf("@%s key %q is reserved for the field's GraphQL name", td.Name, key)
		case strings.ContainsAny(val, "\"`\\") || strings.ContainsFunc(val, unicode.IsControl):
			return "", fmt.Errorf("@%s value for %q contains a quote, backtick, backslash or control character, which a struct tag cannot carry", td.Name, key)
		case seen[key]:
			return "", fmt.Errorf("@%s repeats key %q", td.Name, key)
		}
		seen[key] = true
		out.WriteString(" " + key + ":\"" + val + "\"")
	}
	return out.String(), nil
}
