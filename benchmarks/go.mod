module github.com/syssam/graphql-go/benchmarks

go 1.27

replace github.com/syssam/graphql-go => ../

replace github.com/syssam/graphql-go/codegen => ../codegen

replace github.com/syssam/graphql-go/transport/gqlecho => ../transport/gqlecho

replace github.com/syssam/graphql-go/transport/gqlfiber => ../transport/gqlfiber

require (
	github.com/99designs/gqlgen v0.17.98
	github.com/gofiber/fiber/v3 v3.7.0
	github.com/labstack/echo/v5 v5.4.7
	github.com/syssam/graphql-go v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlecho v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlfiber v0.0.0-00010101000000-000000000000
	github.com/valyala/fasthttp v1.80.0
	github.com/vektah/gqlparser/v2 v2.5.67
)

require (
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/fasthttp/websocket v1.5.12 // indirect
	github.com/go-viper/mapstructure/v2 v2.5.0 // indirect
	github.com/goccy/go-yaml v1.19.2 // indirect
	github.com/gofiber/contrib/v3/websocket v1.3.1 // indirect
	github.com/gofiber/schema v1.10.2 // indirect
	github.com/gofiber/utils/v2 v2.6.5 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/golang-lru/v2 v2.0.7 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/molecule-man/go-brrr v1.3.1 // indirect
	github.com/philhofer/fwd v1.2.1 // indirect
	github.com/savsgio/gotils v0.0.0-20250924091648-bce9a52d7761 // indirect
	github.com/sosodev/duration v1.4.0 // indirect
	github.com/syssam/graphql-go/codegen v0.0.0-00010101000000-000000000000 // indirect
	github.com/tinylib/msgp v1.6.5 // indirect
	github.com/urfave/cli/v3 v3.14.0 // indirect
	github.com/valyala/bytebufferpool v1.0.0 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/tools v0.52.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

tool (
	github.com/99designs/gqlgen
	github.com/syssam/graphql-go/codegen/cmd/gqlc
)
