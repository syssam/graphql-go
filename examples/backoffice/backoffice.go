// Package backoffice is a staff-side commerce service -- catalog, sales and
// inventory -- served through Echo: velox for the ORM, uber/fx for the
// services and the process's lifecycle, and gqlc for the GraphQL layer in
// front of them, wiring included.
//
// The ORM and the SDL come from one source, schema/. velox writes both, one
// SDL file per entity; gqlc then binds that SDL straight to velox's entity
// types, one group per entity, so no second model type exists and a resolver
// returns what the ORM returns:
//
//	schema/*.go --velox-gen--> veloxgen/ (ORM, and one velox_<entity>.graphql each)
//	veloxgen/*.graphql + sdl/*.graphql --gqlc (gqlc.yaml)--> graph/
//
// The tables are versioned migrations, migrations/<dialect>/, written by
// velox-gen migrate diff from the same schema and applied at start-up. go
// generate fails while schema/ holds a change no migration writes, so CI's
// stale-output check covers them too (store.go has the command).
//
// The layers are those of a gRPC server, one package per entity in each:
//
//	graph/<entity>            generated.go: bindings, args, Resolver interface
//	                          <entity>.resolvers.go: the Handler, thin, scaffolded
//	graph/model/<entity>      generated: types the SDL declares and Go lacks
//	internal/service/<entity> written: the rules
//
// An edit to one entity recompiles that entity's packages. GUIDE.md walks
// through adding one.
//
// fx builds the database, the services -- which may depend on one
// another -- and the server, and runs start hooks in dependency order and stop
// hooks in reverse: the database is migrated before the server listens, and
// the server has drained and shut down before the database closes.
//
// fx stops at the services. The GraphQL layer is not registered with it:
// NewSchema hands service.Services to graph.Wire, which gqlc generates, and
// that builds every entity's Handler. Nothing there is resolved by reflection
// when the process starts, and an entity left out does not compile.
package backoffice

//go:generate go tool velox-gen -out veloxgen -plugin velox-graphql:engine=graphql-go,sdlfiles=entity,requirededges=nonnull ./schema
//go:generate go tool gqlc -config gqlc.yaml
//go:generate go tool velox-gen migrate diff -check -replay=false -dir migrations/sqlite -dialect sqlite ./schema
//go:generate go tool velox-gen migrate diff -check -replay=false -dir migrations/postgres -dialect postgres ./schema

import (
	"go.uber.org/fx"

	"github.com/syssam/graphql-go/examples/backoffice/internal/service"
	"github.com/syssam/graphql-go/transport/drain"
)

// Config is what the process supplies; everything else is built from it.
type Config struct {
	// Addr is the listen address. ":0" picks a free port; Server.Addr
	// reports the one chosen.
	Addr string
	// Driver is "sqlite" (modernc.org/sqlite, the default) or "postgres"
	// (a pgx pool, through velox's veloxpgx).
	Driver string
	// DSN is the driver's data source.
	DSN string
	// MaxConns bounds the database connections the replica holds, open and
	// idle alike; zero is 20. See configurePool.
	MaxConns int
}

// Module is the application, minus its Config: the services, the GraphQL
// layer in front of them, and the server.
var Module = fx.Module("backoffice", service.Module,
	fx.Supply(DBOptions(nil)),
	fx.Provide(
		NewDB,
		NewSchema,
		NewExecutor,
		drain.New,
		NewEcho,
		NewServer,
	),
	// Nothing depends on *Server, and fx builds only what is asked for.
	fx.Invoke(func(*Server) {}),
)
