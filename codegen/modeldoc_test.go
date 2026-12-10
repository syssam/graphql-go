package codegen

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The SDL is the documentation of every generated type, and a reader opens
// the model, not the schema. A description reaches Go as a doc comment on the
// declaration it describes -- models, fields, inputs, enums and their values,
// and the args structs -- and a hostile one, holding "*/" and a line break,
// still yields a file that compiles.
const docSDL = `"""
A person.
Hostile: */ and a second line.
"""
type User {
  "The user's id."
  id: ID!
  "Primary role."
  role: Role!
  posts("How many." first: Int): [String!]!
}

"An access level."
enum Role {
  "Full access."
  ADMIN
  "Read only."
  VIEWER
}

"Filters users."
input UserFilter {
  "Match on role."
  role: Role
}

type Query { users(filter: UserFilter, "Max results." limit: Int): [User!]! }
`

func generateDocModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeTempModule(t, dir)
	writeFiles(t, dir, map[string]string{"schema.graphql": docSDL})
	if err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"schema.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSDLDescriptionsBecomeDocComments(t *testing.T) {
	t.Parallel()
	dir := generateDocModule(t)
	models := readFile(t, filepath.Join(dir, "graph", "model", "models.go"))
	for _, want := range []string{
		"// A person.\n// Hostile: */ and a second line.\ntype User struct",
		"\t// The user's id.\n\tID ",
		"\t// Primary role.\n\tRole ",
		"// An access level.\ntype Role string",
		"\t// Full access.\n\tRoleAdmin ",
		"\t// Read only.\n\tRoleViewer ",
		"// Filters users.\ntype UserFilter struct",
		"\t// Match on role.\n\tRole ",
	} {
		if !strings.Contains(models, want) {
			t.Errorf("models.go lacks %q\n%s", want, models)
		}
	}
	gen := readFile(t, filepath.Join(dir, "graph", "generated.go"))
	for _, want := range []string{
		"// UsersArgs holds the arguments of Query.users.\ntype UsersArgs struct",
		"\t// Max results.\n\tLimit ",
		"// UserPostsArgs holds the arguments of User.posts.\ntype UserPostsArgs struct",
		"\t// How many.\n\tFirst ",
	} {
		if !strings.Contains(gen, want) {
			t.Errorf("generated.go lacks %q\n%s", want, gen)
		}
	}
	if testing.Short() {
		return
	}
	goBuild(t, dir)
}

// A generated enum says what it is and whether a value is one of its own,
// as gqlgen's enums do, so a model moved from gqlgen keeps compiling against
// code that calls either.
func TestGeneratedEnumHasStringAndIsValid(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping go test subprocess")
	}
	dir := generateDocModule(t)
	writeFiles(t, dir, map[string]string{"graph/model/enum_test.go": `package model

import (
	"fmt"
	"testing"
)

func TestRole(t *testing.T) {
	var s fmt.Stringer = RoleViewer
	if s.String() != "VIEWER" {
		t.Errorf("String() = %q", s.String())
	}
	for _, r := range []Role{RoleAdmin, RoleViewer} {
		if !r.IsValid() {
			t.Errorf("%s is not valid", r)
		}
	}
	for _, r := range []Role{"", "admin", "OWNER"} {
		if r.IsValid() {
			t.Errorf("%q is valid", string(r))
		}
	}
}
`})
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = dir
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	run := exec.Command("go", "test", "./graph/model")
	run.Dir = dir
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
}

// The embed directive refuses a file whose name before its first dot is a
// Windows device name, on every platform, so con.graphql copied into schema/ was a generate
// that succeeded and a package that never built. It is refused before
// anything is written.
func TestGenerateRefusesASourceNamedForAWindowsDevice(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"con.graphql", "Aux.graphqls", "nul.v2.graphql", "com1.graphql", "LPT9.graphql"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{
				"schema/" + name:      `type Query { me: String }`,
				"schema/user.graphql": `type User { id: ID! }`,
			})
			err := Generate(context.Background(), Config{
				Dir:         dir,
				SchemaGlobs: []string{"schema/*"},
				Output:      "graph",
				Package:     "hello/graph",
			})
			if err == nil {
				t.Fatalf("generated from %s, whose copy go:embed refuses", name)
			}
			for _, want := range []string{name, "device name"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error does not say %q: %v", want, err)
				}
			}
			if _, statErr := os.Stat(filepath.Join(dir, "graph")); !os.IsNotExist(statErr) {
				t.Errorf("graph/ was written before the refusal: %v", statErr)
			}
		})
	}
	// A positive control: a name that only starts like a device is fine.
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"schema/console.graphql": `type Query { me: String }`, "schema/com10.graphql": `type User { id: ID! }`})
	if err := Generate(context.Background(), Config{
		Dir:         dir,
		SchemaGlobs: []string{"schema/*.graphql"},
		Output:      "graph",
		Package:     "hello/graph",
	}); err != nil {
		t.Fatalf("console.graphql and com10.graphql are not device names: %v", err)
	}
}
