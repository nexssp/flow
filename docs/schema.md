# NFlow schemas

`@schema` declares a reusable object contract. Struct tags describe field names,
validation rules, and optional defaults:

```nflow
@schema PackInput {
  TreeDepth int    `json:"tree_depth" default:"1" validate:"gte=1"`
  Format    string `json:"format"     default:"markdown"`
}

@pipeline pack
  :request-schema=PackInput
  srcpack.pack
@end

{} -> pipeline.pack
```

Place `!` immediately after a field name, as in `Name! string`, to require the
JSON key to be present. This is separate from `validate`: a required marker
accepts a present empty string, zero, or `false` unless an additional validation
rule rejects that value. Validation tags remain available for constraints such
as `email`, `min`, `oneof`, and `dive,required`.

The `:request-schema=PackInput` pipeline-header modifier applies the schema at
every request boundary, before the pipeline's first action. This works for a
programmatic call to the compiled `pipeline.pack` action as well as for a
pipeline invoked by a Flow or CLI listener. The NFlow schema tags remain the
single source of defaults and validation rules; callers do not need a separate
defaulting step. A `:response-schema=PackOutput` modifier validates the result
after the pipeline body without applying defaults. Response schemas must not
declare any `default` tag; the compiler reports a clear error before execution
if one is present, even when its value is empty.

New declarations can put those contracts in the pipeline signature:

```nflow
@pipeline create_order(order_req: !CreateRequest): !CreateResponse
  orders.create(name: (order_req.name))
@end
```

The request parameter may use any valid, non-reserved identifier. In the body,
that name is an immutable lexical binding to the validated request value,
including defaults. It is an ordinary expression in projections and action
arguments, so `name: order_req.name` and `{ name: order_req.name }` need no
wrapper parentheses. Parentheses are only for grouping compound expressions.
`input` remains the original invocation payload, and `.`
remains the current pipeline value. Omit the input type with `()` when only an
output contract is declared, as in `@pipeline status(): StatusResponse`. An
input-only signature can omit the result type, and the existing `@pipeline
NAME` form remains valid when no signature contract is needed. Types name a
declared schema (or an array selector such as `[]CreateRequest`). Prefix a type
with `!` to keep the existing strictness behavior: only that boundary rejects
unknown fields. The request name does not change the single-object pipeline
call or how Flow steps are connected; `->` remains the dataflow operator. A
body-level `as` binding in the same pipeline scope cannot reuse the request
parameter name.

During migration, `:request-schema=...` and `:response-schema=...` remain
supported. A signature and a legacy modifier may declare the same boundary
together only when both the schema selector and strictness agree; conflicting
declarations fail compilation rather than choosing one silently. Existing
modifier-only pipelines therefore need no immediate rewrite.

## Schemas, pipeline arguments, and functions

These features describe different layers. A request schema defines the shape,
defaults, and validation rules for a pipeline's incoming object; a response
schema defines the returned-object contract. A named pipeline argument map
constructs that incoming object at the call site. `@func` is a complementary
helper for a small pure calculation used in a projection, condition, or
argument map—it does not replace a pipeline or either schema boundary. An
included function library can be reused under its `@include` namespace, but
request defaults are still supplied by the request schema. Defaults are applied
before the pipeline body runs, so a function sees the effective defaulted input.

```nflow
@func pricing.taxMinor(subtotalMinor int, ratePercent int) int = subtotalMinor * ratePercent / 100
@schema CheckoutRequest {
  subtotal_minor int `json:"subtotal_minor" default:"2500" validate:"gte=0"`
}
@pipeline checkout
  :request-schema=CheckoutRequest
  { subtotal_minor: .subtotal_minor, tax_minor: pricing.taxMinor(.subtotal_minor, 8) }
@end

{} -> pipeline.checkout
```

Function parameters/results support `int`, `int64`, `float64`, `string`,
`bool`, `any`, arrays `[]T`, and objects `map[string]T`, with nesting; a body
may use `= expression` or a braced, multiline expression block. Use `any` only
for deliberately dynamic JSON values. Collection arguments are converted and
validated recursively against the declared type at call time; collection
results are checked against it.
Inside a braced body, ordered expr-lang `let` bindings may precede a final
expression, which supplies the result. These bindings are local to the function;
the body is not Go syntax and does not allow I/O or workflow actions. See the
[function language reference](language-reference.md#expressions-projections-and-symbols)
for scope and compile-time rules.

Response checks accept typed Go structs as well as maps. The boundary validates
an inspection view produced by `schema.NormalizeObject` and returns the original
Go value unchanged, so a typed result remains typed for callers and later
pipeline composition. The helper follows `encoding/json`: exported fields and
their `json` names are used, `json:"-"` and unexported fields are ignored,
embedded fields follow Go JSON promotion rules, nested structs become nested
maps, nil pointer fields become JSON `null` unless omitted by a tag, and
`omitempty` fields may be absent. A nil top-level value or non-object JSON value
is rejected. Strict response schemas check every JSON-visible top-level field;
permissive schemas allow undeclared fields without projecting them away.

Every boundary accepts `[]Type` selectors, for example
`:request-schema=[]PackInput`, `:in-schema=[]PackInput`,
`:response-schema=[]PackOutput`, and `:out-schema=[]PackOutput`; shared
`:schema=[]Type` applies the same array contract to both boundaries. `Type` may
be a declared schema or supported scalar such as `string`. Flow requires the
selected value to encode as a JSON array and validates each item. Request object
items receive defaults before validation; response items are validated without
defaults. Prefix the selector with `!`, as in `:in-schema=![]PackInput`, to
reject undeclared fields in every object item. Response arrays are returned
unchanged after validation. Request object arrays are passed downstream as
`[]any` of maps after defaults are applied; response arrays preserve the
original value, including its Go type.

By default, fields not listed in a request or response schema are allowed and
preserved. Prefix a schema name with `!` to make only that boundary reject
unknown fields, for example `:request-schema=!PackInput` or
`:response-schema=!PackOutput`. Request and response strictness are independent.
In a pipeline header, `:schema=Name` applies the same schema to both request and
response boundaries; `:schema=!Name` makes both strict. A shared schema must not
declare defaults because response validation never applies them. Use
`:request-schema` and `:response-schema` when the shapes differ or only one
boundary should be validated. For a bodyless GET pipeline, use only
`:response-schema=Name` to preserve the nil request; `:schema` also validates the
request boundary. Do not combine `:schema` with boundary-specific selectors in
one header; Flow rejects the ambiguous combination.

For shorter headers, `:in-schema=PackInput` is an additive alias for
`:request-schema=PackInput`, and `:out-schema=PackOutput` aliases
`:response-schema=PackOutput`. The long forms remain fully supported and are
not deprecated. Do not specify both spellings for the same boundary in one
pipeline header; Flow rejects the duplicate rather than guessing which one wins.

Schemas from an explicitly included module are reusable by their qualified
name; they do not become unqualified declarations in the importing module. If
`memory_types.nflow` declares `@schema ChatTurn`, a caller can write:

```nflow
@include "./memory_types.nflow" AS memory
@pipeline memory_search
  :in-schema=!memory.ChatTurn
  noop
@end
```

The same qualified name is available to `:request-schema`, `:response-schema`,
`:out-schema`, and `schema.validate` in that importing source. A schema declared
locally with the same name remains distinct from `memory.ChatTurn`.

A `default` tag supplies a value only when its JSON field is **absent**. An
explicit value—including `null`, `0`, or an empty slice—is preserved. Defaults
are applied before presence and value checks, so a defaulted `Name!` field is
present by the time requiredness is checked; all resulting values are still
checked against the field's type and validation rules. Malformed defaults are
rejected when the `@schema` declaration is compiled.

## Secret fields

Use the dedicated `secret` field type for credentials and other sensitive
strings. At a request boundary, Flow wraps the incoming wire string in an
opaque Secret value; it is not an ordinary Flow string and cannot be used in
concatenation, formatting, conversions, or other expressions. A secret can be
passed through unchanged only to an action parameter explicitly declared as
`secret`. `http.request` declares both `bearer` and `authorization` this way:
`bearer` adds the `Bearer ` scheme prefix, while `authorization` sends the
secret's value exactly as the Authorization header. Both must be non-empty and
are mutually exclusive. Other string-keyed headers can be supplied through
`headers`, but the raw `Authorization` field is forbidden there (case-insensitively),
so credentials must use one of the typed parameters.

```nflow
@schema ApiRequest {
	APIKey! secret `json:"api_key"`
}

@pipeline call_api
  :request-schema=ApiRequest
  http.request(url: "https://api.example/v1/items", bearer: .api_key)
@end
```

Secret fields must be scalar, cannot have source or programmatic defaults, and
do not support additional `validate` constraints. Use `APIKey!` to require the
key; the legacy `validate:"required"` rule remains supported with its
non-zero-value semantics. Pipeline request schemas preserve their nominal Secret
type for checking; a plain string cannot be substituted at an action boundary.
Compile-time checks require typed Secret expressions to target secret-typed
parameters. When Flow builds an injected action's argument payload, inherited
fields containing Secret values are omitted; a Secret is passed only through an
explicit typed argument. Flow redacts typed Secret values in JSON, execution
traces, and event sinks; the existing key-based redactor remains a fallback for
untyped payloads.

## Nested schemas

Declare a schema before using its name as a field type. Flow applies its tags
recursively to nested objects and to each element of a `[]Schema` field:

```nflow
@schema Attempt {
  AttemptID! string `json:"attempt_id"`
  ExpectedCurrency! string `json:"expected_currency" default:"USD"`
}
@schema Candidate {
  Attempt! Attempt `json:"attempt"`
}
@schema Request {
  Candidates! []Candidate `json:"candidates" validate:"min=1,max=15,dive,required"`
}
```

The `expected_currency` default is added when it is absent inside a candidate's
`attempt`, before that nested object is validated. Required markers and other
validation rules are checked at every level; `dive,required` constrains each
list element, while `Candidates!` requires the list key itself. A nested
value with the wrong shape (for example, a string where a `Candidate` object is
expected) fails validation. Map payloads such as `map[string]any` remain
intentionally open-ended: Flow does not treat their contents as a named nested
schema.

Schema `default` and `validate` tag values can reference previously declared
symbols. This lets the same values drive both application logic and typed
validation:

```nflow
@symbols memory { search, put, chat_turn }
@schema MemoryRequest {
  Operation! string `json:"operation" default:"memory.search" validate:"oneof=memory.search memory.put memory.chat_turn"`
}
```

Bare symbol declarations use their names as string values, so this default
becomes `"search"` and the `oneof` rule accepts only the three declared
operations. Resolved defaults are then parsed according to the field's declared
type, so a string-valued symbol such as `"201"` can provide an integer default.
Declare the symbol namespace before the schema; an unknown member inside a
declared namespace is a compile-time error. See [Symbols](symbols.md) for scope
and declaration forms.

Use `@symbols` for general file-local constants and `@enum` for a closed set of
wire strings. An enum member's wire value defaults to its name; explicit values
must be unique, nonempty, and contain no whitespace. Enum fields accept only
their declared wire values at runtime, and `ToJSONSchema` emits the full set:

```nflow
@enum OrderStatus {
  pending
  paid = "settled"
  cancelled = "cancelled_by_user"
}
@schema Order {
  status OrderStatus `json:"status" default:"OrderStatus.pending"`
  refund_status! OrderStatus `json:"refund_status" validate:"oneof=OrderStatus.paid OrderStatus.cancelled"`
}
{ status: OrderStatus.paid, refund_status: OrderStatus.cancelled } -> Order.validate
```

Enum defaults must explicitly name a member of that exact enum; Flow does not
infer a default. On enum fields, `oneof` can narrow the accepted members, but
each operand must name a member of the same enum. On ordinary string fields,
`oneof` retains its existing validator behavior. An included enum is visible
only through its `@include` alias, such as `billing.OrderStatus` and
`billing.OrderStatus.paid`.

## Supported values

- `string`, booleans, integer types, and `float32`/`float64` use their natural
tag value, parsed according to the declared field type. For example:
`default:"false"`, `default:"12"`, and `default:"1.5"`.
- Slice, map, and struct fields use JSON in the tag value, such as
`default:"[\"a\",\"b\"]"` or
`default:"{\"enabled\":true}"`.
- `any` parses a valid JSON literal as JSON; otherwise the tag value remains a
string. For example, `default:"true"` is a boolean and `default:"fast"` is a
string.
- Slice fields accept Go slice values such as `[]string` and `[]any` without
  converting or replacing the supplied value. The schema checks the container
  kind; use validation tags such as `validate:"dive,required"` for scalar
  element constraints. When the slice element type names a previously declared
  `@schema`, each element is also checked recursively and may receive nested
  defaults.

Composite defaults are values, not deep merges: a supplied object or array
replaces the missing field as a whole. Other input fields are preserved.

## Effective values in Go

`schema.ApplyDefaults` returns a new map with defaults applied and does not
mutate the input. `schema.ApplyDefaultsAndValidate` does the same and also
validates the effective object:

```go
effective, err := schema.ApplyDefaultsAndValidate(ctx, packInputSchema, payload)
if err != nil {
    return nil, err
}
depth := effective["tree_depth"] // int(1) when the field was absent
```

`schema.Validate` applies defaults before checking the object. The materialized
`PackInput.validate` action returns the effective map to the next pipeline step,
so downstream actions can consume the values. `ToJSONSchema` also emits parsed
`default` values as JSON Schema annotations; use the Go APIs or the pipeline
boundary when actual value application is required.

`schema.ToJSONSchema` recursively converts linked nested schemas, arrays,
required fields, enum values, nullable pointer fields, and scalar types to a
JSON-shaped map. `int` fields retain JSON Schema's `number` type to match Flow's
current runtime validation, which accepts fractional numeric values; duration
fields use `integer`. Nullable enum fields include `null` in both their type and
enum constraints. Its historical default remains permissive; Go callers that need
closed objects can use
`schema.ToJSONSchemaWithOptions(schema, schema.JSONSchemaOptions{Strict: true})`.
Strict mode sets `additionalProperties: false` on declared objects, including
nested objects and array items. Explicit map fields remain open objects with
`additionalProperties: true`, because Flow validates their shape but intentionally
does not constrain map contents.

`@const.load "settings.json" as settings :schema=Settings` likewise validates
the loaded object and makes any defaults available in the imported constants.

No Kernel API change is required: schema parsing, defaulting, validation, and
passing the effective object downstream are owned by Flow's schema and pipeline
extensions.
