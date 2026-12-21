package graphql

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/vektah/gqlparser/v2/ast"
)

// QueryCost is a Shopify / GitHub-style cost model computed from the
// compiled plan and variable values, before resolvers run.
//
// A field costs FieldWeight[Type.field] (default 1) plus the cost of its
// sub-selection multiplied by the list size. List size is the largest
// positive ListArguments value sent (default "first", "last"), or
// DefaultListSize when the field returns a list and neither argument is
// present. __typename is free, and so are __schema and __type with all they
// select: see WithMaxDepth.
//
// The schema can declare the same model with the demand-control directives
// of Apollo and IBM's cost specification, which the build reads when the SDL
// declares them (bare, or under a federation @link spelling) and which apply
// only here, under WithQueryCost:
//
//   - @cost(weight:) on a field is its weight, and on an object, scalar or
//     enum is the weight of every field returning that type that has no
//     @cost of its own; a field returning an interface or union weighs what
//     its costliest member declares, a member without @cost weighing one.
//     An entry in FieldWeight wins over
//     either. The weight is the field's, charged once, not once per list
//     element as Apollo's router charges it.
//   - @listSize(assumedSize:) replaces DefaultListSize for the field, and
//     slicingArguments replaces ListArguments, largest value still winning.
//     sizedFields sends the field's page size to the named lists of the type
//     it returns and to nothing else, whether or not Connections is set;
//     a field that is itself a list is priced at DefaultListSize of them.
//     A field without @listSize inherits its interfaces', and two that
//     differ are a NewSchema error.
//     requireOneSlicingArgument is not enforced: a field with none of its
//     slicing arguments is priced by assumedSize or DefaultListSize, and
//     one with several by the largest.
//
// @cost on an argument or input field is checked and not priced. A malformed
// argument to either directive is a NewSchema error.
//
// Experimental: what a field means, and its default, may change before v1;
// adding a field will not break a caller. See docs/api-stability.md.
type QueryCost struct {
	// Max is the maximum allowed cost. Zero means unlimited.
	Max int
	// DefaultListSize is used when a list field has no first/last.
	// Zero is treated as 10.
	DefaultListSize int
	// ListArguments names the arguments that bound a connection or list.
	// Empty means first, last.
	ListArguments []string
	// FieldWeight overrides the default weight of 1 for a schema
	// coordinate such as "Query.search", and the field's @cost.
	FieldWeight map[string]int
	// Report writes extensions.cost on every response, including operations
	// rejected by Max. Operations refused by WithMaxDepth/WithMaxComplexity
	// are rejected before a plan exists and so carry no cost.
	Report bool
	// Connections prices a Relay connection by the page size it asked for.
	// first/last sit on the connection field, one level above the edges list
	// they bound, so without this the arguments are invisible to the cost and
	// every connection is charged DefaultListSize whether it asked for one
	// element or a thousand.
	//
	// It is off by default because turning it on changes the number an
	// existing deployment has set its Max against.
	Connections bool
	// Actual also reports actualQueryCost, summed from the fields that were
	// really resolved rather than from assumed list sizes. Requested cost has
	// to guess how long a list will be; actual cost counts it, so the two
	// together say whether DefaultListSize is set anywhere near reality.
	//
	// It costs one integer add per resolved field on the write path, which is
	// why it is separate from Report rather than implied by it.
	Actual bool
}

// Validate reports each FieldWeight key that prices nothing in s, one error per
// key in key order, joined. A weight is looked up by the object type that owns
// the field, so a typo, a field since renamed, and a key on an interface (whose
// fields are priced under each implementing object) all fall back to weight 1
// without a word; so does a key on an introspection type, which is never
// priced. NewExecutor logs the same finding once per process: call Validate
// from a start-up check or a test to fail on it instead.
//
// It reads only FieldWeight, and a nil Schema reports nothing.
func (c QueryCost) Validate(s *Schema) error {
	if s == nil {
		return nil
	}
	keys := make([]string, 0, len(c.FieldWeight))
	for k := range c.FieldWeight {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var errs []error
	for _, k := range keys {
		if reason := s.weightKeyProblem(k); reason != "" {
			errs = append(errs, fmt.Errorf("graphql: QueryCost.FieldWeight %q %s", k, reason))
		}
	}
	return errors.Join(errs...)
}

// weightKeyProblem says why a FieldWeight key prices nothing, or is empty
// when it prices a field of an object type.
func (s *Schema) weightKeyProblem(key string) string {
	typeName, field, ok := strings.Cut(key, ".")
	if !ok || typeName == "" || field == "" {
		return `is not a "Type.field" coordinate`
	}
	def := s.ast.Types[typeName]
	switch {
	case strings.HasPrefix(typeName, "__"):
		return "names an introspection type, which is never priced"
	case def == nil:
		return "names no type in the schema"
	case def.Kind == ast.Interface:
		return "names an interface, and a weight is read under the object type that implements it: key each implementer"
	case def.Kind != ast.Object:
		return "names " + kindPhrase(def.Kind) + ", which has no fields to price"
	case def.Fields.ForName(field) == nil:
		return "names no field of " + typeName
	}
	return ""
}

func kindPhrase(k ast.DefinitionKind) string {
	switch k {
	case ast.Union:
		return "a union"
	case ast.Enum:
		return "an enum"
	case ast.Scalar:
		return "a scalar"
	case ast.InputObject:
		return "an input object"
	}
	return "a " + strings.ToLower(string(k))
}

func (c QueryCost) listArgs() []string {
	if len(c.ListArguments) == 0 {
		return []string{"first", "last"}
	}
	return c.ListArguments
}

func (c QueryCost) defaultList() int {
	if c.DefaultListSize <= 0 {
		return 10
	}
	return c.DefaultListSize
}

// fieldWeight is FieldWeight's entry for fd, else the field's @cost when sdl,
// else 1.
func (c QueryCost) fieldWeight(fd *fieldDef, sdl bool) int {
	if c.FieldWeight != nil {
		if w, ok := c.FieldWeight[coordinate(fd.object.name, fd.name)]; ok {
			return w
		}
	}
	if sdl && fd.cost != nil && fd.cost.hasWeight {
		return fd.cost.weight
	}
	return 1
}

// WithMaxComplexity rejects operations whose static field count (aliases
// included) exceeds n. Zero, the default, means unlimited. __schema and
// __type count as one field each: see WithMaxDepth.
func WithMaxComplexity(n int) ExecutorOption {
	return func(e *Executor) { e.maxComplexity = n }
}

// WithMaxDepth rejects operations whose selection nesting exceeds n.
// Zero, the default, means unlimited.
//
// __schema and __type count as one level, whatever they select, here and in
// WithMaxComplexity, and cost nothing in QueryCost. These limits are set against an API's own
// queries, and the introspection query IDEs and client generators send nests
// its type references seven levels deep, so charging it would lock the tools
// out of any API that sets them. Introspection is bounded instead by
// graphql-js's MaxIntrospectionDepth rule: a path may pass through at most two
// of fields, interfaces, possibleTypes and inputFields. A public API should
// still DisableIntrospection.
func WithMaxDepth(n int) ExecutorOption {
	return func(e *Executor) { e.maxDepth = n }
}

// WithMaxPlanFields rejects an operation whose plan would hold more than n
// fields, counting a field selected on an interface or union once for each
// concrete type it could be. Zero, the default, means unlimited.
//
// It bounds what WithMaxComplexity does not. Complexity counts the fields a
// query selects, and the plan compiled from it holds each of them once for
// every possible type of what it is selected on: 990 aliases on an interface
// with 5 000 implementers are a complexity of 991 and a plan of 4.95 million
// fields, which measured 4.6 s and 952 MB to compile. A plan field is roughly
// 176 bytes, so n fields are about n × 176 bytes for one plan, 18 MB at
// 100 000. Set n to the implementers of the widest interface a client can
// select on times the fields a real query selects there, and not far above
// it. There is no default because that product belongs to a schema: a number
// that suits ten implementers refuses ordinary queries on five thousand.
//
// The count is taken from the document before anything is compiled, and for
// an operation within the limit it is exactly the number of fields the plan
// holds. One over it is refused with COMPLEXITY_LIMIT_EXCEEDED, and the
// count stops there, so refusing costs about what n allows -- or a document's
// worth of fields, where that is more -- however large the plan would have
// been. The number in the error is then how far the count got; an operation
// small enough to count in full is told its own.
//
// __schema and __type are counted with everything they select, unlike in
// WithMaxDepth: what they select is in the plan. The introspection query an
// IDE sends is 64 fields.
//
// This is not one of the limits ExecutorStats.RequestsUnbounded reports on.
// It bounds what a request costs to plan, not what it asks resolvers to do.
func WithMaxPlanFields(n int) ExecutorOption {
	return func(e *Executor) { e.maxPlanFields = n }
}

// WithMaxResponseBytes bounds the size of each response's data: one query or
// mutation, or one subscription event. A response over the limit has null
// data and a single RESPONSE_TOO_LARGE error in place of any other errors,
// and execution stops resolving fields once it sees the limit passed.
//
// A response is rejected when its finished data is over the limit, or when
// the limit was passed at any point while executing: execution was cut short
// from then on, so the result is rejected even if null bubbling later
// discarded the bytes that passed it. While executing, a field other than
// __typename is checked before it is written, so each buffer being written
// concurrently can pass the limit by about one field's output before execution
// notices. The errors list is not counted. Zero means unlimited. The default
// is 64 MiB, which measured no cost distinguishable from no limit.
func WithMaxResponseBytes(n int64) ExecutorOption {
	return func(e *Executor) { e.maxResponseBytes = n }
}

// WithMaxErrors bounds how many errors one response carries. Past n, field
// errors are dropped, and a single ERROR_LIMIT_EXCEEDED error is appended in
// their place; the data is unaffected. A dropped error is not presented or
// given a path, except that concurrent fields racing the limit may be
// presented before they are dropped, so a presenter that logs can run a few
// more than n times. Errors that explain why a request stopped (cancellation,
// timeout, an oversized response) are always kept. Request errors from
// parsing and validation are cut the same way. Which field errors are kept is
// the order they were recorded in, which for concurrent fields is not
// deterministic. Zero means unlimited. The default is 1000: generous enough
// that a list with a failed field on each of hundreds of rows keeps every
// error, bounded enough that a million failing elements do not become a
// million errors in memory.
func WithMaxErrors(n int) ExecutorOption {
	return func(e *Executor) { e.maxErrors = n }
}

// WithMaxTokens caps the tokens a document may have: parsing stops at the
// limit and the request is refused with GRAPHQL_PARSE_FAILED. Parsing and
// validation run before WithMaxDepth, WithMaxComplexity and WithQueryCost
// can, on every document, valid or not, and gqlparser's default rules are
// not all linear in it, so this and WithMaxNesting are what bound that work.
// Zero means unlimited, which leaves gqlparser's recursive parser bounded
// only by the request body: about a million levels of [ overflows the
// goroutine stack, which no recover catches, and the transports' 1 MiB
// default body keeps a document under that. The default is 15 000, gqlgen's
// and Apollo Router's.
func WithMaxTokens(n int) ExecutorOption {
	return func(e *Executor) { e.maxTokens = n }
}

// WithMaxNesting caps how deeply a document's selection sets, or its input
// value literals, may nest as written: { a { b } } and [[1]] are both 2. A
// deeper document is refused with GRAPHQL_PARSE_FAILED before validation,
// whose ValuesOfCorrectType check does work at every level proportional to
// what is below it. It is not WithMaxDepth: that counts an operation's
// depth after fragments are expanded, this counts the text. Zero means
// unlimited. The default is 100.
func WithMaxNesting(n int) ExecutorOption {
	return func(e *Executor) { e.maxNesting = n }
}

// WithOperationTimeout bounds how long one operation may run: a query or
// mutation from the moment Execute is called, parsing and every interceptor
// included, or one subscription event, never a stream as a whole. Opening a
// subscription is not bounded either — its interceptors, authorization and
// source opener share the context the stream lives on, which a deadline
// would end. Each entry of an HTTP batch is its own operation, so a batch of
// n may take n times the timeout.
//
// At the deadline the operation's context is done, so fields not yet started
// are skipped and resolvers that honour their context return; the response
// keeps the data already written, with OPERATION_TIMEOUT errors where work was
// cut. A resolver's own error is kept in that error's chain, with its
// extensions. It does not force a response out on time: the executor waits
// for every resolver it started, so one that ignores its context still holds
// the response until it returns.
//
// Only this executor's own deadline is OPERATION_TIMEOUT. When a deadline the
// caller set ends execution, the executor reports REQUEST_CANCELLED, and a
// resolver's error for it is passed through unchanged. Zero, the default,
// means no timeout: the right bound depends on the workload, and a wrong
// default would cut short legitimate slow operations.
func WithOperationTimeout(d time.Duration) ExecutorOption {
	return func(e *Executor) { e.operationTimeout = d }
}

// WithQueryCost enables Shopify-style query cost. When c.Max > 0,
// operations above the cap are rejected before execution.
func WithQueryCost(c QueryCost) ExecutorOption {
	return func(e *Executor) {
		cp := c
		e.cost = &cp
	}
}

// rejectIfOverCost is the one limit that depends on variables, so it cannot
// be applied before the plan is compiled the way depth and complexity are.
func (e *Executor) rejectIfOverCost(oc *OperationContext) *Error {
	if e.cost == nil || e.cost.Max <= 0 || oc.plan == nil {
		return nil
	}
	if n := oc.ensureCost(*e.cost); n > e.cost.Max {
		return Errorf("query exceeds cost limit: %d > %d", n, e.cost.Max).
			WithCode(CodeTooComplex).
			WithExtension("requestedQueryCost", n).
			WithExtension("maxQueryCost", e.cost.Max)
	}
	return nil
}

// rejectByMetrics applies the static limits to metrics computed before the
// plan is compiled, so that a query over a limit is never compiled at all.
// It is the only place they are applied: a plan exists only for an operation
// that passed here, under the limits of the one executor whose cache holds
// it, so there is nothing for a second check on the plan to find.
func (e *Executor) rejectByMetrics(m planMetrics) *Error {
	if e.maxComplexity > 0 && m.complexity > e.maxComplexity {
		return Errorf("query exceeds complexity limit: %d > %d", m.complexity, e.maxComplexity).
			WithCode(CodeTooComplex).
			WithExtension("complexity", m.complexity).
			WithExtension("maxComplexity", e.maxComplexity)
	}
	if e.maxDepth > 0 && m.depth > e.maxDepth {
		return Errorf("query exceeds maximum depth: %d > %d", m.depth, e.maxDepth).
			WithCode(CodeMaxDepth).
			WithExtension("depth", m.depth).
			WithExtension("maxDepth", e.maxDepth)
	}
	if e.maxPlanFields > 0 && m.fields > e.maxPlanFields {
		return Errorf("query exceeds plan field limit: %d > %d", m.fields, e.maxPlanFields).
			WithCode(CodeTooComplex).
			WithExtension("planFields", m.fields).
			WithExtension("maxPlanFields", e.maxPlanFields)
	}
	return nil
}

func (e *Executor) attachCost(oc *OperationContext, resp *Response) {
	if e.cost == nil || !e.cost.Report || oc == nil || oc.plan == nil {
		return
	}
	n := oc.ensureCost(*e.cost)
	payload := map[string]any{"requestedQueryCost": n}
	if e.cost.Max > 0 {
		payload["maxQueryCost"] = e.cost.Max
	}
	// An operation rejected before execution resolved nothing, so reporting a
	// zero would read as "this query was free" rather than "it never ran".
	if e.cost.Actual && oc.actualOK {
		payload["actualQueryCost"] = int(oc.actualCost)
	}
	if resp.Extensions == nil {
		resp.Extensions = map[string]any{}
	}
	resp.Extensions["cost"] = payload
}

func (oc *OperationContext) ensureCost(cfg QueryCost) int {
	if oc.costOK {
		return oc.costValue
	}
	oc.costValue = queryCostOf(oc.plan.sel, costWalk{vars: oc.Variables, cfg: cfg, sdl: true})
	oc.costOK = true
	return oc.costValue
}

// costKey memoizes the cost walk. It carries paid as well as the selection
// set: the same *selectionSet costs differently paid and unpaid, so a memo
// keyed on the pointer alone would hand the second visit whatever the first
// one computed.
type costKey struct {
	sel  *selectionSet
	paid bool
}

// costWalk is the state of one cost walk.
type costWalk struct {
	vars map[string]any
	cfg  QueryCost
	// sdl reads @cost and @listSize. It is off for OperationContext.Cost's
	// fallback, which prices an executor that has no cost model.
	sdl bool
	// paid reports that an enclosing connection's page size has already
	// counted the elements of a list at this level.
	//
	// The memo below keys on it, and the reason that is insurance rather than
	// a live bug is one line further down: childPaid is set in exactly one
	// place, and only for a field that is not itself a list. So a selection
	// set shared between two visits is the sub-selection of one AST field
	// node, and paid for it follows from that node alone. Add a second place
	// that sets it, or set it for a list, and the key stops being insurance.
	paid bool
	// memo keeps the walk linear in the plan's DAG rather than in the tree
	// that DAG unfolds to. It lives for exactly one request, because vars and
	// cfg are fixed only within one, and it is shared through the recursion
	// because copying a costWalk copies the map header rather than the map.
	memo map[costKey]int
}

func (w costWalk) withPaid(paid bool) costWalk {
	w.paid = paid
	return w
}

// spec is f's @cost and @listSize when this walk reads them.
func (w costWalk) spec(f *planField) *fieldCostSpec {
	if !w.sdl || f.def == nil {
		return nil
	}
	return f.def.cost
}

func queryCostOf(sel *selectionSet, w costWalk) int {
	if w.memo == nil {
		w.memo = make(map[costKey]int)
	}
	return queryCostMemo(sel, w)
}

func queryCostMemo(sel *selectionSet, w costWalk) int {
	if sel == nil {
		return 0
	}
	key := costKey{sel: sel, paid: w.paid}
	if n, ok := w.memo[key]; ok {
		return n
	}
	n := setCost(sel, w, nil, 0)
	w.memo[key] = n
	return n
}

// setCost sums sel's fields, taking the costliest possible type. A field
// named in sized is a list whose length is size, the enclosing field's page
// size under @listSize(sizedFields:); with sized nil every field prices
// itself.
func setCost(sel *selectionSet, w costWalk, sized []string, size int) int {
	sum := func(fields []*planField) int {
		n := 0
		for _, f := range fields {
			s := -1
			if sized != nil && f.def != nil && slices.Contains(sized, f.def.name) {
				s = size
			}
			n = costAdd(n, fieldCostAs(f, w, s))
		}
		return n
	}
	if sel.byType == nil {
		return sum(sel.fields)
	}
	n := 0
	for _, concrete := range sel.byType {
		n = max(n, sum(concrete.fields))
	}
	return n
}

// fieldCostAs prices one field. w.paid is what stops first: 200 from
// multiplying with the edges list's own default and pricing a page of 200 as
// one of 2000: the connection's page size counted those elements already.
//
// size, when not negative, is the list length an enclosing
// @listSize(sizedFields:) gave f.
func fieldCostAs(f *planField, w costWalk, size int) int {
	if f.kind == fieldTypename || (f.def != nil && isIntrospectionRoot(f.def.name)) {
		return 0
	}
	weight := 1
	if f.def != nil && f.def.object != nil {
		weight = w.cfg.fieldWeight(f.def, w.sdl)
	}
	// A leaf multiplies nothing, so its multiplier need not be computed.
	// Working one out means reading arguments off every scalar field in the
	// query, and scalars are most of the fields in most queries.
	if f.sub == nil {
		return weight
	}

	// The page size pays for the named lists below and is not this field's
	// multiplier: the connection's other fields are priced once.
	if spec := w.spec(f); spec != nil && spec.sized != nil {
		n, ok := pageArg(f, w)
		if !ok {
			n = defaultListSize(f, w)
		}
		set := setCost(f.sub, w.withPaid(false), spec.sized, n)
		// The page size and assumedSize are the named lists', so a field
		// that is itself a list has no length of its own to read: it takes
		// the default list size, or the one an enclosing connection gave it,
		// rather than one.
		if f.def != nil && f.def.typ != nil && f.def.typ.Elem != nil {
			outer := w.cfg.defaultList()
			if size >= 0 {
				outer = size
			}
			set = costMul(set, outer)
		}
		return costAdd(weight, set)
	}

	mult, childPaid := 1, false
	switch isList := f.def != nil && f.def.typ != nil && f.def.typ.Elem != nil; {
	case isList && size >= 0:
		// Sized by the connection above, unless it names a page of its own.
		mult = size
		if n, ok := pageArg(f, w); ok {
			mult = n
		}
	case isList && w.paid:
		// Paid for by the connection above, unless it names a page size of
		// its own: then it is not that connection's edges but a second page,
		// and the client chose its length. Left at one, items(first: 500)
		// cost what items(first: 5) did.
		if n, ok := pageArg(f, w); ok {
			mult = n
		}
	case isList:
		mult = listMultiplier(f, w)
	case w.cfg.Connections:
		if n, ok := pageArg(f, w); ok {
			mult, childPaid = n, true
		}
	}

	// f.sub is non-nil: a leaf returned above.
	return costAdd(weight, costMul(queryCostMemo(f.sub, w.withPaid(childPaid)), mult))
}

// costAdd and costMul saturate rather than wrap. A client picks the page
// sizes, so three nested first: 2147483647 lists are one request away, and a
// wrapped product is negative: under any Max, and a credit to ext/throttle.
func costAdd(a, b int) int {
	switch {
	case b > 0 && a > math.MaxInt-b:
		return math.MaxInt
	case b < 0 && a < math.MinInt-b:
		return math.MinInt
	}
	return a + b
}

// costMul expects m >= 0: every page size and DefaultListSize is at least
// 1, and @listSize(assumedSize: 0) is 0.
func costMul(a, m int) int {
	switch {
	case m == 0:
		return 0
	case a > 0 && a > math.MaxInt/m:
		return math.MaxInt
	case a < 0 && a < math.MinInt/m:
		return math.MinInt
	}
	return a * m
}

func listMultiplier(f *planField, w costWalk) int {
	if n, ok := pageArg(f, w); ok {
		return n
	}
	return defaultListSize(f, w)
}

// defaultListSize is f's @listSize(assumedSize:), else DefaultListSize.
func defaultListSize(f *planField, w costWalk) int {
	if spec := w.spec(f); spec != nil && spec.hasAssumed {
		return spec.assumedSize
	}
	return w.cfg.defaultList()
}

// pageArg returns the largest positive pagination argument on f, reporting
// whether there was one. Only a positive value counts, so first: 0 is priced
// like no first at all, at the default list size: that errs high for a
// request that asks for nothing, never low. The largest wins because a request
// that sends both first and last must be priced at the bigger page, never the
// smaller one the client happened to name first.
func pageArg(f *planField, w costWalk) (int, bool) {
	if f.ast == nil {
		return 0, false
	}
	names := w.cfg.listArgs()
	if spec := w.spec(f); spec != nil && spec.slicing != nil {
		names = spec.slicing
	}
	best, found := 0, false
	for _, name := range names {
		if n, ok := asCostInt(pageValue(f, name, w.vars)); ok && n > 0 && (!found || n > best) {
			best, found = n, true
		}
	}
	return best, found
}

// pageValue is the value the resolver will be handed for the argument name:
// what the client sent wins, null included, and an argument left out, or
// given a variable the request did not set, takes its declared default.
// Pricing only what was written made omitting first cheaper than writing its
// default out.
//
// An argument the query does not write at all is the common case, and its
// default is the one the field's decoder converted when the schema was built:
// converting it again here was an allocation per list field per request.
func pageValue(f *planField, name string, vars map[string]any) any {
	if f.ast.Definition == nil {
		return nil
	}
	if f.ast.Arguments.ForName(name) == nil && f.def != nil && f.def.args != nil {
		for _, st := range f.def.args.setters {
			if st.name == name {
				return st.defaultRaw
			}
		}
		return nil
	}
	def := f.ast.Definition.Arguments.ForName(name)
	if def == nil {
		return nil
	}
	v, _, _ := argumentValue(f.ast, def, vars)
	return v
}

func asCostInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return clampCostInt(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return clampCostInt(i), true
		}
		// Int coercion accepts 5e2 and 500.0 (rawInt64), so the price must
		// too: a page size it cannot read here is priced as DefaultListSize
		// while the resolver still receives the real one.
		f, err := n.Float64()
		if err != nil && !math.IsInf(f, 0) {
			return 0, false
		}
		return floatCostInt(f)
	case float64:
		return floatCostInt(n)
	default:
		return 0, false
	}
}

// floatCostInt clamps before converting, because converting a float64 beyond
// the range of int, or NaN, is implementation defined in Go.
// clampCostInt saturates where int is 32 bits, as floatCostInt does, so a
// page size of 1<<32 is priced as the largest int and not as zero.
func clampCostInt(n int64) int {
	return int(max(min(n, math.MaxInt), math.MinInt))
}

func floatCostInt(n float64) (int, bool) {
	switch {
	case math.IsNaN(n):
		return 0, false
	case n >= math.MaxInt:
		return math.MaxInt, true
	case n <= math.MinInt:
		return math.MinInt, true
	}
	return int(n), true
}
