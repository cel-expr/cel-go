# Unknown Handling by Kind (`UnknownRequest` and `UnknownHandler`) Design

Status: draft for review. This proposal generalizes how `cel-go` represents and resolves
`types.Unknown` values by **kind**, unifying asynchronous function execution and extension-defined
deferred work under a small, expression-ID-aware API in `common/types`, `interpreter`, and `cel`.

---

## Part 1: High-Level Overview

### Current Unknown Handling

CEL treats `types.Unknown` as a first-class value in three-valued logic (`true || unknown == true`,
`false && unknown == false`, `unknown || unknown == MergeUnknowns(...)`). Today, `cel-go` uses
`types.Unknown` for two unrelated purposes stored inside the same `attributeTrails` map:

| Purpose | Created by | Stored in `types.Unknown` | Resolved by |
|---|---|---|---|
| **Missing input** (partial evaluation) | `PartialActivation` + `OptPartialEval` | `attributeTrails[exprID] = [attrTrail]` | Returned to caller as a final `Unknown` (or `ResidualAst`) |
| **Pending async call** | `ExecutionFrame.ComputeResult` (`decls.AsyncBinding`) | `attributeTrails[callID] = [unspecifiedAttribute]` | Hard-coded loop in `ConcurrentEval` via `HasUnknownFunction()` and `DispatchPendingAsyncCalls(unk.IDs())` |

### Why Revise It

1. **ID namespace collision:** Attribute unknowns key `attributeTrails` by **AST expression ID**,
   while pending async calls key the same map by sequential **`callID`** with an empty
   `unspecifiedAttribute`. Mixing partial evaluation with async calls causes
   `DispatchPendingAsyncCalls(unk.IDs())` to treat attribute AST node IDs as async call IDs.
2. **Closed resolution loop:** `ConcurrentEval` hard-codes async call dispatch and `DrainStrategy`
   waiting. Extensions that need batched or on-demand external work (such as batched RPC/database
   lookups or content classification) cannot plug into `ConcurrentEval` without building a separate
   outer retry loop or launching an unbatched goroutine per call.
3. **Non-replaceable async scheduling & ambiguous failure:** Hosts cannot override async execution
   (for cross-call batching, replay, or deterministic testing), and `HasUnknownFunction()` cannot
   distinguish missing caller input from unresolvable external work.

### Core Idea

Separate **missing input** (`attributeTrails`) from **pending external work** (`requests`) on
`types.Unknown` — both keyed by **AST expression ID** — and replace the hard-coded async loop in
`ConcurrentEval` with a kind-dispatched `UnknownHandler` loop where asynchronous function calls are
simply the default handler for `cel.AsyncCallKind`.

---

## Part 2: High-Level Design

### Minimal, Expression-ID-Aware API Surface

The entire extension API consists of **two interfaces, one small struct, and one `ProgramOption`**,
preserving AST expression IDs end to end (creation, inspection, and handler resolution):

```go
// Package common/types

type UnknownRequestKind string

type UnknownRequest interface {
	Kind() UnknownRequestKind // selects the handler
	Key() any                 // identity within the kind for deduplication
}

// NewUnknownRequest creates an Unknown pending reqs at AST expression id
// (pass 0 from function bindings; the interpreter relabels it to the call's node ID).
func NewUnknownRequest(id int64, reqs ...UnknownRequest) *Unknown

// GetRequests returns the requests recorded for AST expression id, mirroring
// GetAttributeTrails(id). Walk IDs() to inspect all attribute trails and requests.
func (u *Unknown) GetRequests(id int64) ([]UnknownRequest, bool)
```

```go
// Package cel

type UnknownKind = types.UnknownRequestKind
type UnknownRequest = types.UnknownRequest

// PendingRequest pairs a deduplicated UnknownRequest with the sorted AST expression ID(s)
// that produced it in the current evaluation pass (for tracing, source correlation, or
// node-labeled errors).
type PendingRequest struct {
	Request UnknownRequest
	ExprIDs []int64
}

type UnknownHandler interface {
	Kind() UnknownKind
	// Resolve handles all deduplicated requests of this kind from one pass and reports
	// whether it made progress toward resolving them.
	Resolve(ctx context.Context, reqs []PendingRequest) (progress bool, err error)
}

func UnknownHandlers(handlers ...UnknownHandler) ProgramOption
```

For callers that specifically want to **replace** the default asynchronous function scheduler (most
callers never touch this), `cel` additionally exposes:

```go
// Package cel (optional override for async calls)

const AsyncCallKind UnknownKind = "cel.async"

type AsyncCallRequest interface {
	UnknownRequest
	async.Call // existing: CallID(), Function(), Overload()
	Args() []ref.Val
	Invoke(ctx context.Context) ref.Val
	Complete(res ref.Val)
}
```

The default `cel.AsyncCallKind` handler stays internal to `cel` and continues to honor existing
`cel.ConcurrentDrainStrategy`, `cel.ConcurrentMaxConcurrency`, and `cel.ConcurrentObserver` options
— adding **zero** new exports to `cel/async`.

### Execution Flow

```mermaid
flowchart LR
    X["Exec(frame)"] -->|"Value or attribute-only Unknown"| R["Return Val, Err: nil"]
    X -->|"types.Err"| E["Return Err"]
    X -->|"Unknown with requests"| G["Group by Kind(), dedupe by Key() + merge ExprIDs"]
    G -->|"No handler registered"| U["Return *types.Err: unresolved requests"]
    G --> H1["cel.async handler (default)"]
    G --> H2["Other kind handlers"]
    H1 --> W["Wait for handlers"]
    H2 --> W
    W -->|"ctx done / handler err / !progress"| F["Return error"]
    W -->|"progress"| X
```

1. `ConcurrentEval` executes the program on its `ExecutionFrame`.
2. A concrete value, a `*types.Err`, or an attribute-only `Unknown` (no `GetRequests(id)` entries)
   ends evaluation immediately.
3. Otherwise, `ConcurrentEval` walks `unk.IDs()` and `unk.GetRequests(id)`, groups requests by
   `Kind()`, deduplicates by `Key()` while collecting each request's originating `ExprIDs`, and runs
   all matched handlers **concurrently** with the caller's `ctx`.
4. If any handler made progress (`progress == true`) and none errored, `ConcurrentEval` re-executes
   on the **same `ExecutionFrame`** with the **same input**.
5. If no handler is registered for the remaining requests or no handler makes progress, evaluation
   fails closed with a `*types.Err` labeled with the first request's AST expression ID, naming the
   unresolved kinds and distinct request counts.

### Short Example: Batched Lookup Handler

```go
const lookupKind cel.UnknownKind = "com.example.lookup"

type lookupReq struct {
	cache *lookupCache // per-evaluation state travels in the request
	id    string
}

func (r lookupReq) Kind() cel.UnknownKind { return lookupKind }
func (r lookupReq) Key() any              { return r }

// Function binding: returns cached value or an UnknownRequest (ID 0 is labeled by interpreter).
func lookupFn(cache *lookupCache) cel.UnaryBinding {
	return func(arg ref.Val) ref.Val {
		id := string(arg.(types.String))
		if v, ok := cache.Get(id); ok {
			return types.String(v)
		}
		return types.NewUnknownRequest(0, lookupReq{cache: cache, id: id})
	}
}

// Program-scoped, stateless handler registered via cel.UnknownHandlers(&lookupHandler{client}).
type lookupHandler struct{ client BatchClient }

func (h *lookupHandler) Kind() cel.UnknownKind { return lookupKind }

func (h *lookupHandler) Resolve(ctx context.Context, reqs []cel.PendingRequest) (bool, error) {
	// Batch-fetch all distinct IDs from one pass (e.g. across items.all(x, lookup(x) == 'ok')),
	// write results into each request's cache, and return (true, nil).
	// Each item's ExprIDs identifies the AST node(s) that requested it (e.g. for tracing or errors).
	return h.fetchIntoCaches(ctx, reqs)
}
```

### Key Design Choices

- **Symmetric, expression-ID-aware `types.Unknown`:** `GetRequests(id)` mirrors
  `GetAttributeTrails(id)` directly — one primitive accessor per concept, no redundant methods —
  and `PendingRequest.ExprIDs` carries expression attribution into handlers without forcing request
  implementations to know their AST node ID.
- **Stateless handlers, stateful requests:** Handlers are registered once per `Program` (and may be
  provided via `cel.Lib.ProgramOptions()`) and shared across concurrent evaluations. Per-evaluation
  state (a call tracker, cache, or session) travels on the request itself, avoiding any `Prepare`
  callback or variable-map rewriting.
- **`ConcurrentEval` is the only resolving entry point:** `Eval` and `ContextEval` remain
  single-pass and predictable.
- **Fail closed on unresolved requests, preserve partial evaluation:** Missing inputs
  (`attributeTrails`) still return `*types.Unknown`. Unresolved external work (`requests`) returns
  `*types.Err` so misconfigured handlers or unmet requirements never masquerade as partial results.
- **Context is the liveness backstop:** No arbitrary pass limit; evaluation stops automatically when
  `!progress`, when `ctx` ends, or when `cel.CostLimit` is exceeded.

---

## Part 3: Detailed Design

### 3.1. `common/types.Unknown` Internals

```go
type Unknown struct {
	attributeTrails map[int64][]*AttributeTrail
	requests        map[int64][]UnknownRequest
}
```

- **AST expression-ID labeling:** Standard function bindings (`UnaryOp`, `BinaryOp`, `FunctionOp`)
  do not know their AST node ID and construct requests with ID `0`. The interpreter relabels ID-0
  requests to the call node's ID on every call path (direct, late-bound, and async) via
  `types.LabelUnknownNode(nodeID, val)` — parallel to `labelErrNode` for `*types.Err`.
- **Single primitive accessor:** `u.GetRequests(id)` mirrors `u.GetAttributeTrails(id)` and returns
  a cloned slice (or `nil, false` when absent). Callers walk `u.IDs()` to see every expression ID
  and inspect its trails and/or requests.
- **Merging and containment:**
  - `MergeUnknowns` unions both `attributeTrails` and `requests` per expression ID without
    deduplicating (the same request may appear once per comprehension iteration).
  - `IDs()` returns the sorted union of expression IDs across `attributeTrails` and `requests`.
  - `Contains(other)` verifies that every trail and every request (matched by `Kind()` and `Key()`,
    guarded by `reflect.ValueOf(key).Comparable()`) in `other` is present in `u` at the same ID.

### 3.2. `ConcurrentEval` Resolution Mechanics

After each `p.interpretable.Exec(frame)` pass:

1. **Collection, grouping, and deduplication:** Walk `unk.IDs()` and `unk.GetRequests(id)`:
   - If no ID has requests, return `EvalResult{Val: out, EvalDetails: det, Err: nil}` (final
     attribute-only partial evaluation result).
   - For kinds present in `p.unknownHandlers`, deduplicate by comparable `Key()` within each kind,
     merging deduplicated sorted `ExprIDs` onto the corresponding `PendingRequest` (for example,
     `lookup('a') || lookup('a')` at nodes `3` and `7` yields one `PendingRequest` with
     `ExprIDs: [3, 7]`; repeated comprehension iterations at node `5` yield `ExprIDs: [5]`).
     Uncomparable keys are kept as separate `PendingRequest` entries without panicking.
2. **Concurrent execution:** Active handlers are launched in deterministic sorted-kind order with
   `sync.WaitGroup` and receive the caller's `ctx`. A panic in `Resolve` is recovered and converted
   into an error (`<kind>: handler panic: <val>`).
3. **Exit precedence:**
   1. `ctx.Err() != nil` -> return `EvalResult{Val: out, EvalDetails: det, Err: ctx.Err()}`.
   2. Any handler returned an error (ignoring errors when `ctx.Err() != nil`) -> return
      `errors.Join(...)` with each error prefixed by `<kind>: `.
   3. No handler registered (`len(batches) == 0`) or `!progress` -> return `*types.Err` (in both
      `EvalResult.Val` and `EvalResult.Err`) labeled with the first expression ID in `unk.IDs()`
      carrying a request:
      ```text
      unresolved unknown requests: cel.async (1), com.example.lookup (3)
      ```
4. **Replacement semantics:** Passing multiple handlers for the same `UnknownKind` to
   `cel.UnknownHandlers(...)` uses last-wins replacement. Passing a `nil` handler returns an error
   from `env.Program(...)`.

### 3.3. Interactions with Existing CEL Features

- **Partial evaluation & mixed unknowns:**
  - Attribute-only `Unknown` (no `GetRequests(id)` entries): returned directly with `Err: nil`.
  - Mixed attribute + request `Unknown` (e.g. `missing_var || lookup('a') == 'ok'`): requests are
    resolved first. If `lookup('a') == 'ok'` becomes `true`, short-circuiting yields `true`; if
    `false`, the next pass returns the attribute-only `Unknown` for `missing_var`.
  - `ResidualAst`: `unk.IDs()` always contains valid AST expression IDs (no call-ID pollution).
- **Synchronous `Eval` / `ContextEval`:**
  - Expressions with `decls.AsyncBinding` calls continue to fail fast with the existing
    `ConcurrentEval`-required error.
  - Synchronous bindings returning `NewUnknownRequest` return the `*types.Unknown` untouched on
    `Eval`/`ContextEval` (single pass, no resolution, no error conversion), where callers can
    inspect `unk.IDs()` and `unk.GetRequests(id)` directly.
- **Cost and memory tracking:** All passes share the same `ExecutionFrame`, so `cel.CostLimit` and
  `cel.MemoryLimit` accumulate across passes and naturally bound runaway resolution loops.
- **Policy composition (`policy`):** `policy.Compile` builds `aggregate` via list concatenation
  (`(c1 ? [o1] : []) + ...`) and `match` via nested ternaries. Because `unknown + list` collapses to
  `unknown`, returning `Unknown` for unresolvable work would hide concrete rule verdicts. Failing
  closed with `*types.Err` reports evaluation failure explicitly while keeping `aggregate`'s return
  type a single `list`.

### 3.4. Alternatives Considered

1. **Outer retry loop outside `cel` with a `Prepare` hook:** Creates two separate driver loops,
   prevents concurrent resolution alongside async calls, loses `ExecutionFrame` state/cost
   continuity, and cannot rewrite arbitrary `Activation` inputs.
2. **Per-evaluation handler registration (via `context.Context` or new `Program` method):** Adds
   implicit context coupling or widens `cel.Program`; carrying per-evaluation state in requests
   keeps handlers stateless and composable via `cel.Lib.ProgramOptions()`.
3. **Flatten requests without expression IDs (`Requests() []UnknownRequest`):** Loses AST node
   attribution on both `types.Unknown` and inside `UnknownHandler.Resolve`, preventing source-level
   tracing and node-labeled error reporting. Keeping only `GetRequests(id)` (mirroring
   `GetAttributeTrails(id)`) plus `PendingRequest.ExprIDs` gives full expression-ID awareness with
   no duplicate accessors.
4. **Expose `cel/async.Handler` and `interpreter.AsyncEvaluation`:** Forces `interpreter` to export
   internal channel/gate plumbing (`Completions()`, `ActiveCalls()`, `Launch()`) and widens the
   public API for little benefit; keeping the default async handler internal to `cel` keeps
   custom async replacement to a single narrow `AsyncCallRequest` interface.

### 3.5. Open Questions

1. **Request serialization (`cel/io.go`):** Out-of-process resolution or persisting undecided
   requests requires marshaling support. *Proposed:* defer until a concrete caller requires it.
2. **Optional pass cap:** Should `ConcurrentEval` also offer a `MaxResolutionRounds(n)` option in
   addition to `ctx` deadlines and `cel.CostLimit`? *Proposed:* start with `ctx` + `CostLimit` and
   add a cap only if operators request one.

---

## Part 4: Detailed Migration (Async Calls & Compatibility)

### 4.1. Migrating Async Calls onto `cel.AsyncCallKind`

The migration touches four internal locations without changing existing caller code:

1. **`interpreter/frame.go` (`ExecutionFrame.ComputeResult`):**
   - **Before:** returned `types.NewUnknown(acs.callID, nil)` (keyed by `callID` with
     `unspecifiedAttribute`).
   - **After:** returns `types.NewUnknownRequest(id, newAsyncCallRequest(acs, f.ctx))` (keyed by
     AST expression `id`).
2. **`interpreter/async.go`:**
   - Defines unexported `asyncCallRequest` implementing `cel.AsyncCallRequest` (`Kind()`, `Key()`
     returning `r.acs`, `CallID()`, `Function()`, `Overload()`, `Args()`, `Invoke(ctx)`,
     `Complete(res)`).
   - Retains existing `asyncGate`, `asyncCallStateTracker`, and `launch(...)` internals unchanged.
3. **`cel/program.go` (`newProgram` and `ConcurrentEval`):**
   - Moves the existing `DispatchPendingAsyncCalls` + `completions` + `p.drainStrategy` wait loop
     into an unexported default `UnknownHandler` for `cel.AsyncCallKind` (`defaultAsyncHandler`),
     installed automatically in `newProgram` unless `cel.UnknownHandlers(...)` already registered a
     handler for `cel.AsyncCallKind`.
   - Simplifies `ConcurrentEval` to the single kind-dispatched loop in Part 2.
4. **`interpreter/interpretable.go`:**
   - Applies `types.LabelUnknownNode(id, val)` alongside `labelErrNode(id, val)` on call evaluation
     paths so synchronous bindings returning `NewUnknownRequest(0, ...)` are attributed to their AST
     node ID.

### 4.2. Custom Async Handler Example

Replacing the default async scheduler requires implementing only `UnknownHandler` against
`cel.AsyncCallRequest`:

```go
type deterministicAsyncHandler struct{}

func (deterministicAsyncHandler) Kind() cel.UnknownKind { return cel.AsyncCallKind }

func (deterministicAsyncHandler) Resolve(ctx context.Context, reqs []cel.PendingRequest) (bool, error) {
	for _, p := range reqs {
		ar := p.Request.(cel.AsyncCallRequest)
		ar.Complete(ar.Invoke(ctx))
	}
	return len(reqs) > 0, nil
}

prg, err := env.Program(ast, cel.UnknownHandlers(deterministicAsyncHandler{}))
```

### 4.3. Backwards Compatibility

| Existing API / Test | Compatibility |
|---|---|
| `cel/program_async_test.go` | Passes unchanged — default `cel.AsyncCallKind` handler preserves `DrainStrategy`, concurrency limits, observers, retry, timeout, and cancellation. |
| `cel/async` package | Zero breaking changes and zero new exported types. |
| `ExecutionFrame.SetCompletions` | Signature unchanged (`chan<- int64` or internal to `cel`/`interpreter`). |
| `ExecutionFrame.DispatchPendingAsyncCalls` | Kept working and marked deprecated; no longer called by `ConcurrentEval`. |
| `types.Unknown.HasUnknownFunction()` | Preserved for any external caller constructing `NewUnknown(id, nil)`; no longer used by `ConcurrentEval`. |
| Partial evaluation & `ResidualAst` | Unchanged for attribute-only unknowns; fixes call-ID/AST-ID collision when combined with async calls. |

### 4.4. Test Plan

- **`common/types/unknown_test.go`:** `NewUnknownRequest` (nil filtering), `GetRequests(id)`
  (mirroring `GetAttributeTrails(id)`), `LabelUnknownNode`, `MergeUnknowns`, `IDs()`, and
  `Contains()` (including uncomparable keys).
- **`interpreter/async_test.go`:** Pending async calls emit `AsyncCallRequest` at the AST node ID
  (not `callID`); `Invoke`/`Complete` lifecycle; mixed partial evaluation + async call no longer
  collides on IDs; deprecated `DispatchPendingAsyncCalls` still works.
- **`cel/unknown_handlers_test.go` & `cel/program_async_test.go`:**
  - Single batch per pass with deduplication and merged, sorted `PendingRequest.ExprIDs` across
    repeated call sites and comprehensions; concurrent multi-kind resolution; `ctx` propagation.
  - Unresolved-requests `*types.Err` labeled with the first request's expression ID (no handler /
    `!progress`), handler errors & panic recovery.
  - Last-wins replacement order, including custom `cel.AsyncCallKind` replacement.
  - Attribute-only `Unknown` returned unchanged; mixed attribute + request resolution; `Eval` and
    `ContextEval` remaining single-pass.
  - Existing `cel/program_async_test.go` passing unmodified.
