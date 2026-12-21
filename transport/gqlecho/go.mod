module github.com/syssam/graphql-go/transport/gqlecho

go 1.27

require (
	github.com/coder/websocket v1.8.15
	github.com/labstack/echo/v5 v5.4.7
	github.com/syssam/graphql-go v0.0.0-00010101000000-000000000000
)

require (
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/vektah/gqlparser/v2 v2.5.64 // indirect
	golang.org/x/net v0.64.0 // indirect
)

replace github.com/syssam/graphql-go => ../../
