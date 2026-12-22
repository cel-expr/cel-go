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
	Args() []ref.Val                   // returns a cloned slice
	Invoke(ctx context.Context) ref.Val // recovers panics; guards nil/closed ch and nil ref.Val
	Complete(res ref.Val)              // stores a *types.Err if res == nil
}
```

For custom `cel.AsyncCallKind` handlers, `Args()` returns a cloned slice so callers cannot mutate
internal call state; `Invoke(ctx)` recovers panics and converts `nil` or closed result channels,
`nil` `ref.Val` results, and `ctx` cancellation into `*types.Err`; and `Complete(nil)` stores a
`*types.Err` (never `nil`) so an incomplete call cannot trigger an infinite resolution loop. Custom
`Invoke`/`Complete` calls do **not** trigger `cel.AsyncCallObserver` — lifecycle callbacks belong to
the default scheduler, so custom handlers that replace it own their own observation (for example,
for batched or replayed calls).

The default `cel.AsyncCallKind` handler stays internal to `cel` and continues to honor existing
`cel.ConcurrentDrainStrategy`, `cel.AsyncMaxConcurrency`, `cel.AsyncCallObserver`, and
`cel.AsyncCompletionBufferSize` options — adding **zero** new exports to `cel/async`.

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
   all matched handlers **concurrently** under a per-pass cancellable context derived from the
   frame's cancellable context (`frame.ctx.ctx`, cancelled on the first handler error/panic).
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

// Per-evaluation late-bound function (declare the overload with cel.LateFunctionBinding() and
// supply a fresh cache per evaluation via cel.FunctionVars). Returns the cached value or an
// UnknownRequest (ID 0 is labeled by the interpreter).
//
// Do NOT close over a mutable cache in cel.UnaryBinding/BinaryBinding/FunctionBinding: those are
// registered once at Env/Program creation time and receive no ExecutionFrame, Activation, or
// context.Context, so sharing one cache across concurrent evaluations would cause data races,
// unbounded growth, and cross-tenant leakage.
func lookupFn(cache *lookupCache) cel.LateBoundFunction {
	return func(_ string, args ...ref.Val) ref.Val {
		id := string(args[0].(types.String))
		if v, ok := cache.Get(id); ok {
			return types.String(v)
		}
		return types.NewUnknownRequest(0, lookupReq{cache: cache, id: id})
	}
}

// Per-evaluation call site:
//
//	act, err := cel.FunctionVars(vars, map[string]cel.LateBoundFunction{
//		"lookup": lookupFn(newLookupCache()),
//	})
//	res := <-prg.ConcurrentEval(ctx, act)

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
  provided via `cel.Lib.ProgramOptions()`; see §3.3 for keeping `ConstantFoldingOptimizer` from
  invoking them at compile time) and shared across concurrent evaluations. Because
  `cel.UnaryBinding`/`BinaryBinding`/`FunctionBinding` are registered once at `Env`/`Program`
  creation time and receive no `ExecutionFrame`, `Activation`, or `context.Context`, they must not
  close over a shared mutable cache (which would risk data races, unbounded growth, and cross-tenant
  leakage). Instead, per-evaluation state (a call tracker, cache, or session) must be supplied per
  evaluation via `cel.LateBoundFunction` (`cel.FunctionVars`) or carried inside an input variable
  (such as an annotated receiver or session object) and attached to the request itself, avoiding any
  `Prepare` callback or variable-map rewriting. (A per-evaluation memo/result store on
  `ExecutionFrame` is noted in §3.5 as a future option for self-contained `cel.Lib` bindings.)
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
  do not know their AST node ID and construct unknowns with ID `0` (for both `NewUnknown(0, trail)`
  and `NewUnknownRequest(0, req)`). The interpreter relabels **both** ID-`0` `attributeTrails` and
  ID-`0` `requests` to the call node's ID on every call path (direct, late-bound, and async) via
  `types.LabelUnknownNode(nodeID, val)` — parallel to `labelErrNode` for `*types.Err`.
  `LabelUnknownNode` is copy-on-write (never mutating the input `*Unknown` or its maps/slices in
  place), preserves all non-zero expression IDs (such as `PartialActivation` trails) without
  removing any attribute trails, and merges relabeled ID-`0` trails and requests into any existing
  entries at `nodeID` (using the same comparable `(Kind, Key)` deduplication as `MergeUnknowns` for
  requests). As a result, a binding that attaches both an attribute trail and a request at ID `0`
  lands cleanly under `[nodeID]` rather than splitting `unk.IDs()` across `[0, nodeID]`.
- **Single primitive accessor:** `u.GetRequests(id)` mirrors `u.GetAttributeTrails(id)` and returns
  a cloned slice (or `nil, false` when absent). Callers walk `u.IDs()` to see every expression ID
  and inspect its trails and/or requests.
- **Merging, containment, formatting, and legacy flag:**
  - `MergeUnknowns` unions both `attributeTrails` and `requests` per expression ID. For `requests`,
    it clones `unk1`'s request slices before appending (no shared backing-array mutation) and
    deduplicates entries with matching comparable `(Kind(), Key())` per expression ID to prevent
    unbounded slice growth across repeated merges (e.g. comprehensions or boolean trees).
    Uncomparable keys are retained without panicking.
  - `IDs()` returns the sorted union of expression IDs across `attributeTrails` and `requests`.
  - `Contains(other)` performs subset matching per expression ID for `requests` (every request in
    `other.requests[id]` is present in `u.requests[id]`, even when `u` holds additional requests at
    `id`), alongside checking `attributeTrails`. Request matching compares `Kind()` and `Key()`:
    `nil` keys are checked explicitly before calling `reflect.ValueOf(key).Comparable()` (matching
    only another `nil` key of the same kind), comparable keys match via `==`, and uncomparable keys
    never panic and compare unequal (consistent with treating them as distinct entries during
    deduplication).
  - `Unknown.String()` is updated to format `requests` (in addition to `attributeTrails`) so
    request-only unknowns do not format as `""`.
  - `HasUnknownFunction()` remains `false` for `requests` — it continues to inspect only
    `attributeTrails` for `unspecifiedAttribute` (preserving compatibility for callers using
    `NewUnknown(id, nil)`).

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
   - **Mixed registered and unregistered kinds:** When a pass yields requests of both a registered
     kind and an unregistered kind (for example, `fast() || unregistered()`), `groupRequests`
     dispatches the registered kinds first rather than failing immediately. If resolving the
     registered kinds short-circuits the expression on the next pass, evaluation succeeds; if the
     unregistered kind is still needed once no registered kind remains, `len(batches) == 0` fails
     closed with an unresolved-requests error.
2. **Concurrent execution & cancellation:** For each pass, `ConcurrentEval` derives a per-pass
   cancellable context `passCtx, cancelPass := context.WithCancel(frame.ctx.ctx)` (always cancelled
   when the pass finishes) and launches active handlers in deterministic sorted-kind order with
   `sync.WaitGroup`, passing `passCtx`. A panic in `Resolve` is recovered and converted into an
   error (`<kind>: handler panic: <val>`). On the first handler error or panic, `cancelPass()` is
   called immediately so sibling handlers abort promptly and `ConcurrentEval`'s fail-fast contract
   is preserved. (Note: `defaultAsyncHandler` uses `passCtx` only for its per-pass wait and launches
   background async goroutines on `frame.ctx.ctx` — see §4.1 — so in-flight calls outlive a single
   pass under `DrainNone`/`DrainReady` and are cancelled by `frame.Close()`.)
   - **Multi-kind head-of-line blocking trade-off:** Waiting on `wg.Wait()` means a slow handler for
     one kind delays re-evaluation until it returns, even if a faster handler for another kind
     already resolved a branch that would short-circuit the expression (e.g. `fast() || slow()`).
     Re-evaluating on the first handler to report progress (while leaving other handlers in flight)
     is an alternative/future option, traded off here for simpler per-pass synchronization and
     avoiding concurrent handler writes during `Exec(frame)`.
3. **Exit precedence and `EvalResult` contract:**
   Post-pass and resolution `ConcurrentEval` exit paths follow a single, self-consistent
   `EvalResult` contract (pre-evaluation setup errors such as a `nil` program/context or frame
   creation failure, and recovered `Exec` panics such as `EvalCancelledError` or
   `cost.LimitExceededError`, continue to return `Val: nil` as in `cel/program.go`;
   `InterruptError` continues to wrap `context.Cause(ctx)` in `Err`):

   | Exit condition | `EvalResult.Val` | `EvalResult.Err` | Rationale |
   |---|---|---|---|
   | Concrete value or attribute-only `Unknown` | `out` | `nil` | Normal completion (including partial evaluation) |
   | `ctx.Err() != nil` | `out` (last `*types.Unknown`) | `ctx.Err()` | Preserves pending unknown state on timeout/cancellation (matches existing `ConcurrentEval` contract; requests must not retain pooled `*evalContext`, see §4.1) |
   | Runtime `types.Err`, handler error/panic, or unresolved requests (`len(batches) == 0` / `!progress`) | `errVal` (`*types.Err`) | `errVal` | Consistent `*types.Err` in both `Val` and `Err` across every evaluation and resolution failure |

   Exit precedence after a resolution round:
   1. `ctx.Err() != nil` -> return `EvalResult{Val: out, EvalDetails: det, Err: ctx.Err()}`.
   2. Any handler returned an error or panicked (ignoring errors when `ctx.Err() != nil`) -> wrap
      `errors.Join(...)` (each prefixed by `<kind>: `) as a `*types.Err`
      (`types.WrapErr(...).(*types.Err)`) and return
      `EvalResult{Val: errVal, EvalDetails: det, Err: errVal}`.
   3. No handler registered (`len(batches) == 0`) or `!progress` -> return `*types.Err` (in both
      `EvalResult.Val` and `EvalResult.Err`) labeled with the first expression ID in `unk.IDs()`
      carrying a request:
      ```text
      unresolved unknown requests: cel.async (1), com.example.lookup (3)
      ```
4. **Replacement semantics & validation:** Passing multiple handlers for the same `UnknownKind` to
   `cel.UnknownHandlers(...)` uses last-wins replacement. Passing a `nil` handler or a handler with
   an empty `h.Kind() == ""` returns an error from `env.Program(...)`.

### 3.3. Interactions with Existing CEL Features

- **Partial evaluation & mixed unknowns:**
  - Attribute-only `Unknown` (no `GetRequests(id)` entries): returned directly with `Err: nil`.
  - Mixed attribute + request `Unknown` (e.g. `missing_var || lookup('a') == 'ok'`): requests are
    resolved first. If `lookup('a') == 'ok'` becomes `true`, short-circuiting yields `true`; if
    `false`, the next pass returns the attribute-only `Unknown` for `missing_var`.
  - `ResidualAst`: `Env.ResidualAst` reads `details.State()` (via `interpreter.PruneAst`) rather
    than `unk.IDs()` directly; additionally, `unk.IDs()` itself always contains valid AST expression
    IDs (no call-ID pollution).
- **Synchronous `Eval` / `ContextEval`:**
  - Expressions with `decls.AsyncBinding` calls continue to fail fast with the existing
    `ConcurrentEval`-required error.
  - Synchronous bindings returning `NewUnknownRequest` return the `*types.Unknown` untouched on
    `Eval`/`ContextEval` (single pass, no resolution, no error conversion), where callers can
    inspect `unk.IDs()` and `unk.GetRequests(id)` directly.
- **Constant folding (`cel/folding.go`):** `NewConstantFoldingOptimizer`'s `evaluateExpr` currently
  calls `prg.ConcurrentEval(context.Background(), partialActivation)` (skipping only async and
  late-bound calls). Update `cel/folding.go` so constant folding evaluates without unknown-handler
  resolution (for example, single-pass `Eval` with `BypassAsyncProtection()`, or clearing registered
  unknown handlers on the folding program), preventing synchronous bindings paired with
  library-registered `cel.UnknownHandlers(...)` from firing live external handlers at compile time
  with `context.Background()`. Any returned `*types.Unknown` continues to be treated as
  `errCannotFold`.
- **Cost and memory tracking:** All passes share the same `ExecutionFrame`, so `cel.CostLimit`
  accumulates across passes and, together with `ctx` deadlines/cancellation (and the optional pass
  cap in §3.5), bounds runaway resolution loops. By contrast, `cel.MemoryLimit` tracks a peak
  single-value watermark (aggregate element count) and prices `*types.Unknown` as `1`; it does not
  accumulate across passes and does not bound repeated resolution rounds.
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
3. **Per-evaluation memo/result store on `ExecutionFrame`:** If `cel.Lib` extensions need
   self-contained synchronous bindings that resolve `UnknownRequest`s without requiring callers to
   wire per-evaluation `cel.FunctionVars` (or carry state on an input variable), should
   `ExecutionFrame` expose a per-evaluation memo/result store (or frame-aware binding variant)?
   *Proposed:* start with `cel.LateBoundFunction` (`cel.FunctionVars`) and input-carried state, and
   revisit a frame-scoped store as a future option if extension ergonomics require it.

---

## Part 4: Detailed Migration (Async Calls & Compatibility)

### 4.1. Migrating Async Calls onto `cel.AsyncCallKind`

The migration touches four internal locations without changing existing caller code:

1. **`interpreter/frame.go` (`ExecutionFrame.ComputeResult`):**
   - **Before:** short-circuited on `acs.ResultOrUnknown()` and returned
     `types.NewUnknown(acs.callID, nil)` (keyed by `callID` with `unspecifiedAttribute`).
   - **After:** short-circuits **only** on a completed `acs.result != nil`; otherwise returns
     `types.NewUnknownRequest(id, newAsyncCallRequest(acs, ...))` (keyed by AST expression `id`).
     `asyncCallRequest` must reference only **non-pooled** per-evaluation async state (such as
     `acs`, its `asyncGate`, and the frame's `context.Context`/`AsyncObserver`) — **not** the pooled
     `f.ctx` (`*evalContext`) or pooled `*asyncCallStateTracker`, which `ExecutionFrame.Close()`
     zeros and returns to `evalContextPool` / `asyncCallStateTrackerPool` (retaining `f.ctx` would
     cause use-after-pool-release races when `EvalResult.Val` is returned on cancellation or
     retained by a handler).
2. **`interpreter/async.go`:**
   - Defines unexported `asyncCallRequest` implementing `cel.AsyncCallRequest` (`Kind()`, `Key()`
     returning `r.acs`, `CallID()`, `Function()`, `Overload()`, `Args()` returning a cloned slice,
     `Invoke(ctx)` recovering panics and guarding `nil`/closed channels and `nil` `ref.Val`, and
     `Complete(res)` storing a `*types.Err` when `res == nil` so an evaluation cannot loop
     infinitely). Custom `Invoke`/`Complete` calls do not invoke `AsyncObserver`.
   - Updates `asyncCallState.ResultOrUnknown()` and `asyncCallStateTracker.launch(...)` to emit
     `types.NewUnknownRequest` at `acs.id` (not legacy request-less `types.NewUnknown(acs.callID, nil)`)
     while `acs.started && acs.result == nil` (and when a launch slot cannot be acquired), so
     still-in-flight async calls on Pass 2+ under `async.DrainNone`/`async.DrainReady` cannot cause
     `ConcurrentEval` to terminate prematurely as an attribute-only partial evaluation.
   - Retains existing `asyncGate` and `asyncCallStateTracker` internals otherwise unchanged.
3. **`cel/program.go` (`newProgram` and `ConcurrentEval`):**
   - Moves the existing `DispatchPendingAsyncCalls` + `completions` + `p.drainStrategy` wait loop
     into an unexported default `UnknownHandler` for `cel.AsyncCallKind` (`defaultAsyncHandler`),
     installed automatically in `newProgram` unless `cel.UnknownHandlers(...)` already registered a
     handler for `cel.AsyncCallKind`.
   - `defaultAsyncHandler` launches background async goroutines on the frame's cancellable context
     (`frame.ctx.ctx`, cancelled by `frame.Close()`), **not** the raw caller `ctx` and **not** the
     per-pass handler context (`passCtx`), while waiting on `completions` against `passCtx`.
   - To avoid deadlocking on `<-completions`, `defaultAsyncHandler.Resolve` returns `(true, nil)`
     immediately if any request in `reqs` has already completed before waiting, and returns
     `(false, nil)` if `frame.ActiveAsyncCalls() == 0` and `completions` is empty.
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
| `types.Unknown.HasUnknownFunction()` | Preserved for any external caller constructing `NewUnknown(id, nil)`; remains `false` for `requests` and is no longer used by `ConcurrentEval`. |
| Partial evaluation & `ResidualAst` | Unchanged for attribute-only unknowns; fixes call-ID/AST-ID collision when combined with async calls. |

### 4.4. Test Plan

- **`common/types/unknown_test.go`:** `NewUnknownRequest` (nil filtering), `GetRequests(id)`
  (mirroring `GetAttributeTrails(id)`), `LabelUnknownNode` (relabeling both ID-`0` `attributeTrails`
  and ID-`0` `requests` while preserving non-zero IDs), `MergeUnknowns`, `IDs()`, and `Contains()`
  (including uncomparable keys).
- **`interpreter/async_test.go`:** Pending async calls emit `AsyncCallRequest` at the AST node ID
  (not `callID`); `Invoke`/`Complete` lifecycle; mixed partial evaluation + async call no longer
  collides on IDs; deprecated `DispatchPendingAsyncCalls` still works.
- **`cel/unknown_handlers_test.go` & `cel/program_async_test.go`:**
  - Single batch per pass with deduplication and merged, sorted `PendingRequest.ExprIDs` across
    repeated call sites and comprehensions; concurrent multi-kind resolution; `ctx` propagation.
  - Mixed registered + unregistered request kinds short-circuiting when a registered kind resolves
    the expression, and failing closed when the unregistered kind remains needed.
  - Unresolved-requests `*types.Err` labeled with the first request's expression ID (no handler /
    `!progress`), handler errors & panic recovery (consistent `*types.Err` in both `Val` and `Err`).
  - Last-wins replacement order, including custom `cel.AsyncCallKind` replacement.
  - Attribute-only `Unknown` returned unchanged; mixed attribute + request resolution; `Eval` and
    `ContextEval` remaining single-pass.
  - Existing `cel/program_async_test.go` passing unmodified.
