# Feature Request: Add `chunk` to `ext/lists`

We want to add a `chunk` receiver method to the existing `ext/lists` extension in
`cel-go` that splits a list into consecutive sublists of at most `size` elements.

## Example CEL Expressions

```cel
[1, 2, 3, 4, 5].chunk(2) == [[1, 2], [3, 4], [5]]
['a', 'b', 'c', 'd'].chunk(2) == [['a', 'b'], ['c', 'd']]
[].chunk(3) == []
```

## Notes
- Adding to the existing `ext/lists.go` library (not a brand new extension).
- Needs version gating, docs, cost model + soundness tests, and conformance-portable test cases.
