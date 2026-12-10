package codegen

import (
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
)

// emitModel renders the model types of one group, or of the whole schema
// when group is empty: each type declaresModel names, and nothing else.
func (b *builder) emitModel(group string) string {
	selfPkg := "model"
	if group != "" {
		selfPkg = group
	}
	var body strings.Builder
	for _, name := range b.typeNames(ast.Enum) {
		if !b.inGroup(name, group) || !b.declaresModel(name) {
			continue
		}
		def := b.schema.Types[name]
		writeDoc(&body, "", def.Description)
		body.WriteString("type " + name + " string\n\nconst (\n")
		consts := make([]string, 0, len(def.EnumValues))
		for _, ev := range def.EnumValues {
			c := name + goIdent(strings.ToLower(ev.Name))
			consts = append(consts, c)
			writeDoc(&body, "\t", ev.Description)
			body.WriteString("\t" + c + " " + name + " = \"" + ev.Name + "\"\n")
		}
		body.WriteString(")\n\n")
		// gqlgen's enums carry both, and code moved from it calls them.
		body.WriteString("// String returns the value as the schema spells it.\n")
		body.WriteString("func (v " + name + ") String() string { return string(v) }\n\n")
		body.WriteString("// IsValid reports whether v is one of the values " + name + " declares.\n")
		body.WriteString("func (v " + name + ") IsValid() bool {\n\tswitch v {\n\tcase " + strings.Join(consts, ", ") + ":\n\t\treturn true\n\t}\n\treturn false\n}\n\n")
	}
	for _, name := range b.typeNames(ast.Scalar) {
		if !b.inGroup(name, group) || !b.declaresModel(name) {
			continue
		}
		if strings.TrimSpace(b.schema.Types[name].Description) != "" {
			writeDoc(&body, "", b.schema.Types[name].Description)
			body.WriteString("//\n")
		}
		body.WriteString("// " + name + " is a custom scalar; bind it with graphql.Scalar in NewSchema options.\n")
		body.WriteString("type " + name + " string\n\n")
	}
	for _, kind := range []ast.DefinitionKind{ast.Interface, ast.Union} {
		for _, name := range b.typeNames(kind) {
			if !b.inGroup(name, group) || !b.declaresModel(name) {
				continue
			}
			writeDoc(&body, "", b.schema.Types[name].Description)
			body.WriteString("type " + name + " interface {\n")
			for _, m := range b.markerMethods(name) {
				body.WriteString("\t" + m + "()\n")
			}
			body.WriteString("}\n\n")
		}
	}
	for _, name := range b.typeNames(ast.Object) {
		if !b.inGroup(name, group) || !b.declaresModel(name) {
			continue
		}
		def := b.schema.Types[name]
		writeDoc(&body, "", def.Description)
		body.WriteString("type " + name + " struct {\n")
		for _, fd := range def.Fields {
			if strings.HasPrefix(fd.Name, "__") {
				continue
			}
			if b.fieldKind(name, fd) != fieldPure {
				continue
			}
			writeDoc(&body, "\t", fd.Description)
			body.WriteString("\t" + b.fieldIdent(name, fd.Name) + " " + b.goType(fd.Type, selfPkg, false))
			// The directive's tags as well as the generated json one: jsonTag
			// steps aside for a directive spelling json, so writing only
			// jsonTag here left such a field with no json tag at all.
			// Validated when the builder was made.
			extra, _ := b.tagsFor(fd.Directives)
			if tags := strings.TrimPrefix(b.jsonTag(fd)+extra, " "); tags != "" {
				body.WriteString(" `" + tags + "`")
			}
			body.WriteString("\n")
		}
		body.WriteString("}\n\n")
		for _, abstract := range b.markersOf(name) {
			body.WriteString("func (*" + name + ") " + b.markerMethod(abstract) + "() {}\n\n")
		}
	}
	for _, name := range b.typeNames(ast.InputObject) {
		if !b.inGroup(name, group) || !b.declaresModel(name) {
			continue
		}
		def := b.schema.Types[name]
		writeDoc(&body, "", def.Description)
		body.WriteString("type " + name + " struct {\n")
		for _, fd := range def.Fields {
			writeDoc(&body, "\t", fd.Description)
			// The tag pins the SDL name. Deriving it back from the Go name is
			// lossy: an SDL field named ownerID becomes OwnerID, which derives
			// to ownerId, and the binding then fails to match the schema.
			// Validated when the builder was made, so the error cannot occur here.
			extra, _ := b.tagsFor(fd.Directives)
			body.WriteString("\t" + b.fieldIdent(name, fd.Name) + " " +
				b.goType(fd.Type, selfPkg, b.cfg.NullableInputOmittable) +
				" `graphql:\"" + fd.Name + "\"" + b.jsonTag(fd) + extra + "`\n")
		}
		body.WriteString("}\n\n")
	}
	s := body.String()
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return b.header(selfPkg, "holds the types generated from the GraphQL schema.") + b.importBlock(s, selfPkg) + s
}
