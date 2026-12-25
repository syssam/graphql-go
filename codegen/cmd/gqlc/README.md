# gqlc

`gqlc` generates `graphql` bindings from SDL. It loads no Go packages unless
`autoBind` names some, and then only their export data: models are emitted
from the schema, and fields that are not struct data become methods on a
`Resolver` interface.

```yaml
# gqlc.yaml
schema:
  - schema.graphql
output: graph
package: example.com/app/graph
nullableInputOmittable: true
models:
  Time: time.Time
```

```sh
go tool gqlc -config gqlc.yaml        # or go run github.com/syssam/graphql-go/codegen/cmd/gqlc
```

`go tool gqlc` needs `tool github.com/syssam/graphql-go/codegen/cmd/gqlc` in your
`go.mod` (`go get -tool github.com/syssam/graphql-go/codegen/cmd/gqlc`). gqlc is
in the `github.com/syssam/graphql-go/codegen` module, beside the root module
the generated code imports; keep the two at the same release, which is what
`go get -u` of both does. It is a module of its own so that `golang.org/x/tools`,
which `autoBind` needs, is not in the graph of a project that does not generate.

`schema` takes files and globs. `**` as a path element is any number of
directories, so `schema/**/*.graphql` is every SDL file under `schema/`; it
does not descend into a directory whose name starts with a dot, or into the
output's own `schema/`. A glob that matches nothing is an error. A source may
have any extension: each is copied into `<output>/schema/` under its own name
with `.graphql`, which is what the generated package embeds, so gqlgen's
`user.graphqls` is `user.graphql` there. Two sources whose copies would share
a name -- compared without letter case, since the filesystem the output lands
on may compare them so -- are refused with both named.

A `models` entry is a Go type: a predeclared one (`int`, `map[string]any`), or
`import/path.Type` behind any `*` and `[]`, the type being what follows the
last dot (`gopkg.in/guregu/null.v4.String`). A map or a generic over another
package's type cannot be written in one entry; declare a named type for it and
map that.

A group is a Go package named after its SDL file, so a name Go or the
generated code already uses gets a `grp` suffix: a keyword, a predeclared type
or constant, or `append` (`error.graphql` is the `errorgrp` group), `main`, `init`, `model`,
`internal`, the output package's own name, and the few names the generated
files declare beside their imports (`r`, `v`, `a`, `ctx`, `sdl`, `opts`,
`all`, `err`, and with `federation`, `fed`, `src`, `subgraph`, `entities`,
`none`). `groups.rename` gives such a file a name of your choosing.

| | |
|---|---|
| `gqlc -h` | what gqlc does, every flag, and every `gqlc.yaml` key in a line |
| `gqlc -check` | generate in memory, write nothing, and fail naming each file a generate would create, rewrite or delete |
| `gqlc -check -stubs` | the same, and fail while a scaffolded stub still panics |
| `gqlc -check -orphans` | the same, and fail on an exported method of a scaffold target that no Resolver has |
| `gqlc -verify` | generate, then `go build` everything under `output` and fail with what the compiler says |
| `gqlc -version` | the graphql-go version gqlc was built from, and the Go that built it |
| `gqlc -schema FILES -out DIR` | generate with no `gqlc.yaml`; the package is read from the nearest `go.mod` |

`-verify` is for the generate that exits 0 over code that does not compile: a
type `models` binds by name is not read unless `autoBind` is set, so a field
is written from the SDL's name and the struct may spell it another way, and a
hand-written implementation beside the generated code may no longer fit its
interface. With `-verify` that generate is the one that fails. It is the only
time gqlc compiles Go, so it is off unless asked for: with nothing changed it
costs what the build cache costs -- about four seconds at 560 packages -- and
it builds everything under `output` on every run, so a failure is not
reported once and passed the next time. The files are written either way.

`-check` is the step that keeps generated code honest in CI and in a
pre-commit hook, without running the generator over the tree and asking
git what changed:

```sh
go tool gqlc -config gqlc.yaml -check
```

A check that passes prints nothing and exits 0; one that fails names each
file, relative to the directory of `gqlc.yaml`, and exits 1. It refuses
whatever a generate would refuse, scaffold configuration included, so a broken
configuration is never reported as up to date: that, and any other failure,
exits 2, as `diff` does, so a CI step can tell "regenerate" from "broken". A file that differs only in
line endings is the same file, to a check as to a generate: a Windows
checkout with `core.autocrlf` does not make everything stale.

When a field would be answered by something else -- a Resolver method, a
field of the bound type, or one of its methods -- a check names that too, below
the files, and a generate says it in a note:

```
and answer these fields with something else:
  Task.createdAt: resolver TaskCreatedAt → field CreatedAt
```

That is how `autoBind` works: a field the Go type gains is bound to it. But
the value served may then come from somewhere else (a derived time before, the
stored column after), and a rewritten `generated.go` alone does not say so.
Only a `generated.go` both runs have is compared, so a field whose group was
renamed is not named.

A check does not look for missing scaffolded methods. Stubs are added to code
you own, so whether they are all there is the compiler's to say: a missing
method at the `var _ Resolver` line beside the implementation, a missing
implementation where it is used -- in `wire.go`, with `wire` configured, or in
your own call to `Bindings`.

What the compiler cannot report is a stub left as it was scaffolded. It
compiles, and every test that does not select its field passes. A generate
names those in one note after each run, the first ten of them (`gqlc:
scaffold: 2 Resolver method(s) still hold the panic gqlc wrote ...:
Product.weight, Query.products`), and `-check -stubs` fails while there are
any, naming each with its file:

```sh
go tool gqlc -config gqlc.yaml -check -stubs
```

A stub is a method whose whole body is still the `panic("not implemented:
...")` gqlc wrote. Once you change that body in any way, gqlc treats the method
as yours. A stub no Resolver asks for any more is not one of these, since no
query reaches it; it is a leftover, below. `-stubs` needs `scaffold`, which says where the implementations are,
and is refused without `-check`.

The other thing a compiler cannot see is the reverse: a field dropped from the
SDL, or one `autoBind` now answers from Go, leaves its method on the
implementation, and an extra method satisfies the
interface, so it compiles and nothing calls it. A generate names those in a note
too (`scaffold user: impl.Resolver has methods ...: Archived. If the SDL dropped
their fields, or a Go field or method answers them now, delete them.`), which a CI job does not read. `-check -orphans`
fails on them, naming each with its file, and judges a type that serves several
groups by all of their Resolvers:

```sh
go tool gqlc -config gqlc.yaml -check -orphans
```

It is opt-in because an exported method can be the author's own, `String` for
instance, and the check cannot tell it from a leftover: asking for it says that
every exported method of the scaffold target is a resolver. It needs `scaffold`
and is refused without `-check`.

With one SDL group, implement `graph.Resolver` and call
`graph.NewSchema(r, extra...)`. With two or more, implement each group's
`Resolver` and pass its bindings, the way a gRPC server registers each service:

```go
graph.NewSchema(user.Bindings(userResolver), post.Bindings(postResolver), extra...)
```

There is no struct aggregating the groups. A group left out fails `NewSchema`
with the types it leaves unbound, where an unset field in an aggregate compiled,
built, and failed on the first request to reach it. Groups with no `Resolver`
are registered by `NewSchema` itself. Custom scalars listed under `models` must
still be bound in the `NewSchema` options: `graphql.Time("Time")` for one
mapped to `time.Time`, `graphql.Scalar` for the rest. gqlc lists each with
the call to add.

Each group is emitted as one `generated.go` holding its argument structs,
`Resolver` interface and bindings; the compiler rebuilds per package, so extra
files bought nothing.

Multiple SDL files (or `codegen.Config.GroupFunc`) split bindings *and*
models into per-group packages (`<group>/` and `model/<group>/`), so editing
one entity recompiles that group, the root package and `main` rather than the
whole schema. Models can be split because generated models hold only leaf
fields -- composite fields are resolver methods -- so object types never
reference each other. Input objects can, and a reference cycle between two
groups' inputs falls back to a single shared `model` package. A single group
stays flat.

`structObjectFields: true` relaxes that for models a service fills in by hand:
an object-typed field with no arguments then lives in the struct instead of a
resolver method, so two groups' models can refer to each other. The same
fallback applies -- a cycle among them puts every model in one shared package --
so the option can cost a finer split but never produces an import cycle.

`tagDirective` carries struct tags from the SDL onto input-object fields, for a
service that validates the decoded input with them:

```yaml
tagDirective: { name: goTag, keyArg: key, valueArg: value }
```

```graphql
directive @goTag(key: String!, value: String!) repeatable on INPUT_FIELD_DEFINITION
input CreateUser { email: String @goTag(key: "valid", value: "required,email") }
```

generates `Email graphql.Omittable[*string] \`graphql:"email" valid:"required,email"\``. The tags follow the
`graphql` tag in directive order. Without the key the directive is not read, so a validator
that depends on the tags runs over a struct with nothing to validate and nothing fails. A
key or value a struct tag cannot carry (a quote, backtick, backslash or newline in the value;
a space or colon in the key), a key repeated on one field, and the reserved key `graphql` are
generation errors that name the field.

`jsonTags: true` writes a `json` tag on every generated model field, as gqlgen did: the GraphQL
name, with `,omitempty` when the field is nullable. Code that reads the tag by reflection needs
it, and without it that code falls back to the Go field name or skips the field rather than
failing -- a struct-to-map helper, a validator naming the offending field in an error, a masker
finding a field to redact, a setter table matching an aggregate's operations.

A Go name is derived the way Go code is written: the SDL name is split on `_` and at camel-case
boundaries, each word is capitalized, and a word on staticcheck ST1003's initialism list is written
in capitals, plural `s` aside. So `userId` is `UserID`, `idIn` is `IDIn`, `httpUrl` is `HTTPURL`,
`userIds` is `UserIDs`, and enum value `CREATED_AT` of `Sort` is the constant `SortCreatedAt`.
Letters a word already has in capitals stay (`SKU`, `HTTPServer`). The GraphQL names on the wire
are unchanged: every generated field carries its SDL name in a tag.

`fieldNames` overrides the Go name derived for an SDL field or argument. A leading underscore keeps
an `X` by default (`_lastUpdatedAt` is `XLastUpdatedAt`), because dropping it would leave the
field unexported and could collide with a sibling; a schema with one such name and no sibling to
collide with can keep the plain name instead:

```yaml
fieldNames:
  _lastUpdatedAt: LastUpdatedAt
```

The value must be an exported Go identifier, and two names that end up identical on one type are
refused with their SDL coordinates -- `user_id` and `userId` on one type are both `UserID`, and
one of them needs a `fieldNames` entry.

`fields` says how one field is answered, by type and by field, where gqlc's own reading is not
the one to go by:

```yaml
fields:
  Employee:
    salary: { resolver: true }        # always a Resolver method
    hourlyRate: { resolver: true }
  AiMcpServer:
    url: { name: URL }                # the Go field is called URL
  Invoice:
    total: { name: Total, method: true }     # bind to a method
    note: { name: Note, value: true }        # a value field at a nullable position
    lines: { name: Items, method: true, value: true }   # a method returning []Line
```

`resolver: true` puts the field on its group's `Resolver` whatever Go field or method could
answer it. It is for a field a service gates -- a salary, a bank account number: bound to the
struct, it is read past the gate by every connection, `node(id)` and edge that reaches the
type. `name` is the Go struct field to read where it is not the one gqlc derives; with
`method: true` it is a method, given the field's arguments if it has any, and with
`value: true` the field holds, or the method returns, `T` where the nullable position would have
`*T`, or a list of objects as `[]T` where it would be `[]*T`. An entry outranks
what `autoBind` found for that field and leaves the rest of the type as it was.

With `autoBind` set, `name` alone is enough: the Go type is read, so `{ name: Items }` finds the
field or the method and what it returns, as `@goField(name: "Items")` does, and a name that
cannot answer the field is refused. `method` and `value` are for a type gqlc does not read.

`fieldDirective` says the same as `resolver: true` from inside the SDL
(`@goField(forceResolver: true)`), and is the one to use when the schema is yours to annotate
and the fact belongs beside the field. `fields` is for SDL another generator writes, and for a
list that has to be read in one place, as a list of gated fields does. `fieldNames` is a
rename: it changes the Go name gqlc derives -- on models, argument structs and Resolver methods
-- wherever the SDL name appears, or at one coordinate. `fields.name` renames nothing; it says
which field of a struct you wrote answers one field of one type.

`fieldDirective.nameArg` reads gqlgen's `@goField(name: "MaxStorageGB")`, and means what gqlgen
meant by it: on a model gqlc writes, the Go name the field gets (as a `fieldNames` entry for that
coordinate would; one written in `fieldNames` wins); on a type bound to Go, also the Go field or
method that answers it, looked up by exactly that name rather than by matching the SDL name. A
name nothing on the type has leaves a Resolver method of that name. Two places where it would
bind nothing are refused with the field's coordinate: a field of an input object bound to Go
(the engine's `Input[T]` matches by `graphql` or `json` tag or by Go field name, so tag the Go
field `graphql:"maxGb"` instead -- a name that already derives the SDL name, `AuthorID` for
`authorId`, is accepted), and an interface field (put it on each implementing object's field).
Any other argument on a use of the directive -- `omittable:`, or `name:` with no `nameArg` -- is
refused with the field's coordinate rather than dropped.

An entry that cannot be meant is refused before anything is written, naming the type and
field: `resolver: true` beside any other key, `method` with `value`, either without `name`, an
entry that says nothing, a `name` that is not an exported Go identifier, and a type or field
the schema does not have. `resolver: true` is then checked after generation: gqlc reads each
group's `generated.go` back and fails naming any such field that is not a method on a
`Resolver` interface which the bindings call. `-check` runs the same check, since the files
are written by the time a generate fails it. The flag form has no flag for `fields`.

A schema generated by an ORM needs three more keys, which `examples/backoffice`
uses:

```yaml
autoBind: [./veloxgen]       # bind SDL types to the ORM's own Go types
groups:
  trimPrefix: velox_         # velox_product.graphql is the product group
  rename: { velox: root }    # the ORM's shared file is root
rootFields: returnType       # Query.products goes to the group of Product
```

With `autoBind` set, an object type that `models` or the model directive binds to a struct in
any other package is read too -- a service's own result type, say -- so `url` finds a field
called `URL` by its json tag or by name, a method answers a field, and a field the struct does
not have becomes a Resolver method rather than a guess that does not compile. A struct that
holds types gqlc generates builds only after the first generate; that run says it could not be
read, and the next one reads it.

An ORM that keys rows by `int` should also map `ID: int` under `models`: the engine writes an
int ID as a string, so ids bind straight to the entities' own `ID` fields and arguments arrive
as the int the ORM takes, where `graphql.ID` would need a resolver per type and a parse per
argument. A leaf type that encodes itself -- `MarshalGQL` and `UnmarshalGQL`, as ent and velox
generate for order fields and cursors -- is bound with `graphql.EnumMarshaler` or
`graphql.ScalarMarshaler` automatically, so an ORM's order input and the edge methods taking it
bind as they are.

`rootFields` defaults to `file`: a root field belongs to the group of the file
declaring it, so `extend type Query { ... }` in `user.graphql` is the user
group. `returnType` is for a generator that declares every root field in one
shared file; a field returning a scalar has no type to follow and keeps its
file's group.

Resolver fields run concurrently, one goroutine each, which pays for itself
only when they wait on I/O. Two keys run cheap ones in their parent's
goroutine instead:

```yaml
inlineAccessors: true        # order.Customer(ctx), order.Items(ctx): edge accessors
inline: [Order.totalCents]   # a hand-written resolver you know answers from memory
```

`inlineAccessors` covers every field bound to a model method that takes no
GraphQL arguments; a method with arguments, such as a Relay connection that
may page per row, stays concurrent. Where the ORM loads an edge once for a
whole page, as velox does, the accessor either finds it loaded or waits on
the one batch, so a goroutine per row buys nothing: on `examples/backoffice`'s
fifty-order page `inlineAccessors` took a request from 2.2ms to 1.8ms and
6.8k allocations to 5.9k (`BenchmarkOrderHistoryPage/concurrent`, n=10,
interleaved, p=0.002). The price: an accessor that reads its row's edge alone
queries once per row in sequence rather than concurrently. `inline` names
fields by schema coordinate, and one that names no field fails generation.

`federation: true` makes the schema an Apollo Federation subgraph. The SDL
may use `@key` and the other federation directives without declaring them,
and the generated `NewSchema` takes the entity resolvers,
`NewSchema(entities []fed.Entity, opts...)`, serving `_service` and
`_entities` through `fed.SubgraphFS`. `ValidateSchema` still takes no
resolver: it supplies a placeholder for each `@key` type.
`examples/backoffice`'s `store.Entities` is an entity resolver that answers a
router's whole batch in one query per type.

`scaffold` writes the methods an implementation does not have yet, so a new
field is generate-then-fill-in rather than copy a signature out of
`generated.go`:

```yaml
scaffold:
  product: internal/catalog.ProductResolver   # group: dir.Type
```

Each missing method becomes a stub with the interface's exact signature and a
`panic("not implemented: Query.products")` body, appended to
`internal/catalog/product.resolvers.go`; a new file opens with the type, if it
does not exist yet, and `var _ productgql.Resolver = (*ProductResolver)(nil)`.
A method that exists is never touched, whichever file declares it, and a run
with nothing new changes nothing. New stubs use the names the file already
imports their packages under, and take the next free name where the file has
given theirs to another package; the file is run through gofmt when stubs are
added. A method whose field the SDL dropped still
compiles, so gqlc names it instead (`gqlc: scaffold product: ... has methods
the product Resolver does not: ProductWeight`); only exported methods are
named, and nothing is deleted. The implementation's package is parsed, not
loaded, so gqlc still type-checks no Go code of yours. With one group, the key
is the output package's name.

`groupDir` puts every group's package under one directory of the output
rather than beside `model/` and `schema/`, so generated bindings, generated
models and the resolvers you write can each have a directory of their own
while every group stays its own package:

```yaml
output: graph
groupDir: register        # graph/register/<group>; models stay in graph/model/<group>
scaffold:
  product: graph/resolver.ProductResolver   # every group's resolver in one package
```

A package gqlc no longer writes --
a group moved by `groupDir`, or one whose models all became bindings -- is
deleted on the next run, along with any directory that leaves empty. Only
files gqlc wrote are ever removed: a Go file is known by its `Code generated`
header, and a copy in `<output>/schema/`, which has no header, by the list of
copies the last run left in `schema.go`. An SDL file in that directory that is
not on the list is not deleted and not left either, since the package embeds
the directory whole: the generate fails naming it, for you to add to `schema`,
move or delete. (Output from before `schema.go` carried the list says nothing
about its copies, so a copy whose source you remove in the same step as
upgrading gqlc is refused once, and deleting it by hand settles it.) No Go
file is removed in a directory the go command ignores (`testdata`, `vendor`, or a name starting
with `.` or `_`), in another module (a directory with its own `go.mod`), or in
another gqlc run's output nested inside this one. Whether a file is one this
run wrote is asked of the filesystem: on Windows or macOS a directory whose
letter case changed is the same directory and is kept, while on Linux a stale
file differing only in case is a different file and is deleted. A directory
this process may not read is stepped around, not a failed generate. Code you
wrote that imports a moved package keeps the old path until you change it,
which the compiler reports.

The implementation can also live in the group's own generated package, so
one entity is one package -- what `examples/backoffice` does:

```yaml
scaffold:
  product: graph/product.Handler   # beside graph/product/generated.go
```

Where every group follows one layout, `"*"` says it once, with `{group}` where
the group's name goes, and a new SDL file needs no entry:

```yaml
scaffold:
  "*": graph/{group}.Handler       # every group with a Resolver
  report: graph/reporting.Handler  # a group named here keeps its own line
```

The stubs there name the group's own types unqualified (`args ProductsArgs`)
and do not import the package they are in. The type shares a namespace with
the generated code, so a name gqlc declares there -- `Resolver`, `Bindings`,
an args struct -- is refused with a message, not a redeclaration in a file
marked DO NOT EDIT; so is a helper of yours in that package named like
something gqlc emits, with the file it is in. Models stay in `model/<group>`: models of different groups
refer to each other, and one package each would import in a circle.

`wire` writes one more file, `graph/wire.go`, with a function that constructs
every group's implementation and returns their bindings:

```yaml
scaffold:
  product: graph/product.Handler
  order: graph/order.Handler
wire:
  deps: example.com/app/internal/deps.Deps
```

```go
schema, err := graph.NewSchema(graph.Wire(deps.Deps{DB: db}))
```

`Deps` is a type of yours holding what resolvers need -- a database client,
configuration, services. Each implementation has a constructor,
`NewHandler`, which scaffolding writes with the type. For a type you wrote
yourself it writes nothing: gqlc does not know its fields, so the build fails
on the missing constructor and a note gives the signature to write. A group
with a Resolver and no scaffold target fails generation. Nothing is looked up
when the process starts, so there is no container to run and no group to
forget. The package holding `Deps` must not import `graph`, which imports it.

**Give each group a field of its own.** What a constructor takes is what its
package imports. When `Deps` has a field named after a group -- `Product` for
`product`, `OrderItem` for `orderitem` -- that field is what the group's
constructor is given:

```go
type Deps struct {
	Product *product.Service
	Order   *order.Service
}
```

```go
product.Bindings(product.NewHandler(d.Product)),   // wire.go
func NewHandler(dep *product.Service) *Handler     // scaffolded
```

and `graph/product` imports the product service alone. A constructor taking
all of `Deps` imports every service, so every group's package recompiles when
any service changes. Measured at 300 groups with a service each (Go 1.27, 14
cores):

| | whole `Deps` | a field each |
|---|---|---|
| A method added to one service | 305 packages, 7.0 s, 70 s CPU | 6 packages, 2.1 s, 4 s CPU |
| A service added to `Deps` | 304 packages, 7.1 s | 4 packages, 1.5-1.9 s |
| Cold build | 89 s CPU, 625 MB peak | 77 s CPU, 551 MB peak |
| Binary | 25.0 MB | 22.5 MB |

A constructor that already exists decides for itself. One that takes `Deps`
is passed `d` (or `&d`, for `*Deps`), whatever fields `Deps` has: that is how
a group needing more than its own field asks for everything, and it is why
adding a field to `Deps` never breaks a constructor you wrote. Otherwise its
parameters are matched to fields of `Deps` by name, case and punctuation
aside, so a group says what it needs in the one place it is written:

```go
func NewHandler() *Handler                                       // NewHandler()
func NewHandler(priceList pricelist.Service) *Handler            // NewHandler(d.PriceList)
func NewHandler(product product.Service, stock stock.Service) *Handler
                                                   // NewHandler(d.Product, d.Stock)
```

A group that needs nothing imports nothing, and one that calls three services
imports those three. A parameter of type `Deps` is given the whole value,
beside the others. Of several parameters, one with no name, a name no field
has, a name two fields fold to, or `...` is refused when `wire.go` is
generated. A single parameter whose name is no field's is passed the field
named after its group, and so is one called `dep`: that is what gqlc calls
the parameter of every constructor it scaffolds, whichever field it takes, so
it names none -- a field of yours called `Dep` is asked for with `pass`.
`Deps` there means the configured type, by its package: a service's own
`user.Deps` is not it.

A group with no field named after it is given the whole value; so is a type
that implements several groups, which is constructed once and shared. A field
is also left in the whole value when its type cannot be written exactly in
another package: a struct or interface written inline, an unexported type, a
type from a dot-import, or two fields whose names differ only in case and
punctuation. When a new group gets the whole value for one of those reasons,
or has no field where other groups have theirs, gqlc says so once, at the run
that scaffolds its constructor. `Deps` is read from its source file, from the
one file that declares it; no package is loaded.

**When that reading is wrong, say so.** All of the above is worked out from
source, without type information, and it can be wrong: a constructor that
takes an interface the whole struct satisfies, a field named for something
other than its group. The mistake would be in `wire.go`, which is not yours
to edit, so `pass` states it instead, group by group, as the expression
`wire.go` should write:

```yaml
wire:
  deps: example.com/app/internal/deps.Deps
  pass:
    auth: d              # all of Deps
    audit: "&d"          # a pointer to it; quoted, or YAML reads an anchor
    orderitem: d.Items   # a field not named after the group
```

`d`, `&d`, `d.Field` and `&d.Field` are the four forms. `Wire` takes `Deps`
by value, so a pointer is to `Wire`'s own copy: every group given `&d` shares
it, and it is not the struct the caller holds.

An entry is what `wire.go` writes, whatever the constructor's source looks
like: one that takes something else is a compile error naming it, and one
gqlc scaffolds is written to take exactly that. A field may be embedded, or
promoted from something embedded. A type that implements several groups has
one constructor, so one entry, under any of its groups, speaks for all of
them. A group you do not list is decided as before.

What cannot be meant is refused when you generate, before anything is
written: a group that does not exist; a field `Deps` does not have, or that
is unexported while `Deps` is in another package; two different entries for
groups one type implements; and a field whose type gqlc would have to write
into a constructor and cannot -- there, write the constructor yourself and
the entry stands.

Whether a field exists is checked only where gqlc can read every field
`Deps` has: a struct, declared once, in this module, embedding nothing. A
type in another module, one declared in two files under build constraints,
one defined from another type (`type Deps Base`), and a struct that embeds
anything -- whose promoted fields are not listed -- are not checked, so a
misspelt field there is accepted and the compiler reports it in `wire.go`.

`preset: gqlgen` is the six keys a schema arriving from gqlgen needs, at once --
`modelDirective`, `fieldDirective`, `tagDirective`, `jsonTags`,
`inputListPointers`, `structObjectFields` -- and a key written beside it wins.

`codegen.Config` also offers the rest of `Manifest` -- a type's Go type and
group, a method that takes a context or returns an error -- and Go functions
where these keys take a rule; call `codegen.Generate` from a small program for
those. An unknown key in `gqlc.yaml` is an error rather than being ignored.

An interface or union whose members are all generated models becomes a Go
marker interface (`type Node interface{ IsNode() }`, with the method on each
member), so `Resolver` methods return `model.Node` rather than `any`. When a
member is bound to a type of your own, Go cannot add the method to it and the
abstract type stays `any`.

The blog example is generated this way: `examples/blog/gqlc.yaml` writes
`examples/blog/graph`, and `examples/blog/internal/transport/graphql`
implements `graph.Resolver`.
