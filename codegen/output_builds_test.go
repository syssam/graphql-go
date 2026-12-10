package codegen

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Shapes whose generated output did not compile, or compiled and said less
// than the SDL did. Generated code is verified by compiling it, so most of
// these build; the rest assert the one property that was wrong.

func skipCompileInShort(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("compiles generated code")
	}
}

// buildModule tidies and builds every package of the module, not only the
// generated ones: a scaffold target or a Wire dependency lives outside graph/.
func buildModule(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"mod", "tidy"}, {"build", "./..."}} {
		c := exec.Command("go", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

// A method needing a context or returning an error went through Resolve, and
// that branch dropped the basic-kind conversion the Field branch applies: an
// ORM's (string, error) answering ID! returned string where graphql.ID was
// declared.
func TestAResolvedMethodIsConvertedToTheFieldsType(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	const sdl = `type Product { id: ID! externalId: ID! count: Int! }
type Query { products: [Product!]! }
`
	const src = `package ent

import "context"

type Product struct{ ID string }

func (p *Product) ExternalID(ctx context.Context) (string, error) { return p.ID, nil }
func (p *Product) Count() (int64, error)                           { return 1, nil }
`
	dir := writeEntModule(t, sdl, src)
	autoGenerate(t, dir, Config{})
	buildGenerated(t, dir)
}

// The same through Manifest, where the binding declares Convert itself.
func TestAManifestResolvedMethodIsConverted(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	dir := t.TempDir()
	writeTempModule(t, dir)
	writeFiles(t, dir, map[string]string{
		"schema.graphql": "type Product { id: ID! n: Int! m: Int! }\ntype Query { p: Product }\n",
		"ent/ent.go":     "package ent\n\nimport \"context\"\n\ntype Product struct{ ID string }\n\nfunc (p *Product) N(ctx context.Context) (int64, error) { return 1, nil }\n\nfunc (p *Product) M(ctx context.Context) int64 { return 1 }\n",
	})
	if err := Generate(context.Background(), Config{
		Dir: dir, SchemaGlobs: []string{"schema.graphql"}, Output: "graph", Package: "hello/graph",
		Manifest: &Manifest{Types: []TypeBinding{{
			Name: "Product", Go: GoType{PkgPath: "hello/ent", Name: "Product"},
			Fields: map[string]FieldBinding{
				"id": {Kind: FieldStruct, Convert: true},
				"n":  {Kind: FieldMethod, Context: true, Error: true, Convert: true},
				"m":  {Kind: FieldMethod, Context: true, Convert: true},
			},
		}}},
	}); err != nil {
		t.Fatal(err)
	}
	buildGenerated(t, dir)
}

// A subgraph with no resolvable @key type declared the placeholder resolver
// and never used it: "declared and not used", flat and grouped.
func TestASubgraphWithNoEntityBuilds(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped=%v", grouped), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			files := map[string]string{"schema/schema.graphql": "type Query { ping: Boolean }\n"}
			if grouped {
				files["schema/user.graphql"] = "type User { id: ID! }\nextend type Query { me: User }\n"
			}
			writeFiles(t, dir, files)
			writeTempModule(t, dir)
			if err := Generate(context.Background(), Config{
				Dir: dir, SchemaGlobs: []string{"schema/*.graphql"},
				Output: "graph", Package: "hello/graph", Federation: true,
			}); err != nil {
				t.Fatal(err)
			}
			buildGenerated(t, dir)
		})
	}
}

// The federated grouped NewSchema takes the entities first; its doc example
// left them out, so the example a reader copied did not compile.
func TestTheFederatedSchemaDocExamplePassesEntities(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"schema/schema.graphql": "type Query { ping: Boolean }\n",
		"schema/user.graphql":   "type User @key(fields: \"id\") { id: ID! }\nextend type Query { me: User }\n",
	})
	writeTempModule(t, dir)
	if err := Generate(context.Background(), Config{
		Dir: dir, SchemaGlobs: []string{"schema/*.graphql"},
		Output: "graph", Package: "hello/graph", Federation: true,
	}); err != nil {
		t.Fatal(err)
	}
	src := readFile(t, filepath.Join(dir, "graph", "schema.go"))
	if !strings.Contains(src, "func NewSchema(entities []fed.Entity") {
		t.Fatal("fixture: the grouped NewSchema is not the federated one")
	}
	if !strings.Contains(src, "//\tgraph.NewSchema(entities, user.Bindings(") {
		t.Errorf("the doc example does not pass entities:\n%s", src)
	}
}

// vendor and testdata are directories ./... never reaches, so a group
// package written there was outside every build of the root, and prune, which
// skips them too, never removed it once its SDL was gone.
func TestGroupsTheGoCommandSkipsAreRenamed(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"schema/schema.graphql":   "type Query { ping: Boolean }\n",
		"schema/vendor.graphql":   "type Vendor { id: ID! }\nextend type Query { vendors: [Vendor!]! }\n",
		"schema/testdata.graphql": "type Fixture { id: ID! }\nextend type Query { fixtures: [Fixture!]! }\n",
	})
	writeTempModule(t, dir)
	cfg := Config{Dir: dir, SchemaGlobs: []string{"schema/*.graphql"}, Output: "graph", Package: "hello/graph"}
	if err := Generate(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"vendor", "testdata"} {
		if _, err := os.Stat(filepath.Join(dir, "graph", bad)); err == nil {
			t.Errorf("group package written to graph/%s", bad)
		}
	}
	buildGenerated(t, dir)
	if err := os.Remove(filepath.Join(dir, "schema", "vendor.graphql")); err != nil {
		t.Fatal(err)
	}
	if err := Generate(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"vendor/generated.go", "vendorgrp/generated.go"} {
		if _, err := os.Stat(filepath.Join(dir, "graph", filepath.FromSlash(p))); err == nil {
			t.Errorf("graph/%s left behind after its SDL was removed", p)
		}
	}
}

// A Windows device name cannot be a directory there. The group is renamed;
// the SDL copy keeps its name, which go:embed refuses on every platform, so
// this asserts the directory and does not build.
func TestAGroupNamedAfterAWindowsDeviceIsRenamed(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"con", "aux", "com1", "lpt9"} {
		if got := sanitizeGroup(name, "graph", false); got != name+"grp" {
			t.Errorf("sanitizeGroup(%q) = %q, want %q", name, got, name+"grp")
		}
	}
	if got := sanitizeGroup("com0", "graph", false); got != "com0" {
		t.Errorf("sanitizeGroup(com0) = %q; only com1-com9 are reserved", got)
	}
}

// A directory may be called select or default. identFrom returns the
// keyword itself, which Wire wrote as an import alias and the scaffold as a
// package clause: a syntax error either way.
func TestWireDepsInAKeywordDirectoryBuilds(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	dir, _ := scaffoldModule(t, nil)
	writeFiles(t, dir, map[string]string{
		"internal/select/deps.go": "// Package sel holds deps.\npackage sel\n\n// Deps is shared.\ntype Deps struct{}\n",
	})
	if err := Generate(context.Background(), Config{
		Dir: dir, SchemaGlobs: []string{"schema/*.graphql"},
		Output: "graph", Package: "hello/graph",
		Scaffold: map[string]string{"user": "graph/user.Handler", "post": "graph/post.Handler"},
		Wire:     Wire{Deps: "hello/internal/select.Deps"},
	}); err != nil {
		t.Fatal(err)
	}
	buildModule(t, dir)
}

func TestScaffoldIntoAKeywordDirectoryBuilds(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	dir, generate := scaffoldModule(t, map[string]string{"user": "internal/default.Users", "post": "internal/default.Posts"})
	if err := generate(); err != nil {
		t.Fatal(err)
	}
	buildModule(t, dir)
}

// The package-clause rule itself, beside its positive controls.
func TestPackageIdentSuffixesAKeyword(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"select": "selectpkg", "default": "defaultpkg", "go-yaml": "goyaml", "user": "user", "": "pkg"} {
		if got := packageIdent(in); got != want {
			t.Errorf("packageIdent(%q) = %q, want %q", in, got, want)
		}
	}
}

// UnmarshalGQL(fmt.Stringer) is not graphql.Unmarshaler, whose parameter is
// any; binding the type as a marshaler emitted code that did not compile.
func TestAMarshalerMustTakeAnEmptyInterface(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	const sdl = `
directive @goModel(model: String) on ENUM | OBJECT | SCALAR
enum OrderField @goModel(model: "hello/ent.OrderField") { NAME }
type Doc { id: ID! }
type Query { docs(by: OrderField): [Doc!]! }
`
	const src = `package ent

import (
	"fmt"
	"io"
)

type OrderField struct{ f func() }

func (o OrderField) MarshalGQL(w io.Writer)             { io.WriteString(w, "\"NAME\"") }
func (o *OrderField) UnmarshalGQL(v fmt.Stringer) error { return nil }

type Doc struct{ ID string }
`
	dir := writeEntModule(t, sdl, src)
	autoGenerate(t, dir, Config{ModelDirective: ModelDirective{Name: "goModel", Arg: "model"}})
	buildGenerated(t, dir)
}

// A stub's doc comment is copied from the SDL description, whose bytes
// gqlparser keeps as written; the scaffold wrote them raw, and an invalid
// byte failed the generate after the output was already on disk.
func TestAScaffoldedStubCommentIsValidGo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"schema/user.graphql": "type User { id: ID! }\ntype Query {\n  \"bad \xff byte\"\n  users: [User!]!\n}\n",
	})
	writeTempModule(t, dir)
	if err := Generate(context.Background(), Config{
		Dir: dir, SchemaGlobs: []string{"schema/*.graphql"}, Output: "graph", Package: "hello/graph",
		Scaffold: map[string]string{"graph": "internal/resolver.Resolver"},
	}); err != nil {
		t.Fatal(err)
	}
}

// A target type that is not an identifier was found by parsing the stub file
// that names it -- in apply, after the generated output and the other group's
// stubs were written. Nothing in apply may refuse.
func TestAScaffoldTargetThatIsNoIdentifierIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	dir, generate := scaffoldModule(t, map[string]string{"user": "internal/a.Users", "post": "internal/b.Bad-Name"})
	err := generate()
	if err == nil || !strings.Contains(err.Error(), "Bad-Name") {
		t.Fatalf("err = %v, want a refusal naming Bad-Name", err)
	}
	for _, p := range []string{"internal/a/user.resolvers.go", "graph/schema.go"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err == nil {
			t.Errorf("%s was written before the refusal", p)
		}
	}
}

// The group import was added when the alias appeared anywhere in the text,
// a copied description included, and the unused import did not compile.
func TestAGroupAliasInADescriptionImportsNothing(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"schema/user.graphql":        "type User { id: ID! }\ntype Query {\n  \"Same as usergql.Other.\"\n  count: Int!\n}\n",
		"schema/post.graphql":        "type Post { id: ID! }\nextend type Query { posts: [Post!]! }\n",
		"internal/resolver/users.go": "package resolver\n\n// Users is declared by hand.\ntype Users struct{}\n",
	})
	writeTempModule(t, dir)
	if err := Generate(context.Background(), Config{
		Dir: dir, SchemaGlobs: []string{"schema/*.graphql"}, Output: "graph", Package: "hello/graph",
		Scaffold: map[string]string{"user": "internal/resolver.Users"},
	}); err != nil {
		t.Fatal(err)
	}
	buildModule(t, dir)
}

// Verify relates the output to Dir with filepath.Rel, which fails for a
// relative Dir beside an absolute Output.
func TestVerifyTakesARelativeDir(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	dir := t.TempDir()
	writeTempModule(t, dir)
	writeFiles(t, dir, map[string]string{"schema.graphql": "type Query { a: Int }\n"})
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(wd, dir)
	if err != nil {
		t.Skip(err)
	}
	cfg := Config{Dir: rel, SchemaGlobs: []string{"schema.graphql"}, Output: filepath.Join(dir, "graph"), Package: "hello/graph"}
	// A first generate and a tidy, so the build Verify runs has its require.
	if err := Generate(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = dir
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	cfg.Verify = true
	if err := Generate(context.Background(), cfg); err != nil {
		t.Fatalf("relative Dir %q, absolute Output: %v", rel, err)
	}
}

// jsonTag steps aside for a directive spelling json, and output model fields
// wrote no directive tags, so such a field carried no json tag at all.
func TestADirectiveJSONTagReachesAnOutputField(t *testing.T) {
	t.Parallel()
	dir := generate(t, `directive @goTag(key: String!, value: String) on FIELD_DEFINITION | INPUT_FIELD_DEFINITION
type User { name: String! @goTag(key: "json", value: "full_name") age: Int @goTag(key: "db", value: "age") }
input UserIn { name: String! @goTag(key: "json", value: "full_name") }
type Query { u(in: UserIn): User }
`, Config{JSONTags: true, TagDirective: TagDirective{Name: "goTag", KeyArg: "key", ValueArg: "value"}})
	models := generated(t, dir, "model/models.go")
	for _, want := range []string{
		"Name string `json:\"full_name\"`",
		"Age  *int   `json:\"age,omitempty\" db:\"age\"`",
		"Name string `graphql:\"name\" json:\"full_name\"`",
	} {
		if !strings.Contains(models, want) {
			t.Errorf("models.go lacks %s:\n%s", want, models)
		}
	}
}

// A directive tag on an output field is held to the same refusals as one on
// an input field, now that it is written.
func TestAnOutputFieldTagIsValidated(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"schema.graphql": `directive @goTag(key: String!, value: String) on FIELD_DEFINITION
type User { name: String! @goTag(key: "graphql", value: "x") }
type Query { u: User }
`})
	err := Generate(context.Background(), Config{
		Dir: dir, SchemaGlobs: []string{"schema.graphql"}, Output: "graph", Package: "hello/graph",
		TagDirective: TagDirective{Name: "goTag", KeyArg: "key", ValueArg: "value"},
	})
	if err == nil || !strings.Contains(err.Error(), "User.name") {
		t.Fatalf("err = %v, want a refusal naming User.name", err)
	}
}

// goimports groups by whether the first path element has a dot. Asking of
// the whole path put a module "hello" package with a dotted version element
// in the third-party group.
func TestImportsAreGroupedByTheirFirstElement(t *testing.T) {
	t.Parallel()
	dir := generate(t, "scalar Money\nscalar Time\ntype Item { price: Money! at: Time! }\ntype Query { item: Item }\n",
		Config{Models: map[string]string{"Money": "hello/money.v2.Money", "Time": "time.Time"}})
	models := generated(t, dir, "model/models.go")
	if !strings.Contains(models, "import (\n\tmoneyv2 \"hello/money.v2\"\n\t\"time\"\n)") {
		t.Errorf("hello/money.v2 is not grouped with the standard library:\n%s", models)
	}
}

// ExtraEnums were dropped when discovery bound no object or enum, so an
// unrelated object type decided whether the second enum type was bound.
func TestASecondEnumTypeIsBoundWithNoObjectBeside(t *testing.T) {
	t.Parallel()
	skipCompileInShort(t)
	const sdl = `
directive @goModel(model: String) on ENUM | OBJECT | INPUT_OBJECT
enum Method @goModel(model: "hello/ent.Method") { STRAIGHT_LINE NONE }
input Filters @goModel(model: "hello/ent.Filters") { method: Method }
type Query { count(filter: Filters): Int! %s }
%s
`
	const entSrc = `package ent

import "hello/shared"

type Method string

type Filters struct{ Method *shared.Method }
%s
`
	const sharedSrc = "package shared\n\ntype Method string\n\nconst (\n\tMethodStraightLine Method = \"STRAIGHT_LINE\"\n\tMethodNone Method = \"NONE\"\n)\n"
	run := func(withObject bool) string {
		q, obj, e := "", "", ""
		if withObject {
			q, obj, e = "asset: Asset", "type Asset { id: ID! }", "type Asset struct{ ID string }"
		}
		dir := writeQualModule(t, fmt.Sprintf(sdl, q, obj), fmt.Sprintf(entSrc, e), map[string]string{"shared": sharedSrc})
		return autoGenerate(t, dir, Config{ModelDirective: ModelDirective{Name: "goModel", Arg: "model"}})
	}
	without, with := run(false), run(true)
	if !strings.Contains(with, "shared.Method") {
		t.Fatal("fixture: the second enum type is not bound even beside an object")
	}
	if !strings.Contains(without, "shared.Method") {
		t.Errorf("the second enum type is bound only when an unrelated object is discovered beside it")
	}
}
