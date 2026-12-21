module github.com/syssam/graphql-go/benchmarks

go 1.27

replace github.com/syssam/graphql-go => ../

replace github.com/syssam/graphql-go/codegen => ../codegen

replace github.com/syssam/graphql-go/transport/gqlecho => ../transport/gqlecho

replace github.com/syssam/graphql-go/transport/gqlfiber => ../transport/gqlfiber

require (
	github.com/99designs/gqlgen v0.17.98
	github.com/gofiber/fiber/v3 v3.8.0
	github.com/labstack/echo/v5 v5.5.0
	github.com/syssam/graphql-go v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlecho v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlfiber v0.0.0-00010101000000-000000000000
	github.com/valyala/fasthttp v1.83.0
	github.com/vektah/gqlparser/v2 v2.5.64
)

require (
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/coder/websocket v1.8.17 // indirect
	github.com/fasthttp/websocket v1.5.12 // indirect
	github.com/go-viper/mapstructure/v2 v2.5.0 // indirect
	github.com/goccy/go-yaml v1.19.2 // indirect
	github.com/gofiber/contrib/v3/websocket v1.3.1 // indirect
	github.com/gofiber/schema v1.11.2 // indirect
	github.com/gofiber/utils/v2 v2.6.6 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/golang-lru/v2 v2.0.7 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/molecule-man/go-brrr v1.3.2-0.20261101111244-7f3bd1ff320b // indirect
	github.com/philhofer/fwd v1.2.1 // indirect
	github.com/savsgio/gotils v0.0.0-20250924091648-bce9a52d7761 // indirect
	github.com/sosodev/duration v1.4.0 // indirect
	github.com/syssam/graphql-go/codegen v0.0.0-00010101000000-000000000000 // indirect
	github.com/tinylib/msgp v1.6.5 // indirect
	github.com/urfave/cli/v3 v3.14.0 // indirect
	github.com/valyala/bytebufferpool v1.0.0 // indirect
	golang.org/x/crypto v0.61.0 // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/tools v0.53.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

tool (
	github.com/99designs/gqlgen
	github.com/syssam/graphql-go/codegen/cmd/gqlc
)
