module github.com/syssam/graphql-go/compare

go 1.27

replace github.com/syssam/graphql-go => ../

replace github.com/syssam/graphql-go/benchmarks => ../benchmarks

replace github.com/syssam/graphql-go/codegen => ../codegen

replace github.com/syssam/graphql-go/transport/gqlecho => ../transport/gqlecho

replace github.com/syssam/graphql-go/transport/gqlfiber => ../transport/gqlfiber

require (
	github.com/99designs/gqlgen v0.17.98
	github.com/syssam/graphql-go v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/benchmarks v0.0.0-00010101000000-000000000000
	github.com/syssam/graphql-go/codegen v0.0.0-00010101000000-000000000000
	github.com/vektah/gqlparser/v2 v2.5.64
)

require (
	github.com/agnivade/levenshtein v1.2.2 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/go-viper/mapstructure/v2 v2.5.0 // indirect
	github.com/goccy/go-yaml v1.19.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/golang-lru/v2 v2.0.7 // indirect
	github.com/sosodev/duration v1.4.0 // indirect
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/tools v0.52.0 // indirect
)
