package compiler

import (
	"context"
	"reflect"

	"github.com/nexssp/kernel/action"

	"github.com/nexssp/flow/compiler/secret"
)

// Expr is the root of the AST. Every node knows how to report its children,
// how to validate its contract (Analyze), and how to lower itself into a
// runnable action (Build). Core never switches on concrete AST types.
type Expr interface {
	Node()
	Children() []Expr
	Analyze(resolver CapabilityResolver) error
	Build(ctx context.Context, bCtx *BuildContext) (action.AnyAction, error)
}

type LiteralExpr struct {
	Val any
	Pos Position
}

func (*LiteralExpr) Node()                            {}
func (*LiteralExpr) Children() []Expr                 { return nil }
func (*LiteralExpr) Analyze(CapabilityResolver) error { return nil }
func (l *LiteralExpr) Build(_ context.Context, bCtx *BuildContext) (action.AnyAction, error) {
	act := action.New("literal", func(_ context.Context, _ any) (any, error) {
		return l.Val, nil
	}).Build()
	return inspectBuiltAction(bCtx, act), nil
}

// ValueExpr evaluates a parsed value against the current pipeline input.
// Unlike a LiteralExpr, it can contain references, collections, and typed
// symbol values that need runtime resolution.
type ValueExpr struct {
	Value *Value
	Pos   Position
}

func (*ValueExpr) Node()                            {}
func (*ValueExpr) Children() []Expr                 { return nil }
func (*ValueExpr) Analyze(CapabilityResolver) error { return nil }

// Atom is a single runtime action call.
type Atom struct {
	Name                  string
	Params                map[string]string
	ParamValues           map[string]any // native symbol values; takes precedence over Params
	Modifiers             []string
	ModifierValues        []ModifierValue  // parallel to Modifiers for quoted or native values
	ModifierSources       []ModifierSource // parallel to Modifiers; same length
	SourceModifiers       []string         // modifiers before AtomAdvise consumers rewrite them
	SourceModifierValues  []ModifierValue  // parallel to SourceModifiers
	DirectInput           *Value           // literal or reference written as a pipeline value
	Args                  map[string]*Value
	ArgSchema             []ArgFieldSpec // copied capability argument types used by runtime guards
	SecretBoundary        bool
	SecretArgBoundary     bool
	SecretRequestType     reflect.Type
	SecretResponseType    reflect.Type
	SecretInputNormalizer bool
	ArgSpreads            []*Value // runtime maps spread into structured arguments
	HasArgumentObject     bool     // true when the atom used parenthesized named arguments
	// NamedPipelineArgs marks a named pipeline argument object as the complete
	// request. The pipeline extension sets this; values resolve against state at runtime.
	NamedPipelineArgs bool
	// preserveInputSecrets is set only for statically checked projection expressions.
	preserveInputSecrets bool
	ProjectionValidated  bool
	Prompt               string
	Targets              []string
	Excludes             []string
	// ConfigInject marks an atom written as `op @config`. For stream
	// sources and operators, fields matching @config.<json_name> values
	// are injected into their parameters at build time.
	ConfigInject bool
	Pos          Position // source position of the atom, for compile-time diagnostics
}

// ModifierSource records where a modifier came from. Both fields are
// free-form strings: core never interprets them. Extensions and the
// parser populate them; `nflow explain` renders them.
//
// Kind is a short category. Reserved values: "atom" for a modifier
// written directly on the atom. Extensions add their own
// ("scope", "profile", "pipeline", …).
//
// Label identifies the specific origin within a kind — a profile name,
// a pipeline name. Empty when the kind alone is enough.
type ModifierSource struct {
	Kind  string
	Label string
}

func (*Atom) Node()            {}
func (*Atom) Children() []Expr { return nil }

// SecretBearing reports whether this call carries secret material under
// the compiler's secret-flow analysis: a secret boundary, a secret-typed
// argument, or a request/response type containing a secret.Value. This is
// the single definition of "secret-bearing" for persistence policy: the
// source runner (runnerAtomAdvisor) refuses to journal or persist
// idempotency for such atoms, and precompiled codegen refuses to generate
// them at all (builder.generatedAtomUnsupportedFeatures). SecretInputNormalizer
// is deliberately excluded: it marks input normalization, not secret
// carriage, so a normalizer-only atom is not persistence-banned.
func (a *Atom) SecretBearing() bool {
	if a == nil {
		return false
	}
	return a.SecretBoundary || a.SecretArgBoundary ||
		secret.TypeContains(a.SecretRequestType) || secret.TypeContains(a.SecretResponseType)
}

// PipeExpr: left -> right.
type PipeExpr struct {
	L, R Expr
	Pos  Position
}

func (*PipeExpr) Node()              {}
func (p *PipeExpr) Children() []Expr { return []Expr{p.L, p.R} }

// BindingExpr names the output of one pipeline step without changing the
// value passed to the next step. The syntax extension parses `step as name`;
// an optional selection block (`as name {new: old, keep}`) narrows the value
// at bind time so both the binding and the flowing payload carry only the
// selected top-level fields.
type BindingExpr struct {
	Inner     Expr
	Name      string
	Selection []SelectionField
	// selectionType is the slimmed descriptor computed by typed analysis
	// (nil until analyzed, or when the producer type is dynamic). Build and
	// precompiled codegen consume it; analysis always runs before lowering.
	selectionType *TypeDescriptor
	// selectionProducerType is the producer struct type recorded by typed
	// analysis for known struct producers (nil otherwise); plan builders
	// resolve field index paths against it.
	selectionProducerType reflect.Type
	Pos                   Position
}

// SelectionField is one entry of an `as name { ... }` selection block:
// New is the field name in the slimmed value, Old the top-level field read
// from the step result (Old == New for a bare `keep` entry).
type SelectionField struct {
	New string
	Old string
	Pos Position
}

// HasSelection reports whether this binding narrows its step result.
func (b *BindingExpr) HasSelection() bool {
	return b != nil && len(b.Selection) > 0
}

// SelectionType returns the slimmed descriptor computed by typed analysis,
// or nil when analysis has not run or the producer type is dynamic.
func (b *BindingExpr) SelectionType() *TypeDescriptor {
	if b == nil {
		return nil
	}
	return b.selectionType
}

// SetSelectionType records the slimmed descriptor computed by typed analysis.
func (b *BindingExpr) SetSelectionType(descriptor *TypeDescriptor) {
	if b != nil {
		b.selectionType = descriptor
	}
}

// SelectionProducerType returns the producer struct type recorded by typed
// analysis, or nil when the producer shape is dynamic or not yet analyzed.
func (b *BindingExpr) SelectionProducerType() reflect.Type {
	if b == nil {
		return nil
	}
	return b.selectionProducerType
}

// SetSelectionProducerType records the producer struct type for plan builders.
func (b *BindingExpr) SetSelectionProducerType(valueType reflect.Type) {
	if b != nil {
		b.selectionProducerType = valueType
	}
}
func (*BindingExpr) Node()              {}
func (b *BindingExpr) Children() []Expr { return []Expr{b.Inner} }

// ParallelExpr: N branches executed concurrently.
type ParallelExpr struct {
	Branches []Expr
	Pos      Position
}

func (p *ParallelExpr) Children() []Expr { return p.Branches }
func (*ParallelExpr) Node()              {}

// ParallelBranchNode marks an expression that runs branches
// concurrently and returns a keyed result map (the core & operator
// and the named `parallel { ... }` block). Typed analysis uses it to
// reject :as=name payload merge on parallel steps (atoms-only until
// F2) without switching on extension node types.
type ParallelBranchNode interface {
	Expr
	ParallelBranches()
}

func (*ParallelExpr) ParallelBranches() {}

// FallbackExpr: left || right.
type FallbackExpr struct {
	L, R Expr
	Pos  Position
}

func (*FallbackExpr) Node()              {}
func (f *FallbackExpr) Children() []Expr { return []Expr{f.L, f.R} }

// ConditionalExpr: cond ? then : else.
type ConditionalExpr struct {
	Cond Expr
	Then Expr
	Else Expr
	Pos  Position
}

func (*ConditionalExpr) Node() {}
func (c *ConditionalExpr) Children() []Expr {
	if c.Else == nil {
		return []Expr{c.Cond, c.Then}
	}
	return []Expr{c.Cond, c.Then, c.Else}
}

// ProjectionExpr: raw content `{ ... }`.
type ProjectionExpr struct {
	Raw       string
	Pos       Position
	Validated bool
	TypeCheck TypedExpressionCheck
	// StaticValues contains projection fields whose values are statically known
	// literals. StaticValueExtractor can derive them from the current Raw source.
	StaticValues         map[string]*Value
	StaticValueExtractor func(raw string, pos Position) map[string]*Value
}

func (*ProjectionExpr) Node()              {}
func (p *ProjectionExpr) Children() []Expr { return nil }
func (*ProjectionExpr) ProjectionOutput()  {}

// StaticObjectOutput exposes only fields whose values are known at compile time.
// Consumers must treat omitted fields as unknown, not as absent at runtime.
type StaticObjectOutput interface {
	StaticObjectValues() map[string]*Value
}

// DeclarationReferenceChild describes a child expression and the statically
// known fields available as its implicit input.
type DeclarationReferenceChild struct {
	Expr        Expr
	InputFields map[string]*Value
}

// DeclarationReferenceChildProvider exposes child-specific input boundaries
// to compile-time declaration-reference validation.
type DeclarationReferenceChildProvider interface {
	DeclarationReferenceChildren(inputFields map[string]*Value) []DeclarationReferenceChild
}

func (p *ProjectionExpr) StaticObjectValues() map[string]*Value {
	if p == nil {
		return nil
	}
	if p.StaticValueExtractor != nil {
		return p.StaticValueExtractor(p.Raw, p.Pos)
	}
	return p.StaticValues
}

// LoopExpr: loop(body) until(condition).
type LoopExpr struct {
	Body  Expr
	Until string
	Pos   Position
}

func (*LoopExpr) Node()              {}
func (l *LoopExpr) Children() []Expr { return []Expr{l.Body} }

// AssertExpr: assert(condition, message).
type AssertExpr struct {
	Condition         string
	Message           string
	MessageExpression string
	Pos               Position
}

func (*AssertExpr) Node()              {}
func (a *AssertExpr) Children() []Expr { return nil }

type ValueKind uint8

const (
	ValueString ValueKind = iota
	ValueBare
	ValueNumber
	ValueBool
	ValueNull
	ValueRef
	ValueMap
	ValueSlice
	ValueTyped
	ValueExpression
)

type Value struct {
	Kind           ValueKind
	Str            string
	preserveString bool // true when a resolved config/CLI string must stay a string
	Num            float64
	Bool           bool
	Ref            string
	Map            []MapEntry
	Spreads        []*Value
	Slice          []*Value
	Typed          any
	Expression     string
	Program        ExpressionProgram
	Pos            Position
}

type MapEntry struct {
	Key   string
	Value *Value
}

func (v *Value) IsWholeStateRef() bool {
	return v != nil && v.Kind == ValueRef && v.Ref == ""
}

func AtomNames(e Expr) []string {
	var out []string
	walkExpr(e, func(node Expr) {
		switch n := node.(type) {
		case *Atom:
			out = append(out, n.Name)
		case *ProjectionExpr:
			out = append(out, "{ projection }")
		}
	})
	return out
}

func walkExpr(e Expr, visit func(Expr)) {
	if e == nil {
		return
	}
	visit(e)
	for _, child := range e.Children() {
		walkExpr(child, visit)
	}
}

// DecoratedExpr wraps any primary with postfix modifiers, so constructs
// like `{ ... }:timeout=5s` and `loop(...) until(...):retry=3` behave
// like atoms for policy purposes. Build lowers Inner and applies the
// modifier chain through the same ModifierTable used for atoms.
type DecoratedExpr struct {
	Inner          Expr
	Modifiers      []string
	ModifierValues []ModifierValue
	Pos            Position
}

func (*DecoratedExpr) Node()              {}
func (d *DecoratedExpr) Children() []Expr { return []Expr{d.Inner} }
