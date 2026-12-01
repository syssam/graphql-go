package graphql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

func TestRequirementAnd(t *testing.T) {
	held := func(names ...string) map[string]bool {
		m := map[string]bool{}
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	cases := []struct {
		name string
		got  Requirement
		want [][]string
	}{
		{"zero and x is x", Requirement{}.And(NewRequirement([]string{"a"})), [][]string{{"a"}}},
		{"x and zero is x", NewRequirement([]string{"a"}).And(Requirement{}), [][]string{{"a"}}},
		{"single groups merge", NewRequirement([]string{"a"}).And(NewRequirement([]string{"b"})), [][]string{{"a", "b"}}},
		{"cross product", NewRequirement([]string{"a"}, []string{"b"}).And(NewRequirement([]string{"c"})), [][]string{{"a", "c"}, {"b", "c"}}},
		{"duplicate scopes collapse", NewRequirement([]string{"a"}).And(NewRequirement([]string{"a"})), [][]string{{"a"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !slices.EqualFunc(tc.got.anyOf, tc.want, slices.Equal[[]string]) {
				t.Errorf("anyOf = %v, want %v", tc.got.anyOf, tc.want)
			}
		})
	}

	// Semantics, not just shape: an AND must demand both sides.
	r := NewRequirement([]string{"a"}, []string{"b"}).And(NewRequirement([]string{"c"}))
	if r.Satisfied(held("a")) {
		t.Error("(a|b)&c satisfied by a alone")
	}
	if !r.Satisfied(held("b", "c")) {
		t.Error("(a|b)&c not satisfied by b,c")
	}
}

func TestRequirementAndDoesNotAliasItsInputs(t *testing.T) {
	a := NewRequirement([]string{"a"})
	b := NewRequirement([]string{"b"})
	r := a.And(b)
	r.anyOf[0][0] = "mutated"
	if a.anyOf[0][0] != "a" || b.anyOf[0][0] != "b" {
		t.Error("And shares backing arrays with its operands")
	}
}

const inheritSDL = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
interface Pet @requiresScopes(scopes: [["pet:read"]]) {
  name: String!
  secret: String! @requiresScopes(scopes: [["pet:secret"]])
}
type Dog implements Pet @requiresScopes(scopes: [["dog:read"]]) {
  name: String!
  secret: String!
  bark: String! @requiresScopes(scopes: [["dog:bark"]])
}
type Query { pet: Pet! }
`

func inheritSchema(t testing.TB) *Schema {
	t.Helper()
	s, err := NewSchema(SDL(inheritSDL),
		Query(Field("pet", func(Root) authzPet { return &authzDog{} })),
		Interface[authzPet]("Pet"),
		Object[authzDog]("Dog",
			Field("name", func(*authzDog) string { return "rex" }),
			Field("secret", func(*authzDog) string { return "bones" }),
			Field("bark", func(*authzDog) string { return "woof" }),
		),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	return s
}

func TestEffectiveRequirementsAreComputedAtBuild(t *testing.T) {
	s := inheritSchema(t)
	dog := s.objects["Dog"]
	all := func(scopes ...string) map[string]bool {
		m := map[string]bool{}
		for _, sc := range scopes {
			m[sc] = true
		}
		return m
	}

	if dog.requires.Satisfied(all("dog:read")) {
		t.Error("Dog's type-level requirement ignores its interface's type-level requirement")
	}
	if !dog.requires.Satisfied(all("dog:read", "pet:read")) {
		t.Error("Dog's type-level requirement is not dog:read AND pet:read")
	}

	name := dog.fields["name"].requires
	if !name.Satisfied(all("dog:read", "pet:read")) || name.Satisfied(all("dog:read")) {
		t.Errorf("Dog.name should inherit exactly dog:read AND pet:read, got %v", name.anyOf)
	}

	secret := dog.fields["secret"].requires
	if secret.Satisfied(all("dog:read", "pet:read")) {
		t.Error("Dog.secret does not inherit Pet.secret's field-level requirement")
	}
	if !secret.Satisfied(all("dog:read", "pet:read", "pet:secret")) {
		t.Errorf("Dog.secret should need dog:read, pet:read and pet:secret, got %v", secret.anyOf)
	}

	bark := dog.fields["bark"].requires
	if !bark.Satisfied(all("dog:read", "pet:read", "dog:bark")) || bark.Satisfied(all("dog:read", "pet:read")) {
		t.Errorf("Dog.bark should add its own dog:bark, got %v", bark.anyOf)
	}

	if q := s.objects["Query"].fields["pet"].requires; !q.IsZero() {
		t.Errorf("Query.pet declares nothing and inherits nothing, got %v", q.anyOf)
	}
}

func TestEffectiveRequirementOverTheGroupCapFailsBuild(t *testing.T) {
	// 9 groups on the object times 9 on the field is 81, over the cap of 64.
	nine := func(prefix string) string {
		var b strings.Builder
		b.WriteString("[")
		for i := range 9 {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(`["` + prefix + string(rune('a'+i)) + `"]`)
		}
		b.WriteString("]")
		return b.String()
	}
	sdl := `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT
type Big @requiresScopes(scopes: ` + nine("o") + `) { f: String! @requiresScopes(scopes: ` + nine("f") + `) }
type Query { big: Big! }
`
	_, err := NewSchema(SDL(sdl),
		Query(Field("big", func(Root) *authzFoo { return &authzFoo{} })),
		Object[authzFoo]("Big", Field("f", func(*authzFoo) string { return "" })),
	)
	if err == nil {
		t.Fatal("NewSchema accepted an effective requirement of 81 groups")
	}
	if !strings.Contains(err.Error(), "Big.f") {
		t.Errorf("error does not name the coordinate: %v", err)
	}
}

func TestRequiresScopesOnAnUnenforcedLocationFailsBuild(t *testing.T) {
	// Names are distinctive rather than single letters so that a coordinate
	// match in the assertion below actually pins the right location, rather
	// than merely matching a substring of some other, unrelated identifier.
	cases := []struct {
		name  string
		extra string // appended SDL carrying the misplaced directive
		coord string
	}{
		{"union", `union MisplacedUnion @requiresScopes(scopes: [["x"]]) = UnionMember`, "MisplacedUnion"},
		{"enum", `enum MisplacedEnum @requiresScopes(scopes: [["x"]]) { A }`, "MisplacedEnum"},
		{"enum value", `enum MisplacedEnumValue { A @requiresScopes(scopes: [["x"]]) }`, "MisplacedEnumValue.A"},
		{"scalar", `scalar MisplacedScalar @requiresScopes(scopes: [["x"]])`, "MisplacedScalar"},
		{"input object", `input MisplacedInputObject @requiresScopes(scopes: [["x"]]) { a: String }`, "MisplacedInputObject"},
		{"input field", `input MisplacedInputField { a: String @requiresScopes(scopes: [["x"]]) }`, "MisplacedInputField.a"},
		{"argument", `type MisplacedArgOwner { f(a: String @requiresScopes(scopes: [["x"]])): String }`, "MisplacedArgOwner.f(a:)"},
		{"interface field argument", `interface MisplacedArgPet { name(a: String @requiresScopes(scopes: [["x"]])): String }`, "MisplacedArgPet.name(a:)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sdl := `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE | UNION | ENUM | ENUM_VALUE | SCALAR | INPUT_OBJECT | INPUT_FIELD_DEFINITION | ARGUMENT_DEFINITION
type UnionMember { a: String }
type Query { ok: String }
` + tc.extra
			_, err := NewSchema(SDL(sdl), Query(Field("ok", func(Root) string { return "" })))
			if err == nil {
				t.Fatalf("NewSchema accepted @requiresScopes on a %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.coord) || !strings.Contains(err.Error(), "not enforced") {
				t.Errorf("error should name %q and say it is not enforced: %v", tc.coord, err)
			}
		})
	}
}

// A directive naming it repeatable, or an extension re-declaring it, adds a
// second occurrence to the same Directives list rather than replacing the
// first: gqlparser merges extension directives and skips the non-repeatable
// check for them. requirementOf must AND every occurrence it finds, or the
// second declaration is silently dropped from the effective requirement.
func TestRequirementCombinesEveryOccurrenceOnExtendType(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT
type Dog @requiresScopes(scopes: [["a"]]) { name: String! }
extend type Dog @requiresScopes(scopes: [["b"]])
type Query { dog: Dog! }
`
	s, err := NewSchema(SDL(sdl),
		Query(Field("dog", func(Root) *authzDog { return &authzDog{} })),
		Object[authzDog]("Dog", Field("name", func(*authzDog) string { return "" })),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	req := s.objects["Dog"].requires
	held := func(names ...string) map[string]bool {
		m := map[string]bool{}
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	if req.Satisfied(held("a")) {
		t.Error("extend type Dog's second @requiresScopes was dropped: satisfied by a alone")
	}
	if !req.Satisfied(held("a", "b")) {
		t.Errorf("Dog's type-level requirement should be a AND b, got %v", req.anyOf)
	}
}

// Same as above for an interface split across a base declaration and an
// extension, which is where the reviewer confirmed the merge behaviour.
func TestRequirementCombinesEveryOccurrenceOnExtendInterface(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
interface Pet @requiresScopes(scopes: [["a"]]) { name: String! }
extend interface Pet @requiresScopes(scopes: [["b"]])
type Dog implements Pet { name: String! }
type Query { pet: Pet! }
`
	s, err := NewSchema(SDL(sdl),
		Query(Field("pet", func(Root) authzPet { return &authzDog{} })),
		Interface[authzPet]("Pet"),
		Object[authzDog]("Dog", Field("name", func(*authzDog) string { return "" })),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	req := s.objects["Dog"].requires
	held := func(names ...string) map[string]bool {
		m := map[string]bool{}
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	if req.Satisfied(held("a")) {
		t.Error("extend interface Pet's second @requiresScopes was dropped: Dog satisfied by a alone")
	}
	if !req.Satisfied(held("a", "b")) {
		t.Errorf("Dog's inherited type-level requirement should be a AND b, got %v", req.anyOf)
	}
}

// A directive declared repeatable can occur twice on one field without any
// extend at all; the same ForName-only bug drops the second occurrence here
// too.
func TestRequirementCombinesRepeatableDirectiveOccurrencesOnAField(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) repeatable on FIELD_DEFINITION | OBJECT
type Query { a: String! @requiresScopes(scopes: [["x"]]) @requiresScopes(scopes: [["y"]]) }
`
	s, err := NewSchema(SDL(sdl), Query(Field("a", func(Root) string { return "" })))
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	req := s.objects["Query"].fields["a"].requires
	held := func(names ...string) map[string]bool {
		m := map[string]bool{}
		for _, n := range names {
			m[n] = true
		}
		return m
	}
	if req.Satisfied(held("x")) {
		t.Error("the second @requiresScopes occurrence was dropped: satisfied by x alone")
	}
	if !req.Satisfied(held("x", "y")) {
		t.Errorf("Query.a's requirement should be x AND y, got %v", req.anyOf)
	}
}

// checkRequiresScopes must shape-check every occurrence, not only the first
// ForName match, or a malformed second declaration silently passes the build.
func TestNewSchemaRejectsMalformedSecondOccurrence(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) repeatable on FIELD_DEFINITION | OBJECT
type Query { a: String! @requiresScopes(scopes: [["x"]]) @requiresScopes(scopes: ["y"]) }
`
	_, err := NewSchema(SDL(sdl), Query(Field("a", func(Root) string { return "" })))
	if err == nil {
		t.Fatal("NewSchema accepted a malformed second @requiresScopes occurrence")
	}
	if !strings.Contains(err.Error(), "Query.a") {
		t.Errorf("error does not name the coordinate Query.a: %v", err)
	}
}

// A @requiresScopes on the schema definition itself reads as "the whole API
// requires x" while guarding nothing: nothing walks b.ast.SchemaDirectives.
func TestRequiresScopesOnSchemaDefinitionFailsBuild(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on SCHEMA | FIELD_DEFINITION
schema @requiresScopes(scopes: [["x"]]) { query: Query }
type Query { ok: String }
`
	_, err := NewSchema(SDL(sdl), Query(Field("ok", func(Root) string { return "" })))
	if err == nil {
		t.Fatal("NewSchema accepted @requiresScopes on the schema definition")
	}
	if !strings.Contains(err.Error(), "not enforced") {
		t.Errorf("error does not say the schema-level directive is unenforced: %v", err)
	}
}

// Same as above via `extend schema`, which gqlparser folds into the same
// b.ast.SchemaDirectives list as the primary schema block.
func TestRequiresScopesOnExtendSchemaFailsBuild(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on SCHEMA | FIELD_DEFINITION
type Query { ok: String }
extend schema @requiresScopes(scopes: [["x"]])
`
	_, err := NewSchema(SDL(sdl), Query(Field("ok", func(Root) string { return "" })))
	if err == nil {
		t.Fatal("NewSchema accepted @requiresScopes on an extend schema block")
	}
	if !strings.Contains(err.Error(), "not enforced") {
		t.Errorf("error does not say the schema-level directive is unenforced: %v", err)
	}
}

// A directive definition's own argument is a type-system position nothing
// enforces either: b.ast.Directives[name].Arguments is never walked.
func TestRequiresScopesOnADirectiveDefinitionArgumentFailsBuild(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | ARGUMENT_DEFINITION
directive @foo(a: String @requiresScopes(scopes: [["x"]])) on FIELD_DEFINITION
type Query { ok: String }
`
	_, err := NewSchema(SDL(sdl), Query(Field("ok", func(Root) string { return "" })))
	if err == nil {
		t.Fatal("NewSchema accepted @requiresScopes on a directive definition's argument")
	}
	if !strings.Contains(err.Error(), "@foo(a:)") || !strings.Contains(err.Error(), "not enforced") {
		t.Errorf("error should name @foo(a:) and say it is not enforced: %v", err)
	}
}

// And allocates len(acc)*len(next) groups; combining several interfaces'
// many-group requirements can multiply into an enormous allocation before a
// check made only after the fact ever runs. The fix must check the product
// before each And, fail once with the type's own coordinate, and skip the
// object's fields entirely rather than have each of them redo the same
// explosion and report its own error.
func TestEffectiveRequirementCapCheckedBeforeCombining(t *testing.T) {
	manyGroups := func(prefix string, n int) string {
		var b strings.Builder
		b.WriteString("[")
		for i := range n {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(`["` + prefix + strconv.Itoa(i) + `"]`)
		}
		b.WriteString("]")
		return b.String()
	}
	sdl := `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
interface I1 @requiresScopes(scopes: ` + manyGroups("a", 30) + `) { f: String! g: String! }
interface I2 @requiresScopes(scopes: ` + manyGroups("b", 30) + `) { f: String! g: String! }
type Big implements I1 & I2 { f: String! g: String! }
type Query { big: Big! }
`
	_, err := NewSchema(SDL(sdl),
		Query(Field("big", func(Root) *authzFoo { return &authzFoo{} })),
		Object[authzFoo]("Big",
			Field("f", func(*authzFoo) string { return "" }),
			Field("g", func(*authzFoo) string { return "" }),
		),
	)
	if err == nil {
		t.Fatal("NewSchema accepted an effective requirement whose product is astronomically large")
	}
	if !strings.Contains(err.Error(), "Big") {
		t.Errorf("error does not name the type Big: %v", err)
	}
	if n := strings.Count(err.Error(), "@requiresScopes"); n != 1 {
		t.Errorf("got %d cap-related errors, want exactly 1 (per-field errors must be suppressed once the type-level value already failed): %v", n, err)
	}
}

// `type Dog implements Pet` plus `extend type Dog implements Pet` gave
// obj.def.Interfaces = [Pet, Pet], and ANDing Pet's requirement with itself
// squares its own group count, which can trip the cap on a schema that is
// otherwise well within it. gqlparser refuses that SDL since v2.5.64, so the
// dedup in combineWithInterfaces is driven with the repeated name directly.
func TestDuplicateInterfaceNameIsNotCombinedTwice(t *testing.T) {
	const pet = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
interface Pet @requiresScopes(scopes: [["a"], ["b"], ["c"], ["d"], ["e"], ["f"], ["g"], ["h"]]) { name: String! }
type Dog implements Pet { name: String! }
type Query { pet: Pet! }
`
	if _, err := NewSchema(SDL(pet + "extend type Dog implements Pet\n")); err == nil || !strings.Contains(err.Error(), "can only implement Pet once") {
		t.Fatalf("NewSchema with Pet implemented twice: %v, want gqlparser's refusal; if it is accepted again, this test must build the schema end to end", err)
	}

	b := &schemaBuilder{
		ast:           gqlparser.MustLoadSchema(&ast.Source{Input: pet}),
		reqDirectives: []reqDirective{{name: authDirective, arg: "scopes", shape: ScopesNested, builtin: true}},
	}
	req, capped := b.combineWithInterfaces("Dog", Requirement{}, []string{"Pet", "Pet"}, func(d *ast.Definition) ast.DirectiveList { return d.Directives })
	if capped || len(b.errs) > 0 {
		t.Fatalf("capped = %v, errs = %v (Pet's 8 groups combined with itself would be 64, exactly at the cap, but combined with anything else would trip it)", capped, b.errs)
	}
	if got := req.groupCount(); got != 8 {
		t.Errorf("Dog's requirement from [Pet, Pet] has %d groups, want 8 (Pet counted once, not squared to 64)", got)
	}
}

// gqlparser accepts repeated `extend type T @requiresScopes(...)` even when
// the directive is not declared repeatable, and requirementOf must AND every
// occurrence (fix round 1) -- but combining them is itself where the
// resource cost was: four occurrences of 30 groups multiply to 810,000
// before any caller-level check (a post-hoc groupCount comparison in
// resolveAuthRequirements, since removed as unreachable) ever got a chance to run, all inside requirementOf
// with no cap of its own (fix round 2). Correctness held even before round
// 2 -- this exact scenario already failed with one error under the
// unmodified round-1 code, just after paying for the full 810,000-group
// allocation first; see the task-2 fix-round-2 report for the measured
// before/after cost of that allocation. This pins the correctness outcome
// permanently; andCapped inside requirementOf is what makes it cheap.
// The same explosion, but on the *interface* an implementer inherits from.
// combineWithInterfaces has a branch of its own for it: requirementOf reports
// the interface's own occurrences as already capped, so the value it returns
// is not the interface's real requirement and there is nothing valid left to
// AND into the implementer. Combining it anyway would give the implementer a
// requirement weaker than the interface declares -- a silently widened door --
// which is why the branch returns rather than falling through.
//
// It was the only path in combineWithInterfaces nothing reached: every other
// cap test explodes on the object or the field, not on what it inherits.
func TestInterfaceWhoseOwnRequirementIsCappedFailsItsImplementer(t *testing.T) {
	manyGroups := func(prefix string, n int) string {
		var b strings.Builder
		b.WriteString("[")
		for i := range n {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(`["` + prefix + strconv.Itoa(i) + `"]`)
		}
		b.WriteString("]")
		return b.String()
	}
	sdl := `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
interface Pet @requiresScopes(scopes: ` + manyGroups("a", 30) + `) { name: String! }
extend interface Pet @requiresScopes(scopes: ` + manyGroups("b", 30) + `)
extend interface Pet @requiresScopes(scopes: ` + manyGroups("c", 30) + `)
type Dog implements Pet { name: String! }
type Query { pet: Pet! }
`
	_, err := NewSchema(SDL(sdl),
		Query(Field("pet", func(Root) authzPet { return &authzDog{} })),
		Interface[authzPet]("Pet"),
		Object[authzDog]("Dog", Field("name", func(*authzDog) string { return "" })),
	)
	if err == nil {
		t.Fatal("NewSchema accepted an implementer of an interface whose own requirement " +
			"is over the cap; Dog would carry a requirement weaker than Pet declares")
	}
	if !strings.Contains(err.Error(), "Dog") && !strings.Contains(err.Error(), "Pet") {
		t.Errorf("error names neither the interface nor its implementer: %v", err)
	}
}

func TestExtendOccurrencesOverTheCapFailBuildWithOneError(t *testing.T) {
	manyGroups := func(prefix string, n int) string {
		var b strings.Builder
		b.WriteString("[")
		for i := range n {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(`["` + prefix + strconv.Itoa(i) + `"]`)
		}
		b.WriteString("]")
		return b.String()
	}
	sdl := `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT
type Big @requiresScopes(scopes: ` + manyGroups("a", 30) + `) { f: String! }
extend type Big @requiresScopes(scopes: ` + manyGroups("b", 30) + `)
extend type Big @requiresScopes(scopes: ` + manyGroups("c", 30) + `)
extend type Big @requiresScopes(scopes: ` + manyGroups("d", 30) + `)
type Query { big: Big! }
`
	_, err := NewSchema(SDL(sdl),
		Query(Field("big", func(Root) *authzFoo { return &authzFoo{} })),
		Object[authzFoo]("Big", Field("f", func(*authzFoo) string { return "" })),
	)
	if err == nil {
		t.Fatal("NewSchema accepted a type whose extend occurrences multiply to 810,000 groups")
	}
	if !strings.Contains(err.Error(), "Big") {
		t.Errorf("error does not name the type Big: %v", err)
	}
	if n := strings.Count(err.Error(), "@requiresScopes"); n != 1 {
		t.Errorf("got %d cap-related errors, want exactly 1: %v", n, err)
	}
}

// The tests above pin the error an over-cap requirement produces, but an
// uncapped build still produces it: a later andCapped rejects the oversized
// value after it was built, so replacing andCapped with plain And kept every
// one of them green. What the cap exists to prevent is the cross product
// being allocated at all, so this bounds NewSchema's allocations. Three
// occurrences of 64 groups is 262,144 groups -- one allocation each --
// uncapped, and a capped build stops before the second product. A count of
// allocations, not a duration, so a slow or loaded machine cannot flip it.
func TestEffectiveRequirementCapPreventsBuildingTheProduct(t *testing.T) {
	groups := func(prefix string) string {
		var b strings.Builder
		b.WriteString("[")
		for i := range maxRequirementGroups {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(`["` + prefix + strconv.Itoa(i) + `"]`)
		}
		b.WriteString("]")
		return b.String()
	}
	cases := []struct {
		name string
		sdl  string
	}{
		{
			// requirementOf combines every occurrence on one definition.
			name: "extend occurrences",
			sdl: `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
type Big @requiresScopes(scopes: ` + groups("a") + `) { f: String! }
extend type Big @requiresScopes(scopes: ` + groups("b") + `)
extend type Big @requiresScopes(scopes: ` + groups("c") + `)
type Query { big: Big! }
`,
		},
		{
			// combineWithInterfaces combines each implemented interface.
			name: "interfaces",
			sdl: `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
interface I1 @requiresScopes(scopes: ` + groups("a") + `) { f: String! }
interface I2 @requiresScopes(scopes: ` + groups("b") + `) { f: String! }
interface I3 @requiresScopes(scopes: ` + groups("c") + `) { f: String! }
type Big implements I1 & I2 & I3 { f: String! }
type Query { big: Big! }
`,
		},
	}
	const product = maxRequirementGroups * maxRequirementGroups * maxRequirementGroups
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			allocs := testing.AllocsPerRun(1, func() {
				_, err = NewSchema(SDL(tc.sdl),
					Query(Field("big", func(Root) *authzFoo { return &authzFoo{} })),
					Object[authzFoo]("Big", Field("f", func(*authzFoo) string { return "" })),
				)
			})
			if err == nil || !strings.Contains(err.Error(), "more than 64 groups") {
				t.Fatalf("NewSchema did not reject the over-cap requirement: %v", err)
			}
			t.Logf("NewSchema allocations: %.0f", allocs)
			if allocs >= product/4 {
				t.Errorf("NewSchema made %.0f allocations; the uncapped product alone is %d, so the cross product was built before the cap rejected it", allocs, product)
			}
		})
	}
}

// A requirement that hit the cap leaves the coordinate's stored requirement
// zero, so coverage would otherwise add "declares no authorization" for every
// field of it -- a misleading error per field burying the one real cause.
func TestCapErrorIsNotBuriedUnderCoverageErrors(t *testing.T) {
	nine := func(prefix string) string {
		var b strings.Builder
		b.WriteString("[")
		for i := range 9 {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(`["` + prefix + strconv.Itoa(i) + `"]`)
		}
		b.WriteString("]")
		return b.String()
	}
	const header = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT
directive @public on FIELD_DEFINITION | OBJECT
type Query { big: Big! @public }
`
	cases := []struct {
		name  string
		sdl   string
		coord string
	}{
		{
			name: "type-level cap",
			sdl: header + `type Big @requiresScopes(scopes: ` + nine("a") + `) { f: String! g: String! }
extend type Big @requiresScopes(scopes: ` + nine("b") + `)
`,
			coord: "Big:",
		},
		{
			name: "field-level cap",
			sdl: header + `type Big @requiresScopes(scopes: ` + nine("a") + `) { f: String! @requiresScopes(scopes: ` + nine("b") + `) g: String! }
`,
			coord: "Big.f:",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewSchema(SDL(tc.sdl),
				Query(Field("big", func(Root) *authzFoo { return &authzFoo{} })),
				Object[authzFoo]("Big",
					Field("f", func(*authzFoo) string { return "" }),
					Field("g", func(*authzFoo) string { return "" }),
				),
				RequireAuthCoverage(),
			)
			if err == nil {
				t.Fatal("NewSchema accepted an over-cap requirement")
			}
			msg := err.Error()
			if n := strings.Count(msg, "more than 64 groups"); n != 1 {
				t.Errorf("got %d cap errors, want 1: %v", n, msg)
			}
			if !strings.Contains(msg, tc.coord) {
				t.Errorf("cap error does not name %q: %v", tc.coord, msg)
			}
			if n := strings.Count(msg, "declares no authorization"); n != 0 {
				t.Errorf("got %d coverage errors for a capped coordinate, want 0: %v", n, msg)
			}
		})
	}
}

func inheritExec(t testing.TB, held ...string) *Executor {
	t.Helper()
	have := map[string]bool{}
	for _, h := range held {
		have[h] = true
	}
	return NewExecutor(inheritSchema(t), WithAuthorizer(ScopeAuthorizer(
		func(context.Context) map[string]bool { return have })))
}

func TestInheritedRequirementDeniesField(t *testing.T) {
	cases := []struct {
		name  string
		held  []string
		query string
		deny  bool
	}{
		{"object-level denies a field that declares nothing", []string{"pet:read"}, `{ pet { name } }`, true},
		{"interface type-level denies", []string{"dog:read"}, `{ pet { name } }`, true},
		{"interface field-level denies the implementer's field", []string{"dog:read", "pet:read"}, `{ pet { secret } }`, true},
		{"same, selected through an inline fragment", []string{"dog:read", "pet:read"}, `{ pet { ... on Dog { secret } } }`, true},
		{"everything held allows", []string{"dog:read", "pet:read", "pet:secret"}, `{ pet { name secret } }`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := run(t, inheritExec(t, tc.held...), tc.query, "")
			if !tc.deny {
				if len(resp.Errors) > 0 {
					t.Fatalf("unexpected errors: %s", errorsJSON(resp.Errors))
				}
				return
			}
			if len(resp.Errors) == 0 {
				t.Fatalf("not denied; data = %s", resp.Data)
			}
			if got := resp.Errors[0].Extensions["code"]; got != CodeForbidden {
				t.Errorf("code = %v, want %v", got, CodeForbidden)
			}
		})
	}
}

// Apollo clients add __typename to every selection, so leaving it unguarded
// would make it the one field of a guarded type that is never authorized.
// Guarding it does not hide how many rows exist; see the known limit in the
// authorization spec, §9.2. An Authorize
// request error would also leave data null with a non-empty Errors slice, so
// this pins the specific code and path a denied object site must produce --
// not just that something went wrong.
func TestTypenameIsGuardedByTheObjectRequirement(t *testing.T) {
	resp := run(t, inheritExec(t), `{ pet { __typename } }`, "")
	if len(resp.Errors) != 1 {
		t.Fatalf("want exactly 1 error denying __typename, got %d: %s", len(resp.Errors), errorsJSON(resp.Errors))
	}
	if string(resp.Data) != "null" {
		t.Errorf("__typename is String!, so its denial must bubble; data = %s", resp.Data)
	}
	e := resp.Errors[0]
	if got := e.Extensions["code"]; got != CodeForbidden {
		t.Errorf("code = %v, want %v", got, CodeForbidden)
	}
	if got, want := e.Path.String(), "pet.__typename"; got != want {
		t.Errorf("path = %q, want %q", got, want)
	}

	resp = run(t, inheritExec(t, "dog:read", "pet:read"), `{ pet { __typename } }`, "")
	if len(resp.Errors) > 0 {
		t.Fatalf("held scopes still denied __typename: %s", errorsJSON(resp.Errors))
	}
	if got, want := string(resp.Data), `{"pet":{"__typename":"Dog"}}`; got != want {
		t.Errorf("data = %s, want %s", got, want)
	}
}

func TestTypenameOfAnUnguardedTypeHasNoSite(t *testing.T) {
	e := NewExecutor(shapeSchema(t))
	p, _, perrs := planForTest(t, e, `{ me { __typename id } }`)
	if perrs != nil {
		t.Fatalf("plan: %v", perrs)
	}
	for _, s := range p.shape.Sites() {
		if s.Kind == SiteObject {
			t.Errorf("unguarded type User produced an object site %q", s.Coord)
		}
	}
}

// objectSiteFor memoizes per *objectType "so every __typename on a type shares
// a decision". Nothing checked that: making it append a fresh site each time
// leaves every test in this repository green, because one decision per site
// still reaches the right field.
//
// What it changes is what the Authorizer is asked. With sharing, a type is one
// question and one answer. Without it, the same type is asked once per
// __typename in the document, and an Authorizer that answers per index -- which
// is the only way Decision.Set can be used -- can allow one and deny another,
// so one response shows __typename in one place and refuses it in another for
// the same type. It also lets a document grow the Decision by repeating
// __typename, which is free for the client to do.
func TestEveryTypenameOfOneTypeSharesOneObjectSite(t *testing.T) {
	const query = `{
		a: pet { __typename }
		b: pet { __typename }
		c: pet { alias: __typename __typename }
	}`

	// decide answers every object site with o and reports how many it was
	// asked about, plus the response.
	decide := func(o Outcome) (int, *Response) {
		t.Helper()
		asked := 0
		e := NewExecutor(inheritSchema(t), WithAuthorizer(AuthorizerFunc(
			func(_ context.Context, shape *AuthShape, dec *Decision) error {
				for i, s := range shape.Sites() {
					if s.Kind == SiteObject {
						asked++
						if err := dec.Set(i, o); err != nil {
							t.Errorf("Set: %v", err)
						}
						continue
					}
					// Everything else allowed, so the object site is the only
					// thing deciding the outcome below.
					if err := dec.Set(i, Allow()); err != nil {
						t.Errorf("Set: %v", err)
					}
				}
				return nil
			})))
		return asked, run(t, e, query, "")
	}

	asked, allowed := decide(Allow())
	if asked != 1 {
		t.Errorf("the authorizer was asked about %d object sites; one type is one "+
			"question, and repeating __typename must not grow the Decision", asked)
	}
	if n := strings.Count(string(allowed.Data), `"Dog"`); n != 4 {
		t.Fatalf("one Allow produced %d of 4 __typename values, so the sites are not "+
			"shared: %s (errors %s)", n, allowed.Data, errorsJSON(allowed.Errors))
	}

	askedAgain, denied := decide(Deny("dog:read or pet:read", "Dog"))
	if askedAgain != 1 {
		t.Errorf("object sites asked = %d, want 1", askedAgain)
	}
	if n := strings.Count(string(denied.Data), `"Dog"`); n != 0 {
		t.Errorf("one Deny left %d __typename values in the response, so some "+
			"__typename of the same type was governed by a different site: %s",
			n, denied.Data)
	}
	if len(denied.Errors) == 0 {
		t.Error("the deny produced no error")
	}
}

func TestObjectSiteAdmitsOnlyAllowAndDeny(t *testing.T) {
	for _, tc := range []struct {
		name    string
		o       Outcome
		wantErr bool
	}{
		{"Allow", Allow(), false},
		{"Deny", Deny("dog:read or pet:read", "Dog"), false},
		{"Null", Null(), true},
		{"Zero", Zero(), true},
		{"Redact", Redact(func(v any) any { return v }), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var setErr error
			e := NewExecutor(inheritSchema(t), WithAuthorizer(AuthorizerFunc(
				func(ctx context.Context, shape *AuthShape, d *Decision) error {
					for i, s := range shape.Sites() {
						if s.Kind == SiteObject {
							setErr = d.Set(i, tc.o)
						}
					}
					return nil
				})))
			run(t, e, `{ pet { __typename } }`, "")
			if tc.wantErr && setErr == nil {
				t.Errorf("Decision.Set accepted %s on an object site", tc.name)
			}
			if !tc.wantErr && setErr != nil {
				t.Errorf("Decision.Set rejected %s on an object site: %v", tc.name, setErr)
			}
		})
	}
}

// typenameOne, typenameItem, typenameSecret and typenameOpen back
// TestTypenameGuardWritePaths' schema: a nullable concrete parent, a nullable
// list, a non-null list element and a union with one guarded and one
// unguarded member, so the write-path probes below exercise every shape
// __typename's object-site enforcement has to bubble through correctly.
type typenameOne struct{}
type typenameItem struct{}
type typenameSecret struct{}
type typenameOpen struct{}

const typenameSDL = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT
type One @requiresScopes(scopes: [["one:read"]]) { name: String! }
type Item @requiresScopes(scopes: [["item:read"]]) { name: String! }
type Secret @requiresScopes(scopes: [["secret:read"]]) { name: String! }
type Open { name: String! }
union Mixed = Open | Secret
type Query {
  one: One
  list: [Item]
  secrets: [Secret!]
  mixed: [Mixed]
}
`

func typenameSchema(t testing.TB) *Schema {
	t.Helper()
	s, err := NewSchema(SDL(typenameSDL),
		Query(
			Field("one", func(Root) *typenameOne { return &typenameOne{} }),
			Field("list", func(Root) []*typenameItem { return []*typenameItem{{}, {}} }),
			Field("secrets", func(Root) []*typenameSecret { return []*typenameSecret{{}, {}} }),
			Field("mixed", func(Root) []any { return []any{&typenameOpen{}, &typenameSecret{}} }),
		),
		Object[typenameOne]("One", Field("name", func(*typenameOne) string { return "" })),
		Object[typenameItem]("Item", Field("name", func(*typenameItem) string { return "" })),
		Object[typenameSecret]("Secret", Field("name", func(*typenameSecret) string { return "" })),
		Object[typenameOpen]("Open", Field("name", func(*typenameOpen) string { return "" })),
		Union[any]("Mixed"),
	)
	if err != nil {
		t.Fatalf("NewSchema: %v", err)
	}
	return s
}

func typenameExec(t testing.TB, held ...string) *Executor {
	t.Helper()
	have := map[string]bool{}
	for _, h := range held {
		have[h] = true
	}
	return NewExecutor(typenameSchema(t), WithAuthorizer(ScopeAuthorizer(
		func(context.Context) map[string]bool { return have })))
}

// TestTypenameGuardWritePaths pins the exact data and error path a denied
// __typename object site produces through every write shape it can be
// reached from, and that holding the guarding scope produces the full data
// with no errors for the same query.
func TestTypenameGuardWritePaths(t *testing.T) {
	cases := []struct {
		name        string
		query       string
		full        []string // scopes that satisfy every guarded site this query touches
		deniedData  string
		deniedPaths []string // dotted Path.String() form, in the order Errors reports them
		allowedData string
	}{
		{
			name:        "nullable concrete parent bubbles the parent to null",
			query:       `{ one { __typename } }`,
			full:        []string{"one:read"},
			deniedData:  `{"one":null}`,
			deniedPaths: []string{"one.__typename"},
			allowedData: `{"one":{"__typename":"One"}}`,
		},
		{
			name:        "nullable list nulls each denied element and keeps walking",
			query:       `{ list { __typename } }`,
			full:        []string{"item:read"},
			deniedData:  `{"list":[null,null]}`,
			deniedPaths: []string{"list[0].__typename", "list[1].__typename"},
			allowedData: `{"list":[{"__typename":"Item"},{"__typename":"Item"}]}`,
		},
		{
			name:        "a non-null list element nulls the whole list and stops at the first failure",
			query:       `{ secrets { __typename } }`,
			full:        []string{"secret:read"},
			deniedData:  `{"secrets":null}`,
			deniedPaths: []string{"secrets[0].__typename"},
			allowedData: `{"secrets":[{"__typename":"Secret"},{"__typename":"Secret"}]}`,
		},
		{
			name:        "a union nulls only the guarded member",
			query:       `{ mixed { __typename } }`,
			full:        []string{"secret:read"},
			deniedData:  `{"mixed":[{"__typename":"Open"},null]}`,
			deniedPaths: []string{"mixed[1].__typename"},
			allowedData: `{"mixed":[{"__typename":"Open"},{"__typename":"Secret"}]}`,
		},
		{
			name:        "an alias is used in the error path",
			query:       `{ one { x: __typename } }`,
			full:        []string{"one:read"},
			deniedData:  `{"one":null}`,
			deniedPaths: []string{"one.x"},
			allowedData: `{"one":{"x":"One"}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := run(t, typenameExec(t), tc.query, "")
			if got := string(resp.Data); got != tc.deniedData {
				t.Fatalf("denied data = %s, want %s (errors: %s)", got, tc.deniedData, errorsJSON(resp.Errors))
			}
			if len(resp.Errors) != len(tc.deniedPaths) {
				t.Fatalf("got %d errors, want %d: %s", len(resp.Errors), len(tc.deniedPaths), errorsJSON(resp.Errors))
			}
			for i, e := range resp.Errors {
				if got := e.Path.String(); got != tc.deniedPaths[i] {
					t.Errorf("error[%d].path = %q, want %q", i, got, tc.deniedPaths[i])
				}
				if got := e.Extensions["code"]; got != CodeForbidden {
					t.Errorf("error[%d].code = %v, want %v", i, got, CodeForbidden)
				}
			}

			resp = run(t, typenameExec(t, tc.full...), tc.query, "")
			if len(resp.Errors) > 0 {
				t.Fatalf("held scopes still denied: %s", errorsJSON(resp.Errors))
			}
			if got := string(resp.Data); got != tc.allowedData {
				t.Errorf("allowed data = %s, want %s", got, tc.allowedData)
			}
		})
	}
}

// TestTypenameGuardsAGuardedRoot covers a type-level requirement on the root
// type itself: the operation's own top-level object has no parent to bubble
// into, so a denied root __typename must null the whole response.
func TestTypenameGuardsAGuardedRoot(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT
type Query @requiresScopes(scopes: [["root:read"]]) { ok: String! }
`
	build := func(t testing.TB) *Schema {
		t.Helper()
		s, err := NewSchema(SDL(sdl), Query(Field("ok", func(Root) string { return "fine" })))
		if err != nil {
			t.Fatalf("NewSchema: %v", err)
		}
		return s
	}
	exec := func(t testing.TB, held ...string) *Executor {
		t.Helper()
		have := map[string]bool{}
		for _, h := range held {
			have[h] = true
		}
		return NewExecutor(build(t), WithAuthorizer(ScopeAuthorizer(
			func(context.Context) map[string]bool { return have })))
	}

	resp := run(t, exec(t), `{ __typename }`, "")
	if string(resp.Data) != "null" {
		t.Fatalf("data = %s, want null", resp.Data)
	}
	if len(resp.Errors) != 1 {
		t.Fatalf("want 1 error, got %d: %s", len(resp.Errors), errorsJSON(resp.Errors))
	}
	if got, want := resp.Errors[0].Path.String(), "__typename"; got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
	if got := resp.Errors[0].Extensions["code"]; got != CodeForbidden {
		t.Errorf("code = %v, want %v", got, CodeForbidden)
	}

	resp = run(t, exec(t, "root:read"), `{ __typename }`, "")
	if len(resp.Errors) > 0 {
		t.Fatalf("held scope still denied: %s", errorsJSON(resp.Errors))
	}
	if got, want := string(resp.Data), `{"__typename":"Query"}`; got != want {
		t.Errorf("data = %s, want %s", got, want)
	}
}

// __schema and __type are fields of the query root, so a guarded Query type
// guards introspection too. That fails closed, which is intended: this pins
// it so a change exempting introspection is a visible decision.
func TestGuardedQueryTypeGuardsIntrospection(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT
type Query @requiresScopes(scopes: [["root:read"]]) { ok: String! }
`
	exec := func(t testing.TB, held ...string) *Executor {
		t.Helper()
		s, err := NewSchema(SDL(sdl), Query(Field("ok", func(Root) string { return "fine" })))
		if err != nil {
			t.Fatalf("NewSchema: %v", err)
		}
		have := map[string]bool{}
		for _, h := range held {
			have[h] = true
		}
		return NewExecutor(s, WithAuthorizer(ScopeAuthorizer(
			func(context.Context) map[string]bool { return have })))
	}
	for _, query := range []string{
		`{ __schema { queryType { name } } }`,
		`{ __type(name: "Query") { name } }`,
	} {
		t.Run(query, func(t *testing.T) {
			resp := run(t, exec(t), query, "")
			if len(resp.Errors) == 0 {
				t.Fatalf("introspection allowed without root:read; data = %s", resp.Data)
			}
			if got := resp.Errors[0].Extensions["code"]; got != CodeForbidden {
				t.Errorf("code = %v, want %v", got, CodeForbidden)
			}
			if strings.Contains(string(resp.Data), `"Query"`) {
				t.Errorf("denied introspection still returned schema data: %s", resp.Data)
			}

			resp = run(t, exec(t, "root:read"), query, "")
			if len(resp.Errors) > 0 {
				t.Fatalf("root:read held but introspection denied: %s", errorsJSON(resp.Errors))
			}
			if !strings.Contains(string(resp.Data), `"Query"`) {
				t.Errorf("data = %s, want the Query type's name", resp.Data)
			}
		})
	}
}

// The other half of "@public on the field or on its own object type": the
// object-type form exempts every field of that type in one line, and it was
// the only branch of validateAuthCoverage nothing reached. It is the blunt
// instrument of the coverage mode -- one directive silences a whole type --
// so it has to be exactly as wide as documented and no wider.
func TestRequireAuthCoverageObjectPublicExemptsItsOwnFields(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
directive @public on FIELD_DEFINITION | OBJECT | INTERFACE
interface Pet { name: String! }
type Dog implements Pet @public { name: String! age: Int! }
type Query { pet: Pet! @public }
`
	if _, err := NewSchema(SDL(sdl),
		Query(Field("pet", func(Root) authzPet { return &authzDog{} })),
		Interface[authzPet]("Pet"),
		Object[authzDog]("Dog",
			Field("name", func(*authzDog) string { return "" }),
			Field("age", func(*authzDog) int { return 0 }),
		),
		RequireAuthCoverage(),
	); err != nil {
		t.Fatalf("@public on the object type did not exempt its own fields: %v", err)
	}
}

type authzOwner struct{}

// And no wider: it exempts the type it is written on, not the types that type
// refers to. A @public that leaked through a field reference would silence
// most of a schema from one line.
func TestRequireAuthCoverageObjectPublicDoesNotReachReferencedTypes(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT
directive @public on FIELD_DEFINITION | OBJECT
type Owner @public { name: String! dog: Dog! }
type Dog { name: String! }
type Query { owner: Owner! @public }
`
	_, err := NewSchema(SDL(sdl),
		Query(Field("owner", func(Root) *authzOwner { return &authzOwner{} })),
		Object[authzOwner]("Owner",
			Field("name", func(*authzOwner) string { return "" }),
			Field("dog", func(*authzOwner) *authzDog { return &authzDog{} }),
		),
		Object[authzDog]("Dog", Field("name", func(*authzDog) string { return "" })),
		RequireAuthCoverage(),
	)
	if err == nil || !strings.Contains(err.Error(), "Dog.name") {
		t.Fatalf("@public on Owner exempted Dog.name, which it does not own; err = %v", err)
	}
}

// Exemption stays explicit per type: an interface's @public must not quietly
// exempt every implementer.
func TestRequireAuthCoverageInterfacePublicDoesNotExempt(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
directive @public on FIELD_DEFINITION | OBJECT | INTERFACE
interface Pet @public { name: String! }
type Dog implements Pet { name: String! }
type Query { pet: Pet! @public }
`
	_, err := NewSchema(SDL(sdl),
		Query(Field("pet", func(Root) authzPet { return &authzDog{} })),
		Interface[authzPet]("Pet"),
		Object[authzDog]("Dog", Field("name", func(*authzDog) string { return "" })),
		RequireAuthCoverage(),
	)
	if err == nil || !strings.Contains(err.Error(), "Dog.name") {
		t.Fatalf("interface @public exempted Dog.name; err = %v", err)
	}
}

// The requirement coverage accepts must be the one authorization enforces.
func TestRequireAuthCoverageAcceptsInterfaceTypeRequirement(t *testing.T) {
	const sdl = `
directive @requiresScopes(scopes: [[String!]!]!) on FIELD_DEFINITION | OBJECT | INTERFACE
directive @public on FIELD_DEFINITION | OBJECT
interface Pet @requiresScopes(scopes: [["x"]]) { name: String! }
type Dog implements Pet { name: String! }
type Query { pet: Pet! @public }
`
	if _, err := NewSchema(SDL(sdl),
		Query(Field("pet", func(Root) authzPet { return &authzDog{} })),
		Interface[authzPet]("Pet"),
		Object[authzDog]("Dog", Field("name", func(*authzDog) string { return "" })),
		RequireAuthCoverage(),
	); err != nil {
		t.Fatalf("NewSchema rejected a field covered by its interface's type-level requirement: %v", err)
	}
}

var errPolicyDown = errors.New("dial tcp 10.0.3.7:8181: connect: connection refused")

func TestAuthorizerTransportErrorIsNotShownToClients(t *testing.T) {
	var presented error
	e := NewExecutor(shapeSchema(t),
		WithAuthorizer(AuthorizerFunc(func(context.Context, *AuthShape, *Decision) error {
			return errPolicyDown
		})),
		WithErrorPresenter(func(ctx context.Context, err error) *Error {
			presented = err
			return DefaultErrorPresenter(ctx, err)
		}),
	)
	resp := run(t, e, `{ me { salary } }`, "")
	if len(resp.Errors) == 0 {
		t.Fatal("operation was not rejected")
	}
	if strings.Contains(resp.Errors[0].Message, "10.0.3.7") || strings.Contains(resp.Errors[0].Message, "dial tcp") {
		t.Errorf("client saw the policy backend's error: %q", resp.Errors[0].Message)
	}
	if got := resp.Errors[0].Extensions["code"]; got != CodeInternal {
		t.Errorf("code = %v, want %v", got, CodeInternal)
	}
	var ge *Error
	if !errors.As(presented, &ge) || !errors.Is(ge.Err, errPolicyDown) {
		t.Errorf("the presenter lost the original cause; got %v", presented)
	}
}

func TestAuthorizerStructuredErrorStillShown(t *testing.T) {
	e := NewExecutor(shapeSchema(t), WithAuthorizer(AuthorizerFunc(
		func(context.Context, *AuthShape, *Decision) error {
			return Errorf("tenant suspended").WithCode(CodeForbidden)
		})))
	resp := run(t, e, `{ me { salary } }`, "")
	if len(resp.Errors) == 0 || resp.Errors[0].Message != "tenant suspended" {
		t.Fatalf("an *Error built on purpose was not passed through: %s", errorsJSON(resp.Errors))
	}
}

func TestAuthorizerTransportErrorIsNotShownAtSubscribe(t *testing.T) {
	src, e := newAuthSubGuardedExecutor(t, nil)
	e.authorizer = AuthorizerFunc(func(context.Context, *AuthShape, *Decision) error {
		return errPolicyDown
	})
	_, err := e.Subscribe(t.Context(), &Request{Query: `subscription { messages { id } }`})
	var se *SubscribeError
	if !errors.As(err, &se) || se.Response == nil || len(se.Response.Errors) == 0 {
		t.Fatalf("Subscribe error = %v, want a SubscribeError with a response", err)
	}
	if msg := se.Response.Errors[0].Message; strings.Contains(msg, "10.0.3.7") {
		t.Errorf("subscriber saw the policy backend's error: %q", msg)
	}
	if n := src.opens.Load(); n != 0 {
		t.Errorf("source opened %d times", n)
	}
}

// A mistake in the policy is not a decision, and what explains it is written
// for whoever maintains the policy: the coordinate, the outcome that does not
// fit there, what to use instead. An *Error an Authorizer returns is shown to
// the client as something written for it, so these must not be one, or a bug
// in a policy publishes the schema position it is about and a nullable
// position can be told from a non-null one by which sentence comes back.
func TestPolicyMistakeIsLoggedAndNotShownToTheClient(t *testing.T) {
	t.Run("an outcome its field cannot represent", func(t *testing.T) {
		logged := captureLog(t)
		e := NewExecutor(shapeSchema(t), WithAuthorizer(AuthorizerFunc(
			func(_ context.Context, _ *AuthShape, d *Decision) error { return d.Set(0, Drop()) })))
		resp := run(t, e, `{ me { salary } }`, "")
		if resp.Data != nil {
			t.Fatalf("data = %s, want the operation rejected", resp.Data)
		}
		assertPolicyMistake(t, resp.Errors, logged, "Drop is valid only for an instance site, not User.salary")
	})
	t.Run("a site that does not exist", func(t *testing.T) {
		logged := captureLog(t)
		e := NewExecutor(shapeSchema(t), WithAuthorizer(AuthorizerFunc(
			func(_ context.Context, _ *AuthShape, d *Decision) error { return d.Set(99, Allow()) })))
		resp := run(t, e, `{ me { salary } }`, "")
		assertPolicyMistake(t, resp.Errors, logged, "site 99 is out of range")
	})
	t.Run("an instance reply of the wrong length", func(t *testing.T) {
		logged := captureLog(t)
		short := objectAuthorizerFunc(func(context.Context, []ObjectCheck) ([]Outcome, error) { return nil, nil })
		e := newInstanceExecutorWith(t, short)
		resp := run(t, e, `{ customers { id } }`, "")
		assertJSON(t, resp.Data, `null`)
		assertPolicyMistake(t, resp.Errors, logged, "returned 0 outcomes for 3 checks at Customer")
	})
	t.Run("at subscribe", func(t *testing.T) {
		logged := captureLog(t)
		src, e := newAuthSubGuardedExecutor(t, nil)
		e.authorizer = AuthorizerFunc(func(_ context.Context, _ *AuthShape, d *Decision) error {
			return d.Set(0, Zero())
		})
		_, err := e.Subscribe(t.Context(), &Request{Query: `subscription { messages { id } }`})
		var se *SubscribeError
		if !errors.As(err, &se) || se.Response == nil {
			t.Fatalf("Subscribe error = %v, want a SubscribeError with a response", err)
		}
		assertPolicyMistake(t, se.Response.Errors, logged, "Zero is not valid for Subscription.messages")
		if n := src.opens.Load(); n != 0 {
			t.Errorf("source opened %d times", n)
		}
	})
	// The control: an error the Authorizer wrote for the client still reaches it.
	t.Run("a refusal the Authorizer wrote", func(t *testing.T) {
		e := NewExecutor(shapeSchema(t), WithAuthorizer(AuthorizerFunc(
			func(context.Context, *AuthShape, *Decision) error {
				return Errorf("Sign in to see salaries.").WithCode(CodeForbidden)
			})))
		resp := run(t, e, `{ me { salary } }`, "")
		assertErrorContains(t, resp.Errors, "Sign in to see salaries.")
	})
}

// authzExtError mimics a policy backend's transport error type that also
// happens to implement ExtensionsProvider -- a real client for a tracing or
// observability system might attach exactly this kind of metadata to its own
// errors, with no idea that graphql-go would otherwise forward it verbatim.
type authzExtError struct {
	msg string
}

func (e *authzExtError) Error() string { return e.msg }

func (e *authzExtError) GraphQLExtensions() map[string]any {
	return map[string]any{"internalHost": "10.0.3.7:8181", "traceID": "abc-secret-123"}
}

func TestAuthorizerCauseExtensionsAreNotMergedOnQuery(t *testing.T) {
	e := NewExecutor(shapeSchema(t), WithAuthorizer(AuthorizerFunc(
		func(context.Context, *AuthShape, *Decision) error {
			return &authzExtError{msg: "dial tcp 10.0.3.7:8181: connect: connection refused"}
		})))
	resp := run(t, e, `{ me { salary } }`, "")
	if len(resp.Errors) == 0 {
		t.Fatal("operation was not rejected")
	}
	if _, ok := resp.Errors[0].Extensions["internalHost"]; ok {
		t.Errorf("the cause's extensions leaked to the client: %v", resp.Errors[0].Extensions)
	}
	if got := resp.Errors[0].Extensions["code"]; got != CodeInternal {
		t.Errorf("code = %v, want %v", got, CodeInternal)
	}
}

func TestAuthorizerCauseExtensionsAreNotMergedAtSubscribe(t *testing.T) {
	src, e := newAuthSubGuardedExecutor(t, nil)
	e.authorizer = AuthorizerFunc(func(context.Context, *AuthShape, *Decision) error {
		return &authzExtError{msg: "dial tcp 10.0.3.7:8181: connect: connection refused"}
	})
	_, err := e.Subscribe(t.Context(), &Request{Query: `subscription { messages { id } }`})
	var se *SubscribeError
	if !errors.As(err, &se) || se.Response == nil || len(se.Response.Errors) == 0 {
		t.Fatalf("Subscribe error = %v, want a SubscribeError with a response", err)
	}
	if _, ok := se.Response.Errors[0].Extensions["internalHost"]; ok {
		t.Errorf("the cause's extensions leaked to the subscriber: %v", se.Response.Errors[0].Extensions)
	}
	if n := src.opens.Load(); n != 0 {
		t.Errorf("source opened %d times", n)
	}
}

// TestAuthorizerWrappedCauseStillMatchesErrorsIs proves errors.Is still
// finds errPolicyDown through fmt.Errorf's %w wrapping and then through
// authorizerCauseError, even though authorizerCauseError has no Unwrap for errors.As
// to walk.
func TestAuthorizerWrappedCauseStillMatchesErrorsIs(t *testing.T) {
	var presented error
	e := NewExecutor(shapeSchema(t),
		WithAuthorizer(AuthorizerFunc(func(context.Context, *AuthShape, *Decision) error {
			return fmt.Errorf("policy: %w", errPolicyDown)
		})),
		WithErrorPresenter(func(ctx context.Context, err error) *Error {
			presented = err
			return DefaultErrorPresenter(ctx, err)
		}),
	)
	resp := run(t, e, `{ me { salary } }`, "")
	if len(resp.Errors) == 0 {
		t.Fatal("operation was not rejected")
	}
	if resp.Errors[0].Message != "internal system error" {
		t.Errorf("message = %q, want the generic message", resp.Errors[0].Message)
	}
	var ge *Error
	if !errors.As(presented, &ge) || !errors.Is(ge.Err, errPolicyDown) {
		t.Errorf("errors.Is could not find the cause through the wrapper; got %v", presented)
	}
}

// The wrapper's own Error() is the last thing between a policy backend's
// failure text and the client. *Error.Err is exported and *Error unwraps to
// it, so an interceptor, a logger or anything formatting the chain with %v
// reaches this method -- and the cause it holds is typically a transport
// error naming an internal host. Returning the cause's text here compiles,
// passes every other test in this package, and discloses the address.
func TestAuthorizerCauseDoesNotStringifyTheCause(t *testing.T) {
	const secret = "dial tcp 10.4.2.7:8443: connect: connection refused"
	var presented error
	e := NewExecutor(shapeSchema(t),
		WithAuthorizer(AuthorizerFunc(func(context.Context, *AuthShape, *Decision) error {
			return errors.New(secret)
		})),
		WithErrorPresenter(func(ctx context.Context, err error) *Error {
			presented = err
			return DefaultErrorPresenter(ctx, err)
		}),
	)
	resp := run(t, e, `{ me { salary } }`, "")
	if len(resp.Errors) == 0 {
		t.Fatal("operation was not rejected")
	}
	if strings.Contains(errorsJSON(resp.Errors), "10.4.2.7") {
		t.Errorf("the backend address reached the response: %s", errorsJSON(resp.Errors))
	}
	var ge *Error
	if !errors.As(presented, &ge) {
		t.Fatalf("presented is not an *Error: %v", presented)
	}
	if got := ge.Err.Error(); strings.Contains(got, "10.4.2.7") {
		t.Errorf("Err.Error() = %q, which discloses the backend address", got)
	}
	// Unwrap is the other route to the same string, and the wrapper
	// deliberately has none -- so the chain stops here rather than handing a
	// caller the cause itself.
	if inner := errors.Unwrap(ge.Err); inner != nil {
		t.Errorf("the wrapper unwrapped to %v; errors.As can now reach the cause", inner)
	}
}

// Inheritance usually yields one AND group such as {dog:read, pet:read}. A
// denial that flattened it into "dog:read or pet:read" would tell a client
// that holding either scope is enough, sending them after the wrong grant.
func TestScopeAuthorizerDenialStatesAnInheritedAndAsAnd(t *testing.T) {
	resp := run(t, inheritExec(t), `{ pet { name } }`, "")
	if len(resp.Errors) != 1 {
		t.Fatalf("want 1 error, got %d: %s", len(resp.Errors), errorsJSON(resp.Errors))
	}
	msg := resp.Errors[0].Message
	if want := `Permission "dog:read and pet:read" denied`; !strings.Contains(msg, want) {
		t.Errorf("message = %q, want it to contain %q", msg, want)
	}
}
