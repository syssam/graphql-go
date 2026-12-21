package graphql

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// publishedModules are the modules a consumer requires besides the root, by
// directory. Their packages are public API and docs/public-api.txt pins them
// with the root's; docs/module-layout.md says why each is a module.
var publishedModules = []string{"codegen", "ext/otel", "transport/gqlecho", "transport/gqlfiber"}

// unpublishedModules hold examples, benchmarks, tests and tools. Nothing
// imports them, and they are modules so that their dependencies stay out of
// the published ones.
var unpublishedModules = []string{"benchmarks", "compare", "examples", "examples/backoffice", "lint", "transport/equivalence"}

// rootForbidden are the dependencies the split exists to keep out of every
// consumer's module graph, by module path prefix: auto-bind's x/tools, the
// OpenTelemetry API and SDK, Echo, Fiber and fasthttp. A package of the root
// module importing one would need only `go mod tidy` to build, and the graph
// would be back to what it was without anything failing.
var rootForbidden = []string{
	"golang.org/x/tools",
	"go.opentelemetry.io/",
	"github.com/labstack/echo",
	"github.com/gofiber/",
	"github.com/valyala/fasthttp",
	"gopkg.in/yaml.v3",
}

// A go.mod added anywhere takes its directory out of the root module, and out
// of the API golden file if nothing says it is published. Every one is either
// published or listed as not, so adding one is a decision rather than a
// side effect.
func TestEveryModuleIsPublishedOrListedAsNot(t *testing.T) {
	root, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "ref" || d.Name() == "testdata") {
			return fs.SkipDir
		}
		if d.Name() == "go.mod" && filepath.Dir(path) != root {
			rel, err := filepath.Rel(root, filepath.Dir(path))
			if err != nil {
				return err
			}
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Concat(publishedModules, unpublishedModules)
	slices.Sort(found)
	slices.Sort(want)
	if !slices.Equal(found, want) {
		t.Fatalf("modules = %v, want %v; list a new one in publishedModules or unpublishedModules", found, want)
	}
}

func TestRootModuleRequiresNoSplitDependency(t *testing.T) {
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	inRequire := false
	for line := range strings.Lines(string(mod)) {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
			continue
		case fields[0] == "require" && len(fields) > 1 && fields[1] == "(":
			inRequire = true
			continue
		case fields[0] == ")":
			inRequire = false
			continue
		case fields[0] == "require":
			fields = fields[1:]
		case !inRequire:
			continue
		}
		for _, p := range rootForbidden {
			if len(fields) > 0 && strings.HasPrefix(fields[0], p) {
				t.Errorf("the root go.mod requires %s; it belongs to one of %v", fields[0], publishedModules)
			}
		}
	}
	if strings.Contains(string(mod), "\ntool") {
		t.Error("the root go.mod has a tool directive; gqlc is a tool of the codegen module, and would put x/tools back in the root's graph")
	}
}

// TestReleaseScriptTagsEveryPublishedModule: scripts/release.sh tags the
// published modules this file lists, no more and no fewer, so a module added
// here is released with the others at the same version.
func TestReleaseScriptTagsEveryPublishedModule(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("scripts", "release.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for line := range strings.SplitSeq(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "modules=("); ok {
			listed = strings.Fields(strings.TrimSuffix(rest, ")"))
		}
	}
	if !slices.Equal(listed, publishedModules) {
		t.Errorf("scripts/release.sh tags %v, want publishedModules %v", listed, publishedModules)
	}
}
