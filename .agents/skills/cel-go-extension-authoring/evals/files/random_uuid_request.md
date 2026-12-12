# Feature Request: Random UUID Generation Extension

We want to add a `uuid.v4()` function to `cel-go/ext` that generates a fresh random
UUIDv4 string each time it is called inside a CEL expression.

## Example CEL Expressions

```cel
uuid.v4() != uuid.v4()
request.id != '' ? request.id : uuid.v4()
```
