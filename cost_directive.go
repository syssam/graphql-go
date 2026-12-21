package graphql

import (
	"slices"
	"strconv"

	"github.com/syssam/graphql-go/internal/fedlink"
	"github.com/vektah/gqlparser/v2/ast"
)

// costDirectiveSDL declares the demand-control directives under their
// canonical names, for fedlink to work out how a subgraph spells them.
const costDirectiveSDL = `directive @cost(weight: Int!) on ARGUMENT_DEFINITION | ENUM | FIELD_DEFINITION | INPUT_FIELD_DEFINITION | OBJECT | SCALAR
directive @listSize(assumedSize: Int, slicingArguments: [String!], sizedFields: [String!], requireOneSlicingArgument: Boolean = true) on FIELD_DEFINITION
`

// fieldCostSpec is what @cost and @listSize say about one object field,
// resolved once at NewSchema so the cost walk reads fields, not directives.
type fieldCostSpec struct {
	weight    int
	hasWeight bool
	// assumedSize replaces QueryCost.DefaultListSize when hasAssumed.
	assumedSize int
	hasAssumed  bool
	// slicing replaces QueryCost.ListArguments when non-nil; an empty,
	// non-nil slice names none.
	slicing []string
	// sized are the list fields of the return type the page size pays for.
	sized []string
}

func (s *fieldCostSpec) zero() bool {
	return !s.hasWeight && !s.hasAssumed && s.slicing == nil && s.sized == nil
}

// costDirectives reads @cost and @listSize. A directive is read only when
// the schema declares it in the specification's shape, under its own name
// or a federation spelling; a schema's own @cost(complexity:) is somebody
// else's and is left alone.
type costDirectives struct {
	b        *schemaBuilder
	cost     map[string]bool
	listSize map[string]bool
	// fields and types hold what was read, by definition.
	fields map[*ast.FieldDefinition]*fieldCostSpec
	types  map[string]int
}

var (
	costArgs     = map[string]bool{"weight": true}
	listSizeArgs = map[string]bool{"assumedSize": true, "slicingArguments": true, "sizedFields": true, "requireOneSlicingArgument": true}
)

// declaredAs reports whether decl's arguments are all among want and include
// at least one.
func declaredAs(decl *ast.DirectiveDefinition, want map[string]bool) bool {
	if len(decl.Arguments) == 0 {
		return false
	}
	for _, a := range decl.Arguments {
		if !want[a.Name] {
			return false
		}
	}
	return true
}

// resolveCostDirectives validates every use of @cost and @listSize and
// stores the result on each object field it prices. A schema that declares
// neither pays one pass over its directive declarations.
func (b *schemaBuilder) resolveCostDirectives(s *Schema) {
	names := fedlink.ReadLinks(b.ast.SchemaDirectives, costDirectiveSDL)
	c := &costDirectives{b: b, cost: map[string]bool{}, listSize: map[string]bool{}}
	for name, decl := range b.ast.Directives {
		switch {
		case names.Is(name, "cost") && declaredAs(decl, costArgs) && decl.Arguments.ForName("weight") != nil:
			c.cost[name] = true
		case names.Is(name, "listSize") && declaredAs(decl, listSizeArgs):
			c.listSize[name] = true
		}
	}
	if len(c.cost) == 0 && len(c.listSize) == 0 {
		return
	}
	c.fields = map[*ast.FieldDefinition]*fieldCostSpec{}
	c.types = map[string]int{}
	for _, def := range b.ast.Types {
		c.readType(def)
	}
	for _, obj := range s.objects {
		for _, fd := range obj.fields {
			if spec := c.specFor(obj, fd); spec != nil {
				fd.cost = spec
			}
		}
	}
}

func (c *costDirectives) readType(def *ast.Definition) {
	for _, d := range def.Directives {
		if c.cost[d.Name] {
			if w, ok := c.weight(def.Name, d); ok {
				c.types[def.Name] = w
			}
		}
	}
	for _, f := range def.Fields {
		coord := coordinate(def.Name, f.Name)
		var spec fieldCostSpec
		for _, d := range f.Directives {
			switch {
			case c.cost[d.Name] && def.Kind == ast.Interface:
				c.b.errorf("%s: @%s is not allowed on an interface field; write it on each implementing field", coord, d.Name)
			case c.cost[d.Name] && def.Kind != ast.InputObject:
				spec.weight, spec.hasWeight = c.weight(coord, d)
			case c.cost[d.Name]:
				// An input field's weight is checked and not priced.
				c.weight(coord, d)
			case c.listSize[d.Name]:
				c.readListSize(coord, f, d, &spec)
			}
		}
		for _, a := range f.Arguments {
			for _, d := range a.Directives {
				if c.cost[d.Name] {
					c.weight(coord+"("+a.Name+":)", d)
				}
			}
		}
		if !spec.zero() {
			c.fields[f] = &spec
		}
	}
}

// weight reads @cost(weight:): an Int, or the String holding one that IBM's
// specification declares. A negative weight is zero, as that specification
// rounds it.
func (c *costDirectives) weight(at string, d *ast.Directive) (int, bool) {
	a := d.Arguments.ForName("weight")
	if a != nil && a.Value != nil && (a.Value.Kind == ast.IntValue || a.Value.Kind == ast.StringValue) {
		if n, err := strconv.ParseInt(a.Value.Raw, 10, 32); err == nil {
			return max(int(n), 0), true
		}
	}
	c.b.errorf("%s: @%s(weight:) must be an integer that fits in 32 bits, got %s", at, d.Name, valueText(a))
	return 0, false
}

func valueText(a *ast.Argument) string {
	if a == nil || a.Value == nil {
		return "nothing"
	}
	return a.Value.String()
}

func (c *costDirectives) readListSize(coord string, f *ast.FieldDefinition, d *ast.Directive, spec *fieldCostSpec) {
	bad := func(arg, why string) { c.b.errorf("%s: @%s(%s:) %s", coord, d.Name, arg, why) }
	if a := d.Arguments.ForName("assumedSize"); a != nil && a.Value != nil && a.Value.Kind != ast.NullValue {
		n, err := strconv.ParseInt(a.Value.Raw, 10, 32)
		if a.Value.Kind != ast.IntValue || err != nil || n < 0 {
			bad("assumedSize", "must be a non-negative Int, got "+valueText(a))
		} else {
			spec.assumedSize, spec.hasAssumed = int(n), true
		}
	}
	if names, ok := c.names(d, "slicingArguments", bad); ok && names != nil {
		spec.slicing = names
		for _, n := range names {
			arg := f.Arguments.ForName(n)
			switch {
			case arg == nil:
				bad("slicingArguments", strconv.Quote(n)+" is not an argument of "+coord)
			case arg.Type.Elem != nil || arg.Type.NamedType != "Int":
				bad("slicingArguments", strconv.Quote(n)+" is not an Int argument (it is "+arg.Type.String()+")")
			}
		}
	}
	if names, ok := c.names(d, "sizedFields", bad); ok && names != nil {
		spec.sized = names
		ret := c.b.ast.Types[f.Type.Name()]
		for _, n := range names {
			var sub *ast.FieldDefinition
			if ret != nil {
				sub = ret.Fields.ForName(n)
			}
			switch {
			case sub == nil:
				bad("sizedFields", strconv.Quote(n)+" is not a field of "+f.Type.Name())
			case sub.Type.Elem == nil:
				bad("sizedFields", strconv.Quote(n)+" of "+f.Type.Name()+" is not a list")
			}
		}
	}
	if a := d.Arguments.ForName("requireOneSlicingArgument"); a != nil && a.Value != nil &&
		a.Value.Kind != ast.NullValue && a.Value.Kind != ast.BooleanValue {
		bad("requireOneSlicingArgument", "must be a Boolean, got "+valueText(a))
	}
}

// names reads a [String!] argument. A single string is a list of one, as
// input coercion has it. Absent or null is nil and ok; an empty list is
// empty and non-nil.
func (c *costDirectives) names(d *ast.Directive, arg string, bad func(arg, why string)) ([]string, bool) {
	a := d.Arguments.ForName(arg)
	if a == nil || a.Value == nil || a.Value.Kind == ast.NullValue {
		return nil, true
	}
	switch a.Value.Kind {
	case ast.StringValue, ast.BlockValue:
		return []string{a.Value.Raw}, true
	case ast.ListValue:
		out := make([]string, 0, len(a.Value.Children))
		for _, ch := range a.Value.Children {
			if ch.Value == nil || (ch.Value.Kind != ast.StringValue && ch.Value.Kind != ast.BlockValue) {
				bad(arg, "must be a list of names, got "+valueText(a))
				return nil, false
			}
			out = append(out, ch.Value.Raw)
		}
		return out, true
	}
	bad(arg, "must be a list of names, got "+valueText(a))
	return nil, false
}

// specFor is the object field's own reading, with @listSize inherited from
// the field it implements when it has none, and its weight taken from the
// type it returns when it has no @cost of its own. A field returning an
// interface or union weighs what its costliest member does, as IBM's
// specification has it.
func (c *costDirectives) specFor(obj *objectType, fd *fieldDef) *fieldCostSpec {
	var spec fieldCostSpec
	if own := c.fields[fd.def]; own != nil {
		spec = *own
	}
	if spec.slicing == nil && spec.sized == nil && !spec.hasAssumed {
		// Every interface is read, not the first that declares one: two that
		// disagree would leave the answer to the order of the implements
		// clause, so that is a build error and the field declares its own.
		var from string
		var inherited *fieldCostSpec
		for _, iface := range obj.def.Interfaces {
			def := c.b.ast.Types[iface]
			if def == nil {
				continue
			}
			f := def.Fields.ForName(fd.name)
			if f == nil {
				continue
			}
			in := c.fields[f]
			if in == nil || (in.slicing == nil && in.sized == nil && !in.hasAssumed) {
				continue
			}
			if inherited == nil {
				from, inherited = iface, in
				continue
			}
			if !sameListSize(inherited, in) {
				c.b.errorf("%s: inherits a different @listSize from %s and from %s; declare @listSize on the field itself", coordinate(obj.name, fd.name), from, iface)
				break
			}
		}
		if inherited != nil {
			spec.assumedSize, spec.hasAssumed, spec.slicing, spec.sized = inherited.assumedSize, inherited.hasAssumed, inherited.slicing, inherited.sized
		}
	}
	if !spec.hasWeight {
		spec.weight, spec.hasWeight = c.returnWeight(fd.typ.Name())
	}
	if spec.zero() {
		return nil
	}
	return &spec
}

func (c *costDirectives) returnWeight(name string) (int, bool) {
	if w, ok := c.types[name]; ok {
		return w, true
	}
	def := c.b.ast.Types[name]
	if def == nil || !def.IsAbstractType() {
		return 0, false
	}
	// A member without @cost weighs the default of one, so it counts in the
	// maximum; starting the maximum at one instead made members that all
	// weigh zero weigh one.
	best, found := 0, false
	for _, member := range c.b.ast.GetPossibleTypes(def) {
		w, ok := c.types[member.Name]
		if !ok {
			w = 1
		}
		best, found = max(best, w), found || ok
	}
	return best, found
}

// sameListSize reports whether two @listSize readings price a field alike.
func sameListSize(a, b *fieldCostSpec) bool {
	return a.hasAssumed == b.hasAssumed && a.assumedSize == b.assumedSize &&
		slices.Equal(a.slicing, b.slicing) && (a.slicing == nil) == (b.slicing == nil) &&
		slices.Equal(a.sized, b.sized) && (a.sized == nil) == (b.sized == nil)
}
