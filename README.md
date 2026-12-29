# Boolean Expression Evaluator

[![License Apache 2](https://img.shields.io/badge/License-Apache2-blue.svg)](https://www.apache.org/licenses/LICENSE-2.0)
[![Go](https://img.shields.io/badge/Go-1.27.3+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Reference](https://pkg.go.dev/badge/github.com/microbus-io/boolexp)](https://pkg.go.dev/github.com/microbus-io/boolexp)
[![Test](https://github.com/microbus-io/boolexp/actions/workflows/test.yaml/badge.svg?branch=main&event=push)](https://github.com/microbus-io/boolexp/actions/workflows/test.yaml)
[![Vulnerabilities](https://github.com/microbus-io/boolexp/actions/workflows/vulncheck.yaml/badge.svg?branch=main&event=push)](https://github.com/microbus-io/boolexp/actions/workflows/vulncheck.yaml)
[![Discord](https://img.shields.io/badge/Discord-Join-5865F2?logo=discord&logoColor=white)](https://discord.gg/FAJHnGkNqJ)

The `boolexp` module is a utility for evaluating a boolean expression such as `foo=='bar' && (y==3 || y<0)` against a set of key-value pairs in the form of a `map[string]any` or fields of a `struct`.

Parse an expression once, and evaluate it as many times as needed. An `Expr` is safe for concurrent use.

```go
expr, err := boolexp.Parse("(i==5 || i==7) && s=='hello' && nested.field=~'^[a-z0-9]+$'")
if err != nil {
    return err // The expression is malformed
}
```

Evaluate against a `map[string]any`:

```go
symbols := map[string]any{
    "i": 5,
    "s": "hello",
    "nested": map[string]any{
        "field": "alphanumeric",
    },
}
isTrue, err := expr.Eval(symbols)
```

Evaluate against an object's fields:

```go
type NestedObj struct {
    Field string `json:"field"`
}
type Obj struct {
    I      int       `json:"i"`
    S      string    `json:"s"`
    Nested NestedObj `json:"nested"`
}
object := Obj{
    I: 5,
    S: "hello",
    Nested: NestedObj{
        Field: "alphanumeric",
    },
}
isTrue, err := expr.Eval(object)
```

`boolexp.Eval(expression, symbols)` parses and evaluates in one call, and `boolexp.Validate(expression)` only checks the syntax.

## Syntax

- Logical operators `||`, `&&` and `!`. `&&` binds tighter than `||`
- Comparison operators `==`, `!=`, `<`, `<=`, `>` and `>=`
- Regexp operators `=~` and `!~`, with the value on the left and the pattern on the right: `s=~'^a'`. The pattern can be a symbol: `s=~pattern`. A pattern that is a string literal is compiled by `Parse`. Both operators are false if either side is not a string
- Contains operator `->`, with a list on the left: `roles->'admin'` is true if an element of `roles` is equal to `'admin'`. `roles->nil` is true if an element is `null`, but a symbol on the right that is absent or `null` is in no list
- Length `len(symbol)` of a list or an object: `len(roles)>=2`. It is 0 for a symbol that is absent, and `nil` for one of any other type
- Parentheses `(` and `)`, nested up to 64 deep. Use them to negate a comparison: `!(roles->'admin')`
- Constants `true`, `false` and `nil`. An absent symbol is `nil`
- Decimal number literals such as `5`, `-2.5` or `1e3`. One of 2^53 (9007199254740992) or more, or of -2^53 or less, is an error, since a `float64` may round it: use a string for a large ID
- String literals in `'`, `"` or `` ` ``. There are no escapes: a string that contains one kind of quote is written in another

A symbol on its own is true unless it is absent, `nil`, `false`, zero, or an empty string, list or object.

Symbols are referred to by path:

- `symbol.property` for a name of ASCII letters, digits and underscores
- `symbol['any key']` for any other. It can start the path: `['https://example.com/roles']->'admin'`
- `symbol[0]` for the element of a list at a position, and `symbol[0].property` for a property of that element

Quote a name in an expression only if it is a string: `roles->admin` looks for the value of the symbol `admin`.

`roles.admin` is an older notation for `roles->'admin'`. It matches the text of an element, so `ids.5` is true for both `5` and `"5"`. A number of 2^53 or more matches only a string. Prefer `->`.

Two symbols that are both missing, either absent or `null`, do not compare: `a==b` is false, and so are `a!=b` and `a<=b`. The negation `!(a==b)` is therefore true. An expression that matches one symbol with another, such as `tid==order.tid`, is therefore not true for lack of both. Compare with the literal `nil` to check for a missing symbol.

## Unknown Symbols

Not all symbols may be known at first. Set one that is not to `boolexp.Unknown`, which stands for any value, to find out whether the expression could still be true:

```go
expr, err := boolexp.Parse("roles->'admin' || tid==in.tid")

canPass, err := expr.Eval(map[string]any{
    "tid": "acme",
    "in":  boolexp.Unknown,
}) // true, since it depends on in.tid
```

- If the result is false, no value of the symbol makes the expression true. Without a `tid`, the expression above is false
- If it is true, evaluate the expression again once the symbol is known
- All that is under the symbol, such as `in.tid`, is unknown too
- Each comparison is evaluated on its own, so `in.x==1 && in.x==2` is true, though no value fits both
- `Unknown` must be a value in a `map[string]any` or a `[]any`

`expr.Symbols()` lists the symbols that an expression refers to: `roles`, `tid` and `in.tid` for the one above.

## Values

Symbols other than plain strings, `float64` numbers, booleans, `map[string]any` and `[]any` are encoded to JSON and decoded again with the defaults of `encoding/json/v2`, which determine what an expression sees:

- Every number is a `float64`, which holds integers exactly only up to 2^53. Larger ones, such as Snowflake IDs, may round to one of their neighbors, so that `id==other` can be true for two different IDs. Keep such an ID in a string: `id=='1234567890123456789'`. A number beyond the range of a `float64`, such as `1e400`, makes `Eval` return an error.
- An empty list or object is false, and so is a nil slice or map: use `roles` or `!roles` to check for one. A nil slice (other than a `[]byte`) or map is an empty list or object rather than `nil`, so `roles==nil` is false for it.
- `omitempty` omits a field whose JSON value is `""`, `null`, `[]` or `{}`. A zero number or `false` is present, so `n==0` and `f==false` are true for it. Use `omitzero` to omit those.
- A `time.Duration` is a number of nanoseconds, which is exact up to 104 days. A condition spells it out: `timeout>60000000000` is true if `timeout` is over a minute.
- A `[]byte` or `[N]byte` is a base64 string, not a list of numbers. That of a nil `[]byte` is empty, so `data==''` is true for it.
- A value that cannot be encoded makes `Eval` return an error. Examples are a struct whose fields are all unexported, and a string of invalid UTF-8 in a struct or a `[]string`. A plain string in a `map[string]any` or `[]any` is not encoded, nor checked.
- Symbols that nest maps and lists over 1024 deep, or that contain themselves, make `Eval` return an error.

A `map[string]any` whose numbers are all `float64`, with nothing else to encode, is evaluated as is, which is the fastest. To evaluate several expressions against the same symbols, call `Normalize` once and pass its result to each `Eval`.

## Benchmark

Evaluating a parsed expression against a normalized map takes about 219 nanoseconds and allocates no memory. The expression of the benchmark has five conditions, including a nested property and a list lookup:

```
id==1234567890 && name=='widget' && active && nested.a==1 && tags.b
```

| Operation | Symbols | Time | Memory | Allocations |
|---|---|---:|---:|---:|
| `expr.Eval` | Normalized map | 219 ns | 0 B | 0 |
| `expr.Eval` | Map with some values to convert | 1,010 ns | 922 B | 15 |
| `expr.Eval` | Struct | 1,939 ns | 1,121 B | 20 |
| `boolexp.Parse` | | 818 ns | 1,688 B | 26 |
| `boolexp.Eval` | Normalized map | 1,055 ns | 1,688 B | 26 |
| `boolexp.Eval` | Struct | 2,903 ns | 2,814 B | 46 |

A normalized map is the result of `Normalize`, or any `map[string]any` whose numbers are all `float64` and that has nothing else to encode, such as decoded JSON. For the best performance, parse an expression once and keep the `Expr`.

These are the medians of 5 runs on an Apple M1 Pro with Go 1.27.5. To run the benchmark:

```sh
go test -run x -bench . -benchmem -count 5
```
