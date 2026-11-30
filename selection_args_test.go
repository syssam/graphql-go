package graphql

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
)

// An ORM planning its loads from a parent's selection needs each child
// field's arguments before that child resolves, and it cannot name the
// generated argument struct. Real clients send first/where as variables, so
// SelectedField.Args, which is nil for those, answers the rare case.
const selectionArgsSDL = `
type Query { feed: Feed! }
input PostWhere { titleContains: String }
type Feed { posts(first: Int = 10, after: String, where: PostWhere): [Post!]! }
type Post { id: ID! title: String! }
`

type selFeed struct{}
type selPost struct{ ID, Title string }
type selWhere struct{ TitleContains *string }
type selPostsArgs struct {
	First *int
	After *string
	Where *selWhere
}

func captureFeedSelection(t *testing.T, query string, vars map[string]any) (Selection, map[string]any) {
	t.Helper()
	s, err := NewSchema(SDL(selectionArgsSDL),
		Object[Root]("Query", Resolve("feed", func(context.Context, Root) (*selFeed, error) { return &selFeed{}, nil })),
		Object[selFeed]("Feed", ResolveArgs("posts", func(context.Context, *selFeed, selPostsArgs) ([]selPost, error) {
			return []selPost{{ID: "1", Title: "t"}}, nil
		})),
		Object[selPost]("Post",
			Field("id", func(p *selPost) ID { return ID(p.ID) }),
			Field("title", func(p *selPost) string { return p.Title }),
		),
		Input[selWhere]("PostWhere",
			InputField("titleContains", func(w *selWhere, v *string) { w.TitleContains = v }),
		),
		Args[selPostsArgs](
			InputField("first", func(a *selPostsArgs, v *int) { a.First = v }),
			InputField("after", func(a *selPostsArgs, v *string) { a.After = v }),
			InputField("where", func(a *selPostsArgs, v *selWhere) { a.Where = v }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	var (
		sel     Selection
		opVars  map[string]any
		touched bool
	)
	e := NewExecutor(s, WithFieldInterceptor(FieldInterceptorFunc(
		func(ctx context.Context, fc *FieldContext, next FieldHandler) (any, error) {
			if fc.Field.Name == "feed" {
				sel, opVars, touched = fc.Selection(), OperationFrom(ctx).Variables, true
			}
			return next(ctx)
		})))
	raw, err := json.Marshal(vars)
	if err != nil {
		t.Fatal(err)
	}
	resp := e.Execute(context.Background(), &Request{Query: query, Variables: raw})
	if len(resp.Errors) > 0 {
		t.Fatalf("errors: %v", resp.Errors)
	}
	if !touched {
		t.Fatal("feed was never intercepted")
	}
	return sel, opVars
}

func selectedByAlias(t *testing.T, s Selection) map[string]SelectedField {
	t.Helper()
	out := map[string]SelectedField{}
	for f := range s.Fields() {
		out[f.Alias] = f
	}
	return out
}

func TestSelectedFieldArgumentMapReadsVariablesAndDefaults(t *testing.T) {
	sel, vars := captureFeedSelection(t, `query Q($n: Int, $w: PostWhere, $cur: String) {
		feed {
			a: posts(first: $n, where: $w, after: $cur) { id }
			b: posts { title }
			c: posts(first: 3, where: {titleContains: "go"}) { id title }
		}
	}`, map[string]any{"n": 2, "w": map[string]any{"titleContains": "x"}})

	got := selectedByAlias(t, sel)
	if len(got) != 3 {
		t.Fatalf("want the three aliases of posts, got %v", got)
	}
	for alias, want := range map[string]map[string]any{
		// $cur is not supplied: an absent variable is an absent argument,
		// not a null one, so a caller can tell "no cursor" from "cursor null".
		"a": {"first": json.Number("2"), "where": map[string]any{"titleContains": "x"}},
		"b": {"first": json.Number("10")},
		"c": {"first": json.Number("3"), "where": map[string]any{"titleContains": "go"}},
	} {
		f := got[alias]
		if f.Name != "posts" {
			t.Errorf("%s: name %q", alias, f.Name)
		}
		m, err := f.ArgumentMap(vars)
		if err != nil {
			t.Fatalf("%s: %v", alias, err)
		}
		if !reflect.DeepEqual(m, want) {
			t.Errorf("%s: ArgumentMap = %#v, want %#v", alias, m, want)
		}
	}
	if got["a"].Args != nil {
		t.Errorf("a's arguments use variables, so the plan cannot have decoded them; Args = %#v", got["a"].Args)
	}
}

func TestSelectedFieldSelectionIsPerAlias(t *testing.T) {
	sel, _ := captureFeedSelection(t, `{ feed { a: posts { id } b: posts { title } } }`, nil)
	got := selectedByAlias(t, sel)
	a, b := got["a"].Selection(), got["b"].Selection()
	if !a.Has("id") || a.Has("title") {
		t.Errorf("a selects only id; got id=%v title=%v", a.Has("id"), a.Has("title"))
	}
	if !b.Has("title") || b.Has("id") {
		t.Errorf("b selects only title; got id=%v title=%v", b.Has("id"), b.Has("title"))
	}
	// Sub answers by field name and so sees one alias; this is what the
	// per-field Selection is for.
	if sub, _ := sel.Sub("posts"); sub.Has("id") == sub.Has("title") {
		t.Errorf("Sub(posts) should be exactly one alias's selection")
	}
	for f := range a.Fields() {
		if !f.Selection().IsEmpty() {
			t.Errorf("leaf %s has a sub-selection", f.Name)
		}
		if m, err := f.ArgumentMap(nil); m != nil || err != nil {
			t.Errorf("leaf %s without arguments: ArgumentMap = %v, %v", f.Name, m, err)
		}
	}
}

func TestSelectionForTypeSplitsAnAbstractSelection(t *testing.T) {
	var sel Selection
	s, err := NewSchema(SDL(fixtureSDL), newFixture().options()...)
	if err != nil {
		t.Fatal(err)
	}
	e := NewExecutor(s, WithFieldInterceptor(FieldInterceptorFunc(
		func(ctx context.Context, fc *FieldContext, next FieldHandler) (any, error) {
			if fc.Field.Name == "search" {
				sel = fc.Selection()
			}
			return next(ctx)
		})))
	run(t, e, `{ search(term: "a") {
		__typename
		... on User { name }
		... on Post { title }
		... on Node { id }
	} }`, "")

	user, post := sel.ForType("User"), sel.ForType("Post")
	for name, want := range map[string]bool{"__typename": true, "name": true, "id": true, "title": false} {
		if user.Has(name) != want {
			t.Errorf("User: Has(%q) = %v, want %v", name, !want, want)
		}
	}
	for name, want := range map[string]bool{"__typename": true, "title": true, "id": true, "name": false} {
		if post.Has(name) != want {
			t.Errorf("Post: Has(%q) = %v, want %v", name, !want, want)
		}
	}
	if !sel.ForType("Dog").IsEmpty() {
		t.Error("Dog is not a possible type of SearchResult, so nothing applies to it")
	}
	// A concrete selection is its own and only type's.
	if !user.ForType("anything").Has("name") {
		t.Error("ForType on a concrete selection must return it unchanged")
	}
}

// IsAbstract and Includes let an ORM tell, from the selection alone, whether
// a field returns a union or interface and whether its own type is a member,
// without the schema. A member no fragment names is still a member: its
// value is still answered, with whatever applies to it (here __typename).
func TestSelectionIsAbstractAndIncludesItsPossibleTypes(t *testing.T) {
	var mu sync.Mutex // search and user resolve concurrently
	sel := map[string]Selection{}
	s, err := NewSchema(SDL(fixtureSDL), newFixture().options()...)
	if err != nil {
		t.Fatal(err)
	}
	e := NewExecutor(s, WithFieldInterceptor(FieldInterceptorFunc(
		func(ctx context.Context, fc *FieldContext, next FieldHandler) (any, error) {
			mu.Lock()
			sel[fc.Field.Name] = fc.Selection()
			mu.Unlock()
			return next(ctx)
		})))
	run(t, e, `{ search(term: "a") { __typename ... on User { name } } user(id: "1") { name } }`, "")

	search, user := sel["search"], sel["user"]
	if !search.IsAbstract() || user.IsAbstract() || (Selection{}).IsAbstract() {
		t.Errorf("IsAbstract: search %v, user %v, zero %v; want true, false, false",
			search.IsAbstract(), user.IsAbstract(), (Selection{}).IsAbstract())
	}
	for name, want := range map[string]bool{"User": true, "Post": true, "Node": false, "Dog": false} {
		if got := search.Includes(name); got != want {
			t.Errorf("search.Includes(%q) = %v, want %v", name, got, want)
		}
	}
	if user.Includes("User") {
		t.Error("a concrete selection names no type, so Includes is false")
	}
}

// A FieldInterceptor that enforces a rule over what the client SENT (a readonly
// input key, a filter on a hidden column) cannot use the decoded argument struct:
// it cannot name it, and it cannot tell an omitted key from one sent as null.
// FieldContext.ArgumentMap is the same answer SelectedField gives, for the field
// the interceptor was handed.
func TestFieldContextArgumentMapSeesWhatTheClientSent(t *testing.T) {
	s, err := NewSchema(SDL(selectionArgsSDL),
		Object[Root]("Query", Resolve("feed", func(context.Context, Root) (*selFeed, error) { return &selFeed{}, nil })),
		Object[selFeed]("Feed", ResolveArgs("posts", func(context.Context, *selFeed, selPostsArgs) ([]selPost, error) {
			return nil, nil
		})),
		Object[selPost]("Post",
			Field("id", func(p *selPost) ID { return ID(p.ID) }),
			Field("title", func(p *selPost) string { return p.Title }),
		),
		Input[selWhere]("PostWhere",
			InputField("titleContains", func(w *selWhere, v *string) { w.TitleContains = v }),
		),
		Args[selPostsArgs](
			InputField("first", func(a *selPostsArgs, v *int) { a.First = v }),
			InputField("after", func(a *selPostsArgs, v *string) { a.After = v }),
			InputField("where", func(a *selPostsArgs, v *selWhere) { a.Where = v }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	// The three posts fields are resolvers, so they run concurrently.
	var mu sync.Mutex
	got := map[string]map[string]any{}
	e := NewExecutor(s, WithFieldInterceptor(FieldInterceptorFunc(
		func(ctx context.Context, fc *FieldContext, next FieldHandler) (any, error) {
			if fc.Field.Name == "posts" {
				m, err := fc.ArgumentMap(OperationFrom(ctx).Variables)
				if err != nil {
					t.Errorf("ArgumentMap: %v", err)
				}
				mu.Lock()
				got[fc.Path().String()] = m
				mu.Unlock()
			}
			return next(ctx)
		})))
	resp := e.Execute(context.Background(), &Request{
		Query: `query Q($w: PostWhere, $cur: String) {
			feed {
				a: posts(where: $w, after: $cur) { id }
				b: posts(after: null) { id }
				c: posts { id }
			}
		}`,
		Variables: json.RawMessage(`{"w":{"titleContains":"x"}}`),
	})
	if len(resp.Errors) > 0 {
		t.Fatalf("errors: %v", resp.Errors)
	}
	want := map[string]map[string]any{
		// $cur was not supplied: absent, not null.
		"feed.a": {"first": json.Number("10"), "where": map[string]any{"titleContains": "x"}},
		// An explicit null is a key the client sent.
		"feed.b": {"first": json.Number("10"), "after": nil},
		"feed.c": {"first": json.Number("10")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ArgumentMap per field = %#v\nwant %#v", got, want)
	}
}

func TestFieldContextArgumentMapOnANilOrHandBuiltContext(t *testing.T) {
	var fc *FieldContext
	if m, err := fc.ArgumentMap(nil); m != nil || err != nil {
		t.Fatalf("nil context: %v, %v", m, err)
	}
	if m, err := (&FieldContext{}).ArgumentMap(nil); m != nil || err != nil {
		t.Fatalf("hand-built context: %v, %v", m, err)
	}
}

// A FieldInterceptor may supply arguments the client did not send (a default
// page size) by replacing fc.Args with a value of the same type. The field then
// runs with it. The original is shared: literal arguments are decoded once per
// plan and every request with the same text reuses them, so the test proves the
// replacement is per request and the shared value is never touched.
func TestFieldInterceptorMayReplaceArgsPerRequest(t *testing.T) {
	var seenFirst []int
	s, err := NewSchema(SDL(selectionArgsSDL),
		Object[Root]("Query", Resolve("feed", func(context.Context, Root) (*selFeed, error) { return &selFeed{}, nil })),
		Object[selFeed]("Feed", ResolveArgs("posts", func(_ context.Context, _ *selFeed, a selPostsArgs) ([]selPost, error) {
			if a.First != nil {
				seenFirst = append(seenFirst, *a.First)
			} else {
				seenFirst = append(seenFirst, -1)
			}
			return nil, nil
		})),
		Object[selPost]("Post",
			Field("id", func(p *selPost) ID { return ID(p.ID) }),
			Field("title", func(p *selPost) string { return p.Title }),
		),
		Input[selWhere]("PostWhere",
			InputField("titleContains", func(w *selWhere, v *string) { w.TitleContains = v }),
		),
		Args[selPostsArgs](
			InputField("first", func(a *selPostsArgs, v *int) { a.First = v }),
			InputField("after", func(a *selPostsArgs, v *string) { a.After = v }),
			InputField("where", func(a *selPostsArgs, v *selWhere) { a.Where = v }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	override := false
	e := NewExecutor(s, WithFieldInterceptor(FieldInterceptorFunc(
		func(ctx context.Context, fc *FieldContext, next FieldHandler) (any, error) {
			if override && fc.Field.Name == "posts" {
				orig := fc.Args.(*selPostsArgs)
				cp := *orig // never mutate the shared original
				n := 99
				cp.First = &n
				fc.Args = &cp
			}
			return next(ctx)
		})))
	run := func(q string) {
		t.Helper()
		if resp := e.Execute(context.Background(), &Request{Query: q}); len(resp.Errors) > 0 {
			t.Fatalf("errors: %v", resp.Errors)
		}
	}
	// `first: 3` is literal, so its args struct lives in the cached plan.
	const q = `{ feed { posts(first: 3) { id } } }`
	run(q)
	override = true
	run(q)
	override = false
	run(q)
	if want := []int{3, 99, 3}; !reflect.DeepEqual(seenFirst, want) {
		t.Fatalf("resolver saw first = %v, want %v: the replacement must apply to one request and leave the shared original alone", seenFirst, want)
	}
}
