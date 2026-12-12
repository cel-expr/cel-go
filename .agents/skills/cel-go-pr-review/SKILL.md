---
name: cel-go-pr-review
description: Perform a structured feature, code, security, and consistency review of a pull request on github.com/cel-expr/cel-go. Use when the user asks to review a CEL-Go PR (by PR number, GitHub URL, or local branch/diff), evaluate a new CEL-Go feature or extension, or check PR compliance with CEL-Go conventions, Go style, security hardening, cost models, library versioning, and cel-conformance tests.
---
# CEL-Go Pull Request Review

Perform a thorough **Feature**, **Code**, and **Consistency** review of a pull
request targeting `github.com/cel-expr/cel-go`.

> **Do not post comments or reviews to GitHub unless explicitly approved.** Use
> read-only `gh` commands to inspect the PR, present your structured review and
> interactive finding selector to the user first, allow editing before approval,
> and only post to GitHub after explicit final approval.

---

## Step 1: Gather PR Context

Use the `gh` CLI (via the `github` skill when available) to inspect the PR
without dumping unbounded output:

```bash
gh pr view <PR> -R cel-expr/cel-go \
  --json number,title,body,author,state,isDraft,baseRefName,headRefName,files,reviews,comments,statusCheckRollup
gh pr diff <PR> -R cel-expr/cel-go --name-only
gh pr checks <PR> -R cel-expr/cel-go
gh api repos/cel-expr/cel-go/pulls/<PR>/comments --paginate \
  --jq '.[] | {path, line, user: .user.login, body}'
```

Then inspect the diff (file by file or bounded chunks) and, when a local
checkout of `cel-expr/cel-go` is available, read the surrounding context of
modified files (existing overloads, cost models, tests, `README.md`, and latest
release tag via `git tag --sort=-creatordate | head -n 10`).

If the user is reviewing local/uncommitted changes instead of an open GitHub PR,
inspect `git status`, `git diff`, and `git log` in the `cel-go` checkout.

---

## Step 2: Feature Review

Evaluate the feature's fit with CEL and CEL-Go **before** diving into detailed
implementation nitpicks:

1. **Fits existing CEL-Go shape & backward compatibility**:
   - Does the change align with CEL's core design (non-Turing-complete,
     side-effect-free, deterministic, portable, safe expression evaluation) and
     existing CEL-Go architecture (core types/checker/interpreter vs. extension
     library)?
   - Watch for changes that rename or alter widely used canonical type or config
     names. In particular, **`type<dyn>` must be special-cased to `"type"`**
     (rather than switching `"type"` to `"type<dyn>"`), since `"type"` is used
     widely across existing configs, policies, and APIs and changing it is
     disruptive. If an alignment change would break established CEL-Go names,
     recommend preserving the established form and updating `cel-conformance` /
     other stacks to match.
   - If the feature fits, proceed directly to **Code Review** and
     **Consistency Review**.

2. **Ported from another CEL stack (`cel-java`, `cel-cpp`, `cel-spec`)**:
   - If the feature originates in `github.com/cel-expr/cel-java`,
     `github.com/cel-expr/cel-cpp`, or `github.com/cel-expr/cel-spec`, proceed
     to review **and add a Cross-Repo Consistency Check**:
     - Use `gh search code` / `gh api` (or a local `cel-spec` checkout) to
       compare function names, overload signatures, argument/return types,
       namespace/receiver conventions, error vs. `optional.none()` semantics,
       and edge-case behavior across the repos.
     - Flag any unexplained semantic, naming, or signature divergence.

3. **Brand new and outside existing CEL feature patterns**:
   - Do **not** rubber-stamp the design. Explicitly highlight this at the top of
     the review and analyze:
     - Whether an **alternative approach** would fit CEL better (e.g., an
       extension library rather than core, a macro vs. function, composing
       existing comprehensions/optionals, or keeping logic host-side).
     - Whether the feature is a **fit for CEL at all**.
   - Raise these design questions prominently before or alongside code-level
     feedback.

---

## Step 3: Code Review

Review every changed file for:

### 3.1 Logical Correctness & Modularity
- Verify semantic correctness across normal, boundary, empty, zero, nil,
  Unicode/UTF-8, dynamic (`dyn`), and error/unknown-value cases.
- Verify compile-time type-checking declarations match runtime bindings
  (argument order, receiver vs. global, return type, type parameters).
- For type-system or `common/env` changes, check cross-package callers of
  `(*types.Type).IsAssignableType`, `IsEquivalentType`, and `SignatureOverlaps`
  outside `checker` (`common/types`, `common/decls`, `policy`, `repl`), and
  verify `isEqualOrLessSpecific` symmetry in `checker/types.go`.
- Check modularity: clean separation of concerns between parsing, checking,
  runtime evaluation, AST validators, and extension wiring; avoid overly
  monolithic functions or leaky abstractions.
- Verify test coverage includes positive cases, negative/error cases, boundary
  inputs, and version-gating tests where applicable.

### 3.2 Style, Readability, Standard Library Reuse, DRY & DAMP
- **Prefer Go Standard Library & Existing Utilities**:
  - Actively look for hand-rolled code that can be simplified using Go standard
    library packages (e.g., `strings` such as `Trim`/`TrimSpace`/`TrimFunc`/
    `Split`/`SplitSeq`/`IndexAny`/`ContainsAny`, `bytes`, `slices`, `maps`,
    `unicode`, `unicode/utf8`, `strconv`, `regexp`, `cmp`, `errors`, `math`,
    `net/netip`, `encoding/*`, `sync`) or existing CEL-Go internal helpers
    (`common/*`).
  - Flag custom character classifiers, whitespace trimmers, parsers, or
    collection loops when a standard library primitive or a simple allowlist
    makes the implementation shorter, clearer, and less bug-prone (keeping
    allocation and hot-path performance trade-offs in mind).
  - Flag new third-party dependencies when the Go standard library or an
    existing `go.mod` dependency already covers the need.
- **DRY code**: Eliminate duplicated logic across overloads, bindings, guards,
  and cost helpers through clean shared functions.
- **DAMP descriptions**: Documentation comments, error messages, and tests
  should be **Descriptive And Meaningful** — prefer clear, self-contained
  descriptions and explicit test cases over cryptic indirection.
- **Go Style Guide & Build Hygiene**: Check naming (package names, exported
  identifiers, receivers, unexported helpers), idiomatic Go error handling, doc
  comment formatting, slice/map preallocation, and adherence to the Google Go
  Style Guide. When new `.go` source or test files are added, verify Apache 2.0
  license headers and corresponding `BUILD.bazel` updates.

### 3.3 Concurrency & Race Conditions
- `cel.Env`, compiled `cel.Program`, library bindings, type adapters, and
  validators are routinely shared and invoked concurrently across goroutines.
- Check for:
  - Shared mutable state (package globals, maps, slices, cached structs,
    mutable fields on library structs) read/written during compilation or
    evaluation without synchronization.
  - Closures captured in `CompileOptions()` / `ProgramOptions()` mutating
    shared state (e.g., capturing `adapt` or mutable buffers across `Env.Extend`
    calls).
  - Inconsistent locking, missing `sync.Once`, lock-order issues, or subtle
    data races.
- When reviewing locally, run `go test -race ./...` on affected packages if
  feasible.

### 3.4 Security & Untrusted Expression Hardening
Assume an **untrusted attacker** controls the CEL expression (and potentially
expression inputs). Audit specifically for:

- **Compute & Memory Exhaustion (DoS)**:
  - Algorithmic complexity blowups (quadratic/exponential runtime, catastrophic
    backtracking, unbounded recursion / stack overflow, unconstrained list/map
    allocations such as large ranges, slices, repeats, or format expansions).
  - Missing size, depth, or precision bounds on parsing/formatting/allocation
    helpers (compare with existing guards such as `maxParseSize`,
    `maxRangeSize`, `maxPrecision`, or checker/interpreter limits). Remember
    that runtime `cel.CostLimit(...)` and `MemoryLimit` evaluate **after** a
    binding returns, so amplifying operations must enforce pre-allocation
    guards before allocating.
  - Uncosted or under-costed operations that could let an expression bypass
    static cost admission or runtime `cel.CostLimit(...)`.
- **Security Measure Bypasses & Constant-Folding Hazards**:
  - Circumventing AST validators, comprehension nesting limits, regex/format
    checks, homogeneous literal checks, or type/field visibility restrictions.
  - Eager `UnaryBinding`/`BinaryBinding`/`FunctionBinding` calls whose
    arguments are constant (including zero-argument calls) are folded at
    compile/optimization time by `cel.NewConstantFoldingOptimizer()` (which
    skips only `cel.LateFunctionBinding()` and `cel.AsyncBinding()`). Flag any
    impure, I/O, or non-deterministic eager binding that could execute or
    freeze a value during optimization.
- **Overflows, Panics & Unhandled Runtime Errors**:
  - Integer overflow/underflow (`int64`/`uint64` arithmetic, negating
    `math.MinInt64`, casting `int64` ↔ `int` ↔ `uint64`, index arithmetic).
  - Unchecked type assertions (e.g., assuming `ref.Val` is a concrete type when
    `dyn`, `types.Err`, or `types.Unknown` could reach a binding), nil pointer
    dereferences, slice out-of-bounds panics, division/modulo by zero, invalid
    UTF-8 slicing.
  - Every failure path on untrusted input must return a CEL error
    (`types.NewErr(...)` / `types.ValOrErr(...)`) or `optional.none()` per
    contract—never panic.

---

## Step 4: Consistency Review

Verify all applicable CEL-Go consistency requirements, especially for extensions
and new function/macro declarations:

1. **Extension Package `README.md`**:
   - Extensions **must** be documented in a `README.md` file inside the package
     where the extension lives (e.g., `ext/README.md` for `package ext`, or
     `ext/<subpkg>/README.md` for subpackages).
   - Check that new functions, types, options, signatures, version notes, and
     examples are documented accurately and match the implementation.

2. **Declaration Docs & Overload Examples**:
   - Extension function declarations **must** include `cel.FunctionDocs(...)`
     (or `FunctionDocs`) on the top-level `cel.Function(...)`.
   - Every overload (`cel.Overload` / `cel.MemberOverload`) **must** include at
     least one `cel.OverloadExamples(...)` (or `OverloadExamples`).

3. **Cost Models (`docs/cost-model.md`)**:
   - Reference:
     `https://github.com/cel-expr/cel-go/blob/master/docs/cost-model.md` (or
     local `docs/cost-model.md`).
   - Verify every new declaration/overload has an associated cost model
     registered via `cel.CostModel(...)` using declarative `cost.Overload` /
     `cost.MemberOverload` (`cost.EvalCost`, and `cost.ResultSize` when
     returning sized or container values).
   - Check:
     - Saturating arithmetic (`cost.Safe*` / `common/cost` combinators) — no
       wrapping `uint64` arithmetic.
     - Container results propagate `List(len, elem)` / `Map(size, key, val)`
       metadata so downstream operations are not underpriced or saturated
       needlessly.
     - Soundness ($\text{Min} \le \text{Actual} \le \text{Max}$) under both
       `DefaultSizingStrategy` and `AggregateSizingStrategy`.
     - If modifying an existing overload's cost model across revisions, check
       for `cost.BeforeVersion(...)` compatibility where appropriate.
     - Verify cost estimation and runtime tracking tests exist.

4. **Extension Library Version Bump**:
   - Extensions **must** receive a library version bump whenever they add new
     features/overloads or change costs **between versioned CEL-Go releases**.
   - Check the latest `v*` release tag in `cel-go` to determine whether the
     extension has already been bumped since the last release:
     - If not yet bumped since the last release tag, require a version bump and
       version-gating (`lib.version >= N`) for new features or cost changes,
       plus version tests and updated docs.
     - If already bumped since the last release tag, verify the new feature/cost
       change is gated under the unreleased bumped version and documented
       consistently.

5. **Conformance Tests (`github.com/cel-expr/cel-conformance`)**:
   - Check the PR description and comments for a reference to a PR against
     `github.com/cel-expr/cel-conformance` providing conformance tests for the
     new feature.
   - If referenced, inspect that PR (`gh pr view <num> -R cel-expr/cel-conformance`)
     to check alignment with the CEL-Go implementation if needed.
   - **Not a blocker**: If no `cel-conformance` PR or tests are present, do not
     block approval solely on this, but **explicitly note it** in the review.

---

## Step 5: Present Findings & Interactive Review Feedback Workflow

### 5.1 Writing Style, Finding Consolidation & Code Blocks (Apply Before Presenting)

- **Clear, plain English — concise without being terse**: Write each finding in
  natural, readable prose (typically 2–4 sentences) explaining what currently
  happens, why it matters, and what to do. Avoid heavy jargon, buzzwords, and
  cramming long lists of internal function names into one dense sentence.
- **Prune subsumed findings**: Before presenting findings or building the
  checkbox list, check whether adopting one higher-level finding removes the
  need for smaller downstream nits (for example, replacing custom helpers with
  a Go standard library function eliminates smaller nits inside those helpers).
  **Keep the single root finding and omit the subsumed ones.** Avoid nitpicking
  untouched code outside the PR's scope.
- **Code blocks only for illustrative example tests**: When flagging a
  non-obvious parsing, escaping, validation, or boundary bug, include a short
  failing-input example test showing the input, what currently happens, and
  what should happen. Do not include code blocks for general prose
  recommendations, regex snippets, or full implementation rewrites.

### 5.2 Present the Structured Review

Organize your review clearly with concrete `file:line` references:
- **Summary & Recommendation**: PR link, CI status, and clear verdict
  (`Approve`, `Approve with nits`, `Request Changes`, or `Needs Design Discussion`).
- **1. Feature Review**: Fit with CEL-Go, cross-repo consistency (`cel-java`,
  `cel-cpp`, `cel-spec`) when applicable, or design alternatives if brand new.
- **2. Code Review**: Grouped into **Blocking**, **Non-Blocking**, and
  **Concurrency & Security**.
- **3. Consistency Review**: Checklist table covering Package `README.md`,
  `FunctionDocs` & `OverloadExamples`, Cost Models (`docs/cost-model.md`),
  Library Version Bump, and `cel-conformance` PR reference *(non-blocking)*.

### 5.3 Interactive Checkbox Selection & Edit-Before-Approval

Whenever there are actionable findings, immediately offer the deduplicated list
as plain-English checkbox options using an interactive checkbox prompt (such as
`ask_question` when available, or a markdown checklist fallback):

1. **Question 1 (`is_multi_select: true`)**: List only the distinct,
   non-subsumed findings as clear, jargon-free checkbox options prefixed with
   category and location (e.g.,
   `[Blocking] path/to/file.go:123 — <plain-English summary>`). Prefix
   recommended items with `(Recommended)`.
2. **Question 2 (`is_multi_select: false`)**: Let the user choose whether to
   edit before approving or approve immediately:
   - `(Recommended) Draft the comments so I can review and edit them before approving`
   - `Approve the selected findings as-is and post as REQUEST_CHANGES` *(or `APPROVE` when appropriate)*
   - `Approve the selected findings as-is and post as COMMENT`
   - `Approve and output the review text here without posting to GitHub`

### 5.4 Edit & Final Approval Loop

- If the user selects **review and edit before approving** (or provides edits),
  present the exact drafted review feedback:
  - Top-level review `event` (`COMMENT` / `REQUEST_CHANGES` / `APPROVE`) and
    `body`.
  - Each selected inline comment numbered with its exact `path`, diff-visible
    `line`, and plain-English `body` (including a short example test only where
    it clarifies the point).
- Ask the user for any edits to wording, severity, line placement, or review
  event (or final approval to submit). Repeat until the user explicitly
  approves.

### 5.5 Submitting Approved Feedback to GitHub

Only after explicit final approval to post on GitHub:
- Verify every inline comment's `line` lies inside a diff hunk on the PR's right
  side (`side: "RIGHT"`); move any out-of-diff remarks into the top-level
  review `body` so the GitHub API does not reject the payload.
- Submit atomically with `gh api -X POST repos/cel-expr/cel-go/pulls/<PR>/reviews --input -`
  with `commit_id`, `event`, `body`, and `comments`, then report the resulting
  GitHub review URL back to the user.