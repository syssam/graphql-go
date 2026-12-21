module github.com/syssam/graphql-go/examples/backoffice

go 1.27.0

replace github.com/syssam/graphql-go => ../..

replace github.com/syssam/graphql-go/codegen => ../../codegen

replace github.com/syssam/graphql-go/ext/otel => ../../ext/otel

replace github.com/syssam/graphql-go/transport/gqlecho => ../../transport/gqlecho

require (
	github.com/XSAM/otelsql v0.44.0
	github.com/labstack/echo/v5 v5.4.7
	github.com/lib/pq v1.12.3
	github.com/syssam/graphql-go v0.0.0-20261130181741-1a67ed02da81
	github.com/syssam/graphql-go/ext/otel v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlecho v0.0.0-00010101000000-000000000000
	github.com/syssam/velox v1.0.0-rc.1.0.20261201020733-33a450051581
	github.com/syssam/velox/contrib/graphql v1.0.0-rc.1.0.20261201020733-33a450051581
	github.com/vektah/gqlparser/v2 v2.5.64
	go.opentelemetry.io/otel/sdk v1.47.0
	go.opentelemetry.io/otel/trace v1.47.0
	go.uber.org/fx v1.24.0
	modernc.org/sqlite v1.63.0
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-sql-driver/mysql v1.10.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.11.0 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/syssam/graphql-go/codegen v0.0.0-00010101000000-000000000000 // indirect
	go.opentelemetry.io/auto/sdk v1.2.1 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/log v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	go.uber.org/dig v1.19.0 // indirect
	go.uber.org/multierr v1.10.0 // indirect
	go.uber.org/zap v1.26.0 // indirect
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/tools v0.52.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

tool (
	github.com/syssam/graphql-go/codegen/cmd/gqlc
	github.com/syssam/velox/cmd/velox-gen
	github.com/syssam/velox/contrib/graphql/cmd/velox-graphql
)
