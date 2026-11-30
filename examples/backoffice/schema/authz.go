package schema

import "github.com/syssam/velox/contrib/graphql"

// requiresScopes puts graphql-go's @requiresScopes on a field or edge: the
// caller needs every scope named. sdl/authz.graphql declares the directive.
func requiresScopes(scopes ...string) graphql.Annotation {
	return graphql.Directives(graphql.NewDirective("requiresScopes", map[string]any{
		"scopes": [][]string{scopes},
	}))
}

// noInputs keeps an edge out of the create and update inputs: rows on its
// far side are created through their own operations, never attached by id.
var noInputs = graphql.Skip(graphql.SkipMutationCreateInput, graphql.SkipMutationUpdateInput)

// editable gives an entity velox-graphql's create and update inputs.
var editable = graphql.Mutations(graphql.MutationCreate, graphql.MutationUpdate)

// fkOnly keeps a foreign key out of its entity's GraphQL type, where the
// edge it is the key of stands for it; the create input still takes the id
// (categoryID), as the edge's.
var fkOnly = graphql.Skip(graphql.SkipType)
