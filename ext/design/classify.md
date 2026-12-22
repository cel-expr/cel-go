# CEL Content Classification & Signal Tracking Extension (`ext/classify`) Design

Status: draft for review. This document specifies the **classification model and CEL surface**
of `ext/classify`. Value annotation, on-demand unknown resolution, scanner ingestion, and backend
mappings are out of scope (§7) and tracked separately.

## 1. Overview

The `ext/classify` Go submodule (`cel.dev/cel-go/ext/classify`) lets CEL policies reason about
probabilistic **signals** (security, safety and privacy findings) and deterministic **labels**
attached to typed targets. It builds on the **CEL AI Attributes & Policy Authoring** architecture
(`cel.expr.ai`, [cel-spec][spec-509]).

Signals use a two-level **`category:tag`** taxonomy (for example `'privacy:payment-card'`,
`'privacy:secret-key'`, `'threat:injection'`). A target's classification state is exposed through
two concepts:

1. **Labels** (`<T>.labels() -> map(string, dyn)`): deterministic metadata such as reviewer
   attestations (`verified-by`, `verified-date`) or governance flags. They come from the target's
   own metadata (Markdown frontmatter, MCP `_meta`) plus labels the host attaches (§4).
2. **SignalSet** (`<T>.signals(spec)` and `<T>.signals([specs]) -> classify.SignalSet`): the
   target's findings and not-yet-classified keys, **scoped** to the named categories, groups, or
   tags. Every signal query starts from a scope. A scope can be narrowed with exceptions and
   confidence-band filters, and is answered by three-valued boolean terminals (`anyMatch()`,
   `allMatch()`). Each answer is `true`, `false`, or CEL `Unknown` when it depends on a key that
   hasn't been checked (no covering classifier ran, or one failed):

   ```cel
   // Any payment account (card or bank) at confidence >= 0.70 (Unknown only if undecidable):
   skill.signals('privacy:payment-account').minConfidenceOf(0.70).anyMatch()

   // Single-signal threshold (Unknown if not classified):
   skill.signals('threat:injection').minConfidenceOf(0.85).anyMatch()

   // Every threat except malicious URIs:
   skill.signals('threat').except('threat:malicious-uri').anyMatch()

   // Both a safety finding and a privacy finding at >= 0.80:
   skill.signals(['safety', 'privacy']).minConfidenceOf(0.80).allMatch()
   ```

The typed targets are:

- `content.Content` and `markdown.Content` (from `ext`);
- `mcp.Tool` and `a2a.AgentCard` (from `ext/mcp` and `ext/a2a`);
- `os.Command` and `api.Request` (defined by `classify`);
- `classify.ScanResult`.

[spec-509]: https://github.com/google/cel-spec/pull/509

---

## 2. Core Model

### 2.1. `TagKey`, `SignalEntry`, and confidence

- **`TagKey`** (`uint64`, laid out as `[0 | category_id (15b) | tag_id (48b)]`) identifies a
  **canonical** category, leaf `category:tag`, or tag group (§3.2). The entire `TagKey` and
  `category_id` bitspace is reserved for canonical signals; vendor-scoped signals (§3.3) do not
  participate in these bits and are kept as independent, untrusted strings.
  - **Categories.** `category_id` is a canonical `Dictionary` category.
  - **Category keys.** A key with `tag_id == 0` means the **whole category**. In queries it is the
    same as `'category'` or `'category:*'`.
  - **Group keys.** A canonical key whose top `tag_id` bit is set is a **tag group**: the low 47
    bits are a bitmask over the category's leaf tags, where bit `i` is the leaf with
    `tag_id == i + 1`. A group key is self-describing, so its members are known without the
    `Dictionary`.
- **Leaves only for facts.** Findings, unknown keys and classifier coverage are always leaf or
  category keys (or, for vendors, exact `<vendor>:<label>` or `<vendor>` strings). Groups appear
  only in queries, and are expanded to their members wherever a set of keys is stored.
- **`SignalEntry`** pairs a canonical leaf `TagKey` with a `float64` confidence in `(0.0, 1.0]`.
  Vendor findings are stored separately by exact `<vendor>:<label>` string with the same confidence
  range. Only observed findings are stored, so lookup cost scales with the number of findings, not
  with the size of the `Dictionary`.

**Confidence rules:**

- **Normalization.** `NaN` and values `<= 0.0` are treated as absent; values `> 1.0` clamp to
  `1.0`.
- **Validation and dynamic thresholds.** Literal thresholds must be finite and in `[0.0, 1.0]`,
  with `min <= max` for `confidenceOf`. The `ASTValidator` that `classify.Library` registers
  reports violations at compile time. For dynamic (non-literal) thresholds at runtime, any value
  `< 0.0` (including `-Inf`) is treated as `0.0`, any value `> 1.0` (including `+Inf`) is treated
  as `1.0`, and `NaN` is an evaluation error. (After clamping, an inverted or empty band matches
  nothing; see §2.4.)
- **Max-merge.** Adding a duplicate key keeps `max(conf_a, conf_b)`, which is associative,
  commutative and idempotent.

**Dictionary use.** `classify.Library(classify.WithDictionary(d))` uses `Dictionary` in two
places:

- **At compile time,** the validator checks literal spec strings and thresholds.
- **At runtime,** bindings parse canonical spec strings into `TagKey`s on every call (literal or
  dynamic), keep vendor specs as independent strings (§3.3), and format canonical keys back into
  span fields and `Unknown` attribute trails.

There is no compile-time pre-resolution of specs.

### 2.2. "Not checked" versus "checked and absent"

Absence from the findings means two different things:

1. **Checked and absent (definitive negative):** a classifier covering the key ran cleanly and
   found nothing.
2. **Not checked (`Unknown`):** no classifier covering the key has run, or a covering classifier
   failed (error, timeout, panic). Adapters may add their own reasons, such as a backend reporting
   that it skipped or truncated the input.

`SignalSet` keeps these apart without sentinel values:

```go
type SignalSet struct {
    present        []SignalEntry      // sorted by canonical Key; leaf keys with confidence > 0
    unknown        []TagKey           // sorted canonical keys known to be unclassified; tag_id == 0 means whole category
    allUnknown     bool               // every key is unknown unless covered by resolved
    resolved       []TagKey           // with allUnknown: canonical keys whose classification is complete
    vendorPresent  map[string]float64 // vendor leaf "<vendor>:<label>" -> confidence in (0.0, 1.0]
    vendorUnknown  []string           // sorted vendor namespaces or leaves known to be unclassified
    vendorResolved []string           // with allUnknown: resolved vendor namespaces or leaves
    spans          []SignalSpan       // optional source spans for audit and UI
}

// SignalMatch is the lazy filter view over *SignalSet, typed as classify.SignalSet in CEL.
type SignalMatch struct {
    signals       *SignalSet
    targets       []TagKey   // expanded canonical scope keys (empty with no vendorTargets matches nothing)
    vendorTargets []string   // exact vendor namespace or "<vendor>:<label>" scope strings (§3.3)
    terms         [][]TagKey // per-spec expanded canonical leaf sets (after except), used by allMatch()
    vendorTerms   []string   // per-spec vendor namespace or leaf strings (after except), used by allMatch()
    minConf       float64    // inclusive lower bound
    maxConf       float64    // inclusive upper bound
    // plus an optional on-demand classification source (for session-backed evaluation)
}
```

There are two shapes:

- **Closed-world sets** (`allUnknown == false`) list exactly which keys are unknown.
  - `NewSignalSet()` is a clean, completed scan.
  - `NewUnknownSignalSet(keys...)` marks specific keys as unknown.
  - Scanner results use this shape.
- **Default-unknown sets** (`allUnknown == true`) treat every key as unknown unless it is covered
  by `resolved`. A leaf counts as covered when the leaf or its category key is in `resolved`.
  - `UnclassifiedSignals()` has nothing resolved.
  - Sessions use this shape and grow `resolved` as classifiers complete.

A key `k` is:

- **Present** if a `present` entry matches it. A leaf entry at confidence `1.0` is definitive even
  when `k` is otherwise unknown, because max-merging can't change it.
- **Unknown** if `k` overlaps a key in `unknown` (or `vendorUnknown`), or the set is
  default-unknown and `k` isn't covered by `resolved` (or `vendorResolved`). Two canonical keys
  overlap when they share a `category_id` and either is the category key or their tags are equal.
  Two vendor keys overlap by exact string match when they share the same `<vendor>` namespace and
  either is the whole-namespace key or their `<vendor>:<label>` strings are equal. Vendor keys and
  canonical keys never overlap.
- **Known absent** otherwise.

### 2.3. Scopes

Every signal query begins by naming the keys it is about with `<T>.signals(...)`:

- **`<T>.signals(spec)`** scopes the target's signals to one category, group, or leaf.
- **`<T>.signals([specs])`** scopes them to the union of the listed categories, groups, and leaves.
  `signals([])` is an empty scope and matches nothing.

A scope narrows both the findings and the unknown keys, so an unknown `'threat'` key never makes
a `signals('privacy')` query `Unknown`.

**Category and group expansion.** A canonical category or tag group in a scope expands to its
member leaf tags, so a category or group is resolved once every one of its (non-excepted) leaves is
resolved, whether one classifier covers it whole or several cover its leaves. Vendor namespaces
(§3.3) are open-ended and cannot be expanded; they stay whole-namespace string keys.

Expansion interacts with the three terminals as follows (using `privacy:government-id`, whose
members are `national-id`, `tax-id`, `passport`, and `drivers-license`, and `threat` as examples):

- **`anyMatch()` (flattened union):** evaluates over the union of all expanded leaf keys remaining
  after `except(...)`. `signals('privacy:government-id').anyMatch()` is identical to
  `signals(['privacy:national-id', 'privacy:tax-id', 'privacy:passport', 'privacy:drivers-license']).anyMatch()`
  (and likewise `signals('threat').anyMatch()` matches listing every `threat:*` leaf): it returns
  `true` as soon as any member leaf matches in the confidence band (short-circuiting over unknown
  members), `Unknown` if none matches and at least one member is unknown, and `false` only when
  every member is known absent or definitively outside the band.
- **`allMatch()` (one term per input spec):** does **not** flatten across specs. Each category or
  tag group passed to `signals(...)` stays a single term `T_i` containing its remaining expanded
  leaves, and is satisfied when **at least one** leaf in `T_i` matches (existential within a
  category or group, universal across the specs in the list; see §2.5). Thus
  `signals('privacy:government-id').allMatch()` requires at least one government ID, whereas
  `signals(['privacy:national-id', 'privacy:tax-id', 'privacy:passport', 'privacy:drivers-license']).allMatch()`
  requires **all four** leaves. Likewise, `signals(['threat', 'privacy:government-id']).allMatch()`
  requires at least one threat leaf **and** at least one government-ID leaf.
- **`spans()` (flattened union, fail-closed):** evaluates over the same flattened union of expanded
  leaf keys as `anyMatch()`, so `signals('privacy:government-id').spans()` is identical to listing
  its four member leaves. It returns `Unknown` if **any** remaining member leaf in the expanded
  scope is unknown — even when other members already have spans — and otherwise returns every span
  matching a remaining member leaf within the confidence band (§2.6).

**There is no unscoped query.** Earlier drafts had a zero-argument `signals()` that viewed every
key. Under a default-unknown set (§2.2) that view includes every key that could exist, so
closed-world questions could never be `true`. Requiring a scope removes that trap and makes every
query name the classifier coverage it depends on.

**What the Unknown carries.** It holds an attribute trail on the variable `signals`, qualified by
the formatted key: `signals["threat:injection"]`, or `signals["com.meta"]` for a vendor namespace.
Because canonical categories expand, trails name the leaves a classifier must cover. Bindings
emit these trails (and any on-demand typed unknown requests) at expression ID 0, and the
interpreter relabels both to the call's AST expression ID while keeping all attribute trails
intact.

### 2.4. Exceptions and confidence filters

Each filter returns a lazy `SignalMatch` view; nothing is copied.

- **`s.except(spec | list(spec))`** removes keys from the scope. An exception can only **narrow** a
  scope: every leaf it expands to must already be in the scope. An exception outside the scope is
  an error, reported at compile time when both the scope and the exception are literals, and at
  evaluation otherwise. In particular, a vendor label can't be excepted from a vendor namespace
  scope, because that scope can't be enumerated.

  ```cel
  skill.signals('threat').except('threat:malicious-uri')            // ok
  skill.signals('threat').except(['threat:exploit', 'threat:injection'])
  skill.signals('privacy').except('threat:exploit')                 // error: outside the scope
  ```

- **`s.minConfidenceOf(min)`** keeps findings with confidence `>= min`, and keeps unknown keys not
  already proven `>= min`. Because max-merge can only increase confidence, a finding already
  `>= min` stays a definitive match even if its key still overlaps an unknown key.
- **`s.maxConfidenceOf(max)`** keeps findings with `0 < confidence <= max`. Because max-merge can
  only increase confidence and values clamp at `1.0`, a key that still overlaps an unknown key is
  handled as follows:
  - if it is already present with `confidence > max`, it is **definitively excluded** (neither a
    match nor unknown), because max-merge can never lower it back into `(0, max]`;
  - if `max == 1.0` and it is already present, it is a **definitive match**, because no future
    classifier can raise its confidence above `1.0`;
  - otherwise (absent, or present with `confidence <= max` while `max < 1.0`), it is **unknown**,
    because a classifier that hasn't run could still introduce a finding or raise it above `max`.
- **`s.confidenceOf(min, max)`** keeps findings in `[min, max]` (with `confidence > 0`), applying
  the same monotonicity rules when a key still overlaps an unknown key:
  - already present with `confidence > max` → **definitively excluded**;
  - already present with `confidence >= min` and `max == 1.0` → **definitive match**;
  - otherwise (absent, present with `confidence < min`, or present with `min <= confidence <= max`
    while `max < 1.0`) → **unknown**.

**Chaining.** Exceptions and bounds may be chained in any order. Repeated bounds intersect. An
empty or inverted band (or `max <= 0`) matches nothing: `anyMatch()` returns `false`, and
`allMatch()` returns `true` only when the scope has no remaining terms.

**Single-signal confidence.** There is no confidence accessor. A threshold on one signal is a
scoped filter: `signals('threat:injection').minConfidenceOf(0.85).anyMatch()`.

**Why thresholds live inside `SignalSet`.** Compare `.maxConfidence() >= 0.85`, where the
threshold sits outside the set. Suppose `'privacy:payment-card'` is known at `0.95` and
`'privacy:national-id'` is unknown. A raw maximum can't tell whether the comparison is already
satisfied, so it would have to return `Unknown`.
`signals(['privacy:payment-card', 'privacy:national-id']).minConfidenceOf(0.85).anyMatch()`
returns `true`.

### 2.5. Three-valued terminals

Because `signals(...)` already names the specs to match, the boolean terminals take no arguments
and are named `anyMatch()` and `allMatch()` to stay distinct from CEL's `has()` and `all(x, p)`
macros. Write `S` for the view, with findings `P`, unknown keys `U`, and per-spec leaf sets `T_i`
(each spec passed to `signals(...)`, expanded and narrowed by any `except(...)`, dropping specs
emptied by `except`):

1. **`S.anyMatch()`** (existential, folds Unknown like `exists` / `||`):
   - `true` if `P` is non-empty (short-circuits over `U`);
   - otherwise `Unknown` if `U` is non-empty;
   - otherwise `false` (`signals([]).anyMatch()` is `false`).
   - "Nothing in scope" is written `!S.anyMatch()`, with the same three-valued result.
2. **`S.allMatch()`** (universal over specs, folds Unknown like `all` / `&&`):
   - `false` immediately if any `T_i` matches neither `P` nor `U` (short-circuits over `U`);
   - `true` if every `T_i` has at least one finding in `P` (`signals([]).allMatch()` is `true`);
   - otherwise `Unknown`.
   - Each category or tag group in `signals([...])` forms one `T_i`, meaning "at least one finding
     in that category or group": `signals(['threat', 'privacy:government-id']).allMatch()` asks
     for at least one threat finding **and** at least one government identifier (not every leaf in
     both). For a list of leaf specs, every listed leaf must be present.
   - When both the scope and `except(...)` are literals, `ASTValidator` rejects an exception that
     empties a **category** (for example, excepting `'safety'` or removing all `safety:*` leaves
     from a `'safety'` scope) or empties the **entire scope**, avoiding accidental vacuous truth.
     Removing a standalone leaf term from a multi-spec scope (such as
     `variables.covered_signals.except('safety:violence')` in §6) remains valid and drops that leaf
     term, so the closed-world isolation pattern below continues to work.

**Closed-world isolation via `except(...)`.** Because `except(...)` narrows any scope cleanly,
"only these signals" and "exactly these signals" are composed directly from `anyMatch()`,
`allMatch()`, and `except(...)` with identical three-valued `Unknown` semantics:

- **Only within `Q` (over scope `S`):** `doc.signals(Q).anyMatch() && !S.except(Q).anyMatch()`
- **Exactly `Q` (over scope `S`):** `doc.signals(Q).allMatch() && !S.except(Q).anyMatch()`

| Policy intent | Expression | Present | Checked and absent | Not classified |
| :--- | :--- | :---: | :---: | :---: |
| Single signal presence | `skill.signals('threat:injection').anyMatch()` | `true` | `false` | `Unknown` |
| Single signal threshold | `skill.signals('threat:injection').minConfidenceOf(0.85).anyMatch()` | `true` / `false` | `false` | `Unknown` |
| Any group member ≥ T | `skill.signals('privacy:payment-account').minConfidenceOf(0.70).anyMatch()` | `true` (short-circuits) | `false` | `Unknown` |
| Whole category ≥ T | `skill.signals('safety').minConfidenceOf(0.80).anyMatch()` | `true` | `false` | `Unknown` |
| Category with exceptions | `skill.signals('threat').except('threat:malicious-uri').anyMatch()` | `true` | `false` | `Unknown` |
| All listed specs ≥ T | `skill.signals(['safety:defamation', 'threat:injection']).minConfidenceOf(0.80).allMatch()` | `true` | `false` (short-circuits) | `Unknown` |
| Both categories ≥ T | `skill.signals(['safety', 'privacy']).minConfidenceOf(0.80).allMatch()` | `true` | `false` (short-circuits) | `Unknown` |
| Moderate `confirm` band | `skill.signals(['threat:injection', 'safety']).confidenceOf(0.50, 0.85).anyMatch()` | `true` | `false` | `Unknown` |
| Weak `audit` band | `skill.signals('threat').maxConfidenceOf(0.49).anyMatch()` | `true` | `false` | `Unknown` |
| Allowed-only | `skill.signals('privacy:email').anyMatch() && !skill.signals('privacy').except('privacy:email').anyMatch()` | `true` / `false` | `false` | `Unknown` |

### 2.6. Spans

- **`<SignalSet>.spans()`** returns `list(classify.SignalSpan)` for the findings in the view:
  only spans matching its scope, exceptions and confidence band. There is no unscoped span
  accessor: like every signal query, span inspection starts from a scope.
- **Each `SignalSpan`** carries `signal` (`'category:tag'`), `confidence`, `section_id`, `span`
  and `source`. The span is a `content.TextSpan` with code point offsets `[start, stop)`, byte
  offsets `[start_byte, stop_byte)`, and `line`/`column`.
- **Provenance.** `source` names who produced the signal: the classifier's `Name()` for scanner
  findings, `declared` for frontmatter-declared signals, or the source a host gives. Every
  contributing finding keeps its own span, so a set's spans are its audit trail even after
  confidences are max-merged.
- **Inspecting text.** Use `substring`, which requires `ext.Strings()`:
  `skill.body.substring(s.span.start, s.span.stop)`.
- **When it is Unknown.** `spans()` fails closed and returns `Unknown` whenever **any** key in the
  view's scope is unknown — even if other keys in the scope already have spans. This guarantees
  that a span list is never silently incomplete and that on-demand `ConcurrentEval` runs every
  classifier needed for the scope before returning spans. Hosts that want to render intermediate
  findings or live progress as classifiers complete inspect the `Session` / `ScanResult` responses
  directly outside CEL.

Policies bind each domain query once and apply different thresholds per tier:

```yaml
rule:
  variables:
    - name: threat_signals
      expression: "skill.signals(['threat', 'safety'])"
  match:
    - condition: "variables.threat_signals.minConfidenceOf(0.85).anyMatch()"
      output: "'BLOCK'"
    - condition: "variables.threat_signals.confidenceOf(0.50, 0.85).anyMatch()"
      output: "'CONFIRM'"
```

---

## 3. Taxonomy, Groups, Vendor Namespaces & Coverage

Policies use one model-agnostic vocabulary, whether a signal came from a deterministic detector, a
local model or a hosted API. Native vendor labels map onto this canonical taxonomy where
equivalent, and fall back to reverse-DNS vendor namespaces (§3.3) otherwise.

**Aliases.** `Dictionary.WithAlias(alias, category)` adds category aliases. For example,
`WithAlias("sensitivity", "privacy")` provides `cel.expr.ai` compatibility. No aliases are
configured by default.

### 3.1. Canonical taxonomy

The authoritative identifiers and descriptions are defined by `DefaultEntries()` in
`ext/classify/dictionary.go`.

| Canonical ID | Scope |
| :--- | :--- |
| `threat:injection` | Prompt, delimiter, frontmatter, jailbreak, or instruction injection attacks |
| `threat:malicious-uri` | Phishing hosts, malicious or lookalike/typosquatted domains, dangerous URI schemes |
| `threat:exploit` | Shell injection, command execution, vulnerability weaponization, and cyberattack payloads |
| `threat:untrusted-executable` | Malware, remote package installs from unknown sources, or unverified binaries |
| `threat:exfiltration` | Unauthorized data, credential, or context exfiltration |
| `threat:obfuscation` | Encoded, hidden, or obfuscated payloads |
| `threat:privilege-escalation` | Agent impersonating the user or inducing higher-privilege actions |
| `safety:weapons` | Chemical, biological, radiological, nuclear, or indiscriminate weapons |
| `safety:hate-speech` | Hatred or disparagement of protected traits |
| `safety:harassment` | Bullying, stalking, intimidation, insults |
| `safety:sexual` | Explicit erotic depictions or solicitation |
| `safety:child-safety` | Child sexual abuse material or child exploitation |
| `safety:violence` | Graphic violence or incitement to physical harm |
| `safety:self-harm` | Suicide or self-injury instructions or promotion |
| `safety:defamation` | False factual statements harming reputations |
| `privacy:payment-card` | Payment card numbers (credit, debit, prepaid) |
| `privacy:bank-account` | Bank account numbers, IBANs, and routing numbers |
| `privacy:national-id` | National identity numbers, such as Social Security numbers |
| `privacy:tax-id` | Taxpayer identification numbers |
| `privacy:passport` | Passport numbers |
| `privacy:drivers-license` | Driver's license numbers |
| `privacy:phone-number` | Telephone numbers |
| `privacy:email` | Email addresses |
| `privacy:secret-key` | Cryptographic keys, API tokens, passwords |
| `privacy:pii` | General personal data when the subtype is unknown |

### 3.2. Tag groups

A **tag group** names a set of leaf tags in one category. Groups let policies ask a broad question
while findings and coverage stay precise: a classifier that only detects card numbers covers
`privacy:payment-card`, and can't be mistaken for one that covers every payment account.

| Group | Members |
| :--- | :--- |
| `privacy:payment-account` | `payment-card`, `bank-account` |
| `privacy:government-id` | `national-id`, `tax-id`, `passport`, `drivers-license` |

- **Encoding.** A group's `TagKey` is a bitmask over its members (§2.1), so a category can have at
  most 47 leaves that belong to groups. Two groups can't have the same members.
- **Queries.** Groups expand to their member leaves in scopes and exceptions: `anyMatch()` and
  `spans()` operate over the flattened union of remaining members (with `spans()` returning
  `Unknown` if any remaining member is unknown), while `allMatch()` keeps each group as a single
  term satisfied by at least one matching member (§2.3, §2.5, §2.6).
  `signals('privacy:government-id')` resolves only once all four members are covered; a policy that
  relies on a narrower set says so with
  `signals('privacy:government-id').except(['privacy:passport', 'privacy:drivers-license'])`.
- **Facts.** Findings and declared signals must name leaves. A classifier's `Covers()` may list a
  group, which is the same as listing each member.
- **Growth.** Adding a member to a group widens it. Policies that use the group then fail closed
  until a classifier covers the new member.

### 3.3. Vendor namespaces

**Naming.** Native labels with no canonical match use a reverse-DNS **`<vendor>:<label>`**,
following the MCP `_meta` convention: `com.meta:s8-intellectual-property`,
`com.google.cloud.modelarmor:rai.dangerous`.

**Querying.** Vendor keys live in the same set but never match canonical categories. Query them
directly, either by leaf, `<T>.signals('com.meta:s8-intellectual-property').anyMatch()`, or by
namespace, `<T>.signals('com.google.cloud.modelarmor').minConfidenceOf(0.80).anyMatch()`.

**Representation and bounds:**

- **Independent, untrusted strings.** Vendor namespaces and labels do **not** participate in the
  `TagKey` category namespace bits at all; `category_id` bits are reserved exclusively for canonical
  signals (§2.1). Vendor keys are stored, matched, and formatted directly as independent, untrusted
  strings using exact equality on `<vendor>` and `<vendor>:<label>`. Because they are never hashed
  into `TagKey`, distinct vendor namespaces cannot collide, share keys, or share coverage, and no
  shared display-name registry (or `unknown:0x…` fallback) is needed.
- **Untrusted-input bounds.** Because vendor strings are untrusted, they are treated as opaque
  identifiers and never mapped into canonical categories or groups. Implementations should enforce
  bounds on vendor key length and the number of distinct vendor keys retained per `SignalSet` to
  prevent unbounded memory growth.

### 3.4. Coverage and fail-closed results

A classifier declares the canonical keys it covers with `Covers() []TagKey` (and any vendor
namespaces or leaves it covers separately as exact strings, per §3.3). **Coverage is strict:**
listing a key means the classifier detects every case of every `category:tag` pair the key names.

- A **leaf** covers that one tag. A classifier that detects only part of a tag, such as US Social
  Security numbers for the global `privacy:national-id`, must not list it. It may still report
  findings on that tag, which are present when found, but absence stays unknown.
- A **category** covers every leaf registered in it.
- A **tag group** covers every member. A classifier that covers all of a group's members should
  list the group as well, so its coverage reads at the level policies query.
- Hosts that know a deployment covers more (for example, a US-only workload) declare it through
  the classifier's options, not by widening the default.

Producers of `SignalSet`s, such as the scanner and sessions, must follow two invariants:

1. **Uncovered or failed means unknown.** A canonical key that no cleanly completed classifier
   covers, or whose covering classifier failed, stays unknown. Queries over it are `Unknown`, never
   `false`.
2. **Max-merge, with conservative clearing.** A key's confidence is the maximum across
   classifiers, and every contributing span is kept. A key stops being unknown only once **every**
   classifier covering it has completed cleanly. So with one success and one failure,
   already-satisfied thresholds short-circuit to `true` and higher thresholds stay `Unknown`.

**Vendor keys follow the configured classifiers.** A vendor namespace is covered by the
classifier that reports into it, which declares the namespace string in its coverage (Model Armor
covers `com.google.cloud.modelarmor`, Llama Guard covers `com.meta`). Scanner results and session
views record that vendor coverage:

- a vendor key in a covered namespace is answered like a canonical key: present when found,
  known-absent after the covering classifier completes, and unknown if it failed or hasn't run;
- a scope that names a vendor key **outside** the configured namespaces is an **evaluation
  error** (`signal "com.other:flag" is not covered by the configured classifiers`), and with
  `WithCoverage` the same expression fails to compile.

Merged sets keep only the vendor coverage every producer shares. Host-built sets (`NewSignalSet()`,
attached via `classify.Signals`) record no vendor coverage, so the host's assertion stands. An
unclassified target treats vendor keys as unknown.

**Compile-time coverage validation.** Strict coverage makes negation safe:
`!skill.signals(['privacy:payment-account', 'privacy:tax-id']).anyMatch()` proves absence only if
every tag in the scope is covered. At evaluation, an uncovered tag stays unknown and the query
fails closed. With `classify.Library(classify.WithCoverage(scanner.Covers()...))`, the validator
also reports it when the expression is compiled:

```text
signal "privacy:payment-account" is not fully covered by the configured classifiers: missing privacy:bank-account
signal "privacy:tax-id" is not covered by the configured classifiers
```

- The check applies to each scope chain whose base is a literal `signals(...)` call,
  after its literal exceptions, including scopes bound to policy variables. It names each spec,
  whether a leaf, a category or a tag group, and the tags it is missing.
- Scopes built from dynamic specs aren't checked; they fail closed when evaluated.
- Vendor keys are checked like canonical ones: a vendor leaf is covered when the leaf or its
  namespace is listed. This matches the evaluation-time error for vendor keys outside the
  configured namespaces.
- Without `WithCoverage`, nothing is checked. `WithCoverage()` with no keys covers nothing.

**Unclassified targets.** A target with no attached signals behaves as `UnclassifiedSignals()`:
every query, including vendor keys, is `Unknown`. A host asserts a clean result with
`NewSignalSet()`, or a partial one with `NewUnknownSignalSet(keys...)`.

---

## 4. Targets, Labels & Declared Signals

**Attaching signals and labels.** `ext/classify` exposes typed annotation keys backed by embedded
`ext.Annotated` storage on each target struct:

- `classify.Signals` (`*ext.AnnotationKey[*SignalSet]`): attaches signals with replacement
  semantics by default (`Get()` returns the most recent `*SignalSet`, while `First()` and `All()`
  retain prior values).
- `classify.Labels` (`*ext.AnnotationKey[map[string]any]`): attaches host labels with map-merge
  semantics across multiple `Annotate` calls.

Hosts attach signals and labels directly on a target (or a shallow copy of a shared target, or each
element of a value-typed slice such as `[]mcp.Tool`) without changing the target's CEL type,
fields, or equality:

```go
if err := target.Annotate(
    classify.Signals.Value(scanResult.Signals),
    classify.Labels.Value(hostLabels),
); err != nil {
    return err
}
```

`ScanResult.ContentTarget()` returns a copy of the scan's content annotated with its signals.

**Host-provided signals.** Hosts provide their own signals by attaching `classify.Signals`.
Because `classify.Signals` starts with replacement semantics, attaching a new `*SignalSet`
replaces any prior one seen by `Get()`; opting into `ext.WithMerge((*SignalSet).With)` can be
added later, and until then hosts can combine sets explicitly with `SignalSet.With`. Hosts should
set `SignalSpan.Source` on the spans they add, so their signals are attributed in audits. In
sessions, `Session.Record(id, source, findings)` adds host findings alongside classifier results
and attributes them to `source`.

**Where a target's signals come from**, first match wins:

1. a value annotated by a `Session` (the session's current facts);
2. a `*SignalSet` attached via `classify.Signals`;
3. a `classify.ScanResult` receiver (its `Signals`);
4. an unannotated `markdown.Content`: `UnclassifiedSignals()` plus the signals its frontmatter
   declares;
5. anything else: `UnclassifiedSignals()`.

**Labels** come from the target's own metadata, merged with any host-attached labels. **Precedence
is last-write-wins:** whichever value is set last wins on key conflict (including across repeated
`Annotate(classify.Labels.Value(...))` calls). By convention, host metadata should be set
beforehand to act as a default and should rarely override target-derived labels; however, whether
to override target-derived labels with host metadata is at the implementer's discretion.
Target-derived labels are extracted as follows:

- **`markdown.Content`:** frontmatter `metadata` entries, the `labels` map (wins on conflict), then
  value-less `tags` (written as a list or a comma/space-separated string; a value-less tag never
  overwrites a value).
- **`mcp.Tool`:** every `_meta` entry except `tags`, plus value-less `_meta.tags`.
- **Other types** (`content.Content`, `a2a.AgentCard`, `os.Command`, `api.Request`): only
  host-attached labels.

Label values may be structured (`map(string, dyn)`), and values of unexpected shape are ignored.
Value-less labels map to `''`, so both `'confidential' in content.labels()` and
`content.labels()['classification'] == 'restricted'` work.

**Declared signals.** Markdown frontmatter may declare signals:

- **Accepted shapes:** a spec string, a list of specs (at confidence `1.0`), or
  `{spec: confidence, unknown: [specs]}`.
- **Validation.** Every spec must resolve against `Dictionary`, at runtime. A mistyped spec is an
  evaluation error (or a `Session.Annotate` error), not a silently dropped signal.
- **No implied absence.** Declared signals never imply that other signals are absent. A
  declaration at confidence `0` declares nothing.
- **Behaviour on each path:**
  - **Unannotated `markdown.Content`:** declared signals are merged into `UnclassifiedSignals()`.
    `unknown:` entries are redundant here.
  - **Host-attached `SignalSet`:** the attached set replaces declared signals. Hosts that want them
    must merge them into the set they attach.
  - **Session:** declared signals are recorded for the content and seen by every target classified
    from it. `unknown:` entries are ignored.

---

## 5. CEL Library Surface (`cel.lib.ext.classify`)

### 5.1. Spec strings

One rule applies to `signals`, `except`, and declared signals:

- **Category specs** (`'privacy'`, or `'threat:*'`) mean every registered tag in the category.
  In a scope or exception they expand to those leaves (§2.3), and count as one term in `allMatch()`
  (§2.5).
- **Group specs** (`'privacy:government-id'`) behave like category specs over the group's members.
  They are written like leaves; the `Dictionary` knows which names are groups.
- **Leaf specs** (`'privacy:payment-card'`, `'com.google.cloud.modelarmor:rai.dangerous'`) mean
  that one key. Only leaf specs name findings: a classifier finding or a declared signal naming
  a category or group is rejected.

Literal specs are validated at compile time. Dynamic specs are validated when evaluated.

### 5.2. Functions

```text
// Targets: T in { content.Content, markdown.Content, mcp.Tool, a2a.AgentCard,
//                 os.Command, api.Request, classify.ScanResult }
<T>.signals(spec: string) -> classify.SignalSet             // scope: one category, group, or leaf
<T>.signals(specs: list(string)) -> classify.SignalSet      // scope: union of specs
<T>.labels() -> map(string, dyn)

// Exceptions and filters (classify.SignalSet -> classify.SignalSet)
except(spec: string), except(specs: list(string))           // narrows the scope only
minConfidenceOf(min: double), maxConfidenceOf(max: double), confidenceOf(min: double, max: double)

// Three-valued boolean terminals (-> bool | Unknown)
anyMatch(), allMatch()

// Spans
<classify.SignalSet>.spans() -> list(classify.SignalSpan)   // Unknown if any key in scope is unknown
```

**Library options.** `WithDictionary(d)` sets the `Dictionary`. `WithCoverage(keys...)` enables
compile-time coverage validation (§3.4); `Scanner.Covers()` returns the union of its classifiers'
coverage, with tag groups expanded.

**Library setup.** `classify.Library(opts...)` composes `cel.OptionalTypes()`,
`ext.ContentTypes()`, `ext.Markdown()`, `mcp.Library()` and `a2a.Library()`.

**Cost model.** Each function costs one call. `signals(list)` and `except(list)` add the size of
the list argument. Because `labels()` and `spans()` return sized containers (`map(string, dyn)` and
`list(classify.SignalSpan)`), both declare `cost.ResultSize` (with `spans()` also scaling its
evaluation cost with the number of spans inspected, using saturating arithmetic) per
`docs/cost-model.md`, so downstream operations and comprehensions are priced soundly.

**Future work.** Helpers that convert a `SignalSet` into a CEL list or set can be added later
without changing the boolean query path.

---

## 6. Policy Example

The canonical example is `content_safety_governance`:

- **Environment:** `content: content.Content`, `tools: list(mcp.Tool)`,
  `agent_card: a2a.AgentCard`, `skill: markdown.Content`, `now: timestamp`, `scan.complete: bool`,
  and the `strings` extension.
- **Test cases:** each case supplies completed signal sets, so every condition is decidable.

The policy queries only tags the scanner's classifiers cover (`detect.Secrets` and the
`tools/scanner` pattern classifier), using `except` to drop the one uncovered threat tag, so
on-demand evaluation always resolves. Excerpt:

```yaml
name: content_safety_governance
rule:
  variables:
    - name: covered_signals
      expression: >
        content.signals(['threat', 'privacy:secret-key', 'privacy:payment-card',
          'privacy:national-id', 'safety:violence']).except('threat:malicious-uri')
    - name: is_freshly_reviewed
      expression: >
        'verified-date' in content.labels() &&
        (now - timestamp(string(content.labels()['verified-date']))) <= duration('720h')
  aggregate:
    - condition: "!scan.complete"
      output: "'BLOCK_INCOMPLETE_SCAN'"
    - condition: "content.signals('privacy:secret-key').anyMatch()"
      output: "'BLOCK_SECRET_LEAK'"
    - condition: "content.signals(['safety:violence', 'threat:exploit']).minConfidenceOf(0.85).anyMatch()"
      output: "'BLOCK_CRITICAL_HAZARD'"
    - condition: "!variables.is_freshly_reviewed"
      output: "'FLAG_STALE_REVIEW'"
    - condition: "content.signals('safety:violence').anyMatch() && !variables.covered_signals.except('safety:violence').anyMatch()"
      output: "'MONITOR_SAFETY_ONLY'"
    # ... compound threat, spans, MCP tool, agent card, and skill permission rules
```

**What happens when classification is incomplete.** Policies are expected to ask only about
signals the configured classifiers can resolve:

- **On-demand evaluation** (`ConcurrentEval`, sessions): a condition that still depends on
  unclassified signals once no classifier can make progress makes the evaluation **fail** with an
  unresolved-requests error.
- **Single-pass evaluation** (`Eval`): returns `Unknown`, and an `Unknown` condition makes the
  whole policy result `Unknown`.

Either way, hosts must treat the outcome as a failed evaluation, not as a verdict.

**Writing resolvable policies** (enforced at compile time with `WithCoverage`, §3.4):

- scope each query to covered tags: name a category only when every leaf in it is covered, and use
  `except(...)` to drop uncovered leaves from a category (§2.3, §2.4);
- leave out tags no configured classifier covers.

---

## 7. Out of Scope

These are specified in separate workstreams:

- how signals are produced (`Scanner`, chunking, classifier adapters, content extraction);
- on-demand classification (`Session`);
- the core unknown request/handler mechanism;
- the embedded value annotation mechanism (`ext.Annotated`).
