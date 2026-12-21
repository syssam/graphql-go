# Building a GraphQL service: an ORM, a service layer and generated wiring

This guide walks through `examples/backoffice` the way the gRPC basics tutorial
walks through a route guide: define the service, generate the code, implement
it, wire it, run it, and then do the loop you will do every day -- add an
entity. Every output below is what the commands printed.

The service is a small shop: seven entities -- Category, Product, Customer,
Order, OrderItem, Warehouse, Stock -- each one package in each layer:

| Path | What | Written by |
|---|---|---|
| `graph/<entity>/generated.go` | bindings, argument structs, the `Resolver` interface | gqlc |
| `graph/<entity>/<entity>.resolvers.go` | the `Handler` implementing it, each method a thin hand-off | you, from gqlc's stubs |
| `graph/model/<entity>` | types the SDL declares and Go does not have | gqlc |
| `internal/service/<entity>` | the rules: an order's states, a stock count, who may change what | you |

An edit to one entity recompiles that entity's packages and not the rest.
Models sit apart from their entity because models of different entities
refer to each other, and a package each would import in a circle.

If you know gRPC, the mapping is close to one to one:

| gRPC | here |
|---|---|
| `.proto` messages and services | velox schema in `schema/`, plus `sdl/*.graphql` |
| `protoc` + `protoc-gen-go-grpc` | `go generate`: velox-gen, then `go tool gqlc` |
| `XServer` interface | each entity's `Resolver` interface, `graph/<entity>/generated.go` |
| the handler implementing it | `graph/<entity>.Handler`, handing each call to `internal/service/<entity>` |
| `RegisterXServer(s, impl)` | nothing to write: gqlc generates `graph.Wire`, which constructs every `Handler` |
| `status.Errorf(codes.NotFound, ...)` | `apperr.New(apperr.NotFound, ...)`, `internal/apperr` |

## Prerequisites

Go 1.27. Nothing else: the database is SQLite in memory, and velox, fx and
Echo come through `go.mod`. The example is its own module, so they never
become the library's dependencies.

    cd examples/backoffice

## 1. Define the service

**The data model is velox schema**, one Go type per entity. This is the only
source of the ORM, the tables and the GraphQL types:

```go
// schema/catalog.go
type Product struct{ velox.Schema }

func (Product) Fields() []velox.Field {
	return []velox.Field{
		field.Int64("category_id").Annotations(fkOnly),
		field.String("sku").NotEmpty().Unique().Annotations(graphql.WhereOps()),
		field.String("name").NotEmpty().
			Annotations(graphql.OrderField("NAME"), graphql.WhereOps()),
		field.Int64("price_cents").NonNegative().
			Annotations(graphql.OrderField("PRICE"), graphql.WhereOps()),
	}
}

func (Product) Edges() []velox.Edge {
	return []velox.Edge{
		edge.From("category", Category.Type).Ref("products").Unique().Required().
			Field("category_id").Annotations(graphql.WhereEdge()),
		edge.To("stocks", Stock.Type).Annotations(noInputs, requiresScopes("inventory:read")),
		edge.To("order_items", OrderItem.Type).Annotations(noInputs),
	}
}

func (Product) Indexes() []velox.Index {
	return []velox.Index{index.Fields("category_id")}
}

func (Product) Annotations() []velox.Annotation {
	return []velox.Annotation{graphql.QueryField(), graphql.RelayConnection(), editable}
}
```

`schema/authz.go` names the annotations used more than once: `editable` is
`graphql.Mutations(graphql.MutationCreate, graphql.MutationUpdate)`,
`noInputs` keeps an edge out of both inputs, `fkOnly` keeps a foreign key out
of the GraphQL type, where its edge stands for it, and `requiresScopes` puts
graphql-go's `@requiresScopes` on a field. Three decisions in there are about
the API, not the data:

- **Which writes to expose.** velox-graphql would write a create and an
  update input for every entity, writing any column. Where a row carries a
  rule -- an order's status, an item's price, a stock count -- the entity
  gets none, and its changes are operations written by hand (below).
- **`noInputs` on to-many edges.** Without it the create and update inputs
  carry `stockIDs`, `addStockIDs`, ... and a client can move rows between
  parents by id.
- **Filtering is opt-in per column.** A column is in `ProductWhereInput` only
  with `graphql.WhereOps()`, and an edge only with `graphql.WhereEdge()`.

Every foreign key gets an index: velox-gen's migration review names each one
that lacks it, since the edge, its batched reads and a delete of the parent
all look rows up by it.

**What velox does not generate is SDL in `sdl/`**, one file per entity:
lookups by id, deletes, domain operations, a federation `@key`. Plus
`sdl/schema.graphql`, which declares the create and update mutations whose
inputs velox wrote, and the subgraph's federation `@link`.

```graphql
# sdl/order.graphql
extend type Mutation {
  placeOrder(input: PlaceOrderInput!): Order!
  payOrder(id: ID!): Order!
  shipOrder(id: ID!): Order!
  cancelOrder(id: ID!): Order!
  deleteOrder(id: ID!): ID!
}

extend type Order @key(fields: "id")
```

A computed field is declared with the entity and answered by a resolver:

```go
// schema/sales.go, in Order's Annotations
graphql.Resolvers(
	graphql.Map("totalCents", "Int!").
		WithComment("Sum of quantity times unit price over the items."),
),
```

**How the two become Go is `gqlc.yaml`.** The keys an ORM-backed service
needs:

```yaml
schema: [veloxgen/*.graphql, sdl/*.graphql]
models:
  Time: time.Time
  ID: int64                       # velox keys rows by int64
modelDirective: { name: goModel, arg: model }
fieldDirective: { name: goField, forceResolverArg: forceResolver }
autoBind: [./veloxgen]            # bind SDL types to velox's own entity types
groups:
  trimPrefix: velox_              # velox_product.graphql is the product group
  rename: { velox: root, schema: root }
rootFields: returnType            # createProduct goes to the product group
zeroForNullInputs: true           # velox's xIsNil and clearX are Go bools
inputListPointers: true           # []*XWhereInput, as velox's methods take them
inlineAccessors: true             # to-one edges answer from the batch: no goroutine each
scaffold:                         # which type implements each group
  product: graph/product.Handler  # in the group's own package
  # ...
```

`codegen/cmd/gqlc/README.md` says what each key does.

## 2. Generate the code

    go generate

It runs `velox-gen` with the velox-graphql plugin, then `go tool gqlc
-config gqlc.yaml`, then checks the migrations are current, in about five
seconds. What comes out:

| Path | What | Edit it? |
|---|---|---|
| `veloxgen/` | the ORM: entities, column handles, edge methods, and one `velox_<entity>.graphql` each | no |
| `graph/<entity>/generated.go` | the entity's `Resolver` interface, argument structs and `Bindings` | no |
| `graph/<entity>/<entity>.resolvers.go` | stubs for methods the `Handler` lacks, in the same package | yes -- yours from then on |
| `graph/model/<entity>/models.go` | types gqlc had to write, such as `PlaceOrderInput`; only order has any | no |
| `graph/schema.go` | `NewSchema(entities, opts...)` over the embedded SDL | no |
| `graph/wire.go` | `Wire(services)`: every entity's `Handler` constructed, and their bindings | no |

The tables are not generated on each run. After a change to `schema/`, write
the migration that brings each dialect's directory to it, and review it:

    go tool velox-gen migrate diff -dir migrations/sqlite -dialect sqlite -name <what> ./schema
    go tool velox-gen migrate diff -dir migrations/postgres -dialect postgres -name <what> ./schema

Until you do, `go generate` fails, naming what the schema changed.

A package gqlc stops writing is deleted on the next run, so a type that
moves to a velox binding does not leave its old model behind.

A group's interface holds only what nothing else answers. For product:

```go
type Resolver interface {
	CreateProduct(ctx context.Context, args CreateProductArgs) (*veloxgen.Product, error)
	UpdateProduct(ctx context.Context, args UpdateProductArgs) (*veloxgen.Product, error)
	DeleteProduct(ctx context.Context, args DeleteProductArgs) (int64, error)
	Products(ctx context.Context, args ProductsArgs) (*veloxgen.ProductConnection, error)
	Product(ctx context.Context, args ProductArgs) (*veloxgen.Product, error)
}
```

Everything else is bound for you: columns to struct fields, `id` to velox's
`ID int64`, and edges -- including `Category.products`, a paged, filtered,
ordered connection -- to velox's generated edge methods, whose arguments
(`*veloxgen.ProductOrder`, `*veloxgen.ProductWhereInput`,
`*veloxgql.Cursor`) are velox's own types.

## 3. Implement: a service, and a resolver in front of it

**The rules are a service**, one package per entity in `internal/service`,
holding the `*velox.DB` and taking and returning velox's types, never
GraphQL's argument structs:

```go
// internal/service/product/product.go
var products = veloxgen.Products // the column and edge handles

func (s *Service) Page(ctx context.Context, p PageArgs) (*veloxgen.ProductConnection, error) {
	return s.db.Query[veloxgen.Product]().Paginate(ctx, p.After, p.First, p.Before, p.Last,
		veloxgen.WithProductOrder(p.OrderBy), veloxgen.WithProductFilter(p.Where))
}

func (s *Service) Get(ctx context.Context, id int64) (*veloxgen.Product, error) {
	// an id naming nothing is null
	return store.OrNil(s.db.Query[veloxgen.Product]().Where(products.ID.EQ(id)).One(ctx))
}
```

`internal/store` holds what every service does the same way: `OrNil`, a
capped `List` (velox refuses a read with no `Limit`), and `Create` and
`Update` from velox-graphql's inputs.

**The entity's `Handler` hands each field to it**, beside the generated code
in the same package, and is the only place GraphQL's argument structs are
read:

```go
// graph/product/product.resolvers.go
func (r *Handler) Products(ctx context.Context, args ProductsArgs) (*veloxgen.ProductConnection, error) {
	return r.svc.Page(ctx, productsvc.PageArgs(args))
}

func (r *Handler) Product(ctx context.Context, args ProductArgs) (*veloxgen.Product, error) {
	return r.svc.Get(ctx, args.ID)
}
```

`PageArgs(args)` is a conversion, not a copy: the service declares the same
fields in the same order, and Go converts between struct types that differ
only in tags. Where the shapes differ -- `placeOrder`'s input -- the
`Handler` builds the service's type in four lines.

Three habits, each because of something velox does:

- **Hand velox the rows a list resolver returns.** velox reads an edge for
  every row of a batch in one statement, and a page's rows are a batch by
  themselves; rows from a service's own query are not, so the `Handler`
  passes them through `store.Batch` (velox's `veloxgql.Batch`). Each selected
  edge is then one query for every row, only selected columns are read, and
  there is no `COUNT(*)` unless `totalCount` is asked for.
  `orders { edges { node { customer items { product } } } }` over three
  orders of two items is four queries; one edge at a time it would be
  thirteen.
- **Batch a computed field yourself.** velox batches an edge only when the
  edge's own field reads it, so `Order.totalCents` calling `o.Items(ctx)`
  would read each order's items alone. It asks graphql-go's `loader` instead,
  and every total one wave asks for is one `GROUP BY` -- whatever the client
  selected beside it.
- **Take a count with a condition**, never a read-then-write:
  `quantity = quantity - n WHERE quantity >= n` (`stock.Take`). Twenty
  concurrent orders for five units place exactly five; velox's
  `NonNegative()` does not check an addition. The database does (Stock's
  `sqlschema.Checks` puts a `CHECK (quantity >= 0)` on the table), so
  without the condition the orders past the fifth fail with
  `FAILED_PRECONDITION` rather than succeed -- the condition is still what
  turns them into a clean "not enough in stock".

**Errors carry a code**, the way gRPC errors carry a status, and every code
is one constant in `internal/apperr`, as gRPC's are in `codes`. A service's
rule raises its own:

```go
return apperr.New(apperr.FailedPrecondition, "order %d is %s, and this needs %v", id, o.Status, want)
```

and `errors.go` maps what velox raises onto the same codes -- a constraint
by the kind velox reads from the driver's code, never by message text -- and
masks the rest:

| `extensions.code` | when |
|---|---|
| `NOT_FOUND` | the id named no row |
| `BAD_USER_INPUT` | a field rule velox enforces, or an operation's own input check |
| `CONFLICT` | a unique column already holds the value |
| `FAILED_PRECONDITION` | a row still referenced, a CHECK refused, an order in the wrong status, not enough stock |
| `UNAUTHENTICATED` | nobody is signed in and this needs someone |
| `FORBIDDEN` | the viewer is signed in and may not do this |
| `INTERNAL_SERVER_ERROR` | anything else; the message is fixed and the real error is logged |
| `GRAPHQL_VALIDATION_FAILED` | the engine's own: the request itself is invalid |

## 4. Wire and serve

Two layers are assembled two ways, on purpose.

**The services are fx's.** A service may depend on the `*velox.DB` and on
other services, and fx works out the order:

```go
// internal/service/service.go
var Module = fx.Module("service", fx.Provide(category.New, product.New /* ... */))

// Services is every service, filled in by fx.
type Services struct {
	fx.In
	Category *category.Service
	Product  *product.Service
	// ...
}
```

**The GraphQL layer is generated.** Nothing in `graph/` is registered with
fx. `gqlc.yaml` names the type the handlers are built from,

```yaml
wire:
  deps: github.com/syssam/graphql-go/examples/backoffice/internal/service.Services
```

and gqlc writes `graph/wire.go` from the `scaffold` list above it:

```go
func Wire(d service.Services) graphql.SchemaOption {
	return graphql.Options(
		category.Bindings(category.NewHandler(d.Category)),
		customer.Bindings(customer.NewHandler(d.Customer)),
		// ... one line per entity
	)
}
```

Each entity is handed the field of `Services` named after it, so `Wire` reads

```go
		product.Bindings(product.NewHandler(d.Product)),
```

and each `NewHandler` takes its own service and nothing else. `NewSchema` is
one call:

```go
// graph/product/product.resolvers.go
func NewHandler(svc *productsvc.Service) *Handler { return &Handler{svc: svc} }

// server.go
func NewSchema(s service.Services) (*graphql.Schema, error) {
	return graph.NewSchema(s.Entities(), graph.Wire(s), scalars)
}
```

A Handler of the wrong type for its entity, or an entity with no
`NewHandler`, does not compile; an entity with no `scaffold` line fails
`go generate`. There is no list to keep in step by hand and nothing for a
container to resolve at start: building the whole app went from 2.46 ms to
1.85 ms when the handlers left fx (interleaved n=12, p=0.000; 17.5k
allocations to 14.2k), and a request costs what it did.

That each Handler takes one service, and not `Services`, is what keeps the
edit loop per entity: `graph/product` imports the product service alone, so
changing the order service recompiles `graph/order` and not the other six. A
Handler taking the whole struct would import every service; at 300 entities
that turned one service's new method from 6 recompiled packages into 305
(`codegen/cmd/gqlc/README.md` has the table).

fx still runs the lifecycle: start hooks in dependency order -- migrate, then
listen -- and stop hooks in reverse: drain streams, shut the server down,
close the database.

## 5. Who may read and write what

A public API needs four kinds of rule. Who may do what is the services'
decision, whoever calls them -- GraphQL, a job, another transport -- as
graphql.org recommends; what a query may *see* is GraphQL's, because only the
plan knows what was selected.

The policy itself is this shop's, not a recommendation: customers are listed
to anyone with their emails masked, orders are their owner's, stock levels are
staff's. Another application draws those lines elsewhere with the same four
mechanisms:

The row rules are one velox filter, `service.ReadRules`, which `NewDB`
opens the database with. Being the DB's, they are in every statement on it,
and no code path added later can go around them.

| Rule | Where | What it costs |
|---|---|---|
| Stock levels are internal | `@requiresScopes` on `Product.stocks`, put there by an annotation in `schema/catalog.go`, where the policy answers an empty list; and a read rule on every other stock query (`stock.Filter`): the `stocks` and `stock` roots, `Warehouse.stocks`, any edge read | nothing for `Product.stocks`: decided before anything resolves, so velox does not query stocks. Elsewhere one `WHERE 1 = 0`: a shopper's list is empty and a lookup null, the same answer |
| An email is personal data | `@requiresScopes` on `Customer.email`; the policy masks it (`c*@example.com`), except a customer's own address, decided per row by `graphql.RedactRow` | the column is read, since masking rewrites a value |
| A customer sees only their orders | a rule on every order statement, and on every order-line statement, a line being theirs when its order is (`order.Filter`) | one indexed `"customer_id" = ?`, in the list, its count, a lookup by id, every edge read and a router's fetch -- and for lines `EXISTS` of their order under the same condition, whether they are reached from an order, a product or the `orderItems` root; an anonymous read fails with `UNAUTHENTICATED` before any SQL |
| A customer moves only their orders | the same rule, which velox ANDs into every order `UPDATE` and `DELETE` too, and `placeOrder` refusing a `customerID` not the viewer's with `FORBIDDEN` | nothing extra. A rule on reads alone would let a customer pay someone else's order and be told only `NOT_FOUND` |
| Every other write is staff's | each such service method calls `viewer.RequireStaff` -- `UNAUTHENTICATED` anonymously, `FORBIDDEN` for a customer -- and `mutationGate` in `authz.go` refuses the same calls again, first | the gate runs nothing: it reads the document, through fragments and without evaluating `@skip`, and denies any mutation not in `customerMutations`, so one added to the SDL is staff's until listed. It is not `@requiresScopes` on each mutation because one added later would be open until someone annotated it; the gate refuses it until it is listed |

And one kind of limit: `WithMaxDepth(10)` and a cost budget priced by the page
each connection asks for (`Connections: true`), both checked from the plan,
so a refused query runs no SQL. Without `Connections`, `first: 1` is priced
as fifty rows at every level, and legitimate pages get refused.

The viewer comes from an `X-Viewer` header -- `staff` or `customer:<id>` --
which stands in for verifying a token (`internal/viewer`); nothing past the
middleware reads anything but the `Viewer`.

### A federation subgraph

Other services in a federated graph refer to this one's products, customers
and orders. Each has `extend type X @key(fields: "id")` in its `sdl/` file,
`sdl/schema.graphql` adds the Federation v2 `@link`, and `gqlc.yaml`'s
`federation: true` makes `graph.NewSchema` take the entity resolvers. The
service that owns each type answers it -- `product.Service.Entity`,
`customer.Service.Entity`, `order.Service.Entity`, one `store.Entities` each
-- and `service.Services.Entities` lists them. A router's batch of
references is one query per type, and the edges it selects one more each;
an order fetched through the router passes the same ownership rule as one
fetched by a client (`federation_scenarios_test.go`). The loader's query is
the service's own, so velox narrows it only when asked:
`(*veloxgen.Product)(nil).Narrow(ctx, q)` reads the key, the foreign keys
and the columns the router's fragment on Product selects, though `_entities`
returns a union rather than a Product. Do not narrow where a resolver or
directive reads a column the client did not select: it would see zero.

## 6. Call it

    go run ./cmd/server

    GQL='curl -s localhost:8080/graphql -H content-type:application/json -H X-Viewer:staff'
    $GQL -d '{"query":"mutation { createCategory(input:{name:\"Keyboards\"}) { id } }"}'
    $GQL -d '{"query":"mutation { createProduct(input:{sku:\"kb-1\",name:\"Board\",priceCents:5000,categoryID:\"1\"}) { sku category { name } } }"}'
    $GQL -d '{"query":"mutation { createCustomer(input:{name:\"Ada\",email:\"ada@example.com\"}) { id } }"}'
    $GQL -d '{"query":"mutation { createWarehouse(input:{name:\"North\"}) { id } }"}'
    $GQL -d '{"query":"mutation { createStock(input:{quantity:5,warehouseID:\"1\",productID:\"1\"}) { id } }"}'
    $GQL -d '{"query":"mutation { placeOrder(input:{customerID:\"1\",warehouseID:\"1\",items:[{productID:\"1\",quantity:2}]}) { totalCents } }"}'
    $GQL -d '{"query":"{ orders(first:10) { totalCount edges { node { status totalCents customer { name } items { quantity product { sku } } } } } stocks { quantity } }"}'

On PostgreSQL instead of the in-memory SQLite:

    go run ./cmd/server -driver postgres -dsn 'postgres://user:pass@localhost/backoffice?sslmode=disable'

PostgreSQL runs on a pgx pool through velox's `veloxpgx`: at most
`Config.MaxConns` connections (20 by default), each kept until it has been
idle five minutes. SQLite runs on `database/sql`, whose pool `configurePool`
sets to keep as many idle as it may open: `database/sql` keeps two, and when
PostgreSQL ran on it too, the reconnects that followed cost 9% of a
replica's CPU and 37% of a page's time under concurrent load
(`BenchmarkOrderHistoryPageParallel`).
The whole suite runs on a server too, one database per test:

    BACKOFFICE_POSTGRES='postgres://postgres:pass@localhost:5432/postgres?sslmode=disable' go test -race ./...

The last one answers:

    {"data":{"orders":{"totalCount":1,"edges":[{"node":{"status":"PENDING","totalCents":10000,
      "customer":{"name":"Ada"},"items":[{"quantity":2,"product":{"sku":"kb-1"}}]}}]},
      "stocks":[{"quantity":3}]}}

## 7. The daily loop: add an entity

Adding a `Supplier`, with `Product.supplier` pointing at it -- done on a copy
of the example.

**Declare it.** The type in `schema/inventory.go` (18 lines), an optional
foreign key, its edge and its index on Product, the mutations velox wrote
inputs for, which type implements the new group, and where its service will
live -- a type and a constructor for now, with its field in `Services`, so
that what gqlc scaffolds takes the service and not the whole struct:

```go
// schema/catalog.go, in Product
field.Int64("supplier_id").Optional().Nillable().Annotations(fkOnly),
edge.From("supplier", Supplier.Type).Ref("products").Unique().Field("supplier_id"),
index.Fields("supplier_id"),
```

```graphql
# sdl/schema.graphql, in Mutation
createSupplier(input: CreateSupplierInput!): Supplier!
updateSupplier(id: ID!, input: UpdateSupplierInput!): Supplier!
```

```yaml
scaffold:
  supplier:  graph/supplier.Handler
```

```go
// internal/service/supplier/supplier.go
type Service struct{ db *velox.DB }

func New(db *velox.DB) *Service { return &Service{db: db} }

// internal/service/service.go
supplier.New,                // in Module's fx.Provide
Supplier *supplier.Service   // in Services
```

**Generate.** `go generate` writes `veloxgen/supplier.go`, its SDL,
`graph/supplier/generated.go` and, in the same package,
`graph/supplier/supplier.resolvers.go` -- and then fails, because the
schema now holds a change no migration writes:

    velox-gen: migrate diff: migrations/sqlite/schema.json is out of date:
      create-table suppliers
      add-column products.supplier_id
      add-index products.products_product_supplier_id
      add-foreign-key products.products_suppliers_products

**Write the migrations**, one command per dialect (section 2), and read what
they will do: on PostgreSQL the index is built `CONCURRENTLY` and the foreign
key added `NOT VALID` and then validated, in a second file of their own; on
SQLite, which cannot add a foreign key, `products` is rebuilt. `go generate`
then passes (4.3 s, a repeat run over the same input). The scaffolded
`Handler`:

```go
// Handler implements the supplier group's Resolver.
type Handler struct {
	dep *supplier.Service
}

var _ Resolver = (*Handler)(nil)

// NewHandler builds the supplier group's Resolver from the Supplier field of the application's dependencies.
// The generated Wire calls it.
func NewHandler(dep *supplier.Service) *Handler { return &Handler{dep: dep} }

// Suppliers resolves Query.suppliers.
func (r *Handler) Suppliers(ctx context.Context) ([]*veloxgen.Supplier, error) {
	panic("not implemented: Query.suppliers")
}

// CreateSupplier resolves Mutation.createSupplier.
// UpdateSupplier resolves Mutation.updateSupplier.
```

and one more line in `graph/wire.go`,
`supplier.Bindings(supplier.NewHandler(d.Supplier))`. The type, its
constructor and three stubs. (Generated before `Services` has the field, the
constructor takes all of `Services` instead, and gqlc says so.)
`Supplier.id` binds to velox's `ID`, `Supplier.products` -- a full
connection, since Product is one -- to velox's edge method, and
`Product.supplier` likewise; none of them is yours to write.

**Build.** `go build ./...` passes, stubs and all, and the schema builds:
the new entity is already wired.

**Test.** `go test` fails on the one test that pins the list of entities,
which is the reminder that the list changed:

    groups = [category customer order orderitem product root stock supplier warehouse], want [category customer order orderitem product root stock warehouse]

**Implement.** The service's methods, its writes staff's like every other
entity's:

```go
func (s *Service) List(ctx context.Context) ([]*veloxgen.Supplier, error) {
	return store.List(ctx, s.db.Query[veloxgen.Supplier]().OrderBy(suppliers.ID.Asc()))
}

func (s *Service) Create(ctx context.Context, in veloxgen.CreateSupplierInput) (*veloxgen.Supplier, error) {
	if err := viewer.RequireStaff(ctx); err != nil {
		return nil, err
	}
	return store.Create[veloxgen.Supplier](ctx, s.db, in)
}
// Update likewise.
```

and a line or two per stub in the `Handler`, which was scaffolded holding
the service; a list goes through `store.Batch` (section 3):

```go
func (r *Handler) Suppliers(ctx context.Context) ([]*veloxgen.Supplier, error) {
	rows, err := r.dep.List(ctx)
	return store.Batch(ctx, rows, err)
}
```

**Green, and it answers:**

    {"suppliers":[{"id":"1","name":"Keychron","products":{"totalCount":1,"edges":[{"node":{"sku":"kb-1"}}]}}]}

and a customer's `createSupplier` is refused with `FORBIDDEN` before it runs,
by the gate, with nothing added to it. Running `go generate` again leaves the
filled-in `Handler` byte for byte as it was; a field added later arrives as
one new stub at its end.

**60 lines by hand**, not counting blank ones: 21 of schema, 2 of SDL, 1 of
configuration, 3 to provide the service (two lines and an import), 27 of
service (6 of them the staff checks), 5 in the `Handler` (an import among
them), and one in the test that pins the group list -- plus the two
migration commands. No signature typed, no type converted, and nothing
registered for GraphQL: the Handler's type and constructor were scaffolded
and `Wire` picked it up.

That is 21 more than the same entity took when each resolver held its own
queries (39), measured with the velox this example used before. They are the
service -- a second type, a constructor, a method per operation -- and its
staff checks. What they buy is that the rules do not live in GraphQL code: a
job or a test calls `supplier.Service` without an argument struct and meets
the same checks, and changing an entity's rules recompiles what uses that
entity's service and nothing else: its own `graph/<entity>` package,
`internal/service`, and any service that calls it -- the order service calls
stock's, so an edit to stock reaches order's packages as well. An entity
whose service does not use it is not rebuilt.

## 8. Test it

    go test -race ./...

The suite drives the real app over HTTP, and each rule it pins was checked by
removing the rule and watching the test fail:

| Test | Pins |
|---|---|
| `TestTheAPIOffersOperationsNotRawWrites` | no raw write on a rule-carrying entity; no input attaches rows by id |
| `TestProductsPageFilterAndOrder` | cursor paging, filters across an edge, ordering, a nested connection |
| `TestPlaceOrderIsOneTransaction` | all-or-nothing order placement; price taken at order time |
| `TestOrderLifecycle` | the state machine, and stock returned on cancel |
| `TestConcurrentOrdersCannotOversell` | twenty racing orders for five units place five |
| `TestReadAndDeleteByID` | null for a missing id; what a delete may take with it |
| `TestOrdersAreAFixedNumberOfQueries` | one query per edge level across entities, totals in one `GROUP BY`, and no COUNT nobody asked for |
| `TestScenario*` (`scenarios_test.go`) | what large clients send: Relay fragments and variables over fifty orders, projected columns in the SQL, a count badge beside a list, a nested connection, a computed field under projection and in a nested page |
| `TestScenarioRouter*`, `TestScenarioServiceSDLIsComposable` (`federation_scenarios_test.go`) | a router's batch of thirteen references is two queries; several types, one query each; ownership holds through `_entities`; `_service` carries one federation link and every key |
| `TestScenario*` (`authz_scenarios_test.go`) | a withheld edge costs no query; masked personal data; a customer's orders filtered in SQL, by list, count, id and edge, and written only by their owner; catalog and stock writes staff-only; anonymous reads fail closed; deep and wide queries refused with no SQL, and an ordinary page is not |
| `TestEveryReadPathKeepsThePolicy` | every root, lookup and edge reaching a stock level, an order or an order line, as staff, the owner, another customer and nobody: 13 paths, 52 answers |
| `TestMutationGateRefusesEveryUnlistedMutation`, `TestMutationGateExpandsEachFragmentOnce` | every mutation the schema serves is refused to customers unless listed, through fragments and `@skip`; a fragment spread many times is walked once |
| `TestServicesRefuseNonStaffWrites`, `TestOrderServiceRefusesAnonymousWrites` | the services' own half: every staff-only write, and anonymous order writes, refused with no GraphQL in front and nothing changed |
| `TestUnclassifiedErrorsAreMasked` | a driver's error never reaches a client |
| `TestEveryGroupWireReturnsBindsItsOwnEntity` | each line of the generated `Wire` binds exactly its own entity; without it the schema does not build and names that entity |
| `TestEveryEntityIsItsOwnGroup` | one package per entity, its `Handler` beside its generated code |
| `TestStopWaitsOutAnUnusedConnection` | shutdown survives a client's idle pre-connection |

## Reference: what velox cannot check for you

- **A validator checks the values velox writes, not the result of an
  addition.** `Quantity.Sub(n)` is `quantity = quantity - n` in the
  database, so `NonNegative()` never sees the result. Declare the bound as a
  CHECK too (`sqlschema.Checks` in the schema's annotations) so the database
  refuses it (`TestScenarioStockCannotGoNegativeWhateverThePath`), and take a
  count with a condition in the same statement, as `stock.Take` does
  (section 3).
- **A computed field's reads are not batched.** velox batches an edge only
  when the edge's own field reads it; a resolver that reads one reads it for
  its own row alone. Batch it yourself, as `Order.totalCents` does with a
  loader (section 3).
- **A foreign key with no index** is named by `velox-gen migrate diff` in a
  `review:` comment, not refused; read the migration before committing it.
