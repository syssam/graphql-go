package codegen

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const helloSDL = `
type User { id: ID! name: String! }
type Query { user(id: ID!): User users: [User!]! }
`

func TestGenerateHelloFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.graphql"), []byte(helloSDL), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"schema.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
	})
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := os.ReadFile(filepath.Join(dir, "graph", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(bindings)
	for _, want := range []string{
		`graphql.Object[model.User]("User"`,
		`graphql.Field("id"`,
		`graphql.Field("name"`,
		`graphql.Query(`,
		`graphql.ResolveArgs("user"`,
		`graphql.Resolve("users"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("generated.go missing %s\n%s", want, src)
		}
	}
	// ResolveArgs names the struct, and NewSchema derives its binding from
	// that; an empty Args[A]() beside it is a second generic instantiation
	// per field for nothing.
	if strings.Contains(src, "graphql.Args[") {
		t.Errorf("generated.go registers an empty Args binding\n%s", src)
	}
	for _, rel := range []string{"schema.go", "model/models.go", "schema/schema.graphql"} {
		p := filepath.Join(dir, "graph", filepath.FromSlash(rel))
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, filepath.Join(dir, "graph", "generated.go"), bindings, 0); err != nil {
		t.Fatalf("generated.go does not parse: %v", err)
	}
}

func writeTempModule(t *testing.T, dir string) {
	t.Helper()
	_, thisFile, _, _ := runtime.Caller(0)
	root := filepath.Dir(filepath.Dir(thisFile))
	mod := `module hello

go 1.27

require github.com/syssam/graphql-go v0.0.0

require github.com/vektah/gqlparser/v2 v2.5.37

replace github.com/syssam/graphql-go => ` + filepath.ToSlash(root) + `
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), sum, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGeneratedHelloExecutes(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping go test subprocess")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.graphql"), []byte(helloSDL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"schema.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
	}); err != nil {
		t.Fatal(err)
	}
	writeTempModule(t, dir)
	stub := `package graph

import (
	"context"
	"hello/graph/model"
)

type Stub struct{}

func (Stub) User(_ context.Context, a UserArgs) (*model.User, error) {
	return &model.User{ID: a.ID, Name: "Ada"}, nil
}

func (Stub) Users(context.Context) ([]*model.User, error) {
	u, err := (Stub{}).User(context.Background(), UserArgs{ID: "1"})
	return []*model.User{u}, err
}
`
	if err := os.WriteFile(filepath.Join(dir, "graph", "stub.go"), []byte(stub), 0o644); err != nil {
		t.Fatal(err)
	}
	testSrc := `package graph_test

import (
	"context"
	"hello/graph"
	"testing"

	"github.com/syssam/graphql-go"
)

func TestUserQuery(t *testing.T) {
	t.Parallel()
	s, err := graph.NewSchema(graph.Stub{})
	if err != nil {
		t.Fatal(err)
	}
	q := "{ user(id: \"1\") { id name } }"
	resp := graphql.NewExecutor(s).Execute(context.Background(), &graphql.Request{Query: q})
	defer resp.Release()
	if len(resp.Errors) > 0 {
		t.Fatal(resp.Errors[0])
	}
	want := "{\"user\":{\"id\":\"1\",\"name\":\"Ada\"}}"
	if string(resp.Data) != want {
		t.Fatalf("data = %s", resp.Data)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "graph", "exec_test.go"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = dir
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	cmd := exec.Command("go", "test", "-count=1", "./graph")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
}

func TestGenerateEmptyGlobs(t *testing.T) {
	t.Parallel()
	if err := Generate(context.Background(), Config{Output: "x", Package: "x"}); err == nil {
		t.Fatal("expected error")
	}
}

const richSDL = `
scalar Time
enum Role { ADMIN USER }
input PostFilter { authorId: ID tag: String }
input UpdatePostInput { title: String body: String }
type User { id: ID! name: String! role: Role! createdAt: Time! posts(first: Int): [Post!]! }
type Post { id: ID! title: String! author: User! publishedAt: Time }
type Query { user(id: ID!): User posts(filter: PostFilter): [Post!]! }
`

func TestGenerateRichFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.graphql"), []byte(richSDL), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Generate(context.Background(), Config{
		Dir:                    dir,
		SchemaGlobs:            []string{"schema.graphql"},
		Output:                 "graph",
		Package:                "blog/graph",
		Models:                 map[string]string{"Time": "time.Time"},
		NullableInputOmittable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := os.ReadFile(filepath.Join(dir, "graph", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(bindings)
	for _, want := range []string{
		`"time"`,
		`graphql.Enum[model.Role]("Role"`,
		`model.RoleAdmin: "ADMIN"`,
		`graphql.Input[model.PostFilter]("PostFilter")`,
		`graphql.Input[model.UpdatePostInput]("UpdatePostInput")`,
		`graphql.Resolve("author"`,
		`graphql.ResolveArgs("posts"`,
		`func(v *model.User) time.Time`,
		`func(v *model.Post) *time.Time`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("generated.go missing %s\n%s", want, src)
		}
	}
	if strings.Contains(src, "__type") || strings.Contains(src, "__schema") {
		t.Errorf("introspection fields leaked into generated.go\n%s", src)
	}
	models, err := os.ReadFile(filepath.Join(dir, "graph", "model", "models.go"))
	if err != nil {
		t.Fatal(err)
	}
	ms := string(models)
	for _, want := range []string{
		`type Role string`,
		`RoleAdmin Role = "ADMIN"`,
		`CreatedAt time.Time`,
		`PublishedAt *time.Time`,
		`AuthorID graphql.Omittable[*graphql.ID]`,
		`graphql.Omittable[*string]`,
	} {
		if !strings.Contains(ms, want) {
			t.Errorf("models.go missing %s\n%s", want, ms)
		}
	}
	if strings.Contains(ms, "type Time ") {
		t.Errorf("mapped scalar Time should not emit a model type\n%s", ms)
	}
	res, err := os.ReadFile(filepath.Join(dir, "graph", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	rs := string(res)
	for _, want := range []string{
		`UserPosts(ctx context.Context, obj *model.User, args UserPostsArgs)`,
		`PostAuthor(ctx context.Context, obj *model.Post)`,
	} {
		if !strings.Contains(rs, want) {
			t.Errorf("generated.go missing %s\n%s", want, rs)
		}
	}
	args, err := os.ReadFile(filepath.Join(dir, "graph", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	as := string(args)
	for _, want := range []string{
		`type UserPostsArgs struct`,
		`First *int`,
		`Filter *model.PostFilter`,
	} {
		if !strings.Contains(as, want) {
			t.Errorf("generated.go missing %s\n%s", want, as)
		}
	}
	if strings.Contains(as, "Omittable") {
		t.Errorf("field arguments should not use Omittable\n%s", as)
	}
}

func TestGenerateTwoGroups(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "user.graphql"), []byte(`
type User { id: ID! name: String! posts: [Post!]! }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "post.graphql"), []byte(`
type Post { id: ID! title: String! author: User! }
type Query { users: [User!]! user(id: ID!): User }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"*.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "graph", "generated.go")); err == nil {
		t.Fatal("root generated.go should not exist when there are multiple groups")
	}
	userBind, err := os.ReadFile(filepath.Join(dir, "graph", "user", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	us := string(userBind)
	for _, want := range []string{
		`package user`,
		`graphql.Object[user.User]("User"`,
		`graphql.Resolve("posts"`,
		`func Bindings(r Resolver)`,
	} {
		if !strings.Contains(us, want) {
			t.Errorf("user/generated.go missing %s\n%s", want, us)
		}
	}
	if strings.Contains(us, "graphql.Query") {
		t.Errorf("Query bindings leaked into user group\n%s", us)
	}
	postBind, err := os.ReadFile(filepath.Join(dir, "graph", "post", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	ps := string(postBind)
	for _, want := range []string{
		`package post`,
		`graphql.Object[post.Post]("Post"`,
		`graphql.Query(`,
		`graphql.Resolve("users"`,
		`graphql.ResolveArgs("user"`,
	} {
		if !strings.Contains(ps, want) {
			t.Errorf("post/generated.go missing %s\n%s", want, ps)
		}
	}
	sch, err := os.ReadFile(filepath.Join(dir, "graph", "schema.go"))
	if err != nil {
		t.Fatal(err)
	}
	ss := string(sch)
	for _, want := range []string{
		`func NewSchema(opts ...graphql.SchemaOption)`,
		`user.Bindings(nil)`,
		`post.Bindings(nil)`,
		`"hello/graph/user"`,
		`"hello/graph/post"`,
	} {
		if !strings.Contains(ss, want) {
			t.Errorf("schema.go missing %s\n%s", want, ss)
		}
	}
	if strings.Contains(ss, "Resolvers") {
		t.Errorf("schema.go still aggregates groups in a Resolvers struct\n%s", ss)
	}
	resUser, err := os.ReadFile(filepath.Join(dir, "graph", "user", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(resUser), "UserPosts(") {
		t.Errorf("user/generated.go missing UserPosts\n%s", resUser)
	}
	resPost, err := os.ReadFile(filepath.Join(dir, "graph", "post", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	rp := string(resPost)
	for _, want := range []string{"PostAuthor(", "Users(", "User("} {
		if !strings.Contains(rp, want) {
			t.Errorf("post/generated.go missing %s\n%s", want, rp)
		}
	}
}

func TestGenerateGroupFuncRegistersPureGroupItself(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.graphql"), []byte(helloSDL), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"schema.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
		GroupFunc: func(typeName, _ string) string {
			if typeName == "User" {
				return "user"
			}
			return "query"
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	userBind, err := os.ReadFile(filepath.Join(dir, "graph", "user", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(userBind), "func Bindings()") {
		t.Fatalf("pure user group should expose Bindings() with no Resolver\n%s", userBind)
	}
	if strings.Contains(string(userBind), "type Resolver interface") {
		t.Fatalf("pure user group should not declare a Resolver\n%s", userBind)
	}
	sch, err := os.ReadFile(filepath.Join(dir, "graph", "schema.go"))
	if err != nil {
		t.Fatal(err)
	}
	ss := string(sch)
	// A group with no Resolver has nothing for the caller to supply, so
	// NewSchema registers it; one with a Resolver is the caller's to pass,
	// and only ValidateSchema registers it, with a nil resolver.
	newSchema, validate, _ := strings.Cut(ss, "func ValidateSchema")
	if !strings.Contains(newSchema, "user.Bindings()") {
		t.Errorf("NewSchema does not register the pure user group\n%s", ss)
	}
	if strings.Contains(newSchema, "query.Bindings(") {
		t.Errorf("NewSchema registers the query group, which the caller must pass\n%s", ss)
	}
	if !strings.Contains(validate, "query.Bindings(nil)") || strings.Contains(validate, "user.Bindings(") {
		t.Errorf("ValidateSchema must register exactly the groups that take a Resolver\n%s", ss)
	}
}

func TestGeneratedTwoGroupsExecutes(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping go test subprocess")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "user.graphql"), []byte(`
type User { id: ID! name: String! posts: [Post!]! }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "post.graphql"), []byte(`
type Post { id: ID! title: String! author: User! }
type Query { users: [User!]! }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"*.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
	}); err != nil {
		t.Fatal(err)
	}
	writeTempModule(t, dir)
	userStub := `package user

import (
	"context"

	"hello/graph/model/post"
	"hello/graph/model/user"
)

type Stub struct{}

func (Stub) UserPosts(context.Context, *user.User) ([]*post.Post, error) {
	return nil, nil
}
`
	if err := os.WriteFile(filepath.Join(dir, "graph", "user", "stub.go"), []byte(userStub), 0o644); err != nil {
		t.Fatal(err)
	}
	postStub := `package post

import (
	"context"

	"hello/graph/model/post"
	"hello/graph/model/user"
)

type Stub struct{}

func (Stub) Users(context.Context) ([]*user.User, error) {
	return []*user.User{{ID: "1", Name: "Ada"}}, nil
}

func (Stub) PostAuthor(_ context.Context, _ *post.Post) (*user.User, error) {
	return &user.User{ID: "1", Name: "Ada"}, nil
}
`
	if err := os.WriteFile(filepath.Join(dir, "graph", "post", "stub.go"), []byte(postStub), 0o644); err != nil {
		t.Fatal(err)
	}
	testSrc := `package graph_test

import (
	"context"
	"hello/graph"
	"hello/graph/post"
	"hello/graph/user"
	"strings"
	"testing"

	"github.com/syssam/graphql-go"
)

func TestUsersQuery(t *testing.T) {
	t.Parallel()
	s, err := graph.NewSchema(post.Bindings(post.Stub{}), user.Bindings(user.Stub{}))
	if err != nil {
		t.Fatal(err)
	}
	resp := graphql.NewExecutor(s).Execute(context.Background(), &graphql.Request{Query: "{ users { id name } }"})
	defer resp.Release()
	if len(resp.Errors) > 0 {
		t.Fatal(resp.Errors[0])
	}
	want := "{\"users\":[{\"id\":\"1\",\"name\":\"Ada\"}]}"
	if string(resp.Data) != want {
		t.Fatalf("data = %s", resp.Data)
	}
}

// The point of registering groups one by one: forgetting one is a build
// error naming what it left unbound, not a nil resolver found by a request.
func TestAGroupLeftOutFailsTheBuild(t *testing.T) {
	t.Parallel()
	_, err := graph.NewSchema(post.Bindings(post.Stub{}))
	if err == nil || !strings.Contains(err.Error(), "type User has no Object binding") {
		t.Fatalf("NewSchema without the user group: err = %v", err)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "graph", "exec_test.go"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = dir
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	cmd := exec.Command("go", "test", "-count=1", "./graph")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
}

// rootScalarSDL has an argument-less scalar field on each root type. A root
// object's parent is graphql.Root, which carries no data, so these must be
// resolver methods; emitting them as pure fields produces an accessor on a
// model type that is never generated.
const rootScalarSDL = `
type User { id: ID! name: String! }
type Query { version: String! user(id: ID!): User }
type Mutation { ping: Boolean! }
`

func TestGenerateRootScalarFieldsAreResolvers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.graphql"), []byte(rootScalarSDL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"schema.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
	}); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(filepath.Join(dir, "graph", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, bad := range []string{"model.Query", "model.Mutation"} {
		if strings.Contains(got, bad) {
			t.Errorf("bindings reference %s, which is never generated:\n%s", bad, got)
		}
	}

	r, err := os.ReadFile(filepath.Join(dir, "graph", "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Version(", "Ping("} {
		if !strings.Contains(string(r), want) {
			t.Errorf("Resolver interface missing %s:\n%s", want, r)
		}
	}
}

// TestModelCycleFallsBackToOnePackage covers the case per-group model
// packages cannot express: input objects in two groups that reference each
// other. Go forbids the import cycle, so the models must stay in one package.
func TestModelCycleFallsBackToOnePackage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "alpha.graphql"), []byte(`
type Alpha { id: ID! }
input AlphaFilter { name: String, beta: BetaFilter }
type Query { alpha(f: AlphaFilter): Alpha }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "beta.graphql"), []byte(`
type Beta { id: ID! }
input BetaFilter { name: String, alpha: AlphaFilter }
extend type Query { beta(f: BetaFilter): Beta }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"*.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(dir, "graph", "model", "models.go")); err != nil {
		t.Fatalf("cyclic inputs must fall back to one model package: %v", err)
	}
	for _, g := range []string{"alpha", "beta"} {
		if _, err := os.Stat(filepath.Join(dir, "graph", "model", g)); err == nil {
			t.Errorf("model/%s was emitted despite the input cycle", g)
		}
	}

	// Bindings are still split per group; only the models are shared.
	for _, g := range []string{"alpha", "beta"} {
		b, err := os.ReadFile(filepath.Join(dir, "graph", g, "generated.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "model.") {
			t.Errorf("%s/bindings.go should reference the shared model package:\n%s", g, b)
		}
	}
}

// TestModelsMapToExternalPackage covers a Config.Models entry whose Go type
// lives in a package the generator does not already import. The whole import
// path used to be written inline, which is not valid Go, so only types from
// packages that happened to be imported already (time) worked.
func TestModelsMapToExternalPackage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.graphql"), []byte(`
type Product { id: ID! name: String! }
type Query { product(id: ID!): Product }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"schema.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
		Models:      map[string]string{"Product": "example.com/x/shop.Product"},
	}); err != nil {
		t.Fatalf("generate: %v", err)
	}

	for _, name := range []string{"generated.go"} {
		b, err := os.ReadFile(filepath.Join(dir, "graph", name))
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if strings.Contains(src, "*example.com/x/shop.Product") {
			t.Errorf("%s writes the import path inline:\n%s", name, src)
		}
		if !strings.Contains(src, `"example.com/x/shop"`) {
			t.Errorf("%s is missing the import for the mapped model:\n%s", name, src)
		}
		if !strings.Contains(src, "shop.Product") {
			t.Errorf("%s does not reference shop.Product:\n%s", name, src)
		}
	}
}

func TestSplitModelExpr(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ expr, path, ref string }{
		{"time.Time", "time", "time.Time"},
		{"example.com/x/shop.Product", "example.com/x/shop", "shop.Product"},
		{"*example.com/x/shop.Product", "example.com/x/shop", "*shop.Product"},
		{"string", "", "string"},
		{"[]byte", "", "[]byte"},
		{"map[string]any", "", "map[string]any"},
		// The type is after the last dot: an element of the path may have one.
		{"gopkg.in/yaml.v3.Node", "gopkg.in/yaml.v3", "yamlv3.Node"},
		{"[]*gopkg.in/guregu/null.v4.String", "gopkg.in/guregu/null.v4", "[]*nullv4.String"},
		{"example.com/x/v2.Deps", "example.com/x/v2", "v2.Deps"},
	} {
		path, ref := splitModelExpr(tc.expr)
		if path != tc.path || ref != tc.ref {
			t.Errorf("splitModelExpr(%q) = (%q, %q), want (%q, %q)", tc.expr, path, ref, tc.path, tc.ref)
		}
	}
}

// validateGenerated vets every package in the module at dir and runs
// ValidateSchema for each generated root, given by import path. Compiling is
// half of it: bindings are valid Go whether or not they match the SDL, and
// only building the schema compares the two.
func validateGenerated(t *testing.T, dir string, roots ...string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		writeTempModule(t, dir)
	}
	var src strings.Builder
	src.WriteString("package validate\n\nimport (\n\t\"testing\"\n\n")
	for i, root := range roots {
		fmt.Fprintf(&src, "\troot%d %q\n", i, root)
	}
	src.WriteString(")\n\nfunc TestValidateSchema(t *testing.T) {\n")
	for i, root := range roots {
		fmt.Fprintf(&src, "\tif err := root%d.ValidateSchema(); err != nil {\n\t\tt.Errorf(%q, err)\n\t}\n", i, root+": %v")
	}
	src.WriteString("}\n")
	writeFiles(t, dir, map[string]string{"validate/validate_test.go": src.String()})
	for _, args := range [][]string{{"mod", "tidy"}, {"vet", "./..."}, {"test", "-count=1", "./validate"}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

// A directory ** walks into is a name, not a pattern. Joined back onto the
// rest of the glob unescaped, routes/[id] was read as a character class that
// its own name does not match, so its files were left out without a word, and
// a[b failed the generate as a syntax error in a pattern nobody wrote.
func TestSchemaGlobDoubleStarWalksDirectoriesNamedLikePatterns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"web/query.graphql":            "type Query { ping: Boolean }\n",
		"web/routes/[id]/page.graphql": "type Page { id: ID! }\n",
		"web/a[b/half.graphql":         "type Half { id: ID! }\n",
	})
	want := []string{"web/a[b/half.graphql", "web/query.graphql", "web/routes/[id]/page.graphql"}
	if filepath.Separator != '\\' {
		writeFiles(t, dir, map[string]string{`web/c\d/back.graphql`: "type Back { id: ID! }\n"})
		want = []string{"web/a[b/half.graphql", `web/c\d/back.graphql`, "web/query.graphql", "web/routes/[id]/page.graphql"}
	}
	got, err := sourceFilesMatching(filepath.Join(dir, "web", "**", "*.graphql"), filepath.Join(dir, "graph", "schema"))
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range got {
		rel, _ := filepath.Rel(dir, m)
		got[i] = filepath.ToSlash(rel)
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("matched %v, want %v", got, want)
	}
}

// A path element of ** is any number of directories, none included.
// filepath.Glob reads it as *, exactly one: schema/**/*.graphql, which the
// workflow guide gives as the way to name a tree of SDL, generated from the
// files one level down and silently left out the rest.
func TestSchemaGlobDoubleStarMatchesAnyDepth(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"schema/query.graphql":        "type Query { ping: Boolean }\n",
		"schema/user/user.graphql":    "type User { id: ID! }\nextend type Query { user: User }\n",
		"schema/user/x/y/tag.graphql": "type Tag { id: ID! }\nextend type Query { tag: Tag }\n",
		"schema/user/notes.md":        "not SDL\n",
		"schema/.cache/old.graphql":   "type Query { stale: Boolean }\n",
	})
	if err := Generate(context.Background(), Config{
		// The second glob names a file the first already has: one source.
		Dir: dir, SchemaGlobs: []string{"schema/**/*.graphql", "schema/user/user.graphql"}, Output: "graph", Package: "hello/graph",
	}); err != nil {
		t.Fatal(err)
	}
	copies, err := filepath.Glob(filepath.Join(dir, "graph", "schema", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range copies {
		copies[i] = filepath.Base(c)
	}
	if got, want := strings.Join(copies, " "), "query.graphql tag.graphql user.graphql"; got != want {
		t.Errorf("copied %s, want %s", got, want)
	}

	for name, c := range map[string]struct {
		pattern string
		want    []string
	}{
		"in the middle": {"schema/**/*.graphql", []string{"schema/query.graphql", "schema/user/user.graphql", "schema/user/x/y/tag.graphql"}},
		// Not graph/schema/tag.graphql, the copy the generate above made.
		"at the start":      {"**/tag.graphql", []string{"schema/user/x/y/tag.graphql"}},
		"the copies named":  {"graph/schema/**/tag.graphql", []string{"graph/schema/tag.graphql"}},
		"at the end":        {"schema/user/**", []string{"schema/user/notes.md", "schema/user/user.graphql", "schema/user/x/y/tag.graphql"}},
		"twice":             {"schema/**/x/**/*.graphql", []string{"schema/user/x/y/tag.graphql"}},
		"not a whole name":  {"schema/**.graphql", []string{"schema/query.graphql"}},
		"a directory":       {"schema/*", []string{"schema/query.graphql"}},
		"a named dot-name":  {"schema/.cache/**/*.graphql", []string{"schema/.cache/old.graphql"}},
		"nothing beneath":   {"schema/**/*.gql", nil},
		"no such directory": {"nowhere/**/*.graphql", nil},
	} {
		got, err := sourceFilesMatching(filepath.Join(dir, filepath.FromSlash(c.pattern)), filepath.Join(dir, "graph", "schema"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for i, m := range got {
			rel, _ := filepath.Rel(dir, m)
			got[i] = filepath.ToSlash(rel)
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: %s matched %v, want %v", name, c.pattern, got, c.want)
		}
	}

	// A pattern that names nothing is a mistake, with ** as without.
	err = Generate(context.Background(), Config{
		Dir: dir, SchemaGlobs: []string{"schema/**/*.gql"}, Output: "other", Package: "hello/other",
	})
	if err == nil || !strings.Contains(err.Error(), `"schema/**/*.gql" matched no files`) {
		t.Errorf("err = %v, want the glob named as matching nothing", err)
	}
	if _, serr := os.Stat(filepath.Join(dir, "other")); serr == nil {
		t.Error("output was written for a glob that matched nothing")
	}
}

// **/*.graphql from the project's root also matches the copies gqlc itself
// writes, once it has written them: the first generate worked and the second
// read every type twice.
func TestSchemaGlobDoubleStarLeavesGqlcsOwnCopiesAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"api/query.graphql":     "type Query { ping: Boolean }\n",
		"api/user/user.graphql": "type User { id: ID! }\nextend type Query { user: User }\n",
	})
	cfg := Config{Dir: dir, SchemaGlobs: []string{"**/*.graphql"}, Output: "graph", Package: "hello/graph"}
	for run := 1; run <= 2; run++ {
		if err := Generate(context.Background(), cfg); err != nil {
			t.Fatalf("generate %d: %v", run, err)
		}
	}
	if err := Check(context.Background(), cfg, CheckOptions{}); err != nil {
		t.Errorf("a check after two generates: %v", err)
	}
}
