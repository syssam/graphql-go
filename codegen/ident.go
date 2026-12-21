package codegen

import (
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ident is the Go identifier for an SDL field or argument name: Config.FieldNames when it
// names one, the derived name otherwise.
func (b *builder) ident(sdlName string) string {
	if g, ok := b.cfg.FieldNames[sdlName]; ok {
		return g
	}
	return goIdent(sdlName)
}

// fieldIdent is ident for a field or input field of a type. A FieldNames key
// written as the schema coordinate, Type.field, names that one field and
// outranks a bare key, which names it on every type.
func (b *builder) fieldIdent(typeName, field string) string {
	if g, ok := b.cfg.FieldNames[typeName+"."+field]; ok {
		return g
	}
	return b.ident(field)
}

// argIdent is ident for one argument, whose coordinate is Type.field(arg:).
func (b *builder) argIdent(typeName, field, arg string) string {
	if g, ok := b.cfg.FieldNames[typeName+"."+field+"("+arg+":)"]; ok {
		return g
	}
	return b.ident(arg)
}

// checkFieldNames refuses a Config.FieldNames value that is not an exported Go identifier,
// since the field it names would be unexported and the schema would not bind.
//
// It also refuses a key that names no field or argument in the schema: that is a typo,
// and every other configuration key is checked the same way. Keys are visited in order,
// so the same configuration reports the same thing.
func (b *builder) checkFieldNames() error {
	if len(b.cfg.FieldNames) == 0 {
		return nil
	}
	known := map[string]bool{}
	for name, def := range b.schema.Types {
		for _, fd := range def.Fields {
			known[fd.Name], known[name+"."+fd.Name] = true, true
			for _, arg := range fd.Arguments {
				known[arg.Name], known[name+"."+fd.Name+"("+arg.Name+":)"] = true, true
			}
		}
	}
	var unknown []string
	for _, sdl := range slices.Sorted(maps.Keys(b.cfg.FieldNames)) {
		if g := b.cfg.FieldNames[sdl]; !token.IsIdentifier(g) || !token.IsExported(g) {
			return fmt.Errorf("FieldNames[%q] = %q is not an exported Go identifier", sdl, g)
		}
		if !known[sdl] {
			unknown = append(unknown, strconv.Quote(sdl))
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("FieldNames names no field or argument in the schema: %s", strings.Join(unknown, ", "))
	}
	return nil
}

// initialisms is staticcheck ST1003's default list (honnef.co/go/tools
// config.DefaultConfig), the one golint started: a generated name spells
// these in one case, so it reads as hand-written Go does and passes the
// linter a consumer runs over it.
var initialisms = map[string]bool{
	"ACL": true, "API": true, "ASCII": true, "CPU": true, "CSS": true, "DNS": true,
	"EOF": true, "GUID": true, "HTML": true, "HTTP": true, "HTTPS": true, "ID": true,
	"IP": true, "JSON": true, "QPS": true, "RAM": true, "RPC": true, "SLA": true,
	"SMTP": true, "SQL": true, "SSH": true, "TCP": true, "TLS": true, "TTL": true,
	"UDP": true, "UI": true, "GID": true, "UID": true, "UUID": true, "URI": true,
	"URL": true, "UTF8": true, "VM": true, "XML": true, "XMPP": true, "XSRF": true,
	"XSS": true, "SIP": true, "RTP": true, "AMQP": true, "DB": true, "TS": true,
}

// goIdent derives the exported Go name for an SDL name. It splits on `_` and
// where a lower-case letter is followed by anything else -- ST1003's word
// boundaries -- and upper-cases each word's first letter. A word that is an
// initialism, or one followed by a plural `s` (`Ids`, `Urls`), is written in
// upper case; other letters are kept as written, so `SKU` and `HTTPServer`
// stay as they are. An underscore between two digits is kept, since `v1_2`
// and `v12` are different names.
//
// Two SDL names can now meet (`user_id` and `userId` are both `UserID`);
// checkIdentifiers and checkNameCollisions refuse that, naming both.
func goIdent(name string) string {
	// A leading underscore has no upper case, so upper-casing the first rune
	// left `_lastUpdatedAt` unexported -- and Input[T] skips unexported
	// fields, so the input could never bind and NewSchema refused the whole
	// schema. The generated Go compiled perfectly; only building the schema
	// found it, 342 times on one real schema. A leading underscore is legal
	// in SDL and conventional for a meta field, so it has to produce an
	// exported name rather than be rejected.
	//
	// The X stays rather than being dropped, so that `_x` and `x` on one type
	// do not both become X and collide -- the `graphql` tag pins the SDL name,
	// so a collision would be a compile error in generated code.
	trimmed := strings.TrimLeft(name, "_")
	if trimmed == "" {
		return "X"
	}
	var out strings.Builder
	for _, w := range identWords(trimmed) {
		out.WriteString(identWord(w))
	}
	s := out.String()
	// Prefix when the name was underscored, or when upper-casing cannot
	// export it at all -- a digit or a symbol first.
	if r, _ := utf8.DecodeRuneInString(s); trimmed != name || !unicode.IsUpper(r) {
		s = "X" + s
	}
	return s
}

// enumConstIdent spells an enum value as the suffix of its Go constant. Only
// an all-upper-case value is lower-cased first, which is what turns
// CREATED_AT into CreatedAt: lower-casing createdAt as well lost the boundary
// between its words and spelled it Createdat.
func enumConstIdent(value string) string {
	if strings.IndexFunc(value, unicode.IsLower) < 0 {
		value = strings.ToLower(value)
	}
	return goIdent(value)
}

// identWords splits a name into words at ST1003's boundaries. An underscore
// separating two digits stays, as a word of its own, and a digit followed by
// an upper-case letter ends a word, so v1Id is v, 1, Id and spells V1ID.
func identWords(name string) []string {
	runes := []rune(name)
	var words []string
	start := 0
	for i := 0; i < len(runes); i++ {
		if runes[i] == '_' {
			if i > start {
				words = append(words, string(runes[start:i]))
			}
			j := i
			for j < len(runes) && runes[j] == '_' {
				j++
			}
			if i > 0 && j < len(runes) && unicode.IsDigit(runes[i-1]) && unicode.IsDigit(runes[j]) {
				words = append(words, "_")
			}
			start, i = j, j-1
			continue
		}
		if i+1 < len(runes) && runes[i+1] != '_' &&
			(unicode.IsLower(runes[i]) && !unicode.IsLower(runes[i+1]) ||
				unicode.IsDigit(runes[i]) && unicode.IsUpper(runes[i+1])) {
			words = append(words, string(runes[start:i+1]))
			start = i + 1
		}
	}
	if start < len(runes) {
		words = append(words, string(runes[start:]))
	}
	return words
}

// identWord spells one word of a Go name.
func identWord(w string) string {
	u := strings.ToUpper(w)
	if initialisms[u] {
		return u
	}
	if stem, ok := strings.CutSuffix(w, "s"); ok && stem != "" && initialisms[strings.ToUpper(stem)] {
		return strings.ToUpper(stem) + "s"
	}
	r, n := utf8.DecodeRuneInString(w)
	return string(unicode.ToUpper(r)) + w[n:]
}

func (b *builder) argsName(typeName, field string) string {
	if b.isRoot(typeName) {
		return b.fieldIdent(typeName, field) + "Args"
	}
	return typeName + b.fieldIdent(typeName, field) + "Args"
}

func (b *builder) resolverMethod(typeName, field string) string {
	if b.isRoot(typeName) {
		return b.fieldIdent(typeName, field)
	}
	return typeName + b.fieldIdent(typeName, field)
}
