---
paths:
  - "codegen/**"
  - "codegen/cmd/gqlc/**"
  - "examples/*/gqlc.yaml"
---

# Codegen (`codegen/`, `codegen/cmd/gqlc`)

**Codegen (`codegen/`, `codegen/cmd/gqlc`).** SDL-only: it never loads Go packages unless
`AutoBind` asks, and `TestNoPackagesAreLoadedWithoutAutoBind` is what keeps that true --
only the `len(cfg.AutoBind) > 0` branch enforces it, and a regression there makes no
output wrong, it just costs what gqlgen costs. It emits models,
args structs, a `Resolver` interface and bindings that call the same public constructors as
hand-written code. Each group emits a single `generated.go` holding its args, `Resolver`
interface and bindings — one file per package, since that is the unit the compiler rebuilds.
`Config.Manifest` binds types and fields outright instead of inferring them, which is the
mode an external generator wants; it still loads no Go type information, so a method binding
declares its own shape (`Context`, `Error`). Type bindings are folded into `cfg.Models` in
`newBuilder`, so model references, imports and `mapped` keep working unchanged and only
field kinds and group overrides are read from the manifest afterwards. **A method's
arguments are spread into the call, not passed as the generated args struct** — passing the
struct makes the bound type's package import the generated one, which already imports it for
the model, and that is an import cycle. A type in the manifest gets no inference at all: an
unlisted field is a resolver.

**Do not teach `AutoBind` to reach into a nested struct.** ent and the ORMs derived from it
keep relations in an `Edges` field, so `AbTesting.variants` is `AbTesting.Edges.Variants` in
Go, and on a real 5 503-type schema that covers thousands of fields. It was built and
reverted: the ORM also generates `func (m *AbTesting) ParentTest(ctx) (*AbTesting, error)`,
which calls `QueryParentTest().Only(ctx)` when the edge is not loaded. `Edges.ParentTest` is
the raw field, nil whenever nothing eager-loaded it, so binding to it returns null for data
that exists, silently. The resolver count did not improve either — AutoBind already matched
those as methods, which is the right binding — so the change only demoted a correct method
call to a wrong field read. The reasoning is on `discoverFields`.

**An object bound by name is read wherever its struct lives, once `AutoBind` is on**
(`modelPkgs`, the object loop in `autoBind`). `AutoBind` names the packages to discover types
in; a `Models` entry or the model directive has already said which type, and its package was
loaded only for an enum or an input. An object bound to a service's own struct therefore had
its fields written from the SDL's names: `url` became `v.Url` against a field `URL`, a compile
error in generated code on the real consumer. Such a type is now a `TypeBinding` like a
discovered one, so the same matching applies. **`goQualifier` has to spell a generated model
package as `modelName` does at that moment**: models are split per group only after discovery,
so until then both sides say `model.X`; compared by package name, four fields on the real
schema whose structs hold another group's enum fell to Resolver methods nobody had written
(`TestAutoBindRecognisesAnotherGroupsModelInAHandWrittenStruct`). A struct holding generated
types builds only after the first generate, so that run cannot read it and says so
(`could not be read`); its output may differ from the next run's, which is the one case where
two generates disagree. On the real schema the change is one line, `v.Url` to `v.URL`.

**`Scaffold["*"]` is a pattern for every group with a Resolver that no other key names**
(`expandScaffold`), with `{group}` where the name goes. It is expanded into a plain map before
anything is emitted, because Wire reads the same map. The real consumer listed 560 lines that
all said `graph/<group>.Handler`, and a new SDL file failed the generate until a line was
added; with the one pattern its output is byte-identical.

**A custom scalar is named when it is new, not on every generate** (`reportUnboundScalars`).
gqlc cannot see `NewSchema`, so a scalar bound long ago reads the same as an unbound one, and
the real consumer got the same seven names on every run. What has been named is one line of
the comment on `sdl` in the generated `schema.go`, beside the list of copies and read back by
the same function (`recordedIn`); the next generate leaves those out. It is a prose line, not
an indented one, so a reader of the copies list never takes a scalar for a file.
A check records nothing, so it names a new one each time
(`TestAScalarIsNamedOnceAndANewOneAlone`).

**`Config.Verify` (`gqlc -verify`) is the one place gqlc compiles Go**, and is off by default
for that reason. It runs `go build ./<output>/...` after the writes and fails with the first
twenty lines the compiler printed. It builds everything on every run, not what changed: built
only when changed, a failure was reported once and passed on the next run, which is the shape
`verification.md` exists to catch (`TestVerifyFailsAGenerateWhoseOutputDoesNotBuild`). Warm, the
real consumer's 560 packages build in about four seconds.

`Config.AutoBind` discovers bindings from named packages instead of being told them, and
produces a `Manifest` — so discovery is the only new behaviour and everything downstream is
the manifest path. **Only export data is loaded** (`NeedName | NeedTypes | NeedImports |
NeedDeps`): adding `NeedSyntax` or `NeedTypesInfo` would parse every file of every package,
which is the cost this project exists to avoid, so treat either as a regression. Matching is
json tag, then case-insensitive name, then a method whose shape the generator can call;
anything else falls through to `Resolver`, because a resolver method can always be written
where a bad guess is a compile error in code the user did not write. A Go type over the same
basic kind gets a conversion (`graphql.ID(v.ID)`), since an ORM storing an id as a `string`
still answers `ID!` and refusing would send the commonest field in any schema through a
resolver.

**Discovery is two passes, and the order is the whole correctness of it.** Whether a Go field
can answer a GraphQL field is decided by comparing it against the Go type that field needs,
and that type is only known once every type the same pass binds is in the model map. Deciding
fields as the types are discovered measures each one against the model the generator *would*
have written: `Product.owner` is `*ent.Owner` against `*model.Owner`, so **every**
object-valued and every enum-valued field fell through to the `Resolver` however plainly it
was a struct field. Two smaller instances of the same mistake sit either side of it:
`foldModelDirective` returns a new map and the builder kept its old one, so a field typed by
a `@goModel`-bound type was measured the same wrong way; and enums must be folded before
objects for the same reason. `TestDiscoveryBindsObjectValuedFields`,
`TestDirectiveBindingReachesDiscovery` and `TestAutoBindDiscoversEnumConstants` fail if the
fold moves, and each was confirmed by breaking it.

**Three more places read the model map, and the order they read it in was wrong in
all three.** `modelQualifier` asks `modelExprImports` once per type reference and that
scanned every `Models` entry, which with AutoBind holds one per discovered type: the real
schema took 4m58s to generate and 16s once it was memoized behind `setModels`
(`TestModelExprImportsIsComputedOnce`). Fields are read off the *declared* Go type wherever
a declaration exists, not off whichever type discovery found under that name -- two packages
each holding a `PaymentTerms`, one with a `HasEarlyPaymentDiscount` method and one without,
bound the field to a method the declared type does not have
(`TestFieldsComeFromTheDeclaredType`). And the import block is decided by *parsing* the
generated body rather than searching its text: every custom scalar carries "bind it with
graphql.Scalar in NewSchema options" above it, and that comment alone imported the engine
into 1 006 packages that never used it (`TestNoImportIsWrittenForACommentAlone`).

**An enum's Go constants are discovered by value, never by name.** The generator derives a
constant name from the SDL value for an enum whose model it wrote itself, which is sound
because it wrote both sides; for a mapped enum it is a guess, and a wrong guess is a compile
error in a file marked DO NOT EDIT. `constIndex` reads each exported string constant's *value*
-- `AccessPolicyExpectVisible = "VISIBLE"` answers `VISIBLE` exactly, where the derivation
gives `AccessPolicyExpectationVisible`, and `WorkspaceID = "WORKSPACE_ID"` where it gave
`Workspace_id` before `goIdent` split on `_`. `TypeBinding.Values` carries the result. An enum the SDL does *not* map binds
only when **every** value has a constant: a partial discovery would name the found ones in the
generated model package, where they do not exist, so it binds nothing instead
(`TestPartialEnumDiscoveryBindsNothing`). A mapped enum keeps the derived name for a value it
could not find, which will not compile -- but it did not compile before either, and refusing
to generate would stop a schema that works today. Constants are looked for in the packages
`Models` already names as well as the auto-bound ones, because an ORM declares an enum's Go
type beside the entity that uses it and one real schema names about five hundred such
packages; making the author list them a second time is bookkeeping, and getting it wrong is
silent. Those packages are read for their constants only -- nothing binds from them.

**One SDL enum can have two Go types, and discovery finds the second through an input
struct.** The registry is keyed on `(GraphQL type, reflect.Type)`, so both bindings coexist
and each position decodes into the type it actually holds. An ent-derived ORM produces the
pair as a matter of course: `@goModel` binds `AssetDepreciationMethod` to
`velox/asset.DepreciationMethod`, while the filter struct the same ORM generates carries
`velox/assetdepreciation.Method` for the same column. Only the first is bound, so every input
field using the second is a `NewSchema` error the SDL gives no hint of -- and before
`autoInputFields` learned its name fallback there was no way to fix it from outside either.

`altEnumTypes` walks each bound input object's Go struct, matches its fields to the SDL's, and
records a named type that is not the one the enum is bound to; `Manifest.ExtraEnums` carries
the result and the emitter writes a second `graphql.Enum` beside the first. Three parts of it
are load-bearing:

- **Only input objects are searched.** An object field of the unbound type falls to a
  resolver, which the author writes and can convert in. An input field has nowhere to put that
  conversion, which is why this is worth machinery and the object case is not.
- **`modelPkgs` loads the input objects' packages too, not only the enums'.** The second type
  is reachable only through a declared input struct, and a declared type this pass never
  loaded has no fields to look at. The package holding the second type is then loaded by
  `altEnumPkgs`, because nothing in the config names it -- `packages.Load` returns roots, and
  export data for a dependency does not come back as a package of its own.
- **A partial map binds nothing and is reported instead**, the same bar a first binding is
  held to (`TestPartialSecondTypeBindsNothingAndSaysSo`). A missing value would be
  unrepresentable at every position holding that type -- a wrong answer at run time, where the
  unbound type is at least a refused build.

The import is the part that broke first: a package `Config.Models` already names is imported
under that path already, so registering it a second time is a redeclaration in a file marked
DO NOT EDIT. `extraQualifier` settles the qualifier and the import together, once, because
deciding them twice is how a reference and its import disagree.

**A type that encodes itself binds as it is.** entgql and velox generate order fields as a
struct holding a cursor func, with `MarshalGQL` and `UnmarshalGQL` -- gqlgen's contract. They
used to be dropped below, the order input holding one with them, and every edge method taking
an order fell to a hand-written resolver converting a generated string enum back. The engine
now binds such a type directly (`EnumMarshaler`, `ScalarMarshaler`; output of an enum is still
checked against its declared values), and `isGQLMarshaler` makes AutoBind emit that binding
instead of dropping, for scalars as well: velox's `Cursor` no longer needs a hand-written
`graphql.Scalar`. In `examples/backoffice` it removed the orderBy conversion package and every
connection-edge resolver. `TestAutoBindBindsTypesThatEncodeThemselves` fails with detection or
emission removed.

**An enum whose declared Go type cannot back an enum is modelled instead, and the drop is
reported.** entgql binds an SDL enum to a struct holding a func: not comparable, so
`Enum[T comparable]` cannot take it, and its values are unexported package vars, so nothing
outside that package can name one. 444 of them on the real schema, written into the SDL by
the ORM rather than by hand. Refusing to generate would block the schema; emitting the
binding anyway was 12 959 compile errors. `unbindableTypes` drops the binding and the
generated string enum is what every field, argument and resolver signature then agrees on.
The test is deliberately narrow -- only a Go type whose underlying type is not basic is
refused -- because a named string type with no constants found may simply have them
somewhere this pass did not load. `Config.Notef` carries the report; it is not a log, and
anything that does not meet "a decision the author can act on" belongs in an error or
nowhere.

**A method binds on its result, and its parameters have to be checked too.** `goMethod.fits`
compared the parameter *count* and stopped, while the generator spreads the args struct's
fields into the call as `a.Name` with no conversion -- so every parameter must be exactly the
Go type that argument's field holds. An ORM edge method taking its own `*ent.XOrder`, against
an `XOrder` the generator models itself, emits `cannot use a.OrderBy (*model.XOrder) as
*ent.XOrder`. It was latent until `unbindableTypes` started dropping those containers, which
is the usual shape: the second bug is only reachable once the first is fixed.
`TestAMethodMustMatchItsArgumentTypes` carries a positive control, because "refuse every
method with arguments" would also pass the negative half.

**`goIdent` must produce an *exported* name, and upper-casing the first rune does not.**
A leading underscore has no upper case, so `_lastUpdatedAt` stayed `_lastUpdatedAt` --
unexported, which `Input[T]` skips, so the input could never bind and `NewSchema` refused the
whole schema. 342 fields on the real schema. The generated Go compiled perfectly; only
building the schema found it, which is the third time on this schema that "it compiles" was
read as "it works". A leading underscore is legal in SDL and conventional for a meta field,
so it has to yield a name rather than be rejected. `goIdent` trims the underscores and
prefixes `X`: the prefix stays rather than being dropped so `_x` and `x` on one type do not
both become `X` and collide, which the `graphql` tag would turn into a compile error.
`TestGoIdentExportsALeadingUnderscore` carries positive controls -- `reason`, `id`, `ownerId`
must be untouched -- because "prefix everything" passes the negative half on its own.

**`goIdent` spells names as Go does (2026-12, a pre-v1 break).** It splits on `_` and where a
lower-case letter meets anything else (ST1003's boundaries) or a digit meets a capital (`v1Id` →
`V1ID`), capitalizes each word, and writes a
word on ST1003's default initialism list -- copied from `honnef.co/go/tools/config`, not
guessed -- in capitals, also before a plural `s` (`userIds` → `UserIDs`). Letters already in
capitals stay, so `SKU` and `HTTPServer` are untouched, and an underscore between digits stays
(`v1_2`). An enum constant lower-cases the value first only when it has no lower-case letter,
so `CREATED_AT` → `SortCreatedAt` and `createdAt` → `SortCreatedAt` (it was `SortCreatedat`).
More SDL names now meet (`user_id`/`userId` → `UserID`); `checkIdentifiers` and
`checkNameCollisions` already compare derived names, so that stays a refusal naming both
(`TestUncompilableIdentifiersAreRefused`'s snake/camel cases; `TestGoIdentFollowsGoInitialisms`,
both confirmed by breaking the camel split, the plural rule and the fold). **AutoBind does not use
`goIdent`**: it matches a json tag, then the SDL name case-folded against the Go name, so
`userUrl` finds `UserURL` or `UserUrl` alike and this change moved no binding. Wire's
`foldName` is separate too.

**Only an object type takes a pointer; an abstract one does not.** `goType` added `*` for
object, interface and union alike. For an object that is right -- the Go side is a struct.
For an interface or union the Go side is itself an interface, and `*Noder` satisfies nothing;
the executor resolves the concrete type from the dynamic one. An *unmapped* abstract type
becomes `any` and never reaches that line, which is why it went unnoticed until a schema
mapped one -- `interface Node @goModel(model: "pkg.Noder")`, which the ORM writes.
`TestMappedAbstractTypeIsNotAPointer` checks a union as well as an interface, and asserts the
object keeps its pointer, because "stop adding pointers" would pass the negative half.

**An unmapped abstract type whose members are all generated models gets a marker interface**
(`type Node interface{ IsNode() }`, `func (*User) IsNode() {}`) instead of `any`, so a
resolver returning a type the schema does not allow is a compile error rather than a request
error. `hasMarker` decides it once per type and `setModels` clears the memo, because AutoBind
changes which members are mapped. It falls back to `any` when a member is mapped (Go allows a
method only in the type's own package), when the type is itself mapped (it has a Go type
already), and when a member has a field whose Go name is the method. A marker for an interface
that implements another lists the parent's method too, so the value is assignable upward.
gqlparser's `PossibleTypes` includes those implementing *interfaces*, which the first version
treated as unbindable members and so gave `Node` no marker at all. The bindings pass the marker
as `Interface[T]`; a mapped abstract type stays `Interface[any]`, as before -- the executor
resolves by dynamic type either way. On the real schema (default config, no AutoBind, its one
Resolver collision renamed in a scratch copy) it emits 560 markers and 483 methods; `go vet`
is clean over all 803 packages and `NewSchema` builds it with zero errors in 340 ms, run with a
zero-value stub for every Resolver method and a string binding for each of the ten custom
scalars. That is the default-config result, not the AutoBind one recorded above.

**Every generated struct field must carry its `graphql` tag, args structs included.** Input
objects always did, with the reason written above the line: deriving the SDL name back from
the Go name is lossy. Args structs went without one, and it stayed invisible while every
argument name happened to survive the round trip -- `ownerID` does not (it derives to
`ownerId`) and neither does `_lastUpdatedAt`. Fixing `goIdent` is what surfaced it, which is
the usual shape here: the second bug is only reachable once the first is fixed.
`TestArgsStructPinsTheSDLName` asserts the tag on all three shapes and then builds the
schema, because the tag being present is not the claim -- the binding matching is.

**`Config.FieldDirective` honours `@goField(forceResolver: true)`, and is not redundant with
AutoBind refusing a guess.** AutoBind verifies that a struct field exists; the author is
saying the value must be *computed* -- permission filtering, a conversion, a column that
will not be one tomorrow. Binding it to the column compiles and answers the wrong thing,
which is worse than not compiling. 4 567 on the real schema, and **it moved the resolver
count by zero there** -- every one of them was a computed field the ORM type does not have,
so they were resolvers already. It earns its place on the field that is a column and that
the author wants computed anyway; do not quote it as a migration win. Three places decide a field --
the kind, the emitted call and the `Resolver` interface -- and they now share
`modelAnswers`, because honouring it in the call alone emits a `Resolve` for a method the
interface never declares.

**`FieldDirective.NameArg` reads `@goField(name: "X")` with gqlgen's meaning, and any argument
not configured is refused** (`foldFieldDirective`). The name is folded into `FieldNames` under
the field's coordinate (a written coordinate wins), so models, args and Resolver methods follow
it; on a bound type AutoBind looks up exactly `X` (`matchFieldNamed`/`matchMethodNamed`), not a
json tag or the case-folded SDL name. A `FieldNames` entry still only renames -- the binding half
is the directive's alone, so turning it on changes no existing config's output. **It is refused
where it could bind nothing**: on a field of an input bound to Go, unless the engine already
derives the SDL name from it (`Input[T]` reads tags and `internal/gqlname`, which gqlc shares
with the engine rather than copying -- a `graphql:"maxGb"` tag is what works there), and on an
interface field, which no Go field answers. Before it,
`name:` was dropped silently; the real consumer carries four (`maxStorageGb` → `MaxStorageGB`,
which case-folding happened to match) beside 10 062 `forceResolver`s, and its explicit
`fieldDirective` needs `nameArg: name` or its generate is refused. Eight breaks each fail a
`TestFieldDirective*` test; the identifier check alone is backed up by `checkFieldNames`, which
catches the same names with no coordinate in its message.

**A seventh review (2026-11) found seventeen defects; the pattern behind most is that what is
checked was computed apart from what is emitted.** `declaresModel` is now the list of types
`emitModel` writes, and the cycle check and a per-model-package table of constants read it: a
marked interface is an edge between model packages, an unmarked one (`any`) collides with
nothing, and a root type is neither -- a field returning one is `*graphql.Root`, which the
executor answers as the root (`TestARootTypeAsAFieldTypeIsTheEngineRoot` executes it). Enum
constants are compared across enums (`A._B` and `AX.B` are both `AXB`). Args collisions are
checked over `eachGroupField`, the walk `emitArgs` uses, and `hasResolver` over
`eachResolverField`, so a group whose fields the model answers registers itself. Tests are in
`emit_review_test.go`. **When adding a check, derive it from the emitter's own walk.**

In discovery: a second enum type's package is named by `pathQualifier`, the table mapped
packages use, and always imported under an alias; every distinct second type is bound, not the
first; explicit `ExtraEnums` are validated in `newManifest`; `mergeManifests` decides every
`TypeBinding` field (Values merged key by key, explicit winning), and a reflection test fails on
a field added without a decision; "the first AutoBind pattern wins" holds because `byPattern`
re-sorts the roots `packages.Load` returns in dependency order -- still one Load, export data
only (`discovery_review_test.go`).

**An eighth review (2026-11) found fourteen defects, ten of them in shapes no fixture had**:
generic types and methods, a method hiding a promoted field, `*` and generic `Models` entries,
and two scaffold targets sharing a method name. Each is a compile test now, which is the only
evidence for generated code:
- `found` skips a generic type, and an alias of an instance of one (`TypeParams` reports the
  origin's parameters on an instance, so one check covers both). `describe` refuses a generic
  method. `structFields` keeps a field only where `types.LookupFieldOrMethod` -- Go's own
  selector rule -- says `v.Name` is that field and not a method.
- `namedByExpr` instantiates `Page[int]` so its fields are read; `Models` behind `*` or `[]` is
  refused for anything but a scalar (`checkModelIndirection`), since the generator writes an
  object's pointer itself (`autobind_shapes_test.go`).
- `reconcile` converts only when every value survives (`lossless`): `uint64` into `int`
  compiled and served negative numbers.
- A struct field `[]T`, or a method returning one, answers a list of object `T` (`valueElements`, 2026-12), emitted as
  `[]T` with `Value` set: the engine takes the slice and hands out element addresses, so gqlc
  writes no conversion. It is tried **after** the method, so it takes only what fell to a
  Resolver: a json tag can name the field where a method has the field's name. Not a scalar list
  (`[]string` is not `[]*string`). `valuelist_test.go`; its second test is what a hand-written
  resolver sees.
- `FieldNamed` (gqlc.yaml's `{ name: X }`, 2026-12) is resolved by `bindNamed` with Go's own
  selector lookup, not `structFields`: an entry may name a field discovery hides (`json:"-"`).
  It refuses only what cannot compile. A field whose type merely does not reconcile stays a plain
  read, since assignable is not identical (`type Lines []*Line`) (`fieldnamed_test.go`).
- `modelQualifier` retries until the name is free of mapped, extra-enum and other model
  packages: group `time` yielding to `time.Time` took `timemodel`, another group's package
  (`qualifier_test.go`).
- `checkScaffoldTargets` checks the stub file itself (a directory, or one no build includes, was
  refused after the writes or silently took the stubs) and the signatures every group sharing a
  target needs (`scaffold_refusals_test.go`).
- `plan` checks the context once more after `render`; `Diagnostic.File` makes a relative source
  name absolute before taking it relative to `Dir`; `Package` is checked as a whole import
  path; gqlc's `modulePath` strips a `//` comment and unquotes, still with no `x/mod`
  dependency; a second YAML document holding anything is refused.

On disk: a copy is refused where it would replace a file in `Output/schema` the last run did not
list, unless that file already says the same or is empty (`foreignSchemaFiles`); before, only
files a run did *not* write were asked about, and a hand-written `user.graphql` was overwritten.
**A source read from `Output/schema` itself is never gqlc's**: `copyIsItsSource` keeps it off the
list, and `trustedCopies` stops an older list from deleting it -- where any source lives there, a
listed name is believed only while a source elsewhere copies onto it. The two are deliberately
redundant (either alone keeps the file), so each has its own test. A new resolvers file names its
imports by the same rule as an appended one (`planImports`); the author's file is replaced by
rename (`replaceFile`), never written in place; scaffold target directories are told apart by
`dirSet` (folded real path, then `samePath`), which also took `checkStubs` from 961 probes for 31
targets to one pass.

**A mapped package's qualifier is chosen per import path and always written as an alias.**
It used to be the path's last element, unaliased, which is right only while a package is
named after its directory, no two mapped paths share a last element, and none ends in
`graphql`. velox breaks the first two at once: entity enums in `.../velox/todo`, mutation
inputs in `.../velox/client/todo` under `package todoclient`. The first generate of
`examples/backoffice` did not compile, and one of the two `todo` imports had silently won the
qualifier map. `modelExprImports` now assigns qualifiers once (last element, then the last
two joined, then a number, never `graphql` or `context`) and `exprRef` writes references from
the same table. **AutoBind has to compare under that table too**: it matched a Go type to the
generator's expression by rendering the Go side with the package *name*, so the moment the
two could differ `Todo.status` fell through to the Resolver. `goQualifier` renders a mapped
package by its qualifier, and an unmapped one by its path when its name is some mapped
package's qualifier -- otherwise two different `Status` types read alike, which predates this
change. Five breaks were each confirmed to fail
`TestMappedPackagesGetTheirOwnQualifier` or `TestAutoBindComparesTypesUnderTheGeneratedQualifier`:
no alias, no dedupe, `graphql` unreserved, and either half of `goQualifier`.
`TestPathQualifierIsAnUnusedIdentifier` covers the major-version skip and `identFrom`, each
confirmed the same way.

**Groups are registered one by one, like gRPC services, not aggregated in a struct.** The
grouped root used to emit `Resolvers { User user.Resolver; ... }`. A field left unset
compiled, passed `NewSchema` (the zero value is what `ValidateSchema` builds with), and
failed on the first request to reach it. Now the grouped `NewSchema(opts...)` takes each
group's `Bindings(r)`, so a group left out fails the build with `type X has no Object
binding`, and one passed twice fails with `bound more than once`. It also means a large
service has no 800-field struct to fill: each group is one registration, which `Config.Wire`
writes (`examples/backoffice`'s `graph/wire.go`). `Wire` returns one `graphql.SchemaOption`
(`graphql.Options` over the groups), so it is passed beside other options, not appended to. Each Resolver method carries its
field's coordinate and SDL description, as a gRPC service interface carries the `.proto`
comments (`TestGeneratedGroupIsDocumented`).
Groups with no Resolver are registered by
`NewSchema` itself; `ValidateSchema` registers the rest with a nil resolver.
`TestGeneratedTwoGroupsExecutes` and `TestGenerateGroupFuncRegistersPureGroupItself` both
fail if `NewSchema` registers a resolver group by itself.

**Root fields are grouped per field, not with their type.** `Query` is one type, so grouping by
type put every root field in whichever group declared it, even when the SDL spread them over
`extend type Query` in 800 files: all of a large schema's root resolvers in one package. A root
field now goes to the group of the file declaring it (`fieldInGroup`, `eachGroupField`), and
the engine merges the several `graphql.Query(...)` calls back into one root (`Object` merges
by name). velox declares every root field in one shared file, which by-file grouping would
send back to one package, so `Config.RootFieldGroup` can place a field by `ReturnGroup`
instead. `TestRootFieldsAreGroupedByTheirOwnFile` executes one query across three groups, and
it and `TestRootFieldGroupCanFollowTheReturnedType` fail with roots grouped by type again;
the second alone fails with `RootFieldGroup` ignored.
Grouping per field first made generation groups times types -- every group asked every type
about every field, three times, and every import block recomputed the group list -- 1.8 s at
800 groups against 0.3 s flat. `eachGroupField` indexes the fields once and `uniqueGroups` is
memoized (`TestGroupFieldsAndGroupsAreComputedOnce`); with writes made concurrent it is 0.5 s.
A measurement of this once compared five runs against one; time single runs.

**`Config.Scaffold` writes the Resolver methods an implementation lacks, and nothing else.**
Without it every new field meant reading `generated.go` and copying a signature by hand, which
is where gqlgen's stub generation was the better experience. It parses the target package with
`go/parser` only (method names on one type; nothing loaded), appends stubs to
`<group>.resolvers.go`, and opens a new file with `var _ Resolver = (*T)(nil)` so a signature
the SDL changes is a compile error next to the stubs. The signatures come from
`resolverSignatures`, the same function that renders the interface, so the two cannot differ.
It never edits or removes an existing method. A changed signature is the compiler's to report;
a *removed* field's method still compiles, so `reportStale` names every exported method the
Resolver lacks as a note (`TestScaffoldNamesMethodsTheResolverNoLongerHas`, which fails with
either the exported filter or the interface check removed -- the first version's `HasPrefix`
assertion passed with the filter gone). The
first version imported the group package unconditionally and did not compile when the type
was declared elsewhere and no stub took args -- `TestScaffoldKeepsWhatExists` builds that case.
Four breaks (ignore existing methods, overwrite instead of append, not called, no group check)
each fail a `TestScaffold*` test.

**Stubs appended to an existing file take that file's import names** (`addImports`): a path
it already imports under another name is not imported again, and a name it gives another
package -- a `user` service beside the user group's models -- gives way to `user2`
(`TestScaffoldStubsUseTheImportsTheFileAlreadyHas`, compiled). **`checkScaffoldTargets`
matches targets to output directories through one index** (`outputPackages`): asking per
target whether each output file's directory was the target's tripled a no-op regenerate at 300
groups, and `TestScaffoldTargetsAreMatchedToOutputInOnePass` counts the probes.

**Scaffold reads each target directory once per run** (`indexPackage`, kept in a map for the
run). It used to parse the whole target package once per group, which cost nothing while each
package held ten resolvers and was quadratic once one package held them all: a 300-entity
schema scaffolded into one `graph/resolver` took 41 s to generate against 1.6 s spread over
thirty packages. `TestScaffoldParsesEachFileOnce` counts parses (961 for a 31-file package
with the cache removed). The index is updated with what each group writes (`pkgIndex.add`),
because two groups can share one type and the second must see the type the first declared;
`TestScaffoldTwoGroupsIntoOneType` fails with `Resolver redeclared` without it.

**gqlc refuses three things it used to do silently** (`filesafety_test.go`). Two sources with
one copy name: the SDL copies are embedded by glob from one directory and keyed by name, so a
`schema.graphql` per feature folder left one copy for both, the output compiled, and the
schema failed at start-up on the dropped file's types. A Go file at a path it generates that
does not carry its header: prune always read the header before deleting, writing went straight
over the file (`readExisting`, checked for every file before any is written). And an SDL file
in `Output/schema` that gqlc did not write, wherever the sources are read from
(`foreignSchemaFiles`); it is refused rather than kept because the root embeds the directory
whole.

**A copy is `<stem>.graphql`, and which copies are gqlc's is written down.** A source kept its
own extension, and the root embeds `schema/*.graphql`: gqlgen's `.graphqls` did not compile
(`no matching files found`), and mixed with `.graphql` it compiled with those files' types
missing (`copyName`, `TestSchemaSourcesOfAnyExtensionAreEmbedded`, which builds the schema for
all three mixes). Copy names are compared without letter case on every platform: on macOS
`a/User.graphql` and `b/user.graphql` were one file written twice at once, holding parts of
both. A copy carries no header, so prune went by location and deleted a hand-written
`graph/schema/legacy.graphql` whenever the sources were elsewhere. `schema.go` now lists the
copies in the comment on `sdl` (`emitEmbed`), the next run reads it back (`recordedCopies`),
and `schemaLeftovers` splits what a run did not write into *stale* (listed: deleted) and
*foreign* (not listed: an error naming it, before anything is written, from a check too).
Output with no list -- from before this -- has nothing known to be gqlc's, so a copy whose
source went away across the upgrade is refused once. **A test that plants a stale copy by
hand is planting a foreign file**: use `emptySDL`, a source that declares nothing, generate,
and remove it.

**`**` in a schema glob is `sourceFilesMatching`, not `filepath.Glob`**, which reads `**` as
`*` -- one level, silently, for the pattern the workflow guide itself gives. It skips dot
directories and `Output/schema` (or `**/*.graphql` from the root reads gqlc's own copies as
second sources on the second run), drops directories a pattern matches, and a file two globs
name is one source.

**More that compiled wrong or not at all, each refused or fixed at generate time**
(`review_edges_test.go`, `structfields_test.go`): a group named after a Go keyword, `main`, or a
name the generated code imports under (`graphql`, `context`, `embed`) gets a `grp` suffix -- and
so does one named after anything predeclared or anything the generated code declares where a
group's packages are in scope (`reservedGroup`): `error.graphql` made `error` a package in
every file whose Resolver returns one, and `r`/`v` are the bindings' own parameters, which
`usedQualifiers` also read as uses of a package. Both sets are listed, not asked of `go/types`:
asked, `delete.graphql` and `min.graphql` were renamed though nothing generated writes those
names, and a gqlc built by a newer Go renamed more. Predeclared types and constants are all
reserved, built-in functions only where an emitter calls one (`append`).
`TestEveryNameGeneratedCodeDeclaresIsReserved` parses real output and fails on a declared name
or a called built-in the lists lack, and `TestPredeclaredNamesCoverWhatGeneratedCodeWrites`
holds them to the universe; mapped-package qualifiers go through the
same sets (`reservedQualifier`). An
enum constant with the name of a type in the same model package is an error naming both; a
`TagDirective` for `json` replaces the `JSONTags` tag instead of following it, since reflect
answers a repeated key with the first; a control character in a tag key or value, and a
non-string value, are refused with the field's coordinate; a `FieldNames` key that names nothing
in the schema is refused, in sorted order; AutoBind leaves out a name two embedded structs
promote from one depth, which Go rejects as ambiguous; `Output` may be absolute; and `gqlc -h`
exits 0 while a stray positional argument is an error. A scalar or enum nested in more than two
lists, or an input object in more than one, is refused with its coordinate: the engine has no
binding for the position, so the output compiled and `NewSchema` then failed. A `Package` that
does not end in a Go package name and a `Models` entry that is not a type expression are refused
by name instead of as a formatter error over a file that was never written. An entry is split
at its *last* dot (`splitModelExpr`): at the first after the last slash,
`gopkg.in/guregu/null.v4.String` was that formatter error, and `map[string]encoding/json.RawMessage`
was accepted and imported `"map[string]encoding/json"` (`modelExprOK`). **A list element is
never `Omittable`** (`goType`): with `NullableInputOmittable`, `tags: [String]` was
`[]graphql.Omittable[*string]`, which compiled and which `NewSchema` refused
(`TestOmittableIsNeverAListElement` builds the schema with `InputListPointers` on and off). **The
list itself is wrapped, and a type that is nil by itself is not pointed at**: a nullable list is
`Omittable[[]T]`, and a scalar mapped to `map[string]any`, `any` or a slice is
`Omittable[map[string]any]`, not `Omittable[*map[string]any]`. gqlc left the first a bare slice,
which cannot tell a list left out from one sent as null, and pointed at the second; the real
consumer restored both over 699 fields with a regular expression run on the generated models
after every generate, which also meant `-check` could never pass there. Plain gqlc output now
matches its post-processed models byte for byte. AutoBind does not
offer a field tagged `json:"-"` -- ent writes that on every `Sensitive()` column, and it was
bound by its Go name -- and matches a json tag in key order, where ranging the map picked a
different one of two fields sharing a tag from one generate to the next.

**`Config.Wire` writes `wire.go`: `Wire(d)`, every group's bindings over the Resolver its
constructor builds from one dependencies value.** Something has to construct each group's
implementation and hand the list to `NewSchema`. By hand that is a line per group to keep in
step with the schema; through uber/fx it is reflection at start-up -- about 50 µs a provider
measured, 15 ms at 300 single-provider groups and 41 ms at 800 -- and a group left out is found
when the process starts. gqlc knows every group and, from `Scaffold`, where its implementation
is, so it writes the list: a group whose constructor is missing or takes something else does
not compile, and nothing is resolved at run time. Requests cost the same either way (19.3 µs,
139 allocations, p=0.811, on the example now called `backoffice`): a container is not on the
request path. Every group with a Resolver needs a scaffold target, or generation fails naming it.

**What a constructor takes is what its package imports, and the first version got that wrong.**
`NewHandler(d Deps)` in every group makes every group's package import `Deps`, which names
every service: the fan-in a per-entity layout exists to avoid, reintroduced by the wiring. It
was shipped that way and found only because the owner asked about build time. Measured on a
synthetic 300-entity service (a service package per entity, no ORM; Go 1.27, 14 cores; package
counts and CPU are the reliable figures, wall time moved ±50% between runs):

| | fx registers handlers | `NewHandler(d Deps)` | `NewHandler(d.Field)` |
|---|---|---|---|
| a method added to one service | 6 packages, 6 s CPU | **305 packages, 70 s CPU, 7.0 s** | 6 packages, 4 s CPU |
| a service added | -- | **304 packages, 70 s CPU** | 4 packages, 4 s CPU |
| cold build | 72.5 s CPU, 560 MB peak RSS | 89.2 s, 625 MB | 76.7 s, 551 MB |
| binary | 23.2 MB | 25.0 MB | 22.5 MB |
| start-up, to a built schema | 65.8 ms | 31.7 ms | 31.8 ms |
| heap retained after start | 9.4 MB, 336k mallocs | 6.2 MB, 199k | 6.1 MB, 199k |

So `wireArg` hands a group the field of `Deps` named after it (`foldName`: case and punctuation
aside), and the scaffolded constructor takes that field's type, requalified for the file it is
written into (`depsField.placed`: a package the dependencies file imports keeps its name there
unless the stub file has it taken, and a type declared beside the struct gains the dependencies
package's qualifier). `Deps` is found by parsing its directory with `go/parser`
(`readWire`), like the scaffold targets; nothing is loaded. The whole value goes to a group with
no such field, to an unexported field's group, and to a type implementing several groups, whose
one constructor cannot take a field for each -- that rule is in `wireArg` and is visible only in
the *scaffolded constructor*, since `Wire` emits the shared variable either way, so its test
asserts the constructor (`TestWireHandsOverTheWholeValueWhereNoFieldFits`; the first version of
it passed with the rule broken). A new group given the whole value while others have fields is
reported once, at the run that scaffolds it. The lookup-side `foldName` is redundant today,
because `sanitizeGroup` already strips a group's name to letters and digits; no test can fail
on it.

**A review that ran the generator on its own inputs found ten defects in the first version of
that, nine reproduced, four of them output that did not compile.** What it changed:

- **A constructor that exists decides** (`constructorParam`, `namesType`). Going by the struct
  alone broke every constructor written to take the whole value the moment a like-named field
  appeared -- in `wire.go`, a DO NOT EDIT file -- and gave a group needing more than its field
  no way to ask. The field rule is for constructors gqlc scaffolds.
- **The type written must be the field's type exactly**, since `Wire` passes one where the
  constructor takes the other, so `placed` refuses instead of approximating: an inline struct
  (`types.ExprString` drops tags, and an unexported member belongs to the package it is
  written in), an inline interface with methods, an unexported type, a bare name in a file
  with a dot-import. The check runs per target (`wireArg`), because an unexported type is
  fine when the implementation is in the dependencies package.
- **The struct is read from the file a build uses**: top-level declarations only (a type of
  the same name inside a function had won), not a file `excludedEverywhere`, and no fields at
  all when two files declare it, since those are build-constraint alternatives.
- **An unaliased import is known by its package clause** (`packageName`), read with
  `PackageClauseOnly`; guessed from the directory it resolved a type to the wrong package when
  two imports had each other's names. `dirOf` refuses a directory outside the module root.
- **Import qualifiers avoid every top-level name of the target package** (`pkgIndex.names`),
  variables and constants included; a resolver package's own `var log` met a field of type
  `*log.Logger`.
- **Notes fire where someone can act**: at the run that scaffolds a constructor, for that
  group, when its field could not be handed over or when other groups have fields and it has
  none. Not for a type serving several groups, not when the struct has fields but none is a
  group's, and never on later runs.

Eleven breaks, one per rule, each failed a test in `wire_test.go`; one reverse edit failed
because its text was not unique in the file, which is the reason to check for leftover markers
and not only for a green suite.

**A third review, of that rewrite, found the constructor rule itself too loose.** `namesType`
took any parameter whose type *ended* in the dependencies type's name for the whole value, and
a service that calls its own dependencies `Deps` is an ordinary thing: gqlc scaffolded
`NewHandler(dep user2.Deps)`, wired `d.User`, and on the next run -- same input -- read its own
constructor as taking everything and wired `d`. Now `constructor.takesType` resolves the qualifier
through the declaring file's imports. With it:

- An existing constructor that does not take the dependencies type is passed the group's
  field **whether or not `placed` could write that field's type**: nothing is being written,
  so an unexported type or an inline interface is the author's business. `placed` is consulted
  only for a constructor gqlc scaffolds.
- A constructor taking `*Deps` is passed `&d`. `var NewHandler = func(...)` is a constructor
  (`existingConstructor`, and `pkgIndex.names` on the scaffold side, which had reported it
  missing). Files are read in name order, where ranging a map chose between two build-tagged
  definitions differently from run to run.
- Refused at generation, since nothing generated could compile: a generic dependencies type,
  and two types in one package whose names differ only in the first letter's case, which one
  `NewHandler` would have to build both of.
- A field whose type is in an `internal` package the group's package may not import stays in
  the whole value (`mayImport`).

Seven more breaks, each failing a test. The two things that review left open are closed too.
**A directory spelled two ways across the scaffold targets** (`internal/Resolver`,
`internal/resolver`) was one type to the scaffold and two imports to `wire.go`, and Go will not
import two paths differing only in letter case into one package -- on any platform. `wireDir`
names it by the first spelling, in group-name order, where the filesystem says both are one
directory, and refuses it where they are two or where neither exists yet to ask: guessing there
writes a file that compiles on a Mac and not on Linux. **A constructor that exists only in the
package's own `_test.go` file** was scaffolded a second time, which `go build` accepted and
`go vet` did not; `pkgIndex.inTests` (read only when `Wire` is on) stops the write and the note
names the file. Three more breaks, each failing its test; the first of the two directory tests
takes the other branch on a case-sensitive filesystem, so it runs on both.

**A fourth review found two of those fixes had regressed what they replaced.** Resolving the
dependencies type through imports recognised `deps.Deps` and nothing else, so a constructor
taking the whole value through a dot-import, through `type Deps = deps.Deps` declared in the
package, or from a file whose guess at the package's name was thrown by a `//go:build
generate` `package main` beside it, was passed a field -- where the cruder rule it replaced had
compiled. `constructor.names` now follows dot-imports and the package's own aliases, and
`packageName` takes `main` only when no file says otherwise. For a qualifier no import is
known by, it falls back to "the dependencies package is imported with no name": that covers a
package outside the module, whose name cannot be read, and **has no test**, since a fixture
needs a second module; it also makes the `main` rule redundant for that one input, so breaking
either alone stays green.

The same review, on the rest: `var NewX func(...)` with its value assigned elsewhere is a
constructor; a generic declaration beside a plain one is an alternative under a build
constraint and not a reason to refuse; a test file is read like any other (not when no build
includes it, and variables too). And `wireDir` had two holes. It compared targets only with
each other, so `graph/User` against the group package `graph/user` was found on the second
run, once the directory existed; the packages `wire.go` imports anyway are seeded first now.
And it kept the first spelling in group-name order, which need not be the directory's:
`onDisk` reads the name from the directory listing, the only place a case-insensitive
filesystem says it. Eight more breaks, each failing a test.

**`Wire.Pass` is the way out, and the reason to stop chasing the tail.** Four reviews found
10, 10, 15 and 13 items, most of them here: what a constructor is given is read from source
without type information, and every unusual spelling of "takes everything" is another case.
The defect that mattered was never a wrong reading. It was that a wrong reading lands in
`wire.go`, which nobody may edit, leaving the author to rearrange their own code around the
generator. `pass: {group: d | &d | d.Field | &d.Field}` in `gqlc.yaml` says it outright
(`wirePass`): the value is the expression `wire.go` writes, so there is no vocabulary, and a
field need not be named after its group. An entry is believed over the constructor and over
`placed`; a constructor gqlc scaffolds is written to take exactly it. What cannot be meant is
refused at generation -- a group that is not one, a field the struct lacks or that `wire.go`
cannot read, two different things for one shared type, and a field whose type cannot be written
when the constructor is still gqlc's to write -- and refused *before* `wire.go` is written,
which the first version of the last check was not (it sat in the scaffold, which runs after).
Ten breaks, each failing a test. A group not listed is decided exactly as before, so the
inference is still the default and still has its tail; a miss there now costs one line of
configuration.

**A review of `Pass` found it closed in exactly the places it was for.** `readWire` recorded
named fields only, so `d.Accounts` promoted from an embedded struct, and an embedded
`*post.Service` itself, were refused as "no field" -- when inference had passed `d` and the
entry was the only way to say otherwise. An embedded field is recorded under its type's name
now, and a field not found in a struct that embeds anything is let through for the compiler to
judge. `var NewHandler = build` was a constructor to the scaffold (`idx.names`) and not to
`existingConstructor`, which only read function literals, so the entry was refused as needing a
constructor gqlc could not write; any top-level `NewX` is one that exists. A type serving N
groups needed N identical entries and blamed a group that had none; **one entry under any of
its groups speaks for all** (`targetKey`), and that has to hold for the scaffold as well as for
`wire.go`, since whichever group is scaffolded first writes the constructor. `d._` was accepted
(`token.IsIdentifier("_")` is true) and did not compile. An empty entry is what YAML makes of an
unquoted `&d`, an anchor, and the message says to quote it.

It also found seven behaviours no test failed on, by mutating a copy of the tree: the exact-name
override of `twice`, the refusal for an unreadable struct with a constructor still to write, the
`structRead` gate, the same-package allowance for an unexported field, `TrimSpace`, the note
suppressed for a listed group, and the two orderings in error text. Each has a test now, and
seventeen breaks -- those and the new rules -- each fail one. **"Ten breaks, each failing a
test" was true and was not the claim it read as**: it said the ten rules tried were guarded,
not that every rule was.

**Wire's inference is frozen (2026-11).** A seventh review weighed seven files and six review
rounds against what they buy and found each round mostly patching syntax-only readings of
"takes everything". Do not add a new reading of a constructor or a struct to the inference. A
case it gets wrong is answered by `wire.pass` or by naming the constructor's parameters after
`Deps` fields, both of which say outright what `wire.go` writes. Bug fixes to the existing
readings are fine, and they still need the old-binary-beside-new comparison described below.

**A constructor's parameters are matched to fields by name** (`wireArgs`, `paramField`). The
one-thing rule fit a project with a service per group and nothing else: on nextapp (558 groups)
182 groups needed nothing, which `NewHandler(d)` made a compile error, and 28 needed two to 229
services, which the whole value gave every service the struct holds -- the rebuild cost in the
table above -- so it wired them with a script of its own. Now none is `NewHandler()`, several
are `NewHandler(d.A, d.B)` by each parameter's `foldName`, and a parameter of the `Deps` type
is `d`/`&d` beside them; no name, `_`, a name no field has or two fields fold to, `...`, and a
name that may be a promoted field are refused before `wire.go` is written, naming target,
parameter and constructor (`TestWireRefusesAParameterItCannotMatch`). **A single parameter's
name now wins over the group's field** -- the one change to a constructor that compiled before:
`NewHandler(post post.Service)` in the user group was `d.User` and is `d.Post`. A name says
which field more surely than the group does, and before this a group whose one service was not
named after it had only `wire.pass` to say so. **Except `dep`** (`scaffoldParam`), which is
what gqlc's own scaffolded constructors call theirs and so says nothing: read as a name, a
`Dep` field in the dependencies made the run after the scaffold wire every such constructor
to `d.Dep` -- same input, different `wire.go`, and it compiled where the types matched
(`TestWireReadsAConstructorItScaffoldedAsItWroteIt` generates twice and checks in between). A name that is no field's falls back exactly as
before (`TestWireReadsAnExistingConstructorExactly`, `TestWirePassesWhatAnExistingConstructorTakes`).

**The fix for `var NewHandler = build` broke "a group not listed is decided as before", and a
sixth review found it by diffing eighteen modules against the parent commit's gqlc.** Recorded
as a constructor that exists with an empty parameter, it sent an unlisted group down the
existing-constructor path, which hands over the group's field without asking whether it can be
placed -- so `Deps{User secret}` with that constructor went from `NewHandler(d)`, which
compiled, to `NewHandler(d.User)`, which did not. It is `constructor.unknown` now: there, so
nothing is scaffolded over it and an entry is not refused for wanting one written; unread, so
inference treats the group as it did when it saw no constructor. A later declaration that does
say what it takes replaces it, in whichever file. **The lesson is the method**: "behaves as
before" is a claim about every input, and the only test of it is the old binary beside the new
one.

The same review ran 74 mutations of a copy; 23 survived, 17 of them real. Most were one
mistake: every error about an entry had been tested on an unshared type, where the group being
decided and the group the entry is under are the same, so `from` and `name` were
interchangeable (`TestWirePassErrorsNameTheGroupTheEntryIsUnder` uses a shared type whose first
group has no entry). The rest: an unexported field was refused only after the struct was known
to be readable, though the name alone decides it; "gqlc cannot read Deps" was said of a struct
that had been read and merely embeds something; the missing-field note was printed about a
struct that had not been read; an embedded `Box[int]` was not named; and a refusal that should
come before `wire.go` is written came after, from a later stage, with the same words -- so the
tests of those refusals assert that the file is absent. Twenty-five breaks, each failing a
test.

**Breaking by hand has a failure mode of its own, met here twice.** A reverse edit whose text
is not unique lands nowhere or on the wrong line; and a break whose replacement *contains* the
original text reverses into a doubled edit (`generic && count == 0 && count == 0`), which
compiled, meant the same, and left every later result in that batch unreliable. The helper
that applies a break now refuses both before touching the file. Scaffolding writes
`NewType(d Deps)` with a new type and nothing where the constructor is there. **For a type that
exists without one it writes nothing and says so in a note**: its fields are the author's, so a
constructor could only panic, which compiles and stops the process at start-up -- the failure
this feature moves to the compiler. The first version wrote that stub. **A type serving several
groups is built once** and the one value handed to each (`resolver2 := resolver.NewResolver(d)`,
named so as not to hide its package); a call per group made an instance per group. Imports are
aliased per path, as model imports are, and the stub file's import of the dependencies package
goes through `depsQualifier`: it reuses the name a file already imports the package under, and
otherwise avoids every name in that file's scope, since a dependencies package called `user`
meets the `user` model package there. The dependencies type may be in the generated package in
the flat layout, where `Wire` names it unqualified; with several groups that is refused, as each
implementation would import the root that imports it. In the flat layout an implementation
outside the generated package is refused for the same reason. **`examples/backoffice` (once
`veloxfx`) is the worked case**: fx builds the services, which may depend on one another, and
fills `service.Services`; `graph.Wire(services)` hands each `Handler` its own service and
nothing in `graph/` is registered with fx. Building the whole app went from 2.46 ms to 1.85 ms
(interleaved n=12, p=0.000, spread ±7-10%; 17.5k allocations to 14.2k). Its guide's
add-an-entity walk-through was rerun on a copy, twice: the type, constructor and stubs are
scaffolded, `Wire` gains its line, and the only registration left by hand is the service's.

**`preset: gqlgen` in gqlc.yaml** is `modelDirective`, `fieldDirective`, `tagDirective`,
`jsonTags`, `inputListPointers` and `structObjectFields` at once; a key written beside it wins,
which is why those three booleans are pointers in `fileConfig`, and the directives are filled in
field by field -- merged whole on the name, `modelDirective: {arg: type}` lost its `arg` and
`fieldDirective: {name: goField}` was left with no argument, which switches it off silently. **`FieldNames` takes a schema
coordinate** -- `User.userId`, `Query.user(byId:)` -- which names one field or argument and
outranks a bare key (`fieldIdent`, `argIdent`). A group named `sdl` or `opts` is renamed like
the other reserved names, since the root package declares each beside its unaliased group
imports; `fed` is renamed only when `Federation` is on, which is the only time the root imports
it -- renaming it always would have moved a package a non-federated schema already had.

**`fields` in gqlc.yaml is `Manifest`'s field bindings, there so that no consumer keeps a
wrapper for them** (`codegen/cmd/gqlc/fields.go`). The one real consumer ran a 270-line copy of gqlc's
config parsing to add a manifest from two files of its own: 63 fields a service gates, which
bound to a struct are read past the gate by every connection, `node(id)` and edge, and a few
Go names gqlc does not derive. An entry that could be read two ways is refused, since on that
list either reading is a silent override; `newManifest` already refuses an unknown type or
field; and `checkForcedResolvers` reads each `generated.go` back, under `-check` too because a
generate writes its files before it can fail them. It matches the `// Method resolves
Type.field.` line `emitResolver` writes and derives no method name of its own, so a change to
that line fails every forced field rather than passing one. The wrapper's output and gqlc's
were diffed on that project: 3 187 files, no difference. **Still open, in `newManifest`:** a
`name` entry on a field of an interface or input object is accepted and binds nothing, and one
on a root field emits a call on `model.Query`, which does not exist.

**`gqlc -check` (`codegen.Check`) is a generate that writes and deletes nothing** and returns
`ErrStale` naming each file it would create, rewrite or delete, relative to `Config.Dir`. It
runs every refusal a generate runs first, so a broken configuration is an error and never
"current"; what it would delete comes from `pruneList`, the listing half of `pruneGenerated`,
so the two cannot disagree. Scaffolding is left out on purpose, apart from its configuration
(`checkScaffold`): it adds to code the author owns, and the compiler reports what is missing.
gqlc exits as `diff` does (`exitCode`): 0 current, 1 stale (`ErrStale`, or `ErrStubs` with
`-stubs`), 2 anything else, so CI can tell "regenerate" from "broken".

**`Generate`, `Check` and `Render` share one pipeline in `generate.go`**: `render` (the schema
and configuration refusals, then `emit`), `plan` (`render` plus every refusal about what is on
disk under Output), then `apply` (write, prune, scaffold, verify). A new refusal about the
schema or configuration goes in `render`, so `Render` refuses it too; one that needs the disk
goes in `plan`. Nothing in `apply` may refuse: every refusal must come before the first write.
`TestRenderRefusesWhatAGenerateRefuses` and `TestRenderIsWhatAGenerateWritesAndWritesNothing`
pin the split.

**The context is honoured until the first write.** Every `packages.Load` gets
`Context: ctx` (`autoBind`, `modelPkgs`, `altEnumPkgs`), `autoBind` checks `ctx.Err()` after
each, and `render` checks once more after `emit`. Nothing checks it in `apply`: a write
abandoned halfway leaves a tree that is no run's. `TestEveryLoadStopsAHungGoCommand` puts a
`go` that sleeps on PATH and drives each of the three loads on its own, because the
`ctx.Err()` check after a load hides whether the load itself was given the context -- with
`Context:` removed every other cancellation test stays green -- and `modelPkgs` and
`altEnumPkgs` swallow a failed load, so returning promptly is all there is to observe. A failed alternate-enum load is a note, not a refusal, and is silent only when the
context was cancelled.

**Codegen tests run in parallel** (`t.Parallel()` first in each top-level test): 65 s
serial became about 20 s, and 25 s under `-race`. Three stay serial, each saying why: one
`Chdir`s, one `Setenv`s a fake `go` onto PATH, and `TestBoundedEachUsesAFixedPool` counts every
goroutine in the process. A new test that reads process-wide state belongs with them. Shared
fixture maps (`goTag`, `lastUpdated`, ...) are read-only; one a test mutates is a race,
which `go -C codegen test -race -count=3 .` is the check for.

**No `graphql.Args[A]()` is emitted** (`emitBindings`): `ResolveArgs`/`FieldArgs`/`SubscribeArgs`
name `A` and `NewSchema` derives the binding (`argsDecoderFor`), which is all the empty call
did. Each was one more generic instantiation per field with arguments. Measured on
`examples/backoffice`'s `order` group (7 of them), linux/amd64 export data: graphql-go code
instantiated 91 779 -> 85 185 bytes (-7.2%); compile CPU of that package 439 -> 410 ms
(-6.6%, p=0.000, n=30 interleaved, user+sys of `compile` via `-toolexec`). The
`TestBindingCodeSize` fixture lost its four and its bound went from 118 KB to 112 KB (106 440
measured). The derived decoder builds its value with `reflect.New` rather than `new(A)`.
**Descriptions are doc comments** on models, fields, inputs, enums and values, and each args
struct carries its coordinate (`writeDoc`, through `commentText`); a comment line splits
gofmt's alignment, so a documented field ends a column block. **Generated enums have
`String()` and `IsValid()`**, receiver `v` because `TestEveryNameGeneratedCodeDeclaresIsReserved`
counts a receiver as a declared name and `v` is reserved already (`e` was not). **A source whose
copy's name before the first dot is a Windows device name is refused in `emit`**: `go:embed`
rejects `con.graphql` on every platform (`TestGenerateRefusesASourceNamedForAWindowsDevice`).

**`FuzzRender`** (`fuzz_test.go`) feeds arbitrary SDL to `Render`: no panic, no
`codegen: format` error (gqlc emitting Go that does not parse from text it copied out of the
SDL) and identical output twice. CI's fuzz job finds it by `go test -list`. A seed exists for
each emitter that copies SDL text into Go; a multi-line field description is the one that
catches a broken doc-comment loop in `emit_group.go`.

**A refusal about a place in the SDL is a `*Diagnostic`** (`diagnostic.go`), built with
`b.diag(pos, coord, ...)`, so its error starts `file:line:col: ` relative to `Config.Dir` and a
tool reads the parts through `Diagnostics(err)`. Converted: name collisions, list depth,
`@goField` arguments and name targets, tag directives. A refusal of a configuration key
(`FieldNames`, `Models`, Wire) has no SDL position and stays a plain error. Do not wrap a
diagnostic in `fmt.Errorf("codegen: %w")`: the message carries its own `codegen: ` and the
wrap pushes the position off the front of the line. Two colliding root fields are told the
`FieldNames` entry that fixes them, for the field that is not `Query`'s.

**A review of `-check` ran it and then a generate on nine setups and compared**, and found what
reading had not. Stale SDL copies were named with the output directory twice -- the glob
returns paths under it and the namer joined it again -- in the commonest invocation, a
relative `-config`; every test had used an absolute `t.TempDir()`. A broken scaffold
configuration was reported current, because the check returned before `scaffold`, whose
refusals came first in it. Paths are made absolute before they are named now, a symlink
between `Config.Dir` and `Output` is resolved before giving up on a relative name, and the
deletion report is named under `Output` as written, not as `EvalSymlinks` found it -- macOS
puts `TMPDIR` under `/var`, a link to `/private/var`. A file that differs only in CRLF line
endings is `sameContent` for a generate and a check alike: comparing bytes rewrote, and
reported stale, every generated file in a Windows checkout with `core.autocrlf`. A check that
passes prints nothing, notes included, so that it can stand in a hook. A stale file behind a
byte-order mark is found by prune and by a check too: `hasGeneratedHeader` read exactly the
header's length, so the mark `isGeneratedSource` allows pushed the header out of what was read
(`TestAStaleGeneratedFileBehindAByteOrderMarkIsPruned`). Its mutation run left
nineteen of thirty-five alive; each real one has a test now, among them an exact report whose
three deletions are found in an order that is not the report's -- with two, reversing them
happened to sort them. `gqlc -h` lists every
`gqlc.yaml` key in a line (`TestHelpNamesEveryConfigurationKey` reads `fileConfig`'s tags, so a
key added without a line fails), and `-version` prints the graphql-go version from the binary's
build information -- under `go tool` the version `go.mod` requires and, after `=>`, what a
`replace` points it at (`examples/backoffice` prints `=> ../.. (devel)`). A cached binary built
from the code before the replace was read printed the required version alone, which is how the
first version of this comment came to say a replace is not recorded.

**A change in what answers a field is named, by a generate and a check** (`bindingChanges`).
AutoBind rebinding `Task.createdAt` from a resolver to a newly added `CreatedAt` column changes
the value served, and was visible only as a rewritten `generated.go`. The old answer is read
back from the `generated.go` on disk with `go/parser` (`bindingSources`), so it reads exactly
the shapes `fieldCall` and `manifestFieldCall` write; an emitter shape it does not recognise is
left out, which makes a change unreported rather than misreported, and
`TestBindingSourcesReadsEveryEmittedShape` lists every shape -- add a line there with a new one.
Only a `generated.go` both runs have is compared.

**A stub left as scaffolded is named after every generate, and `CheckOptions.Stubs` (`-check -stubs`)
fails on it** (`scaffoldedStub`). The body must be exactly the one `panic(stubPanic+coord)`
statement: anything the author added makes it theirs. A generate counts what the package held
plus what this run wrote (`pkgIndex.addStubs`), since the index is read before the write; a
check reads `b.checked`, which `checkScaffoldTargets` fills. Only a stub some Resolver asks for
counts, matched by method name (a coordinate outlives a rename): one whose field now binds to Go
is an orphan, and no query reaches its panic. `-stubs` and `-orphans` share `checkedImpls`. `-stubs` is refused without
`-check`, because a generate fails over stubs it has just written.

**A file gqlc stops writing is deleted, and only if it is gqlc's.** `pruneGenerated` removes
every `.go` under `Output` that starts with `generatedHeader` and was not written this run,
then any directory that left empty. Before it, `examples/backoffice` carried four
`graph/model/<group>` packages for types that had since become velox bindings or left the SDL;
they compiled, so nothing reported them. Four limits are the safety of it: no header, no
delete (hand-written, scaffolded, another generator's); a directory the go command ignores
(`testdata`, `vendor`, `.`/`_` names) is not walked, since a golden copy of gqlc output there
is a fixture; a subdirectory is another gqlc root only with *both* a `schema/` directory and a
gqlc-headed `schema.go` (`isGqlcRoot`) -- `schema/` alone skipped a group holding a
hand-written one and left its stale files forever; and `header.go`'s `header` uses the same
constant, so the header written and the header recognised cannot drift. What this run wrote is
recognised **by file identity** (`writtenSet.has`): the same path, or a spelling differing only
in case that `os.SameFile` says is the same file. Both simpler rules were shipped and both were
wrong. An exact compare, on Windows and macOS, walked a file written as
`register/user/generated.go` into an existing `Register/` under the old spelling and deleted
the run's own output (`TestPruneKeepsWhatThisRunWroteWhateverTheCase`, skipped where case
matters; its break must restore exactness on *both* sides of the compare, or the first run
deletes its own uppercase output and the second passes). Folding case instead, argued as "the
safe direction for a delete", kept on Linux a stale `schema/User.graphql` beside the new
`user.graphql`, both embedded, `User` defined twice
(`TestPruneDeletesACaseVariantWhereCaseMatters`, which runs only where case matters -- run it
in `docker run golang:1.27` over a copy of the tree, since a Windows bind mount keeps NTFS's
case rules). Only the filesystem knows which, so it is asked. Headers are read sixteen at a time (`generatedAmong`): at 300
entities in the Handler-per-group layout a regenerate went from 1158 ms to 915 ms median,
interleaved n=12 -- more than disabling prune saved, because the parallel reads warm the
resolver files scaffold then parses: making scaffold's own reads parallel as well measured
969 ms against 995 ms with the samples overlapping, so it was reverted. An entry that vanishes mid-walk is
skipped (`pruneWalker`, driven directly by `TestPruneWalkerSkipsWhatVanished`, since the
symlink version cannot run without privileges on Windows). The header line may end in `\r\n`,
since a checkout with `core.autocrlf` rewrites it and a strict match would silently stop
pruning. `TestStaleGeneratedFilesAreRemoved` fails with the header check, the nested-root
skip, `\r\n` acceptance, empty-directory removal, the ignored-directory skip or
`isGqlcRoot`'s header half broken, and
`TestGroupDirHoldsEveryGroupPackage` with the header check ignored, since the scaffolded
resolvers live inside `Output`.

**`Config.GroupDir` moves group packages to `Output/<GroupDir>/<group>`**, so a project can
lay out generated bindings (`graph/register`), generated models (`graph/model`) and its
resolvers a directory each while every group stays its own package. The file key, the root's
import and the scaffold's import all go through `groupRel`/`groupImport`; three call sites
computing the path separately is how a file and an import of it would disagree. Moving it prunes the old packages; it does not
rewrite imports in code the author wrote, which the compiler reports instead.
`TestGroupDirHoldsEveryGroupPackage` fails with any one of the three sites reverted.

**A group's implementation can be scaffolded into the group's own package**
(`graph/product.Handler`), which is `examples/backoffice`'s layout: one package per entity,
generated code and `Handler` together. Measured at 300 entities against the alternatives
(one `graph/resolver` package, or `graph/resolver/<entity>` beside `graph/register/<entity>`),
it had the fastest edit loop of the layouts with a service layer -- a single resolver package
costs about a second per edit, because any service edit recompiles it. `scaffoldGroup` treats
a target whose directory is the group's (`self`) as that package: signatures unqualified, no
import of itself, `var _ Resolver`. The implementation then shares a namespace with
generated.go, so `pkgIndex.generated` records every top-level name a gqlc-headed file
declares and a clashing target type is refused -- in any package, not only the group's own:
pointing another group's implementation at `graph/user.Resolver` gave a generated interface
methods, which does not compile. `self` is decided by `os.SameFile` when both directories
exist, so `Graph/user` on a case-insensitive filesystem is still the group's own package.
One type can implement several groups, so `reportStale` is given the union of their methods;
judged against one group's, it told the author to delete the other group's live methods on
every run. `TestScaffoldIntoItsOwnGroupPackage` fails with `self` forced false;
`TestScaffoldRefusesAGeneratedNameInItsOwnPackage` with the check removed, limited to `self`,
or on `Bindings` with function names left out of `generated`;
`TestScaffoldOwnPackageInOtherLetterCase` (skipped where case matters) with `samePath` a string
compare; `TestScaffoldTwoGroupsIntoOneType` with `reportStale` judging one group. `GroupDir`'s
reserved names are compared without case for the same filesystems.

The other direction is checked too: a hand-written name in a scaffold target's package that
generated code there also declares (`OrderArgs` in the author's own file) is an error naming
the file, not a redeclaration inside generated.go
(`TestScaffoldNamesAHandWrittenClashWithGeneratedCode`). `impl.R` and `./impl/.R` are one
implementation, and a stale method is reported **once per implementation** after every group
has written its stubs, naming every group it serves
(`TestScaffoldTargetSpellingsAreOneImplementation`,
`TestScaffoldReportsAStaleMethodOncePerType`). `GroupDir` refuses names the go command
ignores -- pruning skips them, so a package left there would never be deleted -- and a path
reaching into another gqlc
run's root, where the two runs would prune each other (`TestGroupDirMayNotReachIntoAnotherRun`).
It also refuses `internal` (nothing outside Output could import the groups) and any element
that is not an import-path element; `C:foo` is caught by `VolumeName` on Windows but is an
ordinary directory on Linux, so only the element check covers both. Scaffold targets are
merged into one implementation after scaffolding, when every target directory exists and
`samePath` can ask the filesystem, bucketed by folded path so three hundred targets are not
stat'd pairwise (`TestScaffoldKeepsTargetsApartWhereCaseMatters` on Linux,
`TestScaffoldTargetSpellingsAreOneImplementation` everywhere). The stale report's union is
built from the method names `scaffoldGroup` already rendered, not a second pass. The per-run
package index (`pkgCache`) is found the same way -- keyed by spelling, `Impl` and `impl` were
two indexes of one directory and a group reading the stale one declared a type twice
(`TestScaffoldOnePackageUnderEverySpelling`, case-insensitive filesystems). `indexPackage`
skips a file no build includes -- a `//go:build` line that needs `ignore` -- whose `package
main` otherwise named a new stub file (`TestScaffoldIgnoresFilesTheBuildLeavesOut`). **It must
not ask the host.** Excluding what `go/build`'s `MatchFile` excludes on the machine running
gqlc hid `handler_linux.go` on Windows, and the Handler declared there was declared again
(`TestScaffoldCountsFilesBuiltElsewhere`, a `plan9` file).

Prune also steps around another module's tree (a `go.mod` below Output, what `output: .`
walks into) and anything unreadable -- it is cleanup after the output is written, and failing
the generate there left scaffolding undone and every later run failing
(`TestPruneLeavesANestedModuleAlone`, `TestPruneWalkerSkipsWhatVanished`). `GroupDir` elements
must also be portable: no trailing dot, device name or `~` (Windows would create `reg` for
`reg.` while the import keeps the dot). The file writes and the header reads share
`boundedEach`, a pool of `ioParallel` workers pulling indices rather than a goroutine per item
parked on a semaphore (`TestBoundedEachUsesAFixedPool`).

The SDL copies are found by `filepath.Glob`, not the walk, and the walk starts from Output's
real path: `WalkDir` follows no link at its root, so merging the two into one walk left a
linked Output or `schema/` pruned of nothing, which a glob and the `//go:embed` reading the
copies both follow (`TestPruneFollowsALinkedOutput`, Linux; `TestPruneFindsSchemaCopiesWhateverTheCase`,
Windows). What prune cannot delete depends on what it is: a stale Go file is dead code that
still compiles, so it is a note and scaffolding goes on (`TestPruneNotesAGoFileItCannotDelete`,
a file held open on Windows); a stale SDL copy is embedded and keeps its types served, so it
fails the generate -- a library caller leaves `Notef` nil and would otherwise never hear of it
(`TestPruneFailsOnAnSDLCopyItCannotDelete`). Before writing, `foreignDir` refuses a group
package directory -- or a `GroupDir` element -- that is a file, another module or another gqlc
run's root, naming it (`TestGroupPackagesStayOutOfForeignDirectories`).

**Two platforms are needed to see all of this.** Five of the tests above run only where case
matters or only where it does not, and one needs symlink privileges Windows withholds; on
this machine run the Linux half with
`docker run --rm -v <repo>:/src:ro golang:1.27` over a `tar` copy of the tree into the
container (a bind mount keeps NTFS's case rules, so every Linux-only test would skip).

One SDL group stays flat in `Output`; two or more become subpackages, each registered by its own `Bindings`, with models split the same way (`model/<group>/`) so a one-group edit
does not invalidate every other group's compiled package — except when two groups' input
objects reference each other, which would be an import cycle and falls back to one shared
`model` package (`modelGroupsAcyclic`). Generated files are strings run through `go/format` (not Jennifer), and
content-equal files are not rewritten (`writeGo`, which the SDL copies and `wire.go` go through
too). That was a sentence with no test for as long as it had been true; it is pinned by
`TestGenerateWritesOnlyWhatChanged`, which fails with the comparison removed. Measured at 300
groups: a regenerate with nothing changed takes 0.38 s, writes no file and recompiles no
package; a field added to one type writes that group's two files and recompiles seven packages
(its models, its service, its group, and the four that assemble everything). Go's build cache
is keyed by content, so it would survive a rewrite; what would not is everything that goes by
timestamp -- a file watcher, an editor's reload, a container layer, rsync. gqlc keeps no cache
of its own: it regenerates in memory on every run, so there is none to go stale.

**A schema can be validated with no resolvers at all, and that is why ten bugs survived.**
Binding validation reads the resolver's *type*, never its behaviour -- `Resolve` captures the
function in a closure that build never calls -- so `NewSchema` accepts a zero value. gqlc
emits `ValidateSchema()` for it in both shapes (`var r Resolver` flat, `g.Bindings(nil)` per group).
Before it existed, answering "is this schema bindable?" on the real schema meant faking all
8 724 resolver methods with a 200-line AST walker, which is why nobody had ever asked: the
question cost a day, so the answer was assumed. It costs 340 ms now and reports the same
zero errors. **Reach for it before believing any claim about a schema**, including your own.

**gqlc reports every custom scalar while generating, because it already knows.** A `models:`
entry chooses a scalar's Go type; it does not register a marshaller, so a *mapped* scalar
needs `graphql.Scalar` exactly as an unmapped one does. Believing otherwise made 21 641 of
the real schema's 33 924 errors a surprise -- `Time` was mapped to `time.Time` and still had
no binding. `reportUnboundScalars` now names all ten with their Go types in one line at
generate time, and for one mapped to `time.Time` the exact call, `graphql.Time("Time")`.
It does not emit that binding itself: a schema that binds `Time` by hand today, as the real
one does, would fail with `bound more than once` on upgrade. The first version of its own test encoded the same misconception, which is
the measure of how easy it is to hold.

**Codegen against a real schema now compiles, and that is not the same as working.** A real
5 503-type ERP schema -- 828 SDL files, an ent-derived ORM, 3 778 `@goModel` and 4 567
`@goField` directives -- generates in about 9 s into 804 packages that `go build` and
`go vet` clean. At `8e78822` the same schema took 4m58s and produced 29 213 compile errors.
Six bugs stood between those two numbers and every one was found by compiling the output
rather than by reading it; they are described above under AutoBind.

**Then `NewSchema` was run on it and reported 33 924 errors in about 400 ms**, which is
11 839 once two of the three causes were fixed. That is the
whole lesson of this file in one result: a clean `go build` over 804 packages looked like
proof and was not, because the generated bindings are valid Go whether or not they match the
SDL, and only `NewSchema` compares the two. Running it needed a stub for every resolver
methods, which is why it had never been run -- `scratchpad/na/stubgen.go` writes a zero-value
`Stub` into every group package by parsing each `Resolver` interface, and `schemacheck.go`
hands them to `NewSchema` together with a binding for each custom scalar. Generate the two
from different scripts and never let one write the other's file: `stubgen` did, and re-running
it silently replaced a working check with a placeholder that would not compile. Reach for that before believing any future "the real schema
works". Do not quote the compile result on its own again.

Eleven passes brought 33 924 down to zero, and **which pass was whose mistake is the part worth
keeping**:

| | errors | whose |
|---|---:|---|
| first run | 33 924 | -- |
| bind the eight custom scalars | 12 283 | **the harness**: `models:` maps a Go type, it does not register a `graphql.Scalar` |
| `Input[T]` honours `json:"-"` | 11 839 | the engine |
| `unbindableTypes` closes over containers | 11 395 | codegen |
| a method's parameter types are checked | -- | codegen; it removed the last *compile* error, not a build error |
| `ZeroForNullInputs` | 360 | a design decision, not a defect: see `ZeroForNull` in schema-build.md |
| `goIdent` exports a leading underscore | 18 | codegen |
| args structs pin the SDL name | 16 | codegen; only reachable once `goIdent` was fixed |
| an abstract type drops the pointer | 14 | codegen |
| a tag that names nothing in the schema falls back to the Go field name | 8 | the engine |
| a second Go type for one SDL enum is discovered | **0** | codegen |

**The last six were invisible to the compiler.** Every one produced Go that built cleanly
over 804 packages and a schema that could not be constructed. Four of them were found only
because a claim of "all that remains is the consumer's" was checked rather than trusted --
the first such claim was wrong by 342 errors, and the last by all eight that were left.

**Zero remain.** The schema builds with nothing hand-written but the ten `graphql.Scalar`
bindings its custom scalars need, which are the author's business by design -- a `models:`
entry chooses a Go type and says nothing about how it marshals.

The last eight were one kind: **two Go types for one SDL enum.** `@goModel` binds
`AssetDepreciationMethod` to `velox/asset.DepreciationMethod`, while the filter struct the
same ORM generates carries `velox/assetdepreciation.Method` for the same column;
`BudgetPeriodType` is the same. Both Go types exist, both carry the same values, and the
registry is keyed on `(name, reflect.Type)` -- so both bindings can live at once, and reading
this as the consumer's inconsistency was reading a supported case as a defect.
`altEnumTypes` now finds the second type through the bound input struct, `modelPkgs` loads
the package it lives in (no `AutoBind` pattern and no directive names it), and the binding is
emitted only when the type's constants cover **every** SDL value. A partial map would bind
some values and leave the rest unrepresentable at that position, which is a wrong answer at
run time where the unbound type is a refused build; what cannot be bound is reported instead,
naming the enum and the Go type so the author can write the map.

Only input objects are searched. An object field of the unbound type falls to a resolver,
which the author writes and can convert in; an input field has nowhere to put that conversion.

The six before them were the engine's, and reading them as the consumer's was the third time a
claim of "all that remains is theirs" was wrong. `AccessPolicyAssertion` carries
`RoleID int64 \`json:"role_id"\`` under an SDL that says `roleId`, which is an ORM naming its
own wire format rather than a mistake, and **the author could not fix it from outside**:
`Input` refuses a second binding for one type name. `autoInputFields` now falls back to the
Go field name for a tag that names nothing in the schema; see `schema-build.md`.

Two thirds of the first number was the harness, which is this file's recurring lesson under
another name: measure the thing, not your setup for measuring it.
