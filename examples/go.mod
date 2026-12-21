// The examples, as an application would depend on this repository: the root
// module, plus each of codegen, ext/otel, gqlecho and gqlfiber that an
// example imports. examples/backoffice is a module of its own.
module github.com/syssam/graphql-go/examples

go 1.27

replace github.com/syssam/graphql-go => ../

replace github.com/syssam/graphql-go/codegen => ../codegen

replace github.com/syssam/graphql-go/ext/otel => ../ext/otel

replace github.com/syssam/graphql-go/transport/gqlecho => ../transport/gqlecho

replace github.com/syssam/graphql-go/transport/gqlfiber => ../transport/gqlfiber

tool github.com/syssam/graphql-go/codegen/cmd/gqlc

require (
	github.com/gofiber/fiber/v3 v3.7.0
	github.com/labstack/echo/v5 v5.4.7
	github.com/syssam/graphql-go v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/ext/otel v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlecho v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlfiber v0.0.0-00010101000000-000000000000
)

require (
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/fasthttp/websocket v1.5.12 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/gofiber/contrib/v3/websocket v1.3.1 // indirect
	github.com/gofiber/schema v1.10.2 // indirect
	github.com/gofiber/utils/v2 v2.6.5 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/molecule-man/go-brrr v1.3.1 // indirect
	github.com/philhofer/fwd v1.2.1 // indirect
	github.com/savsgio/gotils v0.0.0-20250924091648-bce9a52d7761 // indirect
	github.com/syssam/graphql-go/codegen v0.0.0-00010101000000-000000000000 // indirect
	github.com/tinylib/msgp v1.6.5 // indirect
	github.com/valyala/bytebufferpool v1.0.0 // indirect
	github.com/valyala/fasthttp v1.80.0 // indirect
	github.com/vektah/gqlparser/v2 v2.5.64 // indirect
	go.opentelemetry.io/auto/sdk v1.2.1 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/log v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/trace v1.47.0 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/tools v0.52.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)
