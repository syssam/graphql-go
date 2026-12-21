// The tests that hold every HTTP transport to one behaviour. They import
// gqlecho and gqlfiber, which are modules of their own, so they live in a
// module of their own too: in the root module they would put Echo and Fiber
// back in its dependency graph. It has no package to import.
module github.com/syssam/graphql-go/transport/equivalence

go 1.27

replace github.com/syssam/graphql-go => ../../

replace github.com/syssam/graphql-go/transport/gqlecho => ../gqlecho

replace github.com/syssam/graphql-go/transport/gqlfiber => ../gqlfiber

require (
	github.com/coder/websocket v1.8.15
	github.com/gofiber/fiber/v3 v3.7.0
	github.com/labstack/echo/v5 v5.4.7
	github.com/syssam/graphql-go v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlecho v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/transport/gqlfiber v0.0.0-00010101000000-000000000000
)

require (
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/fasthttp/websocket v1.5.12 // indirect
	github.com/gofiber/contrib/v3/websocket v1.3.1 // indirect
	github.com/gofiber/schema v1.10.2 // indirect
	github.com/gofiber/utils/v2 v2.6.5 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/molecule-man/go-brrr v1.3.1 // indirect
	github.com/philhofer/fwd v1.2.1 // indirect
	github.com/savsgio/gotils v0.0.0-20250924091648-bce9a52d7761 // indirect
	github.com/tinylib/msgp v1.6.5 // indirect
	github.com/valyala/bytebufferpool v1.0.0 // indirect
	github.com/valyala/fasthttp v1.80.0 // indirect
	github.com/vektah/gqlparser/v2 v2.5.64 // indirect
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)
