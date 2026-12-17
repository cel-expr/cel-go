# Feature Request: URL / Identifier Slugify Extension

We want a brand-new CEL-Go extension library (`slug`) for normalizing human-readable
titles into URL-safe lowercase ASCII slugs, plus checking whether a string is already a
valid slug.

## Example CEL Expressions

```cel
slug.from('Hello, World!') == 'hello-world'
slug.from('  Multiple   Spaces & Symbols!! ') == 'multiple-spaces-symbols'
slug.isValid('hello-world-2026') == true
slug.isValid('Hello_World') == false
```

## Notes
- Target repo: `github.com/cel-expr/cel-go`
- Should be safe for untrusted policy inputs and work with static cost estimation and runtime cost tracking.
