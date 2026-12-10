package graphql

import (
	"encoding/json"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/vektah/gqlparser/v2/ast"

	"github.com/syssam/graphql-go/internal/jsonr"
)

// coerceVariables implements CoerceVariableValues from the specification:
// missing variables take their default, non-null variables must be present
// and non-null, and every provided value is validated against its declared
// input type. The returned map holds raw (still untyped) values that the
// argument decoders consume.
func (s *Schema) coerceVariables(op *ast.OperationDefinition, raw map[string]any) (map[string]any, *Error) {
	// When the request supplies every declared variable and no other, the
	// coerced map is the decoded one: nothing is defaulted and nothing
	// dropped, and the values are handed on as they are either way. That is
	// the ordinary request, so it is validated in place rather than copied
	// into a second map entry by entry.
	out, fresh := raw, false
	if !suppliesExactly(op, raw) {
		out, fresh = make(map[string]any, len(op.VariableDefinitions)), true
	}
	for _, vd := range op.VariableDefinitions {
		v, has := raw[vd.Variable]
		if !has {
			if vd.DefaultValue != nil {
				dv, err := astJSON(vd.DefaultValue, nil)
				if err != nil {
					return nil, variableError(vd, "has an invalid default value: %v", err)
				}
				out[vd.Variable] = dv
				continue
			}
			if vd.Type.NonNull {
				return nil, variableError(vd, "of required type %q was not provided.", vd.Type.String())
			}
			continue
		}
		if v == nil {
			if vd.Type.NonNull {
				return nil, variableError(vd, "of non-null type %q must not be null.", vd.Type.String())
			}
			if fresh {
				out[vd.Variable] = nil
			}
			continue
		}
		if !s.validInput(vd.Type, v) {
			if err := s.validateInput(vd.Type, v, &inputPath{name: "$" + vd.Variable}); err != nil {
				return nil, variableError(vd, "got invalid value %s; %v", describeJSON(v), err)
			}
		}
		if fresh {
			out[vd.Variable] = v
		}
	}
	return out, nil
}

// suppliesExactly reports whether raw holds every variable op declares and
// nothing else. The counts are compared first: equal counts with every
// declared name present leaves no room for an undeclared one.
func suppliesExactly(op *ast.OperationDefinition, raw map[string]any) bool {
	if len(raw) != len(op.VariableDefinitions) {
		return false
	}
	for _, vd := range op.VariableDefinitions {
		if _, ok := raw[vd.Variable]; !ok {
			return false
		}
	}
	return true
}

// variableDefaultErrors reports every variable default in doc that does not
// coerce to its variable's type. gqlparser checks a default's kind -- a string
// for an Int is refused -- and not its value, so an Int out of range or a
// custom scalar's own refusal reached execution: the operation ran, and the
// default failed whichever field used it, where the same value written as a
// literal argument is a validation error.
func (s *Schema) variableDefaultErrors(doc *ast.QueryDocument) []*Error {
	var errs []*Error
	for _, op := range doc.Operations {
		for _, vd := range op.VariableDefinitions {
			if vd.DefaultValue == nil {
				continue
			}
			dv, err := astJSON(vd.DefaultValue, nil)
			if err == nil && dv != nil && !s.validInput(vd.Type, dv) {
				err = s.validateInput(vd.Type, dv, &inputPath{name: "$" + vd.Variable})
			}
			if err != nil {
				errs = append(errs, variableError(vd, "has an invalid default value: %v", err).WithCode(CodeValidationFailed))
			}
		}
	}
	return errs
}

func variableError(vd *ast.VariableDefinition, format string, args ...any) *Error {
	e := Errorf("Variable \"$%s\" "+format, append([]any{vd.Variable}, args...)...).WithCode(CodeBadUserInput)
	if vd.Position != nil {
		e.Locations = []Location{{Line: vd.Position.Line, Column: vd.Position.Column}}
	}
	return e
}

// validInput is validateInput's verdict without its message: it builds no
// path, and visits an input object's own keys rather than every declared
// field, which for an ent-style WhereInput is two against a hundred. It may
// refuse more than validateInput does, never less; a refusal is re-checked
// there, which also gives the error the same wording and order as ever.
func (s *Schema) validInput(t *ast.Type, v any) bool {
	if v == nil {
		return !t.NonNull
	}
	if t.Elem != nil {
		items, isList := v.([]any)
		if !isList {
			return s.validInput(t.Elem, v)
		}
		for _, it := range items {
			if !s.validInput(t.Elem, it) {
				return false
			}
		}
		return true
	}
	in := s.inputs[t.NamedType]
	if in == nil {
		// Not an input object: scalars and enums hold no path to build,
		// so the full check costs nothing extra.
		return s.validateInput(t, v, nil) == nil
	}
	m, ok := v.(map[string]any)
	if !ok || (in.oneOf && len(m) != 1) {
		return false
	}
	for name, fv := range m {
		fd := in.fields[name]
		if fd == nil || (in.oneOf && fv == nil) || !s.validInput(fd.Type, fv) {
			return false
		}
	}
	for _, name := range in.required {
		if _, present := m[name]; !present {
			return false
		}
	}
	return true
}

// inputInfo is what validInput needs of an input object, indexed once.
type inputInfo struct {
	fields   map[string]*ast.FieldDefinition
	required []string // non-null with no default
	oneOf    bool
}

func indexInputs(schema *ast.Schema) map[string]*inputInfo {
	out := map[string]*inputInfo{}
	for name, def := range schema.Types {
		if def.Kind != ast.InputObject {
			continue
		}
		in := &inputInfo{fields: make(map[string]*ast.FieldDefinition, len(def.Fields)), oneOf: def.Directives.ForName("oneOf") != nil}
		for _, fd := range def.Fields {
			in.fields[fd.Name] = fd
			if fd.Type.NonNull && fd.DefaultValue == nil {
				in.required = append(in.required, fd.Name)
			}
		}
		out[name] = in
	}
	return out
}

// inputPath is where validateInput has got to in a value: the name it was
// given for the whole, then a field or a list index for each level below. It
// is kept as a link back to the level above, on the stack of the call that
// made it, and written out only by the error that names it. Written out on
// the way down instead, as it was, every level built a string one step longer
// than its parent's whether or not anything was wrong beneath it: refusing a
// variable nested 9 900 deep allocated 207 MB for a path of 40 KB.
type inputPath struct {
	parent *inputPath
	// name is a field's, or the whole value's at the root; an element of a
	// list has none and is its index.
	name  string
	index int
}

func (p *inputPath) width() int {
	switch {
	case p.parent == nil:
		return len(p.name)
	case p.name != "":
		return 1 + len(p.name)
	}
	return 2 + len(strconv.Itoa(p.index))
}

// String is the path as a variable error has always written it:
// $v.field[3].other.
func (p *inputPath) String() string {
	n := 0
	for q := p; q != nil; q = q.parent {
		n += q.width()
	}
	b := make([]byte, n)
	for q := p; q != nil; q = q.parent {
		n -= q.width()
		switch at := b[n:n]; {
		case q.parent == nil:
			_ = append(at, q.name...)
		case q.name != "":
			_ = append(append(at, '.'), q.name...)
		default:
			_ = append(strconv.AppendInt(append(at, '['), int64(q.index), 10), ']')
		}
	}
	return string(b)
}

// validateInput checks a raw JSON-shaped value against an input type without
// producing a typed value. It mirrors the checks the typed decoders perform
// so that variable errors are reported before execution starts. path is nil
// for a caller that wants the verdict and not the message.
func (s *Schema) validateInput(t *ast.Type, v any, path *inputPath) error {
	if v == nil {
		if t.NonNull {
			return fmt.Errorf("Expected non-nullable type %q not to be null at %s.", t.String(), path.String())
		}
		return nil
	}
	if t.Elem != nil {
		items, isList := v.([]any)
		if !isList {
			return s.validateInput(t.Elem, v, path)
		}
		for i, it := range items {
			if err := s.validateInput(t.Elem, it, &inputPath{parent: path, index: i}); err != nil {
				return err
			}
		}
		return nil
	}
	def := s.ast.Types[t.NamedType]
	if def == nil {
		return fmt.Errorf("unknown type %q", t.NamedType)
	}
	switch def.Kind {
	case ast.Scalar:
		if validate := s.reg.leafValidators[def.Name]; validate != nil {
			if err := validate(v); err != nil {
				return fmt.Errorf("%w at %s.", err, path.String())
			}
		}
		return nil
	case ast.Enum:
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("Enum %q cannot represent non-string value: %s at %s.", def.Name, describeRaw(v), path.String())
		}
		if def.EnumValues.ForName(str) == nil {
			return fmt.Errorf("Value %q does not exist in %q enum at %s.", str, def.Name, path.String())
		}
		return nil
	case ast.InputObject:
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("Expected type %q to be an object at %s.", def.Name, path.String())
		}
		// A OneOf Input Object arriving whole from a variable is never seen by
		// the validator, which only inspects literals.
		if def.Directives.ForName("oneOf") != nil {
			if len(m) != 1 {
				return fmt.Errorf("OneOf Input Object %q must specify exactly one key at %s.", def.Name, path.String())
			}
			for name, fv := range m {
				if fv == nil {
					return fmt.Errorf("Field %q must be non-null at %s.", def.Name+"."+name, path.String())
				}
			}
		}
		for name := range m {
			if def.Fields.ForName(name) == nil {
				return fmt.Errorf("Field %q is not defined by type %q at %s.", name, def.Name, path.String())
			}
		}
		for _, fd := range def.Fields {
			fv, present := m[fd.Name]
			if !present {
				if fd.Type.NonNull && fd.DefaultValue == nil {
					return fmt.Errorf("Field %q of required type %q was not provided at %s.", fd.Name, fd.Type.String(), path.String())
				}
				continue
			}
			if err := s.validateInput(fd.Type, fv, &inputPath{parent: path, name: fd.Name}); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("type %q is not an input type", def.Name)
}

// describeJSON renders a raw value compactly for error messages.
func describeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return describeRaw(v)
	}
	const limit = 200
	if len(b) > limit {
		// Cut on a rune boundary: half a rune made the error message, and the
		// response carrying it, invalid UTF-8.
		cut := limit
		for cut > 0 && !utf8.RuneStart(b[cut]) {
			cut--
		}
		return string(b[:cut]) + "..."
	}
	return string(b)
}

// decodeVariables parses the request's variables JSON with number precision
// preserved.
//
// It goes through internal/jsonr rather than encoding/json, which decodes
// into map[string]any by reflection: two scalar variables cost a microsecond
// and seventeen allocations there, two fifths of a small request, on the path
// every client that parameterises its queries takes. jsonr produces the same
// values -- FuzzObject holds it to that -- for about a tenth of the time.
func decodeVariables(raw json.RawMessage) (map[string]any, error) {
	vars, err := jsonr.Object(raw)
	if err != nil {
		return nil, fmt.Errorf("variables must be a JSON object: %w", err)
	}
	if vars == nil {
		vars = map[string]any{}
	}
	return vars, nil
}

// valueHasVariables reports whether an argument value references a variable
// anywhere in its tree.
func valueHasVariables(v *ast.Value) bool {
	if v == nil {
		return false
	}
	if v.Kind == ast.Variable {
		return true
	}
	for _, c := range v.Children {
		if valueHasVariables(c.Value) {
			return true
		}
	}
	return false
}

// astJSON evaluates an AST value the way a transport would have decoded
// JSON: integers and floats become json.Number so custom scalars see the
// same representation for literals and variables.
func astJSON(v *ast.Value, vars map[string]any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch v.Kind {
	case ast.Variable:
		return v.Value(vars)
	case ast.IntValue, ast.FloatValue:
		return json.Number(v.Raw), nil
	case ast.StringValue, ast.BlockValue, ast.EnumValue:
		return v.Raw, nil
	case ast.BooleanValue:
		return strconv.ParseBool(v.Raw)
	case ast.NullValue:
		return nil, nil
	case ast.ListValue:
		out := make([]any, 0, len(v.Children))
		for _, c := range v.Children {
			elem, err := astJSON(c.Value, vars)
			if err != nil {
				return nil, err
			}
			out = append(out, elem)
		}
		return out, nil
	case ast.ObjectValue:
		out := make(map[string]any, len(v.Children))
		for _, c := range v.Children {
			if c.Value != nil && c.Value.Kind == ast.Variable {
				if _, ok := vars[c.Value.Raw]; !ok {
					continue
				}
			}
			elem, err := astJSON(c.Value, vars)
			if err != nil {
				return nil, err
			}
			out[c.Name] = elem
		}
		return out, nil
	default:
		return v.Value(vars)
	}
}

// fieldArguments returns the field's arguments with defaults applied and
// numbers normalised to json.Number.
//
// It walks the AST itself rather than calling ast.Field.ArgumentMap, which
// evaluates every literal through gqlparser's Value. That does two things this
// cannot have. It **panics** on an integer literal wider than int64 --
// strconv.ParseInt out of range -- and validation cannot save us there: Int
// and Float reject an oversized literal, but a custom scalar accepts anything
// by definition, so `{ f(v: 123456789012345678901234567890) }` against any
// schema declaring a custom scalar argument is a client-supplied panic on the
// request path, reachable at plan compile as well as at execution. And it
// rounds a float literal through float64, so 9007199254740993.0 reaches a
// custom scalar as 9.007199254740992e+15 inlined and exactly as written when
// sent as a variable -- the same value decoding differently depending on
// whether the client parameterised it, which is precisely what astJSON exists
// to prevent for a Decimal or a big-integer scalar.
//
// The walk below is arg2map's own logic with astJSON in place of Value: an
// argument the query supplies wins, a variable that is absent from vars leaves
// the argument unset so its default applies, and everything else falls back to
// the definition's default. astJSON keeps an integer or float literal as
// json.Number carrying its original text, so neither failure is reachable.
func fieldArguments(f *ast.Field, vars map[string]any) (map[string]any, error) {
	defs := f.Definition.Arguments
	if len(defs) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(defs))
	for _, def := range defs {
		val, has, err := argumentValue(f, def, vars)
		if err != nil {
			return nil, err
		}
		if has {
			out[def.Name] = val
		}
	}
	return out, nil
}

// argumentValue is the value one argument of f takes, and whether it takes
// one at all. It is the rule of the paragraph above for a single argument,
// apart so that the cost walk, which prices a page size, reads the argument
// the resolver will be handed and not one of its own working out.
func argumentValue(f *ast.Field, def *ast.ArgumentDefinition, vars map[string]any) (val any, has bool, err error) {
	if supplied := f.Arguments.ForName(def.Name); supplied != nil {
		if supplied.Value.Kind == ast.Variable {
			val, has = vars[supplied.Value.Raw]
		} else {
			if val, err = astJSON(supplied.Value, vars); err != nil {
				return nil, false, fmt.Errorf("argument %q: %w", def.Name, err)
			}
			has = true
		}
	}
	if !has && def.DefaultValue != nil {
		if val, err = astJSON(def.DefaultValue, vars); err != nil {
			return nil, false, fmt.Errorf("argument %q default: %w", def.Name, err)
		}
		has = true
	}
	return val, has, nil
}
