# Boolean Expression Evaluator

[![License Apache 2](https://img.shields.io/badge/License-Apache2-blue.svg)](https://www.apache.org/licenses/LICENSE-2.0)
[![Go](https://img.shields.io/badge/Go-1.27.3+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Reference](https://pkg.go.dev/badge/github.com/microbus-io/boolexp)](https://pkg.go.dev/github.com/microbus-io/boolexp)
[![Test](https://github.com/microbus-io/boolexp/actions/workflows/test.yaml/badge.svg?branch=main&event=push)](https://github.com/microbus-io/boolexp/actions/workflows/test.yaml)
[![Vulnerabilities](https://github.com/microbus-io/boolexp/actions/workflows/vulncheck.yaml/badge.svg?branch=main&event=push)](https://github.com/microbus-io/boolexp/actions/workflows/vulncheck.yaml)
[![Discord](https://img.shields.io/badge/Discord-Join-5865F2?logo=discord&logoColor=white)](https://discord.gg/FAJHnGkNqJ)

The `boolexp` module is a utility for evaluating a boolean expression such as `foo=='bar' && (y==3 || y<0)` against a set of key-value pairs in the form of a `map[string]any` or fields of a `struct`.

Syntax:
- Logical operators `&&`, `||` and `!`
- Comparison operators `==`, `!=`, `<`, `<=`, `>` and `>=`
- Regexp operators `=~` and `!~`
- Parentheses `(` and `)`
- Constants `true` and `false`
- Number literals such as `5`, `-2.5` or `1e3`
- Dot notation `symbol.property`
- Quotation of string literals using `'`, `"` or `` ` ``

Evaluate against a `map[string]any`:

```go
symbols := map[string]any{
    "i": 5,
    "s": "hello",
    "nested": map[string]any{
        "field": "alphanumeric",
    },
}
isTrue, err := Eval("(i==5 || i==7) && s=='hello' && nested.field=~'^[a-z0-9]+$'", symbols)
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
isTrue, err := Eval("(i==5 || i==7) && s=='hello' && nested.field=~'^[a-z0-9]+$'", object)
```

## Values

Symbols are encoded to JSON and decoded again with the defaults of `encoding/json/v2`, which determine what an expression sees:

- An integer in the range of an `int64` is exact, so that two such IDs never compare equal by rounding. Any other number is read as a `float64`, including a `uint64` above `math.MaxInt64`, which may round. A number beyond the range of a `float64`, such as `1e400`, keeps its literal as a `jsontext.Value`, but does not compare as a number: `x>5` and `x==x` are false for it.
- An empty list or object is false, and so is a nil slice or map: use `roles` or `!roles` to check for one. A nil slice (other than a `[]byte`) or map is an empty list or object rather than `nil`, so `roles==nil` is false for it.
- `omitempty` omits a field whose JSON value is `""`, `null`, `[]` or `{}`. A zero number or `false` is present, so `n==0` and `f==false` are true for it. Use `omitzero` to omit those.
- A `time.Duration` is an integer of nanoseconds. A condition spells it out: `timeout>60000000000` is true if `timeout` is over a minute.
- A `[]byte` or `[N]byte` is a base64 string, not a list of numbers. That of a nil `[]byte` is empty, so `data==''` is true for it.
- Symbols that cannot be encoded make `Eval` return an error. Examples are a string of invalid UTF-8 and a struct whose fields are all unexported.

A `map[string]any` whose values are all as `Normalize` returns them is evaluated as is, without encoding it. The strings in such a map are not checked for invalid UTF-8. To evaluate several expressions against the same symbols, call `Normalize` once and pass its result to each `Eval`.
