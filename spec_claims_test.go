package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// docs/spec-conformance.md lists what was "probed directly, not assumed" --
// but probing is what someone did once, at audit time, with a throwaway
// program. Two of those claims had no test, so the document asserts behaviour
// that nothing keeps true. A published conformance claim that regresses
// silently is worse than no claim.

type specIDArgs struct{ ID ID }

// "Scalar input coercion: ... ID accepting Int but not Float."
//
// Both halves matter. Accepting Int is what lets a client send a database
// bigint unquoted. Refusing Float is what stops 1.5 -- and 5.0, which is
// integral and still not an Int -- becoming an id silently, which would be a
// lookup for a row that does not exist or, worse, a different one.
func TestSpecIDAcceptsIntAndStringOnly(t *testing.T) {
	s, err := NewSchema(SDL(`type Query { row(id: ID!): String! }`),
		Args[specIDArgs](InputField("id", func(a *specIDArgs, v ID) { a.ID = v })),
		Query(ResolveArgs("row", func(_ context.Context, _ Root, a specIDArgs) (string, error) {
			return string(a.ID), nil
		})),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	e := NewExecutor(s)

	for _, c := range []struct {
		name, literal, varJSON, want string
		ok                           bool
	}{
		{name: "int", literal: `5`, varJSON: `5`, want: `{"row":"5"}`, ok: true},
		{name: "negative int", literal: `-5`, varJSON: `-5`, want: `{"row":"-5"}`, ok: true},
		{name: "string", literal: `"abc"`, varJSON: `"abc"`, want: `{"row":"abc"}`, ok: true},
		{name: "float", literal: `1.5`, varJSON: `1.5`},
		// Integral but still a Float: the specification's ID accepts Int or
		// String, and "looks whole" is not one of them.
		{name: "whole float", literal: `5.0`, varJSON: `5.0`},
		{name: "boolean", literal: `true`, varJSON: `true`},
	} {
		t.Run(c.name, func(t *testing.T) {
			lit := run(t, e, `{ row(id: `+c.literal+`) }`, "")
			vr := run(t, e, `query($id: ID!){ row(id: $id) }`, `{"id":`+c.varJSON+`}`)

			for _, got := range []struct {
				form string
				resp *Response
			}{{"literal", lit}, {"variable", vr}} {
				if c.ok {
					if len(got.resp.Errors) > 0 {
						t.Errorf("%s %s was refused: %s", got.form, c.literal,
							errorsJSON(got.resp.Errors))
						continue
					}
					if s := string(got.resp.Data); s != c.want {
						t.Errorf("%s %s = %s, want %s", got.form, c.literal, s, c.want)
					}
					continue
				}
				if len(got.resp.Errors) == 0 {
					t.Errorf("%s %s was accepted as an ID: %s", got.form, c.literal, got.resp.Data)
					continue
				}
				if !strings.Contains(got.resp.Errors[0].Message, "ID") {
					t.Errorf("%s %s: error does not name ID: %s", got.form, c.literal,
						got.resp.Errors[0].Message)
				}
			}
		})
	}
}

// "Response shape: ... data absent on a request error, data: null on a root
// field error."
//
// This is section 7.1 and it is the difference a client keys on: a request
// error means the operation never ran, so there is no data member at all; a
// field error means it ran and produced null. Emitting `"data":null` for a
// validation failure tells the client the query executed and returned nothing,
// which is a different fact.
func TestSpecDataIsAbsentOnARequestErrorAndNullOnAFieldError(t *testing.T) {
	_, e := newFixtureExecutor(t)

	for _, c := range []struct{ name, query string }{
		{"validation failure", `{ nope }`},
		{"parse failure", `{`},
		{"variable coercion failure", `query($v: Int!){ echo(v: $v) }`},
	} {
		t.Run("request error: "+c.name, func(t *testing.T) {
			resp := run(t, e, c.query, "")
			if len(resp.Errors) == 0 {
				t.Fatalf("no error for %q", c.query)
			}
			if resp.Data != nil {
				t.Errorf("data is present (%s) for a request error; section 7.1 says the "+
					"data member must not be present when the operation never ran", resp.Data)
			}
			if !resp.HasRequestErrors() {
				t.Error("HasRequestErrors is false for a request error")
			}
			if body := string(mustJSON(t, resp)); strings.Contains(body, `"data"`) {
				t.Errorf("the serialized envelope carries a data member: %s", body)
			}
		})
	}

	// fail is a non-null String! whose resolver errors, so the field error
	// bubbles to the root and data is the JSON null -- present, and null.
	t.Run("field error on a non-null root field", func(t *testing.T) {
		resp := run(t, e, `{ fail }`, "")
		if len(resp.Errors) == 0 {
			t.Fatal("no error")
		}
		if got := string(resp.Data); got != "null" {
			t.Errorf("data = %q, want the JSON null: the operation ran", got)
		}
		if resp.HasRequestErrors() {
			t.Error("HasRequestErrors is true for a field error")
		}
		if body := string(mustJSON(t, resp)); !strings.Contains(body, `"data":null`) {
			t.Errorf("the serialized envelope has no data:null member: %s", body)
		}
	})
}

func mustJSON(t *testing.T, r *Response) []byte {
	t.Helper()
	b, err := r.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	return b
}

// The four parser gaps in docs/spec-conformance.md, each driven through an
// executor. One test per gap, so that a gqlparser upgrade which changes one
// fails that one test and names the section of the document to rewrite.
//
// The query texts are raw strings on purpose: a probe for an escaping bug
// has to keep its backslashes, and the document records a re-test that
// measured a literal emoji because they had been lost.

type specEchoArgs struct{ S string }

func specEchoExecutor(t *testing.T) *Executor {
	t.Helper()
	s, err := NewSchema(SDL(`type Query { echo(s: String!): String! }`),
		Args[specEchoArgs](InputField("s", func(a *specEchoArgs, v string) { a.S = v })),
		Query(ResolveArgs("echo", func(_ context.Context, _ Root, a specEchoArgs) (string, error) {
			return a.S, nil
		})),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	return NewExecutor(s)
}

// specEcho returns the runes the resolver received for literal, or the first
// error message.
func specEcho(t *testing.T, e *Executor, literal string) ([]rune, string) {
	t.Helper()
	resp := run(t, e, `{ echo(s: "`+literal+`") }`, "")
	if len(resp.Errors) > 0 {
		return nil, resp.Errors[0].Message
	}
	var out struct{ Echo string }
	if err := json.Unmarshal(resp.Data, &out); err != nil {
		t.Fatalf("decode %s: %v", resp.Data, err)
	}
	return []rune(out.Echo), ""
}

// Gap 1, still open in gqlparser v2.5.64: a surrogate with no partner is
// written as U+FFFD where section 2.1.7 requires a syntax error. The pair,
// which upstream fixed in v2.5.59, is checked beside it. When the lone cases
// start failing to parse, gap 1 has closed: flip them and update the document.
func TestSpecGap1LoneSurrogateEscapes(t *testing.T) {
	if `\u` != "\\u" {
		t.Fatal("the probe lost its backslashes")
	}
	e := specEchoExecutor(t)
	for _, c := range []struct {
		name, literal string
		want          []rune
	}{
		{"surrogate pair", `😀`, []rune{0x1F600}},
		{"lone leading surrogate", `\uD83D`, []rune{0xFFFD}},
		{"lone trailing surrogate", `\uDE00`, []rune{0xFFFD}},
		{"leading surrogate then a non-surrogate escape", `\uD83DA`, []rune{0xFFFD, 'A'}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, errMsg := specEcho(t, e, c.literal)
			if errMsg != "" {
				t.Fatalf("%s is now refused (%s): if this is a lone surrogate, gap 1 "+
					"has closed; update docs/spec-conformance.md", c.literal, errMsg)
			}
			if string(got) != string(c.want) {
				t.Errorf("%s reached the resolver as %U, want %U", c.literal, got, c.want)
			}
		})
	}
}

// Gap 2, closed in gqlparser v2.5.64: the braced escape \u{...} is grammar.
// A braced value outside the scalar range is still a syntax error.
func TestSpecGap2BracedUnicodeEscapes(t *testing.T) {
	e := specEchoExecutor(t)
	for _, c := range []struct {
		name, literal string
		want          []rune // nil: a syntax error
	}{
		{"astral", `\u{1F600}`, []rune{0x1F600}},
		{"one digit", `\u{41}`, []rune{'A'}},
		{"leading zeros", `\u{0000041}`, []rune{'A'}},
		{"surrogate", `\u{D800}`, nil},
		{"past the last code point", `\u{110000}`, nil},
		{"empty", `\u{}`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, errMsg := specEcho(t, e, c.literal)
			if c.want == nil {
				if errMsg == "" {
					t.Errorf("%s was accepted as %U, want a syntax error", c.literal, got)
				}
				return
			}
			if errMsg != "" {
				t.Fatalf("%s was refused: %s", c.literal, errMsg)
			}
			if string(got) != string(c.want) {
				t.Errorf("%s reached the resolver as %U, want %U", c.literal, got, c.want)
			}
		})
	}
}

// Gap 3, closed in gqlparser v2.5.64: an operation or fragment definition may
// carry a description; the query shorthand has no slot for one.
func TestSpecGap3ExecutableDescriptions(t *testing.T) {
	e := specEchoExecutor(t)
	for _, q := range []string{
		`"Echo it" query Q { echo(s: "x") }`,
		`"""Block form""" query Q { ...F } "On a fragment" fragment F on Query { echo(s: "x") }`,
	} {
		expectData(t, run(t, e, q, ""), `{"echo":"x"}`)
	}
	if resp := run(t, e, `"No slot" { echo(s: "x") }`, ""); len(resp.Errors) == 0 {
		t.Errorf("a description on the shorthand form was accepted: %s", resp.Data)
	}
}

// Gap 4, closed in the parser in gqlparser v2.5.64: DIRECTIVE_DEFINITION,
// directives applied to a directive definition, and extend directive. The
// introspection half is still the engine's: introDirective.directives returns
// nil, so a deprecated directive reports isDeprecated false. When it returns
// the definition's directives, flip the last assertion.
func TestSpecGap4DirectivesOnDirectiveDefinitions(t *testing.T) {
	s, err := NewSchema(SDL(`
		directive @meta on DIRECTIVE_DEFINITION
		directive @old @deprecated(reason: "use @new") on FIELD
		directive @new on FIELD
		extend directive @new @meta
		type Query { a: String }
	`), Query(Field("a", func(Root) *string { return nil })))
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	e := NewExecutor(s)
	resp := run(t, e, `{ __schema { directives(includeDeprecated: true) { name isDeprecated deprecationReason } } }`, "")
	if len(resp.Errors) > 0 {
		t.Fatalf("introspection: %s", errorsJSON(resp.Errors))
	}
	body := string(resp.Data)
	if !strings.Contains(body, `"name":"old"`) || !strings.Contains(body, `"name":"new"`) {
		t.Fatalf("directives missing: %s", body)
	}
	if !strings.Contains(body, `{"name":"old","isDeprecated":true,"deprecationReason":"use @new"}`) {
		t.Errorf("@old's deprecation does not reach introspection: %s", body)
	}
	// Without includeDeprecated a deprecated directive is left out, as a
	// deprecated field is.
	resp = run(t, e, `{ __schema { directives { name } } }`, "")
	if body := string(resp.Data); strings.Contains(body, `"name":"old"`) || !strings.Contains(body, `"name":"new"`) {
		t.Errorf("the default directive list: %s, want @new without @old", body)
	}

	if _, err := NewSchema(SDL(`
		directive @fieldOnly on FIELD
		directive @x @fieldOnly on FIELD
		type Query { a: String }
	`), Query(Field("a", func(Root) *string { return nil }))); err == nil {
		t.Error("a directive not allowed on DIRECTIVE_DEFINITION was accepted there")
	} else if !strings.Contains(err.Error(), "fieldOnly") {
		t.Errorf("refused for another reason: %v", err)
	}
}
