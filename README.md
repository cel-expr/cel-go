# Common Expression Language

[![GoDoc](https://pkg.go.dev/badge/cel.dev/cel-go.svg)][6]
[![SLSA L3](https://slsa.dev/images/gh-badge-level3.svg)][7]

> [!WARNING]
> **On June 16, 2026, this repository will move to
> github.com/cel-expr/cel-go!**
>
> Please update your links and dependencies. See the [pinned
> issue](https://github.com/cel-expr/cel-go/issues/1329) for details.

The Common Expression Language (CEL) is a non-Turing complete language designed
for simplicity, speed, safety, and portability. CEL's C-like [syntax][1] looks
nearly identical to equivalent expressions in C++, Go, Java, and TypeScript.

```java
// Check whether a resource name starts with a group name.
resource.name.startsWith("/groups/" + auth.claims.group)
```

```go
// Determine whether the request is in the permitted time window.
request.time - resource.age < duration("24h")
```

```typescript
// Check whether all resource names in a list match a given filter.
auth.claims.email_verified && resources.all(r, r.startsWith(auth.claims.email))
```

A CEL "program" is a single expression. The examples have been tagged as
`java`, `go`, and `typescript` within the markdown to showcase the commonality
of the syntax.

CEL is ideal for lightweight expression evaluation when a fully sandboxed
scripting language is too resource intensive. To get started, try the
[Codelab](https://codelabs.developers.google.com/codelabs/cel-go/index.html).

---

* [Overview](#overview)
  * [Environment Setup](#environment-setup)
  * [Parse and Check](#parse-and-check)
  * [Macros](#macros)
  * [Evaluate](#evaluate)
  * [Errors](#Errors)
* [Cost Model](docs/cost-model.md)
* [Examples](examples/README.md)
* [Install](#install)
* [Common Questions](#common-questions)
* [License](#license)

---

## Overview

Determine the variables and functions you want to provide to CEL. Parse and
check an expression to make sure it's valid. Then evaluate the output AST
against some input. Checking is optional, but strongly encouraged.

### Environment Setup

Let's expose `name` and  `group` variables to CEL using the `cel.Variable`
environment option:

```go
import "cel.dev/cel-go/cel"

env, err := cel.NewEnv(
    cel.Variable("name", cel.StringType),
    cel.Variable("group", cel.StringType),
)
```

That's it. The environment is ready to be used for parsing and type-checking.
CEL supports all the usual primitive types in addition to lists, maps, as well
as first-class support for JSON and Protocol Buffers.

### Parse and Check

The parsing phase indicates whether the expression is syntactically valid and
expands any macros present within the environment. Parsing and checking are
more computationally expensive than evaluation, and it is recommended that
expressions be parsed and checked ahead of time.

The parse and check phases are combined for convenience into the `Compile`
step:

```go
ast, issues := env.Compile(`name.startsWith("/groups/" + group)`)
if issues != nil && issues.Err() != nil {
    log.Fatalf("type-check error: %s", issues.Err())
}
prg, err := env.Program(ast)
if err != nil {
    log.Fatalf("program construction error: %s", err)
}
```

The `cel.Program` generated at the end of parse and check is stateless,
thread-safe, and cachable.

Type-checking is an optional, but strongly encouraged step that can reject some
semantically invalid expressions using static analysis. Additionally, the check
produces metadata which can improve function invocation performance and object
field selection at evaluation-time.

#### Macros

Macros are optional but enabled by default. Macros were introduced to
support optional CEL features that might not be desired in all use cases
without the syntactic burden and complexity such features might desire if
they were part of the core CEL syntax. Macros are expanded at parse time and
their expansions are type-checked at check time.

For example, when macros are enabled it is possible to support bounded
iteration / fold operators. The macros `all`, `exists`, `exists_one`, `filter`,
and `map` are particularly useful for evaluating a single predicate against
list and map values.

```javascript
// Ensure all tweets are less than 140 chars
tweets.all(t, t.size() <= 140)
```

The `has` macro is useful for unifying field presence testing logic across
protobuf types and dynamic (JSON-like) types.

```javascript
// Test whether the field is a non-default value if proto-based, or defined
// in the JSON case.
has(message.field)
```

Both cases traditionally require special syntax at the language level, but
these features are exposed via macros in CEL.

### Evaluate

Now, evaluate for fun and profit. The evaluation is thread-safe and side-effect
free. Many different inputs can be sent to the same `cel.Program` and if fields
are present in the input, but not referenced in the expression, they are
ignored.

```go
// The `out` var contains the output of a successful evaluation.
// The `details' var would contain intermediate evaluation state if enabled as
// a cel.ProgramOption. This can be useful for visualizing how the `out` value
// was arrive at.
out, details, err := prg.Eval(map[string]interface{}{
    "name": "/groups/acme.co/documents/secret-stuff",
    "group": "acme.co"})
fmt.Println(out) // 'true'
```

To bound evaluation cost or estimate expression complexity ahead of evaluation
using `Env.EstimateCost`, `cel.CostTracking`, and `cel.CostLimit`, see the
[Cost Model](docs/cost-model.md) guide.

#### Partial State

What if `name` hadn't been supplied? CEL is designed for this case. In
distributed apps it is not uncommon to have edge caches and central services.
If possible, evaluation should happen at the edge, but it isn't always possible
to know the full state required for all values and functions present in the
CEL expression.

To improve the odds of successful evaluation with partial state, CEL uses
commutative logical operators `&&`, `||`. If an error or unknown value (not the
same thing) is encountered on the left-hand side, the right hand side is
evaluated also to determine the outcome. While it is possible to implement
evaluation with partial state without this feature, this method was chosen
because it aligns with the semantics of SQL evaluation and because it's more
robust to evaluation against dynamic data types such as JSON inputs.

In the following truth-table, the symbols `<x>` and `<y>` represent error or
unknown values, with the `?` indicating that the branch is not taken due to
short-circuiting. When the result is `<x, y>` this means that the both args
are possibly relevant to the result.

| Expression          | Result   |
|---------------------|----------|
| `false && ?`        | `false`  |
| `true && false`     | `false`  |
| `<x> && false`      | `false`  |
| `true && true`      | `true`   |
| `true && <x>`       | `<x>`    |
| `<x> && true`       | `<x>`    |
| `<x> && <y>`        | `<x, y>` |
| `true \|\| ?`       | `true`   |
| `false \|\| true`   | `true`   |
| `<x> \|\| true`     | `true`   |
| `false \|\| false`  | `false`  |
| `false \|\| <x>`    | `<x>`    |
| `<x> \|\| false`    | `<x>`    |
| `<x> \|\| <y>`      | `<x, y>` |

In the cases where unknowns are expected, `cel.EvalOptions(cel.OptTrackState)`
should be enabled. The `details` value returned by `Eval()` will contain the
intermediate evaluation values and can be provided to the `interpreter.Prune`
function to generate a residual expression. e.g.:

```cpp
// Residual when `name` omitted:
name.startsWith("/groups/acme.co")
```

This technique can be useful when there are variables that are expensive to
compute unless they are absolutely needed. This functionality will be the
focus of many future improvements, so keep an eye out for more goodness here!

### Errors

Parse and check errors have friendly error messages with pointers to where the
issues occur in source:

```sh
ERROR: <input>:1:40: undefined field 'undefined'
    | TestAllTypes{single_int32: 1, undefined: 2}
    | .......................................^`,
```

Both the parsed and checked expressions contain source position information
about each node that appears in the output AST. This information can be used
to determine error locations at evaluation time as well.

## Install

CEL-Go supports `modules` and uses semantic versioning. For more info
see the [Go Modules](https://github.com/golang/go/wiki/Modules) docs.

And of course, there is always the option to build from source directly.

## Common Questions

### Why not JavaScript, Lua, or WASM?

JavaScript and Lua are rich languages that require sandboxing to execute
safely. Sandboxing is costly and factors into the "what will I let users
evaluate?" question heavily when the answer is anything more than O(n)
complexity.

CEL evaluates linearly with respect to the size of the expression and the input
being evaluated when macros are disabled. The only functions beyond the
built-ins that may be invoked are provided by the host environment. While
extension functions may be more complex, this is a choice by the application
embedding CEL.

But, why not WASM? WASM is an excellent choice for certain applications and
is far superior to embedded JavaScript and Lua, but it does not have support
for garbage collection and non-primitive object types require semi-expensive
calls across modules. In most cases CEL will be faster and just as portable
for its intended use case, though for node.js and web-based execution CEL
too may offer a WASM evaluator with direct to WASM compilation.

### Do I need to Parse _and_ Check?

Checking is an optional, but strongly suggested step in CEL expression
validation. It is sufficient in some cases to simply parse and rely on the
runtime bindings and error handling to do the right thing.

### Why does my expression fail with a nesting and chaining limit error?

Every environment created with `cel.NewEnv` or `cel.NewCustomEnv` limits how
many comprehensions, and how many local variables, can appear on any path
through an expression. Expressions which exceed a limit fail to compile.

| Limit | Default | Validator | Error |
|-------|---------|-----------|-------|
| Comprehensions | 5 | `cel.ValidateComprehensionNestingLimit` | `comprehension exceeds nesting and chaining limit` |
| Local variables | 5 | `cel.ValidateBindNestingLimit` | `local variable exceeds nesting and chaining limit` |

Each limit counts both nesting and chaining. A comprehension, such as `all`,
`exists`, `filter`, or `map`, is nested when it appears in another's loop body,
and chained when it is another's input:

```javascript
// Two comprehensions: nested
xs.all(x, ys.exists(y, x == y))

// Three comprehensions: chained
xs.filter(x, x > 0).map(x, x * 2).exists(x, x == 4)
```

Both count, since a chained stage can multiply the size of its input just as a
nested comprehension does. Comprehensions with an empty iteration range, such
as those produced by `cel.bind()`, do not count toward the comprehension limit.

Local variables are introduced by `cel.bind()`, and by macros which bind
intermediate values, such as `optMap()`, `optFlatMap()`, and `sortBy()`. Each
macro call you write counts once, even when it also binds a hidden variable
internally. For example, six chained `optMap()` calls exceed the limit of five,
and so do six nested `optFlatMap()` calls.

Each violation is reported once, at the comprehension or call where the limit
is first exceeded.

The local variable limit applies to the expressions you write. It is not
applied to the output of `cel.StaticOptimizer`, since optimizers such as
inlining may introduce `cel.bind()` calls of their own.

To use a different limit, set it when creating the environment or when calling
`Env.Extend`:

```go
env, err := cel.NewEnv(
    cel.ASTValidators(
        cel.ValidateComprehensionNestingLimit(3),
        cel.ValidateBindNestingLimit(8),
    ),
)
```

A limit of `-1` turns the check off, and a limit of `0` rejects the construct
entirely. **Breaking change:** before these defaults, there was no limit. To
keep that behavior, set both limits to `-1`:

```go
env, err := cel.NewEnv(
    cel.ASTValidators(
        cel.ValidateComprehensionNestingLimit(-1),
        cel.ValidateBindNestingLimit(-1),
    ),
)
```

Turning the limits off should be a temporary measure. Nested comprehensions
can take high polynomial time to evaluate, so we strongly encourage setting
limits which fit your expressions.

The limits bound the shape of an expression, not the size of the values it
builds. An expression which repeats a list, as in `x + x + x + x`, at each
level can still build very large lists within the limits. When evaluating
untrusted expressions, also set `cel.MemoryLimit` on the program. It stops
evaluation once the values built exceed the limit, measured as the total
number of elements they contain:

```go
prg, err := env.Program(ast, cel.MemoryLimit(1_000_000))
```

The limits can also be set in an environment configuration file. `Env.ToConfig`
always writes out both, so a saved configuration keeps its limits even if the
defaults change:

```yaml
validators:
  - name: cel.validator.comprehension_nesting_limit
    config:
      limit: 3
  - name: cel.validator.bind_nesting_limit
    config:
      limit: -1
```

### Where can I learn more about the language?

* See the [CEL Spec][1] for the specification and conformance test suite.
* Ask for support on the [CEL Go Discuss][2] Google group.

### Where can I learn more about the internals?

* See [GoDoc][6] to learn how to integrate CEL into services written in Go.
* See the [CEL C++][3] toolchain (under development) for information about how
  to integrate CEL evaluation into other environments.

### Why are there multiple entries for cel-go on pkg.go.dev?

Due to historical changes in the module path defined in `go.mod`, documentation on `pkg.go.dev` is split across different paths depending on the version range:

*   **[cel.dev/cel-go](https://pkg.go.dev/cel.dev/cel-go)**: Canonical path for **v0.32.0** and newer.
*   **[github.com/google/cel-go](https://pkg.go.dev/github.com/google/cel-go)**: Path for versions **v0.2.0** through **v0.31.0**.
*   **[github.com/cel-expr/cel-go](https://pkg.go.dev/github.com/cel-expr/cel-go)**: Only contains **v0.1.0** (tagged before `go.mod` was introduced).

### How can I contribute?

* See [CONTRIBUTING.md](./CONTRIBUTING.md) to get started.
* Use [GitHub Issues][4] to request features or report bugs.

### Some tests don't work with `go test`?

A handful of tests rely on [Bazel][5]. In particular dynamic proto support
at check time and the conformance test driver require Bazel to coordinate
the test inputs:

```sh
bazel test ...
```

## License

Released under the [Apache License](LICENSE).

[1]:  https://github.com/cel-expr/cel-spec
[2]:  https://groups.google.com/forum/#!forum/cel-go-discuss
[3]:  https://github.com/cel-expr/cel-cpp
[4]:  https://github.com/cel-expr/cel-go/issues
[5]:  https://bazel.build
[6]:  https://pkg.go.dev/cel.dev/cel-go
[7]:  https://slsa.dev
