package graphql

import (
	"slices"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
)

// authDirective is the SDL directive read into a Requirement. It is a
// package-level name rather than an option because the shape must be
// identical for every executor sharing a schema: the shape travels with the
// cached plan, and a per-executor reading would make one executor's plan
// wrong for another's.
const authDirective = "requiresScopes"

// inputDirective marks an argument whose supplied keys and enum values an
// Authorizer is shown before the field runs.
const inputDirective = "authorizeInput"

// objectDirective marks a type whose individual values an ObjectAuthorizer
// decides on.
const objectDirective = "authorizeObject"

// buildAuthShape walks a compiled selection and records every position that
// declares a requirement, effective (own AND inherited) requirements
// included. It runs once per plan, so the walk is O(plan size) and never
// repeated per request.
func buildAuthShape(root *objectType, sel *selectionSet) *AuthShape {
	b := &shapeBuilder{}
	b.walk(root, nil, sel)
	if len(b.sites) == 0 {
		return nil
	}
	slices.Sort(b.scopes)
	decidable := 0
	for i := range b.sites {
		if b.sites[i].Kind != SiteInstance {
			decidable++
		}
	}
	s := &AuthShape{
		sites:       b.sites,
		scopes:      slices.Compact(b.scopes),
		hasArgSites: b.hasArgSites,
		decidable:   decidable,
	}
	s.src.shape = s
	return s
}

type shapeBuilder struct {
	sites       []AuthSite
	scopes      []string
	seen        map[*selectionSet]bool
	objectSite  map[*objectType]int32
	hasArgSites bool
}

// walk visits a selection set whose parent is obj (concrete) or abs (abstract).
// compileSelection keys its memo by that parent, so a set -- and any
// __typename inside it -- belongs to exactly one parent even when several
// fields reach it, which is what makes an object site well defined.
func (b *shapeBuilder) walk(obj *objectType, abs *abstractType, sel *selectionSet) {
	if sel == nil {
		return
	}
	// A plan reaches the same *selectionSet from more than one parent whenever
	// compileSelection's memo collapses a repeated selection, so this is what
	// keeps the walk linear in the plan's DAG rather than in the tree it
	// unfolds to. It is also what stops a shared field being indexed twice,
	// which would be silent: the second index would win. Sharing does not
	// conflate decisions, because a site's requirement is the field's or
	// object's stored effective requirement (fieldDef.requires / objectType.requires,
	// computed once at NewSchema) and so is the same on every path that reaches it.
	if b.seen == nil {
		b.seen = make(map[*selectionSet]bool)
	}
	if b.seen[sel] {
		return
	}
	b.seen[sel] = true

	for _, f := range sel.fields {
		b.field(obj, f)
	}
	if abs != nil && len(sel.byType) > 0 {
		names := make([]string, 0, len(sel.byType))
		for name := range sel.byType {
			names = append(names, name)
		}
		// Sorted so a document's site indices do not depend on map order.
		slices.Sort(names)
		for _, name := range names {
			b.walk(abs.possible[name], nil, sel.byType[name])
		}
	}
}

func (b *shapeBuilder) field(obj *objectType, f *planField) {
	f.authIdx = -1
	f.argSites = 0
	switch {
	case f.kind == fieldTypename:
		if obj != nil && !obj.requires.IsZero() {
			f.authIdx = b.objectSiteFor(obj)
		}
	case f.def != nil && !f.def.requires.IsZero():
		f.authIdx = int32(len(b.sites))
		b.sites = append(b.sites, AuthSite{
			Coord:    coordinate(f.def.object.name, f.name),
			Field:    f.def.def,
			Object:   f.def.object.def,
			Kind:     SiteOutput,
			Requires: f.def.requires,
			leaf:     f.def.leaf,
		})
		b.scopes = append(b.scopes, f.def.requires.Scopes()...)
	}

	if f.def != nil {
		args := f.def.def.Arguments
		nArgSites := 0
		for _, ad := range args {
			if ad.Directives.ForName(inputDirective) != nil {
				nArgSites++
			}
		}
		// A field with argument sites must reach enforceAuth through the one
		// compare every field already pays; a zero requirement allows. This
		// must run before the argument loop below, which relies on the
		// output site (own or synthesized here) being the last thing
		// appended so the argument sites that follow stay contiguous with
		// it -- see the contiguity invariant on planField.argSites.
		if nArgSites > 0 && f.authIdx < 0 {
			f.authIdx = int32(len(b.sites))
			b.sites = append(b.sites, AuthSite{
				Coord:  coordinate(f.def.object.name, f.name),
				Field:  f.def.def,
				Object: f.def.object.def,
				Kind:   SiteOutput,
				leaf:   f.def.leaf,
			})
		}
		for _, ad := range args {
			d := ad.Directives.ForName(inputDirective)
			if d == nil {
				continue
			}
			kind := SiteFilterArg
			if k := d.Arguments.ForName("kind"); k != nil && k.Value != nil && k.Value.Raw == "WRITE" {
				kind = SiteInputWrite
			}
			var supplied *ast.Value
			if a := f.ast.Arguments.ForName(ad.Name); a != nil {
				supplied = a.Value
			}
			b.sites = append(b.sites, AuthSite{
				Coord:    argCoordinate(coordinate(f.def.object.name, f.name), ad.Name),
				Field:    f.def.def,
				Object:   f.def.object.def,
				Kind:     kind,
				Arg:      ad.Name,
				argType:  ad.Type,
				argValue: supplied,
			})
			b.hasArgSites = true
		}
		// Set once from the pre-pass rather than incremented per append, so a
		// later append landing inside this loop cannot raise the count.
		// enforceAuth walks sites authIdx+1 .. authIdx+argSiteCount() as this
		// field's arguments, so a count one too high reads the next site --
		// the instance site, or another field's output site -- and refuses
		// this field on a deny that was never about it
		// (TestInstanceSitesAtPlanCompile,
		// TestInstanceSiteAlongsideAnArgumentSite).
		f.argSites = int32(nArgSites)
	}

	// Recorded so an Authorizer consulted for some other reason can see that
	// instance checks will happen here. It synthesizes no output site: unlike
	// an argument site, the executor never reaches an instance check through
	// authIdx -- writeList and writeComposite route on hasInstanceSite alone
	// -- so a site here would only enlarge every request's Decision.
	if f.def != nil && b.instanceGuardedAt(f) {
		b.sites = append(b.sites, instanceSiteOf(f))
		f.argSites |= instanceSiteBit
	}

	b.walk(f.target, f.abstract, f.sub)
}

// instanceGuardedAt reports whether f can return a value an ObjectAuthorizer
// decides on. An abstract position is guarded when any implementer is, since
// the concrete type is known only once the value resolves.
func (b *shapeBuilder) instanceGuardedAt(f *planField) bool {
	if f.target != nil {
		return f.target.instanceGuarded
	}
	if f.abstract == nil {
		return false
	}
	for _, obj := range f.abstract.possible {
		if obj.instanceGuarded {
			return true
		}
	}
	return false
}

// objectSiteFor returns the one SiteObject site for obj in this plan, so every
// __typename on a type shares a decision.
func (b *shapeBuilder) objectSiteFor(obj *objectType) int32 {
	if i, ok := b.objectSite[obj]; ok {
		return i
	}
	if b.objectSite == nil {
		b.objectSite = make(map[*objectType]int32)
	}
	i := int32(len(b.sites))
	b.sites = append(b.sites, AuthSite{
		Coord:    obj.name,
		Object:   obj.def,
		Kind:     SiteObject,
		Requires: obj.requires,
	})
	b.scopes = append(b.scopes, obj.requires.Scopes()...)
	b.objectSite[obj] = i
	return i
}

// requirementOf reads every @requiresScopes occurrence off a definition and
// ANDs them together, through andCapped rather than plain And. A
// `repeatable` directive, or an `extend type`/`extend interface`/`extend
// schema` re-declaring it, adds a second occurrence to the same Directives
// list rather than replacing the first -- gqlparser merges extension
// directives into the base list and skips the non-repeatable check for them
// (confirmed against v2.5.37), and does so even when the directive is not
// declared repeatable -- so reading only ds.ForName's first match silently
// dropped every declaration but the first (round 1), and combining every
// occurrence with plain And silently paid for an unbounded cross product
// before any caller-level cap check ever ran (round 2): four occurrences of
// 30 groups already multiply to 810,000 before a post-hoc check could reject
// them. Capping every combination step
// here, inside the one function every combination passes through, is what
// makes every caller safe regardless of how many occurrences a definition
// has -- an object's own directives, a field's own, and an interface's or
// interface field's read through combineWithInterfaces's lookup.
//
// NewSchema's validateAuthDirectives rejects any occurrence whose "scopes"
// value is not a non-empty list of non-empty lists of strings, so by the
// time a plan compiles every matched directive's groups are already
// well-formed; this function only extracts and combines them. The
// nil/absent-argument branches below stay as defensive fallbacks, not as the
// shape guarantee.
//
// ok reports whether the directive occurred at all, regardless of how many
// times. capped reports whether combining its occurrences would exceed
// maxRequirementGroups; when capped is true, req is not the true combined
// value and every caller must record a build error rather than treat it as
// this coordinate's real (or a weakened, or a zero) requirement.
func (b *schemaBuilder) requirementOf(ds ast.DirectiveList) (req Requirement, ok bool, capped bool) {
	for _, rd := range b.reqDirectives {
		for _, d := range ds.ForNames(rd.name) {
			var groups [][]string
			if rd.shape == scopesMarker {
				groups = [][]string{{rd.arg}}
			} else {
				arg := d.Arguments.ForName(rd.arg)
				if arg == nil || arg.Value == nil {
					continue
				}
				groups = groupsOf(arg, rd.shape)
			}
			if groups == nil {
				continue
			}
			ok = true
			combined, within := andCapped(req, NewRequirement(groups...))
			if !within {
				return req, true, true
			}
			req = combined
		}
	}
	return req, ok, false
}

// groupsOf reads one argument into requirement groups according to the declared
// shape. nil means the literal does not match the shape;
// checkRequirementDirectives reports that as a build error, so nil here is
// "already reported" rather than "no requirement".
func groupsOf(arg *ast.Argument, shape ScopeShape) [][]string {
	switch shape {
	case ScopesNested:
		var groups [][]string
		for _, outer := range arg.Value.Children {
			var group []string
			for _, inner := range outer.Value.Children {
				group = append(group, inner.Value.Raw)
			}
			groups = append(groups, group)
		}
		return groups
	case ScopesAllOf:
		var group []string
		for _, elem := range arg.Value.Children {
			group = append(group, elem.Value.Raw)
		}
		if group == nil {
			return nil
		}
		return [][]string{group}
	case ScopesAnyOf:
		var groups [][]string
		for _, elem := range arg.Value.Children {
			groups = append(groups, []string{elem.Value.Raw})
		}
		return groups
	}
	return nil
}

// validateRequirementDirectives rejects a declaration that would read as "no
// requirement" on every site while the schema builds clean: an undeclared
// shape, a name the SDL never declares, an argument the directive does not
// have, or the same name twice. It runs before the other validators so none of
// them walks a malformed declaration.
func (b *schemaBuilder) validateRequirementDirectives() {
	seen := make(map[string]bool, len(b.reqDirectives))
	for _, rd := range b.reqDirectives {
		if seen[rd.name] {
			b.errorf("requirement directive @%s is already declared", rd.name)
			continue
		}
		seen[rd.name] = true
		if rd.shape < ScopesNested || rd.shape > scopesMarker {
			b.errorf("requirement directive @%s: shape must be declared as ScopesNested, ScopesAllOf or ScopesAnyOf", rd.name)
			continue
		}
		if rd.shape == scopesMarker && !rd.viaMarker {
			b.errorf("requirement directive @%s: this shape is reached with MarkerDirective, whose second argument is a scope rather than an argument name", rd.name)
			continue
		}
		if rd.shape == scopesMarker {
			// arg holds the scope, not an argument name. An empty one would
			// give every marked field a requirement nothing can hold.
			if rd.arg == "" {
				b.errorf("marker directive @%s must declare the scope it stands for", rd.name)
			}
			if _, ok := b.ast.Directives[rd.name]; !ok {
				b.errorf("marker directive: no directive @%s is declared in the SDL", rd.name)
			}
			continue
		}
		if rd.builtin {
			continue
		}
		def, ok := b.ast.Directives[rd.name]
		if !ok {
			b.errorf("requirement directive: no directive @%s is declared in the SDL", rd.name)
			continue
		}
		if def.Arguments.ForName(rd.arg) == nil {
			b.errorf("requirement directive @%s has no argument %q", rd.name, rd.arg)
		}
	}
}

// validateAuthDirectives rejects a malformed or misplaced @requiresScopes at
// schema build, joined into NewSchema's errors like every other Go-vs-SDL
// shape mismatch. gqlparser checks the directive's name, location and
// argument presence but never the "scopes" value's shape: a flat list of
// strings decodes to a requirement satisfied by everyone while still creating
// a site. And a placement the engine does not enforce -- a union, enum, enum
// value, scalar, input object, input field, argument, the schema definition
// itself, or a directive definition's own argument -- would read as guarded
// while guarding nothing, so it is an error rather than a no-op. Executable
// locations (a client document's fields, fragments, and so on) need nothing:
// this directive is declared for type-system locations only.
func (b *schemaBuilder) validateAuthDirectives() {
	b.rejectUnenforced("schema", "the schema definition", b.ast.SchemaDirectives)
	for dname, ddef := range b.ast.Directives {
		for _, a := range ddef.Arguments {
			b.rejectUnenforced(argCoordinate("@"+dname, a.Name), "an argument", a.Directives)
		}
	}
	for name, def := range b.ast.Types {
		if def.BuiltIn {
			continue
		}
		switch def.Kind {
		case ast.Object, ast.Interface:
			b.checkRequirementDirectives(name, def.Directives)
			for _, f := range def.Fields {
				coord := coordinate(name, f.Name)
				b.checkRequirementDirectives(coord, f.Directives)
				for _, a := range f.Arguments {
					b.rejectUnenforced(argCoordinate(coord, a.Name), "an argument", a.Directives)
				}
			}
		case ast.InputObject:
			b.rejectUnenforced(name, "an input object", def.Directives)
			for _, f := range def.Fields {
				b.rejectUnenforced(coordinate(name, f.Name), "an input field", f.Directives)
			}
		case ast.Enum:
			b.rejectUnenforced(name, "an enum", def.Directives)
			for _, v := range def.EnumValues {
				b.rejectUnenforced(coordinate(name, v.Name), "an enum value", v.Directives)
			}
		case ast.Union:
			b.rejectUnenforced(name, "a union", def.Directives)
		case ast.Scalar:
			b.rejectUnenforced(name, "a scalar", def.Directives)
		}
	}
}

// validateInputDirectives accepts @authorizeInput only on an argument of an
// object type's field whose named type is an input object or an enum: those
// are the only values with keys or enum identifiers to report. Anywhere else
// it would read as guarded while reporting nothing -- an interface field's
// argument is not enforced because the plan reads the concrete field's own
// definition, and a directive definition's argument is never executed.
func (b *schemaBuilder) validateInputDirectives() {
	reject := func(coord, what string, ds ast.DirectiveList) {
		if ds.ForName(inputDirective) != nil {
			b.errorf("%s: @%s is valid only on an object field's argument of input object or enum type, not on %s", coord, inputDirective, what)
		}
	}
	reject("schema", "the schema definition", b.ast.SchemaDirectives)
	for dname, ddef := range b.ast.Directives {
		for _, a := range ddef.Arguments {
			reject(argCoordinate("@"+dname, a.Name), "a directive argument", a.Directives)
		}
	}
	for name, def := range b.ast.Types {
		if def.BuiltIn {
			continue
		}
		reject(name, "a type", def.Directives)
		for _, f := range def.Fields {
			coord := coordinate(name, f.Name)
			switch def.Kind {
			case ast.Object:
				reject(coord, "a field", f.Directives)
				for _, a := range f.Arguments {
					occ := a.Directives.ForNames(inputDirective)
					if len(occ) == 0 {
						continue
					}
					argCoord := argCoordinate(coord, a.Name)
					if len(occ) > 1 {
						// shapeBuilder.field reads only ds.ForName's first
						// occurrence (authz_shape.go), so a directive
						// declared repeatable would let a second
						// occurrence silently pick the argument's kind
						// instead of being reported.
						b.errorf("%s: @%s must not occur more than once on one argument", argCoord, inputDirective)
						continue
					}
					named := b.ast.Types[a.Type.Name()]
					if named == nil || (named.Kind != ast.InputObject && named.Kind != ast.Enum) {
						b.errorf("%s: @%s is valid only on an argument of input object or enum type, not %s", argCoord, inputDirective, a.Type.String())
						continue
					}
					b.checkInputDirectiveKind(argCoord, a.Directives)
				}
			case ast.Interface:
				reject(coord, "an interface field", f.Directives)
				for _, a := range f.Arguments {
					reject(argCoordinate(coord, a.Name), "an interface field's argument; declare it on the implementing object's field", a.Directives)
				}
			default:
				reject(coord, "an input field", f.Directives)
			}
		}
		for _, v := range def.EnumValues {
			reject(coordinate(name, v.Name), "an enum value", v.Directives)
		}
	}
}

// validateObjectDirectives rejects @authorizeObject anywhere the executor
// would not consult an ObjectAuthorizer. Every rejected location is one where
// a schema author could reasonably expect enforcement and get silence.
func (b *schemaBuilder) validateObjectDirectives() {
	reject := func(coord, what string, ds ast.DirectiveList) {
		if ds.ForName(objectDirective) != nil {
			b.errorf("%s: @%s is valid only on an object type, not %s", coord, objectDirective, what)
		}
	}
	reject("schema", "the schema definition", b.ast.SchemaDirectives)
	for dname, ddef := range b.ast.Directives {
		for _, a := range ddef.Arguments {
			reject(argCoordinate("@"+dname, a.Name), "a directive argument", a.Directives)
		}
	}
	for name, def := range b.ast.Types {
		if def.BuiltIn {
			continue
		}
		switch def.Kind {
		case ast.Object:
			// A root operation type is written by writeObject directly and
			// never reaches writeValue, so no ObjectAuthorizer is ever
			// consulted for it. Rejecting it here keeps the promise the rest
			// of this function makes.
			if isRootType(b.ast, def) {
				reject(name, "a root operation type", def.Directives)
			}
			if occ := def.Directives.ForNames(objectDirective); len(occ) > 1 {
				// gqlparser merges an extension's directives into the base
				// list and skips its own non-repeatable check for them, so a
				// second occurrence reaches here even when the directive is
				// not declared repeatable.
				b.errorf("%s: @%s must not occur more than once on one type", name, objectDirective)
			}
			for _, f := range def.Fields {
				coord := coordinate(name, f.Name)
				reject(coord, "a field", f.Directives)
				for _, a := range f.Arguments {
					reject(argCoordinate(coord, a.Name), "a field argument", a.Directives)
				}
			}
		case ast.Interface:
			reject(name, "an interface", def.Directives)
			for _, f := range def.Fields {
				coord := coordinate(name, f.Name)
				reject(coord, "an interface field", f.Directives)
				for _, a := range f.Arguments {
					reject(argCoordinate(coord, a.Name), "an interface field's argument", a.Directives)
				}
			}
		case ast.InputObject:
			reject(name, "an input object", def.Directives)
			for _, f := range def.Fields {
				reject(coordinate(name, f.Name), "an input field", f.Directives)
			}
		case ast.Enum:
			reject(name, "an enum", def.Directives)
			for _, v := range def.EnumValues {
				reject(coordinate(name, v.Name), "an enum value", v.Directives)
			}
		case ast.Union:
			reject(name, "a union", def.Directives)
		case ast.Scalar:
			reject(name, "a scalar", def.Directives)
		}
	}
}

// checkInputDirectiveKind exists because gqlparser never type-checks a
// directive argument's literal against its declared type, the same gap
// checkRequirementDirectives closes for scopes. Plan compile reads kind by its raw
// name, so an unknown name or a string literal would otherwise build and
// silently classify a write site as a filter.
func (b *schemaBuilder) checkInputDirectiveKind(coord string, ds ast.DirectiveList) {
	for _, d := range ds.ForNames(inputDirective) {
		v := d.Arguments.ForName("kind")
		if v == nil || v.Value == nil || v.Value.Kind != ast.EnumValue ||
			(v.Value.Raw != "FILTER" && v.Value.Raw != "WRITE") {
			b.errorf("%s: @%s kind must be FILTER or WRITE", coord, inputDirective)
		}
	}
}

func (b *schemaBuilder) rejectUnenforced(coord, what string, ds ast.DirectiveList) {
	for _, rd := range b.reqDirectives {
		if ds.ForName(rd.name) != nil {
			b.errorf("%s: @%s is not enforced on %s; declare it on an object, interface or field", coord, rd.name, what)
		}
	}
}

// argCoordinate renders a coordinate for an argument, matching the style
// GraphQL error messages already use for one elsewhere in this package (see
// validateDeprecation): Q3.f(a:) for a field argument, @foo(a:) for a
// directive definition's.
func argCoordinate(owner, arg string) string {
	return owner + "(" + arg + ":)"
}

// andCapped ANDs next into acc, refusing to allocate the cross product when
// it would exceed maxRequirementGroups. Requirement.And allocates
// len(acc)*len(next) groups unconditionally: checking the group count only
// after combining (as an earlier version of this function did) still pays
// for that allocation on the way to reporting the error, and four
// interfaces of 30 groups multiply to 810,000 groups before any check runs
// at all, repeated again per field. ok is false when the product would
// exceed the cap -- computed in int64 so a pathological SDL cannot overflow
// the check meant to catch it -- and acc is returned unchanged so the caller
// can stop combining for that coordinate rather than recomputing an
// already-oversized value.
func andCapped(acc, next Requirement) (Requirement, bool) {
	rc, oc := acc.groupCount(), next.groupCount()
	predicted := int64(oc)
	if rc != 0 {
		if oc == 0 {
			predicted = int64(rc)
		} else {
			predicted = int64(rc) * int64(oc)
		}
	}
	if predicted > int64(maxRequirementGroups) {
		return acc, false
	}
	return acc.And(next), true
}

// combineWithInterfaces ANDs acc with the requirement lookup returns for
// each of obj's implemented interfaces, used for both the type-level
// requirement (lookup reads the interface's own directives) and a field's
// (lookup reads the same-named interface field's). Interface names are
// deduplicated first: `type Dog implements Pet` plus `extend type Dog
// implements Pet` gives Interfaces [Pet, Pet], and ANDing Pet's requirement
// with itself would square its own group count rather than counting it
// once. gqlparser refuses that SDL since v2.5.64; the dedup stays, as it
// costs a map per type at build and an older or patched parser would square
// the count again. Combining stops at the first product that would exceed the cap,
// reporting one error for coord rather than repeating the same explosion
// for every remaining interface; capped reports whether that happened.
func (b *schemaBuilder) combineWithInterfaces(coord string, acc Requirement, interfaces []string, lookup func(*ast.Definition) ast.DirectiveList) (req Requirement, capped bool) {
	seen := make(map[string]bool, len(interfaces))
	for _, iname := range interfaces {
		if seen[iname] {
			continue
		}
		seen[iname] = true
		idef := b.ast.Types[iname]
		if idef == nil {
			continue
		}
		r, _, rcapped := b.requirementOf(lookup(idef))
		if rcapped {
			// r is not trustworthy (see requirementOf): the interface's own
			// occurrences already exceeded the cap before we ever got to
			// combine it with acc, so there is nothing valid left to AND.
			b.capExceeded(coord)
			return acc, true
		}
		combined, within := andCapped(acc, r)
		if !within {
			b.capExceeded(coord)
			return acc, true
		}
		acc = combined
	}
	return acc, false
}

// capExceeded reports coord's effective requirement as over the cap and
// remembers it, so validateAuthCoverage does not add a "declares no
// authorization" error per field of it: the stored requirement is zero only
// because the cap stopped it, and those errors would bury the real cause.
func (b *schemaBuilder) capExceeded(coord string) {
	// The set, not one name: the cap is on the effective requirement, which
	// combines a field's own declarations with its type's and its interfaces'
	// and may draw on more than one spelling. Naming whichever occurrence
	// happened to overflow would point at an arbitrary one of them.
	names := make([]string, 0, len(b.reqDirectives))
	for _, rd := range b.reqDirectives {
		names = append(names, "@"+rd.name)
	}
	b.errorf("%s: effective requirement from %s has more than %d groups", coord, strings.Join(names, ", "), maxRequirementGroups)
	if b.authCapped == nil {
		b.authCapped = make(map[string]bool)
	}
	b.authCapped[coord] = true
}

// resolveAuthRequirements stores each bound field's effective requirement on
// its fieldDef and each object's type-level one on its objectType. Every input
// is schema-level and immutable after build, so the value is identical on
// every path that reaches a field -- which is what keeps a memoized selection
// set shared between parents safe to index once.
//
// When an object's own type-level combination already exceeds the cap, its
// fields are skipped entirely rather than each recomputing (and re-reporting)
// the same explosion: every field would inherit the oversized type-level
// value, and one error per field would bury the coordinate that actually
// caused it.
func (b *schemaBuilder) resolveAuthRequirements(s *Schema) {
	for name, obj := range s.objects {
		typeReq, _, typeCapped := b.requirementOf(obj.def.Directives)
		if typeCapped {
			// typeReq is not trustworthy (see requirementOf): the object's
			// own occurrences alone already exceeded the cap, so there is
			// nothing valid to combine with its interfaces or hand to any
			// field, and obj.requires is left at its zero value.
			b.capExceeded(name)
			continue
		}
		typeReq, capped := b.combineWithInterfaces(name, typeReq, obj.def.Interfaces, func(idef *ast.Definition) ast.DirectiveList {
			return idef.Directives
		})
		obj.requires = typeReq
		if capped {
			continue
		}

		for _, fd := range obj.fields {
			coord := coordinate(name, fd.name)
			req, _, fieldCapped := b.requirementOf(fd.def.Directives)
			if fieldCapped {
				b.capExceeded(coord)
				continue
			}
			req, within := andCapped(req, typeReq)
			if !within {
				b.capExceeded(coord)
				continue
			}
			req, _ = b.combineWithInterfaces(coord, req, obj.def.Interfaces, func(idef *ast.Definition) ast.DirectiveList {
				if ifd := idef.Fields.ForName(fd.name); ifd != nil {
					return ifd.Directives
				}
				return nil
			})
			fd.requires = req
		}
	}
}

// validateAuthCoverage fails the build for any bound field that has no
// effective requirement and no @public, when RequireAuthCoverage is on. It
// reads fieldDef.requires -- the same value shapeBuilder.field enforces -- so a
// field is covered exactly when authorization actually guards it. Exemption
// stays explicit: @public on the field or on its own object type, never
// inherited from an interface. The one other exemption is a field this
// module added for the author, which they cannot annotate; see
// bindhook.CoverageExempt.
func (b *schemaBuilder) validateAuthCoverage(s *Schema) {
	if !b.authCoverage {
		return
	}
	for name, obj := range s.objects {
		if strings.HasPrefix(name, "__") {
			continue
		}
		if obj.def.Directives.ForName("public") != nil {
			continue
		}
		for _, fd := range obj.fields {
			if strings.HasPrefix(fd.name, "__") {
				continue
			}
			if fd.def.Directives.ForName("public") != nil {
				continue
			}
			if !fd.requires.IsZero() {
				continue
			}
			if b.authCapped[name] || b.authCapped[coordinate(name, fd.name)] {
				continue
			}
			if b.coverageExempt[coordinate(name, fd.name)] {
				continue
			}
			b.errorf("field %s declares no authorization; add @requiresScopes or @public", coordinate(obj.name, fd.name))
		}
	}
}

// checkRequirementDirectives shape-checks every occurrence of every declared
// requirement directive on coord, not just the first ds.ForName match: a
// repeatable directive or an extension can add a second occurrence gqlparser
// never folds into the first (see requirementOf), and a malformed one must
// fail the build exactly like a malformed first occurrence would.
func (b *schemaBuilder) checkRequirementDirectives(coord string, ds ast.DirectiveList) {
	for _, rd := range b.reqDirectives {
		if rd.shape == scopesMarker {
			// No argument, so no literal to shape-check.
			continue
		}
		for _, d := range ds.ForNames(rd.name) {
			arg := d.Arguments.ForName(rd.arg)
			valid := false
			switch rd.shape {
			case ScopesNested:
				valid = scopesShapeValid(arg)
			case ScopesAllOf, ScopesAnyOf:
				valid = flatScopesValid(arg)
			}
			if valid {
				continue
			}
			if rd.shape == ScopesNested {
				b.errorf("%s: @%s %s must be a non-empty list of non-empty lists of strings", coord, rd.name, rd.arg)
			} else {
				b.errorf("%s: @%s %s must be a non-empty list of strings", coord, rd.name, rd.arg)
			}
		}
	}
}

// flatScopesValid accepts a non-empty list of string literals, which is what
// ScopesAllOf and ScopesAnyOf read.
func flatScopesValid(arg *ast.Argument) bool {
	if arg == nil || arg.Value == nil || arg.Value.Kind != ast.ListValue || len(arg.Value.Children) == 0 {
		return false
	}
	for _, elem := range arg.Value.Children {
		if elem.Value == nil || elem.Value.Kind != ast.StringValue {
			return false
		}
	}
	return true
}

// scopesShapeValid reports whether arg's value is a non-empty ListValue of
// non-empty ListValues of StringValue leaves — the literal shape
// [[String!]!]! takes on the wire, since gqlparser does not check it itself.
func scopesShapeValid(arg *ast.Argument) bool {
	if arg == nil || arg.Value == nil || arg.Value.Kind != ast.ListValue || len(arg.Value.Children) == 0 {
		return false
	}
	for _, outer := range arg.Value.Children {
		inner := outer.Value
		if inner == nil || inner.Kind != ast.ListValue || len(inner.Children) == 0 {
			return false
		}
		for _, elem := range inner.Children {
			if elem.Value == nil || elem.Value.Kind != ast.StringValue {
				return false
			}
		}
	}
	return true
}
