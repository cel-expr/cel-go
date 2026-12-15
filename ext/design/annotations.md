# Annotations on CEL Object Types (`ext.Annotated`) Design

Status: draft for review. This document specifies how Go hosts and extension libraries attach
out-of-band metadata to CEL native object values without changing their CEL type, fields, or
equality.

## 1. Problem

Hosts often know things about a value that policies should be able to use, but that are not part
of the value's schema. For example:

- classifier results (signals) for a `markdown.Content` skill, or for each `mcp.Tool` in a list;
- labels a host attaches from its own records (a review attestation, a tenant tag);
- a handle that lets a library compute more about the value on demand.

The data must reach **library functions** (for example `skill.signals(spec)` or `t.labels()`)
that receive only the value. It must not change the value's **CEL type, fields, or equality**, so
declarations, type-checking, and existing policies keep working, and it must stay attached to the
**right element** when values arrive in lists (`tools.all(t, t.signals(...)...)`).

## 2. Proposal: embedded `ext.Annotated` + typed `ext.AnnotationKey[T]`

Object types that can carry annotations embed `ext.Annotated`, mirroring how **protobuf
extensions** work: extension data travels inside the struct's hidden storage without changing its
declared schema, type identity, or visible fields, while Go code attaches and reads values using
typed keys (`ext.AnnotationKey[T]`, analogous to `protoimpl.ExtensionInfo`) and exported methods on
`ext.Annotated`.

On `ext.Annotated`, **all struct properties are unexported (private)** and **all methods are exported
(public)**:

- **Private properties:** the backing storage is a single unexported pointer (`store *annotationStore`)
  and the embedded field is tagged `cel:"-" json:"-"`, so CEL expressions, JSON encoders, and
  external callers cannot inspect or mutate backing storage directly.
- **Exported methods:** methods on `ext.Annotated` are exported and promoted onto every struct that
  embeds it, giving Go callers a direct API (`tool.Annotate(...)`, `tool.HasAnnotations()`) with no
  boilerplate. Because CEL native struct types expose only struct fields (never Go methods),
  exported methods stay completely invisible to CEL expressions.
- **Minimal interface surface:** there is only **one** single-method interface (`ext.Annotatable`),
  and **zero** marker interfaces on annotation payload types. Any Go type (`*SignalSet`,
  `map[string]any`, `string`, third-party types) can be stored directly.

### 2.1. API

```go
// AnnotationKey identifies a typed annotation (analogous to a protobuf ExtensionType).
// Pointer identity is the map key: O(1) lookup, zero reflection, and two libraries can attach
// the same Go type (e.g. map[string]any) under distinct keys without colliding.
type AnnotationKey[T any] struct {
	name  string
	merge func(prev, next T) T // optional; when nil, Get() returns Last() (replacement)
}

func NewAnnotationKey[T any](name string, opts ...AnnotationOption[T]) *AnnotationKey[T]
func WithMerge[T any](fn func(prev, next T) T) AnnotationOption[T]

// Value creates an entry that appends v to this key's history (merging if WithMerge is set).
func (k *AnnotationKey[T]) Value(v T) AnnotationEntry

// Replace creates an entry that clears any prior history for this key and stores only v.
func (k *AnnotationKey[T]) Replace(v T) AnnotationEntry

// Typed O(1) readers. target may be a native value T, a pointer *T, or a ref.Val holding one.
func (k *AnnotationKey[T]) Get(target any) (T, bool)   // merged (if WithMerge) else Last
func (k *AnnotationKey[T]) First(target any) (T, bool) // earliest attached value
func (k *AnnotationKey[T]) Last(target any) (T, bool)  // most recent attached value
func (k *AnnotationKey[T]) All(target any) []T         // ordered history for this key

// Annotated holds out-of-band host annotations on a CEL native object struct.
// Its properties are unexported (private); its methods are exported (public).
//
//	type Tool struct {
//	    ext.Annotated `cel:"-" json:"-"`
//	    Name        string          `cel:"name"`
//	    Annotations ToolAnnotations `cel:"annotations"` // no name collision
//	}
type Annotated struct {
	store *annotationStore // unexported (private), immutable once created, nil when empty
}

// Annotate attaches entries by swapping store to a new immutable *annotationStore.
// Promoted onto any struct embedding ext.Annotated; shallow-copying the enclosing struct first
// leaves the original untouched because the underlying store is never mutated.
func (a *Annotated) Annotate(entries ...AnnotationEntry)

// HasAnnotations reports whether any annotations are attached.
func (a Annotated) HasAnnotations() bool

// CELAnnotations satisfies ext.Annotatable. It uses a value receiver so both T (e.g. elements of
// []mcp.Tool) and *T can be read without forcing pointer slices.
func (a Annotated) CELAnnotations() Annotated

// Annotatable is the single 1-method interface required to read annotations. Any struct that
// embeds ext.Annotated satisfies it automatically for both T and *T.
type Annotatable interface {
	CELAnnotations() Annotated
}
```

### 2.2. Storage and lookup semantics

Instead of a flat slice scanned linearly for a type match, `annotationStore` uses a compact
immutable copy-on-write representation: a 1-key inline fast path (avoiding any map allocation for
the common single-annotation case) that promotes to a `map[any]keySlot` keyed by `*AnnotationKey[T]`
pointer identity once two or more keys are attached. Each `keySlot` stores the first value inline
so single-value keys allocate no slice:

```go
type annotationStore struct {
	// Fast path when only 1 key is attached (1 alloc total, zero map allocation):
	singleKey  any
	singleSlot keySlot
	// Populated once 2+ distinct keys are attached (O(1) pointer-identity map lookup):
	entries map[any]keySlot
}

type keySlot struct {
	first  any   // first (and usually only) value — no slice alloc when rest == nil
	merged any   // precomputed at Annotate time when WithMerge is set; else Last
	rest   []any // nil until a 2nd value is attached for the same key
}
```

| Operation | Complexity | Semantics |
|---|---|---|
| `key.Get(v)` | **O(1)** | Returns `slot.merged` (merged if `WithMerge` is configured, else latest / replacement). Zero merge work during CEL evaluation. |
| `key.First(v)` | **O(1)** | `slot.first` — earliest attached value (origin / first-writer wins). |
| `key.Last(v)` | **O(1)** | `slot.first` if `rest == nil`, else `slot.rest[len-1]` — most recent value (override). |
| `key.All(v)` | **O(1)** key lookup | Ordered slice (`first` followed by `rest`) for *this key only* (audit trail, custom folding). |

**Immutability, allocation profile, and value semantics:**

- `Annotated.Annotate(e1, e2, ...)` never mutates an existing `*annotationStore`; it builds a new
  immutable `*annotationStore` and swaps `a.store`. Multiple entries passed in one call share a
  single store allocation.
- **Allocation cost:** unannotated structs have `store == nil` (8 bytes, 0 allocs); 1 key is
  **1 alloc (~48B, no map, no slice)**; 2+ keys batched in one call is **2 allocs** (store + map,
  0 per-key slices until a key receives a second value).
- `Replace(v)` resets a key's slot to `{first: v, merged: v, rest: nil}`, discarding prior history
  for that key.
- Concurrent CEL evaluations read `store` lock-free with no data races.
- Holding a pointer rather than a map or slice directly keeps `ext.Annotated` **comparable** in Go,
  so structs whose other fields are comparable remain comparable with Go `==`.
- Readers unwrap `ref.Val` via `Value()` and guard typed-nil pointers (e.g. `(*mcp.Tool)(nil)`)
  before invoking `CELAnnotations()`.

### 2.3. Core prerequisite: hidden-field equality and zero values (landed)

An embedded field tagged `cel:"-"` is invisible to CEL expressions (no field lookup, no `has()`).
Historically `nativeObj.Equal` and `nativeObj.IsZeroValue` inspected the whole Go struct with
`reflect.DeepEqual` and `reflect.Value.IsZero`, which would have caused an annotated value to
compare unequal to the same unannotated value.

That core prerequisite has already landed in `common/types/native.go` (PR #1702): both
`nativeObj.Equal` and `nativeObj.IsZeroValue` consider only CEL-visible fields for all native
types, ignoring unexported fields and `cel:"-"` fields. As a result, `a == b` is `true` and
`IsZeroValue()` is unchanged regardless of what annotations `ext.Annotated` holds.

---

## 3. End-to-End Example

### 3.1. Extension library defines typed keys (once, like proto extensions)

```go
// package classify
var (
	// Default (replacement): Get() returns the most recently attached *SignalSet.
	Signals = ext.NewAnnotationKey[*SignalSet]("classify.signals")

	// Mergeable: Get() returns the merged label map in O(1); First/Last/All retain history.
	Labels = ext.NewAnnotationKey[map[string]any]("classify.labels",
		ext.WithMerge(mergeLabels))
)
```

### 3.2. Target struct opts in by embedding `ext.Annotated`

```go
// package mcp
type Tool struct {
	ext.Annotated `cel:"-" json:"-"`
	Name        string          `cel:"name"`
	Annotations ToolAnnotations `cel:"annotations"` // no collision with promoted methods
	Meta        map[string]any  `cel:"meta"`
}
```

**Initial target types that embed `ext.Annotated`:**

- `ext.Content` and `ext.MarkdownContent` — each embeds its own `ext.Annotated`. Because Go's
  selector rules prefer the shallower embedded field, `md.Annotate(...)` and `Key.Get(md)` operate
  on `MarkdownContent`'s own annotations, independently of `md.Content`'s;
- `mcp.Tool`, `a2a.AgentCard`;
- `classify.Command`, `classify.Request`.

### 3.3. Host attaches annotations before evaluation

```go
// 1. Freshly constructed or cloned struct (mirrors proto.SetExtension):
tool.Annotate(
	classify.Signals.Value(scanResult.Signals),
	classify.Labels.Value(map[string]any{"owner": "sec"}),
)

// 2. Non-mutating copy of a shared struct (store is immutable, so *orig is unaffected):
annotated := *orig
annotated.Annotate(classify.Labels.Value(map[string]any{"env": "prod"}))

// 3. Replacing a key's value and clearing its prior history:
annotated.Annotate(classify.Signals.Replace(overrideSignals))

// 4. Value-typed slices ([]mcp.Tool): no wrapper or pointer-slice conversion required.
tools := slices.Clone(manifest.Tools)
for i := range tools {
	tools[i].Annotate(classify.Signals.Value(perToolSignals[i]))
}

out, _, err := prg.Eval(map[string]any{"tool": &annotated, "tools": tools})
```

### 3.4. CEL function binding reads annotations in O(1)

```go
// package classify
// Works whether target is a ref.Val holding *mcp.Tool or value-typed mcp.Tool (inside []mcp.Tool).
func (f *classifyFuncs) scope(target ref.Val, keys ...TagKey) ref.Val {
	sigs, ok := Signals.Get(target) // O(1) map lookup
	if !ok {
		sigs = UnclassifiedSignals()
	}
	return f.a.NativeToValue(sigs.Scope(f.dict, keys...))
}
```

### 3.5. What CEL expressions and Go callers observe

- `type(tool) == mcp.Tool` → `true`
- `tool == unannotatedTool` → `true` (via PR #1702 hidden-field equality)
- `tool.signals('threat:injection').anyMatch()` → reads `Signals.Get(target)`
- `tools.all(t, !t.signals('threat:injection').anyMatch())` → reads per-element annotations on `[]mcp.Tool`
- `tool.labels()['owner'] == 'sec' && tool.labels()['env'] == 'prod'` → reads merged `Labels.Get(target)`
- `has(tool.Annotated)` → compile error (hidden by `cel:"-"`)
- `out.Value().(*mcp.Tool)` → returns the concrete Go struct directly (no `ref.Val` wrapper)

---

## 4. Trade-offs

| Concern | Detail | Mitigation |
|---|---|---|
| **Opt-in per type** | Only types that embed `ext.Annotated` can carry annotations. Third-party types need to embed it or wrap it in a local struct. | The policy target types are owned in this repo, and opt-in extensibility mirrors protobuf extensions (`extend` / `extensions`). |
| **In-place `Annotate` on a pointer** | Calling `p.Annotate(...)` updates `p.Annotated.store` on `*p`, like `proto.SetExtension`. | Avoids heap-copying structs the caller already owns. For a shared struct, do an explicit shallow copy (`cp := *p; cp.Annotate(...)`); because `*annotationStore` is immutable, copies never alias each other's annotations. |
| **Propagation** | Values derived inside an expression (`doc.links[0]`, `doc.body + ''`) are other types or new values and carry no annotations. | Library functions read annotations on the receiver; derived values are unannotated and fail closed in `ext/classify`. |
| **Hidden state** | Two values that compare equal can produce different library results (e.g., different attached signals). | Inherent to out-of-band host data, just like protobuf extensions or unknown fields. `All()` retains per-key history for audit and debugging. |
| **Serialization** | Private properties plus `json:"-"` keep annotations out of JSON output. | Annotations are evaluation-time host metadata, not wire schema fields. |
| **Method promotion** | Embedding `ext.Annotated` promotes `Annotate`, `HasAnnotations`, and `CELAnnotations`. | Method names avoid common domain field names (such as `mcp.Tool.Annotations`), and Go methods are never exposed as CEL fields. |

---

## 5. Alternatives considered

1. **`ref.Val` wrapper value.** Needs no per-type opt-in and works for any object type, but
   `v.(*types.X)` assertions and trait checks do not see through the wrapper unless every trait is
   forwarded. Callers that check `.Type()` and cast `Value()` risk observing wrapper behavior
   instead of the concrete Go struct. **Rejected** in favor of embedded `ext.Annotated`.
2. **Flat `[]Annotation` slice with marker interface.** Required every payload type to embed an
   `AnnotationMarker` struct and performed a linear scan on every lookup. Replaced by
   `AnnotationKey[T]` + `map[any]keySlot` for O(1) lookup, zero marker interfaces, and per-key
   `First`/`Last`/`All`/`Merge` semantics.
3. **Mutable map in `annotationStore` (like `proto.SetExtension`).** Reuses one map across many
   sequential `Annotate` calls, but because `ext.Annotated` is embedded in value-copyable Go
   structs (`mcp.Tool`, `ext.Content`), a plain Go copy (`cp := *orig` or slice copy) would
   silently alias the mutable map and risk races under `ConcurrentEval`. **Rejected** in favor of
   the compact immutable copy-on-write store (§2.2).
4. **Separate variables** (`skill` plus `skill_signals`). Explicit, but breaks down for list
   elements (`tools.all(t, ...)`) and cannot be discovered by receiver-only library functions.
5. **Visible metadata fields or a wrapper CEL type.** Changes type declarations and leaks host
   concerns into policy schemas.
6. **Side table keyed by value identity.** Fragile across copies and conversions, and unreachable
   from pure function bindings.
7. **Core `Annotated` trait in `common/types`.** Principled, but requires a larger interpreter and
   core API change. Embedding `ext.Annotated` gives the same transparency using only existing
   native-type machinery.

---

## 6. Example consumer: `ext/classify`

An extension library such as `ext/classify` needs one capability: read the signals and labels
attached to the receiver of `<T>.signals(...)` and `<T>.labels()`, including for elements inside
lists. With embedded `ext.Annotated`, `ext/classify` defines typed keys (`Signals`, `Labels`), hosts
attach them via `target.Annotate(...)` (replacement semantics for `Signals` and map-merge for
`Labels`), and library bindings read them in O(1) via `Key.Get(target)`. The CEL surface does not
change.
