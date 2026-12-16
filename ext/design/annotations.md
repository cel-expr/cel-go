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
  external callers cannot inspect or mutate backing storage directly (see §2.3 for ensuring
  invisibility regardless of `ParseStructTags` configuration and preventing `ext.Annotated` from
  being registered as a constructible CEL type).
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
// Pointer identity is the map key: O(1), zero-reflection key lookup, and two libraries can attach
// the same Go type (e.g. map[string]any) under distinct keys without colliding.
type AnnotationKey[T any] struct {
	name  string
	merge func(prev, next T) T // optional; when nil, Get() returns Last() (replacement)
}

func NewAnnotationKey[T any](name string, opts ...AnnotationOption[T]) *AnnotationKey[T]
func WithMerge[T any](fn func(prev, next T) T) AnnotationOption[T] // nil fn falls back to replacement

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

// Annotate validates all entries up front and attaches them atomically by swapping store to a new
// immutable *annotationStore. Returns an error without modifying store if a is nil (for direct
// (*ext.Annotated)(nil).Annotate(...) calls), if any entry is zero-valued, came from a nil
// AnnotationKey, or carries an untyped nil interface value, or if appending would exceed the
// per-key history bound. Passing zero entries is a no-op returning nil.
//
// Promoted onto any struct embedding ext.Annotated; shallow-copying the enclosing struct first
// leaves the original untouched because the underlying store is never mutated. Note that calling
// promoted t.Annotate(...), t.HasAnnotations(), or t.CELAnnotations() on a nil enclosing struct
// pointer (e.g. (*mcp.Tool)(nil)) still panics in Go before the method runs.
func (a *Annotated) Annotate(entries ...AnnotationEntry) error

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

**Copy-on-write invariants, early-error guards, allocation profile, and value semantics:**

- **Race-free, poisoning-free CoW storage:**
  - `annotationStore` and its `entries` map are strictly immutable once published (`a.store = next`).
    Every `Annotate` call allocates a new `*annotationStore` (cloning `entries` via `maps.Clone`
    when 2+ keys are present) and swaps `a.store` only after construction succeeds.
  - **Happens-before and payload immutability:** because `a.store` is a plain (non-atomic) pointer,
    all `Annotate` calls on a struct instance must happen-before sharing that instance across
    goroutines (or callers must shallow-copy into a fresh variable first). Calling `Annotate`
    concurrently with another `Annotate` or with `Get`/`prg.Eval` on the same instance is a data
    race. Reference-typed payloads (such as `map[string]any`, `*SignalSet`, and slices) must also be
    treated as immutable after attachment, as `annotationStore` does not deep-copy payload values.
  - Appending to `keySlot.rest` enforces a bounded per-key history limit (for example
    `maxAnnotationHistory = 1024`, accounting for `first` plus `rest` and any batched entries in the
    same call) before allocating an exact-sized backing array (`len == cap`):
    ```go
    if len(s.rest) >= maxAnnotationHistory-1 {
        return errAnnotationHistoryLimit // use Replace(v) when history is not needed
    }
    nextRest := make([]any, len(s.rest)+1)
    copy(nextRest, s.rest)
    nextRest[len(s.rest)] = v
    ```
    Bounding per-key history guarantees three properties simultaneously:
    1. **No integer overflow:** neither `len(s.rest)+1` during `Annotate` nor `1+len(s.rest)` in
       `All()` can ever overflow `int` (on 32-bit or 64-bit platforms).
    2. **No slice-aliasing data races:** `nextRest` always has `len == cap` with a fresh backing
       array, so sibling shallow copies branching from a shared `orig` (`a := *orig; b := *orig`)
       cannot overwrite each other's `rest` entries or race concurrently.
    3. **Bounded memory and CoW copy cost:** prevents unbounded O(N²) copy amplification from
       runaway `Value(v)` loops; high-frequency updates that do not need history use `Replace(v)`,
       which resets `rest` to `nil`.
  - `WithMerge(fn)` must be a **pure function** that never mutates `prev` or `next` in place (for
    example, `mergeLabels` allocates/clones a new map). In-place mutation would poison shallow-copied
    originals, corrupt `First`/`All` history, and risk concurrent map read/write panics during
    `Eval`.
  - `All(target)` always returns a fresh slice (`make([]T, 1+len(s.rest))`) so callers cannot
    mutate internal history.
- **Early-error guards (atomic validation):**
  - `Annotate` validates `a != nil` and every `AnnotationEntry` **before** allocating or swapping
    `a.store`. On any invalid entry, `Annotate` returns an error immediately and leaves `a.store`
    completely untouched (limiting any possible damage and keeping `HasAnnotations()` and the
    `singleKey` fast path uncorrupted):
    - `a == nil` → error (`cannot annotate nil target`). This only protects direct
      `(*ext.Annotated)(nil).Annotate(...)` calls; calling promoted `t.Annotate(...)`,
      `t.HasAnnotations()`, or `t.CELAnnotations()` on a nil enclosing struct pointer (e.g.
      `(*mcp.Tool)(nil)`) still panics in Go before the method runs.
    - `nil` `*AnnotationKey[T]` passed to `Value`/`Replace` → records an error on `AnnotationEntry`
      that `Annotate` surfaces immediately.
    - Zero-value `AnnotationEntry{}` (`key == nil`) → error.
    - Untyped `nil` value (`any(v) == nil`, e.g. `key.Value(nil)` when `T` is an interface) → error,
      preventing downstream `raw.(T)` interface-conversion panics.
    - Per-key history limit exceeded (`1 + len(rest) > maxAnnotationHistory`, including multiple
      `Value` entries for the same key within one call) → error, preventing `len+1` integer overflow
      and unbounded CoW memory growth.
    - `Annotate()` with 0 entries → no-op returning `nil` (leaves `store == nil`).
  - Readers (`Get`, `First`, `Last`, `All`) guard `k == nil`, unwrap `ref.Val` via `Value()`, guard
    typed-nil pointers (e.g. `(*mcp.Tool)(nil)`) before calling `Annotatable.CELAnnotations()`, and
    defensively check `raw == nil` before asserting `raw.(T)`. Because `target` is `any`, guarding
    arbitrary typed-nil pointers before invoking `CELAnnotations()` requires either `reflect` (so
    the zero-reflection property in §2.1 applies to key lookup, not the typed-nil guard) or an
    `unsafe` interface-data check.
- **Allocation cost:** unannotated structs have `store == nil` (8 bytes, 0 allocs); 1 key is
  **1 alloc (80B on 64-bit platforms: 16B `singleKey` + 56B `singleSlot` + 8B `entries` map; no map,
  no slice)**; 2+ keys batched in one call is **2–3 allocs** (store + map, 0 per-key slices until a
  key receives a second value).
- `Replace(v)` resets a key's slot to `{first: v, merged: v, rest: nil}`, discarding prior history
  for that key.
- Once all `Annotate` calls on an instance happen-before sharing it (and attached reference-typed
  payloads are not mutated), concurrent CEL evaluations read `store` lock-free with no data races.
- **Go comparability and `cmp.Diff` caveat:** holding a pointer rather than a map or slice directly
  keeps `ext.Annotated` comparable in Go so structs whose other fields are comparable still compile
  with `==`. However, Go `==` compares `a.store == b.store` by pointer identity: two structs with
  identical visible fields (one annotated and one not, or annotated separately) compare `==` in CEL
  but `!=` in Go and act as distinct Go `map` keys. Adding an unexported field to existing public
  structs (such as `ext.MarkdownContent`) will also cause downstream `cmp.Diff` tests to panic
  unless they pass `cmpopts.IgnoreUnexported(ext.Annotated{})` (see §4).

### 2.3. Core prerequisites and visibility safeguards

Keeping `ext.Annotated` completely invisible to CEL expressions and serialization requires four
invariants in `common/types/native.go`:

1. **Top-level hidden-field equality and zero values (landed — PR #1702).**
   Both `nativeObj.Equal` and `nativeObj.IsZeroValue` already consider only CEL-visible fields for
   top-level native structs, ignoring unexported fields and `cel:"-"` fields so `a == b` and
   `IsZeroValue()` are unaffected by `ext.Annotated`.

2. **Preventing `ext.Annotated` exposure when `ParseStructTags(true)` is omitted (tracked in PR #1753).**
   Today, `cel:"-"` is only honored when `types.ParseStructTags(true)` (equivalently
   `types.ParseStructTag("cel")`) is passed via `cel.NativeTypeFor[T](...)` or
   `cel.NativeTypeOf(...)` (or `types.NewNativeType`) to `cel.Types(...)` (which replaces the
   deprecated `ext.NativeTypes(...)`, PR #1733). `types.ParseStructTag("json")` only inspects the
   `json` tag rather than `cel:"-"`; `ext.Annotated` stays hidden there only because it is also
   tagged `json:"-"`. Under default `cel.Types(...)` registration (without those options),
   `fieldNameHandler` is `nil`, which turns an embedded exported `ext.Annotated` into a visible CEL
   field where `has(tool.Annotated)` compiles and leaks `store != nil` (and `IsZeroValue()` returns
   `false` on an annotated zero struct).

   **Recommended remediation:**
   - **Preferred — always honor `cel:"-"` skip tags in `common/types/native.go`:** Honor `cel:"-"`
     unconditionally in `celFieldsByName` — not only when `fieldNameHandler == nil` (i.e. when
     `ParseStructTags(true)` is omitted), but also when a custom `fieldNameHandler` or
     `types.ParseStructTag("json")` is configured. This prevents accidental data leakage across
     *all* native structs (not only `ext.Annotated`, but also any secret or internal struct field
     tagged `cel:"-"`) while staying backwards-compatible with existing structs that carry
     `cel:"..."` rename tags and rely on Go field names. Making full `ParseStructTags` opt-out can
     be evaluated separately as a versioned `cel.Types` UX improvement.
   - **Zero-core-change alternative — unexported field + explicit `CELAnnotations()`:** Any struct
     that wants guaranteed invisibility without relying on struct tags can store `ext.Annotated`
     in an unexported field instead of embedding it:
     ```go
     type Tool struct {
         annotations ext.Annotated // unexported: always hidden from CEL, JSON, and provider discovery
         Name        string        `cel:"name"`
     }
     func (t Tool) CELAnnotations() ext.Annotated                  { return t.annotations }
     func (t *Tool) Annotate(entries ...ext.AnnotationEntry) error { return t.annotations.Annotate(entries...) }
     ```
     Because `field.IsExported()` is `false`, `annotations` is unconditionally hidden in both
     default and tag-parsed `cel.Types` registrations, trading two lines of boilerplate per struct
     for automatic safety.

3. **Preventing `newNativeTypes` from registering skipped/hidden field types (tracked in PR #1755).**
   Even with `ParseStructTags(true)`, `newNativeTypes` in `common/types/native.go` currently walks
   raw `reflect.VisibleFields(t)` without checking `isSkippedField` (unlike `newNativeType`, which
   filters via `visibleFields(t, skipFn)`). As a result, registering any struct with a `cel:"-"`
   field (such as `ext.Annotated` or any hidden struct field) still registers that skipped field's
   Go type in the CEL `Provider`, making `ext.Annotated{}` constructible in CEL expressions.

   **Recommended fix:** Update `newNativeTypes` to traverse only the fields that `newNativeType`
   retained as visible (e.g., iterating `nt.fieldsByName` or `visibleFields(t, skipFn)` instead of
   raw `reflect.VisibleFields`), so skipped/hidden fields never leak their types into the provider.

4. **Recursive CEL-visible zero checks for nested value-typed structs (tracked in PR #1751).**
   PR #1702 fixed top-level `Equal`/`IsZeroValue`, but for a **nested value-typed struct field**
   that embeds `ext.Annotated` (e.g.
   ``type Outer struct { Inner Tool `cel:"inner" json:"inner,omitempty"` }``),
   `common/types/native.go` still calls raw `reflect.Value.IsZero()` on `Inner` in
   `nativeObj.IsZeroValue()`, `nativeObj.IsSet()`, `nativeObj.AggregateSize()`, `makeFieldTester()`,
   and `ConvertToNative(jsonStructType)`. Because `reflect.Value.IsZero()` inspects `Inner`'s
   unexported `store` pointer, annotating an otherwise zero-valued `o.Inner` causes `has(o.inner)`
   to flip from `false` to `true`, `o.IsZeroValue()` to flip to `false`, `nativeObj.AggregateSize()`
   to count `o.Inner` (altering runtime memory/cost accounting), and `json.encode(o)` to emit
   `"inner": {}` despite `omitempty`.

   **Recommended fix:** Replace raw `reflect.Value.IsZero()` on nested struct fields in
   `common/types/native.go` with a recursive CEL-visible zero check (consulting the nested
   `NativeType`'s visible fields / `traits.Zeroer` in `IsZeroValue`, `IsSet`, `AggregateSize`, and
   `makeFieldTester`, and consulting `jsonFields` in `ConvertToNative(jsonStructType)`).

---

## 3. End-to-End Example

### 3.1. Extension library defines typed keys (once, like proto extensions)

```go
// package classify
var (
	// Default (replacement): Get() returns the most recently attached *SignalSet.
	Signals = ext.NewAnnotationKey[*SignalSet]("classify.signals")

	// Mergeable: Get() returns the merged label map in O(1); First/Last/All retain history.
	// mergeLabels must be pure (returns a new map; never mutates prev or next in place).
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

- `ext.Content` (and `ext.MarkdownContent`, which shares `ext.Content`'s single embedded
  `ext.Annotated` once `ext.Content` is embedded in `ext.MarkdownContent`). Sharing the single
  embedded `ext.Annotated` on `ext.Content` avoids split-brain shadowing under Go's selector rules:
  annotations attached to `ext.Content` stay visible when wrapped in `ext.MarkdownContent` and vice
  versa, while callers that want independent annotations on a `Content` and `MarkdownContent` view
  simply shallow-copy (`c := md.Content; c.Annotate(...)`) and rely on CoW isolation;
- `mcp.Tool`, `a2a.AgentCard`;
- `classify.Command`, `classify.Request`.

### 3.3. Host attaches annotations before evaluation

```go
// 1. Freshly constructed or cloned struct (mirrors proto.SetExtension):
if err := tool.Annotate(
	classify.Signals.Value(scanResult.Signals),
	classify.Labels.Value(map[string]any{"owner": "sec"}),
); err != nil {
	return err
}

// 2. Non-mutating copy of a shared struct (store is immutable, so *orig is unaffected):
annotated := *orig
if err := annotated.Annotate(classify.Labels.Value(map[string]any{"env": "prod"})); err != nil {
	return err
}

// 3. Replacing a key's value and clearing its prior history:
if err := annotated.Annotate(classify.Signals.Replace(overrideSignals)); err != nil {
	return err
}

// 4. Value-typed slices ([]mcp.Tool): no wrapper or pointer-slice conversion required.
tools := slices.Clone(manifest.Tools)
for i := range tools {
	if err := tools[i].Annotate(classify.Signals.Value(perToolSignals[i])); err != nil {
		return err
	}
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
- `has(tool.Annotated)` → compile error (hidden regardless of `ParseStructTags` once §2.3 lands)
- `ext.Annotated{}` → compile error (`newNativeTypes` skips hidden field types; §2.3)
- `out.Value().(*mcp.Tool)` → returns the concrete Go struct directly (no `ref.Val` wrapper)

---

## 4. Trade-offs

| Concern | Detail | Mitigation |
|---|---|---|
| **Opt-in per type** | Only types that embed `ext.Annotated` (or hold an unexported `ext.Annotated` field and implement `CELAnnotations()`) can carry annotations. Third-party types need to opt in or wrap in a local struct. | The policy target types are owned in this repo, and opt-in extensibility mirrors protobuf extensions (`extend` / `extensions`). |
| **Go `==`, map keys, and `cmp.Diff`** | Go `==` compares `a.store == b.store` by pointer identity (so equal CEL values with different annotations are `!=` in Go), and adding an unexported field to existing public structs (like `ext.MarkdownContent`) causes `cmp.Diff` to panic by default. | Use CEL equality for policy semantics and avoid annotated structs as Go map keys; pass `cmpopts.IgnoreUnexported(ext.Annotated{})` in Go tests. |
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
