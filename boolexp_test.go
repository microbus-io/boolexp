/*
Copyright (c) 2023-2026 Microbus LLC and various contributors

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package boolexp

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/microbus-io/testarossa"
)

// Normalize converts arrays and maps to []any / map[string]any, and numbers to int64 or float64 -
// following the JSON LITERAL, not the Go type: float32(1.0) marshals to "1" and comes back an int64. That
// is invisible to an expression - all numbers compare as one type - and is what keeps a 64-bit id exact.
func TestNormalize(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	// No-op: already normalized values pass through unchanged.
	m := map[string]any{"x": "1", "y": "2", "z": "3"}
	out, err := Normalize(m)
	assert.NoError(err)
	assert.Equal(m, out)

	out, err = Normalize(map[string]any{
		"arr_int":    []int{1, 2, 3},
		"arr_string": []string{"x", "y", "z"},
		"arr_float":  []float32{1.0, 2.5, 3.33},
		"map_int":    map[string]int{"a": 1, "b": 2, "c": 3},
		"map_string": map[string]string{"a": "A", "b": "B", "c": "C"},
		"map_float":  map[string]float32{"a": 1.0, "b": 2.5, "c": 3.33},
	})
	assert.NoError(err)
	assert.Equal(map[string]any{
		"arr_int":    []any{int64(1), int64(2), int64(3)},
		"arr_string": []any{"x", "y", "z"},
		"arr_float":  []any{int64(1), 2.5, 3.33},
		"map_int":    map[string]any{"a": int64(1), "b": int64(2), "c": int64(3)},
		"map_string": map[string]any{"a": "A", "b": "B", "c": "C"},
		"map_float":  map[string]any{"a": int64(1), "b": 2.5, "c": 3.33},
	}, out)
}

// Proven by mutation rather than by comparing the return value, since equal-but-copied maps would also
// satisfy assert.Equal.
func TestNormalize_NoOpReturnsSameMap(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	m := map[string]any{"a": int64(1)}
	out, err := Normalize(m)
	assert.NoError(err)
	m["b"] = "added later"
	assert.Equal("added later", out["b"])
}

// The normal form of a value does not depend on the values around it, and Normalize does not modify its input.
func TestNormalize_Independent(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	type obj struct{ A []int }
	values := []any{
		nil, true, "s", "a\xff", 5, int64(5), uint64(math.MaxUint64), 2.5, 3.0, float64(1000000000000000128), 1e300, float32(3.33),
		json.Number("3.0"), json.Number("9007199254740993"), json.Number("1e400"), jsontext.Value("3.0"), jsontext.Value(" 1e400"),
		jsontext.Value(`{"a":[1]}`), time.Second, []byte("x"), [2]byte{1, 2}, []string(nil), []any(nil), map[string]any(nil),
		[]any{}, []any{1, 3.0, json.Number("3.0")}, map[string]any{"a": []any{1, "a\xff"}, "b": json.Number("1e2")}, obj{A: []int{1}},
	}
	for _, v := range values {
		alone, err := Normalize(map[string]any{"v": v})
		assert.NoError(err, "%#v", v)
		assert.True(isNormalized(alone), "%#v", v)
		for _, other := range values {
			in := map[string]any{"v": v, "o": other, "l": []any{v, other}, "m": map[string]any{"v": v, "o": other}}
			out, err := Normalize(in)
			assert.NoError(err)
			assert.True(isNormalized(out))
			assert.Equal(alone["v"], out["v"], "%#v next to %#v", v, other)
			assert.Equal(alone["v"], out["l"].([]any)[0], "%#v next to %#v", v, other)
			assert.Equal(alone["v"], out["m"].(map[string]any)["v"], "%#v next to %#v", v, other)
			assert.Equal(map[string]any{"v": v, "o": other, "l": []any{v, other}, "m": map[string]any{"v": v, "o": other}}, in)
		}
	}

	symbols := map[string]any{"ids": []any{float64(1000000000000000128)}}
	cases := []evalCase{{"ids.1000000000000000128.0", true}, {"ids.1000000000000000128", true}, {"ids.1000000000000000100", false}}
	checkEval(t, symbols, cases)
	symbols["unrelated"] = 5
	checkEval(t, symbols, cases)
}

func TestArray(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	symbols := map[string]any{
		"str": []string{"a", "b", "c"},
		"int": []int{1, 2, 3},
		"any": []any{"x", "y", 99},
	}
	tcTrue := []string{
		"str.a",
		"int.1",
		"any.x",
		"any.99",
	}
	for _, tc := range tcTrue {
		b, err := Eval(tc, symbols)
		if assert.NoError(err, tc) {
			assert.True(b, tc)
		}
	}
	tcFalse := []string{
		"str.d",
		"int.4",
		"any.xxx",
		"any.999",
	}
	for _, tc := range tcFalse {
		b, err := Eval(tc, symbols)
		if assert.NoError(err, tc) {
			assert.False(b, tc)
		}
	}
}

func TestSyntax(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	symbols := map[string]any{
		"foo":       "bar",
		"num":       5.0,
		"nil":       nil,
		"copyright": "(c)",
		"roles":     []any{"admin", "manager", 100},
		"level":     5,
		"fib":       []int{1, 2, 3, 5, 8},
		"nested":    map[string]any{"a": 1, "b": "one"},
	}

	tcTrue := []string{
		"true",
		"( ( true )) ",
		"true || false",
		"false || true",
		"true || true",
		"true && true",
		"(true) && ((true))",
		"1==1",
		"1 != 2",
		` "x" == 'x' `,
		` "x" != 'y'`,
		` "x" != ' x'`,
		`"x"`,
		`'x'`,
		"1",
		"1.0",
		"true==true",
		"false==false",
		"!false",
		"!!true",
		"!! !false",
		`!""`,
		`!''`,
		"!nil",
		"nothing==nil",

		"foo!=bar",
		"foo!='baz'",
		"foo=='bar'",
		"foo",
		"copyright=='(c)'",
		"copyright!='(r)'",
		"!foo.nothing",
		"foo.nothing==nil",

		"num==5",
		"num==5.0",
		"num>=5.0",
		"num>4",
		"num!=4",
		"level==5.0",
		"num==level",

		// Simple operators
		"foo=='bar'",
		"foo!='baz'",
		"foo<='bar'",
		"foo<'baz'",
		"foo>='bar'",
		"foo>'bam'",

		// Regular expressions
		"foo=~'bar'",
		"foo=~'(bar|not)'",
		"foo!~'baz'",
		"foo!~'....'",
		"roles.guest || foo=~'b'",

		// Array
		"roles.admin",
		"roles.manager",
		"roles.100",

		// Nested
		"nested.a==1",
		"nested.b==`one`",
		"!nested.c",
	}
	for _, tc := range tcTrue {
		b, err := Eval(tc, symbols)
		if assert.NoError(err, tc) {
			assert.True(b, tc)
		}
	}

	tcFalse := []string{
		"false",
		"( ( false )) ",
		"false || false",
		"false && true",
		"true && false",
		"false && false",
		"(false) && ((false))",
		"1==2",
		"1 != 1",
		` "x" != 'x' `,
		` "x" == 'y'`,
		` "x" == ' x'`,
		`!"x"`,
		`!'x'`,
		"!1",
		"!1.0",
		"true==false",
		"false==true",
		"!true",
		"!!false",
		"! ! ! true",
		`""`,
		`''`,
		"nil",
		"nothing!=nil",

		"foo==bar",
		"foo=='baz'",
		"foo!='bar'",
		"!foo",
		"copyright!='(c)'",
		"copyright=='(r)'",
		"foo.nothing",
		"foo.nothing!=nil",

		"num!=5",
		"num!=5.0",
		"num<5",
		"num<5.0",
		"num>5",
		"num>5.0",
		"level!=5.0",
		"num!=level",

		// Regular expressions
		"foo!~'bar'",
		"foo!~'(bar|not)'",
		"foo=~'baz'",
		"foo=~'....'",
		"roles.admin && foo=~'x'",

		// Array
		"roles.user",
		"roles.20",

		// Nested
		"nested.a!=1",
		"nested.b!=`one`",
		"nested.c",
	}
	for _, tc := range tcFalse {
		b, err := Eval(tc, symbols)
		if assert.NoError(err, tc) {
			assert.False(b, tc)
		}
	}

	tcErr := []string{
		"(",
		")",
		"(true))",
		"(true && (false) && (true)",
		"aa++bb || false",
		"!",
		"",
		"a & b",
		"a | b",
		"a || b.",
		"valid ==",
		"== ==",
		"a > > b",
		"a =~ '[invalid",
		// Close paren before its matching open: previously infinite-looped the paren-resolution
		// pass (depth nets back to 0 so the end-of-scan guard missed it). Now rejected.
		")(",
		")()(",
		"a)(b",
		"))((",
		"a && )(",
		")( || true",
	}
	for _, tc := range tcErr {
		_, err := Eval(tc, nil)
		assert.Error(err, tc)
	}

	_, err := Eval("true", nil) // Nil symbols
	assert.NoError(err)
}

func TestLiteralSpellings(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	// Only "true", "false" and finite numbers are literals. Every other spelling that strconv accepts is
	// an identifier, so an absent symbol by that name reads as absent rather than as a constant.
	names := []string{"t", "T", "f", "F", "TRUE", "True", "FALSE", "False", "inf", "Inf", "infinity", "nan", "NaN"}
	for _, name := range names {
		assert.NoError(Validate(name), name)
		assert.NoError(Validate(name+"==1"), name)

		b, err := Eval(name, map[string]any{})
		if assert.NoError(err, name) {
			assert.False(b, name)
		}
		b, err = Eval("!"+name, map[string]any{})
		if assert.NoError(err, name) {
			assert.True(b, name)
		}
		b, err = Eval(name+"==nil", map[string]any{})
		if assert.NoError(err, name) {
			assert.True(b, name)
		}

		// A symbol by that name is read like any other.
		b, err = Eval(name+"==7", map[string]any{name: 7})
		if assert.NoError(err, name) {
			assert.True(b, name)
		}
		b, err = Eval(name, map[string]any{name: false})
		if assert.NoError(err, name) {
			assert.False(b, name)
		}
	}

	// A finite number compares as before; a would-be infinity literal no longer matches every number.
	b, err := Eval("x<inf", map[string]any{"x": 5})
	if assert.NoError(err) {
		assert.False(b)
	}
	b, err = Eval("x<1e308", map[string]any{"x": 5})
	if assert.NoError(err) {
		assert.True(b)
	}
	b, err = Eval("x==-2.5e-3", map[string]any{"x": -0.0025})
	if assert.NoError(err) {
		assert.True(b)
	}
}

func TestSymbols(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	// Symbols as a map
	symbols := map[string]any{
		"i": 5,
		"s": "hello",
		"nested": map[string]any{
			"field": "alphanumeric",
		},
	}
	v, err := Eval("(i==5 || i==7) && s=='hello' && nested.field=~'^[a-z0-9]+$'", symbols)
	assert.Expect(err, nil, v, true)

	// Symbols as an object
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
	v, err = Eval("(i==5 || i==7) && s=='hello' && nested.field=~'^[a-z0-9]+$'", object)
	assert.Expect(err, nil, v, true)

	// Literal - a scalar can't decode into named symbols, so Eval surfaces Normalize's error.
	l := 9999
	v, err = Eval("i==5 && s=='hello' && obj.field=~'^[a-z0-9]+$'", l)
	assert.Error(err)
	assert.False(v)
}

// FuzzTerminates asserts Validate and Eval always RETURN on arbitrary input - they must never hang.
// It guards termination directly (the property), rather than pre-validating syntax (which would have
// to re-implement the parser's quote-aware paren tracking and could diverge from it). A malformed
// expression must come back as an error, never as an infinite loop: boolexp evaluates author-supplied
// `when` expressions on a caller's hot path, so a hang wedges the calling goroutine permanently.
//
// Regression seed: ")(" (a close paren before its matching open) once span-looped the paren pass
// forever; the parenDepth<0 guard now rejects it. The watchdog turns any future hang class into a
// bounded test failure instead of a hung suite.
func FuzzTerminates(f *testing.F) {
	seeds := []string{
		")(", ")()(", "a)(b", "))((", "a && )(", ")( || true",
		"", "(", ")", "((((((((((", "true", "false",
		`x == "())("`, `a =~ '('`, "len(a)>0 && a->'x'", "['a b'].c[0]", "a[", "len(", "1e", "-", "a.", "a->", "a==1.5e-9223372036854775808", "a==-9223372036854775809", "0x1p-1", "1_0.0e+5", "(a || b) && (c)", "!!!(true)",
		"a && (b || (c && (d)))", "\t\n)(", "a" + strings.Repeat("(", 64),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, expr string) {
		symbols := map[string]any{"a": 1, "b": "x", "c": true}
		done := make(chan struct{})
		go func() {
			defer close(done)
			// Return values are irrelevant; the assertion is that these calls return AT ALL.
			_ = Validate(expr)
			_, _ = Eval(expr, symbols)
			if e, err := Parse(expr); err == nil {
				_, _ = e.Eval(symbols)
			}
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("boolexp did not terminate on %q", expr)
		}
	})
}

// Numbers are compared exactly, not through a float64 - which holds integers only up to 2^53, so
// neighboring 64-bit identifiers collapse onto the same value and two DIFFERENT ids compare equal.
// Integers and fractional numbers still compare as one type, so an expression need not know how a
// number happened to be spelled.
func TestNumericPrecision(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	// Two distinct Snowflake-scale ids, 1 apart: the same float64 rounds both to ...768.
	const id = 1234567890123456789
	const neighbor = 1234567890123456788
	assert.Equal(float64(id), float64(neighbor)) // the trap, stated outright

	symbols := map[string]any{"id": int64(id), "other": int64(neighbor)}

	// Symbol vs literal: the literal side is parsed exactly too, or the comparison rounds there instead.
	v, err := Eval("id==1234567890123456789", symbols)
	assert.Expect(err, nil, v, true)
	v, err = Eval("id==1234567890123456788", symbols)
	assert.Expect(err, nil, v, false)

	// Symbol vs symbol.
	v, err = Eval("id==other", symbols)
	assert.Expect(err, nil, v, false)
	v, err = Eval("id>other", symbols)
	assert.Expect(err, nil, v, true)

	// Ordering is exact at full width, not at float64 resolution.
	v, err = Eval("id>1234567890123456788 && id<1234567890123456790", symbols)
	assert.Expect(err, nil, v, true)
}

func TestIsNormalized(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	tcTrue := []any{
		nil,
		true,
		"hello",
		int64(5),
		float64(5.5),
		json.Number("99999999999999999999999999999999"), // beyond an int64's range
		json.Number("1e400"),                            // beyond even float64's range
		jsontext.Value("1e400"),
		jsontext.Value(" 1e400 "),
		map[string]any{},
		[]any{},
		map[string]any(nil),
		[]any(nil),
		map[string]any{"a": int64(1), "b": []any{"x", float64(2.5), nil}},
		[]any{map[string]any{"a": int64(1)}, []any{int64(2)}},
	}
	for _, tc := range tcTrue {
		assert.True(isNormalized(tc), "%#v", tc)
	}

	tcFalse := []any{
		5,
		int32(5),
		float32(5),
		uint(5),
		[]int{1, 2},
		map[string]int{"a": 1},
		struct{ A int }{A: 1},
		map[string]any{"a": 5},
		map[string]any{"a": []any{"x", 5}},
		[]any{map[string]any{"a": 5}},
		map[string]any{"a": map[string]any{"b": 5}},
		// Only a bare number beyond float64's range is a leaf
		jsontext.Value("5"),
		jsontext.Value("3.0"),
		jsontext.Value(nil),
		jsontext.Value(" 5"),
		jsontext.Value("5x"),
		jsontext.Value(`"s"`),
		jsontext.Value("null"),
		jsontext.Value(`{"a":1}`),
		jsontext.Value("[1]"),
	}
	for _, tc := range tcFalse {
		assert.False(isNormalized(tc), "%#v", tc)
	}
}

// The fast and slow paths must produce identical results.
func TestNormalize_FastPathMatchesSlowPath(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	normalized := map[string]any{
		"str":    "hello",
		"num":    int64(5),
		"frac":   2.5,
		"nested": map[string]any{"a": int64(1), "b": "B"},
		"arr":    []any{"x", int64(2)},
	}
	raw := map[string]any{
		"str":    "hello",
		"num":    5,
		"frac":   2.5,
		"nested": map[string]int{"a": 1, "b": 2}, // "b" differs from normalized's, proving this was converted
		"arr":    []any{"x", 2},
	}

	assert.True(isNormalized(normalized))
	assert.False(isNormalized(raw))

	fast, err := Normalize(normalized)
	assert.NoError(err)
	slow, err := Normalize(raw)
	assert.NoError(err)

	assert.Equal(normalized, fast) // no-op

	assert.Equal(map[string]any{
		"str":    "hello",
		"num":    int64(5),
		"frac":   2.5,
		"nested": map[string]any{"a": int64(1), "b": int64(2)},
		"arr":    []any{"x", int64(2)},
	}, slow)
}

// The documented usage pattern: Normalize once, then Eval repeatedly against the result.
func TestEval_PreDecodedMapReused(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	const id = 1234567890123456789
	type obj struct {
		ID     int64    `json:"id"`
		Name   string   `json:"name"`
		Active bool     `json:"active"`
		Tags   []string `json:"tags"`
	}
	decoded, err := Normalize(obj{ID: id, Name: "widget", Active: true, Tags: []string{"a", "b"}})
	assert.NoError(err)
	assert.True(isNormalized(decoded))

	for _, tc := range []struct {
		expr string
		want bool
	}{
		{"id==1234567890123456789", true},
		{"id==1234567890123456788", false},
		{"name=='widget'", true},
		{"active", true},
		{"tags.a", true},
		{"tags.c", false},
	} {
		v, err := Eval(tc.expr, decoded)
		assert.NoError(err, tc.expr)
		assert.Equal(tc.want, v, tc.expr)
	}
}

// An integer symbol and a fractional literal (and vice versa) are one number domain: a comparison must
// not gate on whether the value arrived as an int64 or a float64.
func TestMixedIntAndFloatComparison(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	symbols := map[string]any{
		"qty":   3,    // int -> int64
		"score": 88.5, // float64
		"zero":  0,    // int64 zero, for the existence/empty path
		"ratio": 2.0,  // marshals to "2" -> int64: JSON has one number type
	}

	for _, exp := range []string{
		"qty==3", "qty>2.5", "qty<3.5", "qty>=3.0", "qty<=3",
		"score>88", "score<89", "score>=88.5", "score!=88",
		"ratio==2", "ratio==2.0", "ratio>1.5",
		"qty", "!zero", // existence: a non-zero number is truthy, a zero one is not
	} {
		v, err := Eval(exp, symbols)
		assert.NoError(err, "%s", exp)
		assert.True(v, "expected %s to evaluate true", exp)
	}

	// A number and a non-number are still different types.
	v, err := Eval("qty=='3'", symbols)
	assert.Expect(err, nil, v, false)
}

// evalCase is an expression and its expected value.
type evalCase struct {
	expr string
	want bool
}

func checkEval(t *testing.T, symbols any, cases []evalCase) {
	t.Helper()
	assert := testarossa.For(t)
	for _, tc := range cases {
		v, err := Eval(tc.expr, symbols)
		if assert.NoError(err, tc.expr) {
			assert.Equal(tc.want, v, tc.expr)
		}
	}
}

// Integers stay exact wherever they are in the tree. The two ids round to the same float64.
func TestNormalize_ExactIntegers(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	const id = 856049323422744577
	const neighbor = 856049323422744578
	assert.Equal(float64(id), float64(neighbor))

	type obj struct {
		ID     int64            `json:"id"`
		Other  int64            `json:"other"`
		Nested map[string]int64 `json:"nested"`
		IDs    []int64          `json:"ids"`
		Deep   []map[string]any `json:"deep"`
	}
	symbols := obj{
		ID:     id,
		Other:  neighbor,
		Nested: map[string]int64{"id": id},
		IDs:    []int64{id},
		Deep:   []map[string]any{{"ids": []int64{id}}},
	}
	out, err := Normalize(symbols)
	assert.NoError(err)
	assert.Equal(map[string]any{
		"id":     int64(id),
		"other":  int64(neighbor),
		"nested": map[string]any{"id": int64(id)},
		"ids":    []any{int64(id)},
		"deep":   []any{map[string]any{"ids": []any{int64(id)}}},
	}, out)

	cases := []evalCase{
		{"id==856049323422744577", true},
		{"id==856049323422744578", false},
		{"id==other", false},
		{"id<other", true},
		{"nested.id==856049323422744577", true},
		{"nested.id==856049323422744578", false},
		{"ids.856049323422744577", true},
		{"ids.856049323422744578", false},
	}
	checkEval(t, symbols, cases)

	// The caller decoded with UseNumber: with and without a value to convert next to them.
	decoded := map[string]any{
		"id":     json.Number("856049323422744577"),
		"other":  json.Number("856049323422744578"),
		"nested": map[string]any{"id": json.Number("856049323422744577")},
		"ids":    []any{json.Number("856049323422744577")},
	}
	assert.True(isNormalized(decoded))
	checkEval(t, decoded, cases)
	decoded["n"] = 5
	assert.False(isNormalized(decoded))
	checkEval(t, decoded, cases)
}

// A number beyond the range of a float64 keeps its literal. It is not empty, but it is not equal to, less than
// or greater than any other value.
func TestNormalize_BeyondFloat64(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	huge := new(big.Int).Exp(big.NewInt(10), big.NewInt(400), nil)
	out, err := Normalize(map[string]any{
		"big":  huge,
		"num":  json.Number("1e400"),
		"list": []json.Number{"-1e400", "2e400"}, // Two, to detect a literal that shares the decoder's buffer
	})
	assert.NoError(err)
	assert.Equal(map[string]any{
		"big":  jsontext.Value(huge.String()),
		"num":  json.Number("1e400"), // Kept
		"list": []any{jsontext.Value("-1e400"), jsontext.Value("2e400")},
	}, out)
	assert.True(isNormalized(out))

	cases := []evalCase{
		{"x", true},
		{"!x", false},
		{"x!=5", true},
		{"x==5", false},
		{"x>5", false},
		{"x<5", false},
		{"x==x", false},
	}
	checkEval(t, map[string]any{"x": huge}, cases)
	checkEval(t, map[string]any{"x": json.Number("1e400")}, cases)
	checkEval(t, map[string]any{"x": jsontext.Value("1e400")}, cases)
}

func TestNormalize_RawValues(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	symbols := map[string]any{
		"f":      jsontext.Value("3.0"),
		"n":      jsontext.Value(" 5 "),
		"nested": jsontext.Value(`{"a":1}`),
		"roles":  json.RawMessage(`["admin"]`),
	}
	out, err := Normalize(symbols)
	assert.NoError(err)
	assert.Equal(map[string]any{
		"f":      float64(3),
		"n":      int64(5),
		"nested": map[string]any{"a": int64(1)},
		"roles":  []any{"admin"},
	}, out)
	checkEval(t, symbols, []evalCase{
		{"f==3", true}, {"f==3.0", true}, {"n==5", true}, {"nested.a==1", true}, {"roles.admin", true},
	})

	// A map of nothing but raw numbers
	checkEval(t, map[string]any{"f": jsontext.Value("3.0"), "z": jsontext.Value("0")}, []evalCase{
		{"f==3", true}, {"f>2.5", true}, {"f", true}, {"z", false},
	})

	// Duplicate names are ambiguous.
	_, err = Eval("nested.a==2", map[string]any{"nested": jsontext.Value(`{"a":1,"a":2}`)})
	assert.Error(err)
}

func TestDuration(t *testing.T) {
	t.Parallel()

	type obj struct {
		Timeout time.Duration         `json:"timeout"`
		Max     time.Duration         `json:"max"`
		Ptr     *time.Duration        `json:"ptr"`
		ByDur   map[time.Duration]int `json:"byDur"`
		List    []time.Duration       `json:"list"`
	}
	d := time.Second
	checkEval(t, obj{
		Timeout: 2 * time.Minute,
		Max:     math.MaxInt64,
		Ptr:     &d,
		ByDur:   map[time.Duration]int{5: 7},
		List:    []time.Duration{time.Second},
	}, []evalCase{
		{"timeout>60000000000", true},
		{"timeout==120000000000", true},
		{"timeout>'1m'", false},
		{"max==9223372036854775807", true},
		{"max==9223372036854775806", false},
		{"ptr==1000000000", true},
		{"byDur.5==7", true},
		{"list.1000000000", true},
	})
}

func TestEmptyListsAndObjects(t *testing.T) {
	t.Parallel()

	type obj struct {
		NilSlice   []string          `json:"nilSlice"`
		EmptySlice []string          `json:"emptySlice"`
		NilMap     map[string]string `json:"nilMap"`
		EmptyMap   map[string]string `json:"emptyMap"`
		EmptyObj   struct{}          `json:"emptyObj"`
		NilPtr     *struct{}         `json:"nilPtr"`
		Slice      []string          `json:"slice"`
		Map        map[string]string `json:"map"`
	}
	cases := []evalCase{
		{"slice", true}, {"!slice", false},
		{"map", true}, {"!map", false},
		{"nilPtr", false}, {"nilPtr==nil", true},
	}
	for _, name := range []string{"nilSlice", "emptySlice", "nilMap", "emptyMap", "emptyObj"} {
		cases = append(cases,
			evalCase{name, false},
			evalCase{"!" + name, true},
			evalCase{name + "==nil", false}, // Empty, which is not nil
			evalCase{name + "!=nil", true},
		)
	}
	checkEval(t, obj{
		EmptySlice: []string{},
		EmptyMap:   map[string]string{},
		Slice:      []string{""},
		Map:        map[string]string{"a": ""},
	}, cases)

	// As a map of any
	checkEval(t, map[string]any{
		"nilSlice": []any(nil), "emptySlice": []any{}, "nilMap": map[string]any(nil), "emptyMap": map[string]any{},
	}, []evalCase{
		{"nilSlice", false}, {"emptySlice", false}, {"nilMap", false}, {"emptyMap", false},
		{"!nilSlice", true}, {"!emptySlice", true}, {"!nilMap", true}, {"!emptyMap", true},
	})
}

// An unrelated symbol that has to be converted does not change the value of an expression.
func TestEval_UnrelatedSymbol(t *testing.T) {
	t.Parallel()

	symbols := map[string]any{
		"ids": []any{jsontext.Value("3.0"), jsontext.Value("1e2"), jsontext.Value("1e400"), 2.0},
		"l1":  []any(nil), "l2": []any(nil),
		"m1": map[string]any(nil), "m2": map[string]any(nil),
	}
	cases := []evalCase{
		{"ids.3", true}, {"ids.100", true}, {"ids.1e400", true}, {"ids.2", true}, {"ids.4", false},
		// Lists and objects do not compare, not even empty ones
		{"l1==l2", false}, {"l1!=l2", true}, {"m1==m2", false}, {"m1!=m2", true},
		{"l1==nil", false}, {"m1==nil", false}, {"l1", false}, {"m1", false},
	}
	checkEval(t, symbols, cases)
	for name, symbol := range symbols { // Each on its own, so that no other symbol is converted
		for _, tc := range cases {
			if strings.HasPrefix(tc.expr, name) && !strings.Contains(tc.expr, "2") {
				checkEval(t, map[string]any{name: symbol}, []evalCase{tc})
			}
		}
	}
	checkEval(t, map[string]any{"l1": []any(nil), "l2": []any(nil)}, []evalCase{{"l1==l2", false}})
	checkEval(t, map[string]any{"m1": map[string]any(nil), "m2": map[string]any(nil)}, []evalCase{{"m1==m2", false}})
	symbols["unrelated"] = 5
	checkEval(t, symbols, cases)
}

// A nil collection in a normalized map evaluates as an empty one.
func TestEval_NilCollections(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	ids := []any{json.Number("3.0")}
	for _, extra := range []any{nil, []any(nil), []any{}, map[string]any(nil), map[string]any{}} {
		checkEval(t, map[string]any{"ids": ids, "extra": extra}, []evalCase{{"ids.3.0", true}, {"extra", false}})
	}

	for _, v := range []any{[]any(nil), []any{}, map[string]any(nil), map[string]any{}, []string(nil), []string{}} {
		checkEval(t, map[string]any{"a": v, "b": v, "a-b": v}, []evalCase{
			{"a", false}, {"!a", true}, {"a==b", false}, {"a!=b", true}, {"a==nil", false}, {"['a-b']", false}, {"len(a)==0", true},
		})
	}

	// Whitespace around a number that keeps its literal makes no difference either.
	for _, literal := range []string{"1e400", " 1e400", "1e400\n"} {
		symbols := map[string]any{"ids": ids, "huge": []any{jsontext.Value(literal)}}
		cases := []evalCase{{"ids.3.0", true}, {"ids.3", true}, {"huge.1e400", true}}
		checkEval(t, symbols, cases)
	}

	// The result of Normalize is normalized.
	for _, symbols := range []any{nil, map[string]any(nil), map[string]string(nil), map[string][]int{"a": nil}} {
		out, err := Normalize(symbols)
		assert.NoError(err)
		assert.True(isNormalized(out))
		again, err := Normalize(out)
		assert.NoError(err)
		assert.Equal(out, again)
		assert.Equal(out == nil, again == nil)
	}
}

func TestOmitEmpty(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	type obj struct {
		N int            `json:"n,omitempty"`
		F bool           `json:"f,omitempty"`
		S string         `json:"s,omitempty"`
		P *int           `json:"p,omitempty"`
		L []int          `json:"l,omitempty"`
		M map[string]int `json:"m,omitempty"`
		E struct{}       `json:"e,omitempty"`
		Z int            `json:"z,omitzero"`
	}
	out, err := Normalize(obj{L: []int{}, M: map[string]int{}})
	assert.NoError(err)
	assert.Equal(map[string]any{"n": int64(0), "f": false}, out)

	checkEval(t, obj{}, []evalCase{
		{"n==0", true}, {"f==false", true}, {"n", false}, {"f", false},
		{"s==''", false}, {"l==nil", true}, {"z==0", false},
	})
}

func TestByteArray(t *testing.T) {
	t.Parallel()

	checkEval(t, map[string]any{"h": [3]byte{1, 2, 3}}, []evalCase{
		{"h=='AQID'", true}, {"h.1", false},
	})
	checkEval(t, map[string]any{"data": []byte(nil)}, []evalCase{
		{"data==''", true}, {"data", false}, {"!data", true},
	})
}

type pointerMarshaler struct{ s string }

func (p *pointerMarshaler) MarshalJSON() ([]byte, error) {
	return []byte(`"` + p.s + `"`), nil
}

// A MarshalJSON on a pointer receiver applies to a value too.
func TestPointerReceiverMarshaler(t *testing.T) {
	t.Parallel()

	checkEval(t, map[string]any{"p": pointerMarshaler{s: "custom"}}, []evalCase{{"p=='custom'", true}})
}

func TestUnencodableSymbols(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	type unexported struct{ x int }
	type obj struct {
		S string `json:"s"`
	}
	type quotedBool struct {
		B bool `json:"b,string"`
	}
	for _, symbols := range []any{
		obj{S: "a\xff"},
		map[string]string{"s": "a\xff"},
		map[string]string{"a\xff": "s"},
		map[string]any{"s": []string{"a\xff"}},
		map[string]any{"s": obj{S: "a\xff"}},
		[]any{map[string]any{"s": "x"}},
		map[string]any{"s": unexported{x: 1}},
		quotedBool{B: true},
		map[string]any{"s": func() {}},
		map[string]float64{"s": math.NaN()},
	} {
		_, err := Normalize(symbols)
		assert.Error(err, "%#v", symbols)
		v, err := Eval("true", symbols)
		assert.Error(err, "%#v", symbols)
		assert.False(v)
	}

	// A plain string is not encoded, whatever else is in the map.
	checkEval(t, map[string]any{"s": "a\xff"}, []evalCase{{"s", true}})
	checkEval(t, map[string]any{"s": "a\xff", "n": 5}, []evalCase{{"s", true}})
}

func TestNormalize_Cycles(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	plain := map[string]any{"a": int64(1)}
	plain["m"] = plain
	mixed := []any{5, nil}
	mixed[1] = mixed
	branching := map[string]any{"n": 5}
	branching["x"], branching["y"], branching["z"] = branching, []any{branching, branching}, branching
	type node struct{ Next *node }
	typed := &node{}
	typed.Next = typed
	for _, symbols := range []any{plain, map[string]any{"l": mixed}, branching, typed, map[string]any{"t": typed}} {
		_, err := Normalize(symbols)
		assert.Error(err)
		_, err = Eval("true", symbols)
		assert.Error(err)
	}

	nested := func(depth int, leaf any) map[string]any {
		m := map[string]any{"leaf": leaf}
		for range depth {
			m = map[string]any{"m": m}
		}
		return m
	}
	for _, leaf := range []any{int64(5), 5} {
		_, err := Normalize(nested(maxNesting-1, leaf))
		assert.NoError(err)
		_, err = Normalize(nested(maxNesting, leaf))
		assert.Error(err)
	}

	// The limit applies to converted values too, so that the result of Normalize is always accepted
	raw := func(depth int) jsontext.Value {
		return jsontext.Value(strings.Repeat(`{"m":`, depth) + "5" + strings.Repeat("}", depth))
	}
	type obj struct {
		R jsontext.Value `json:"r"`
	}
	for _, tc := range []struct {
		symbols any
		ok      bool
	}{
		{raw(maxNesting), true},
		{raw(maxNesting + 1), false},
		{obj{R: raw(maxNesting - 1)}, true},
		{obj{R: raw(maxNesting)}, false},
		{map[string]any{"r": raw(maxNesting - 1)}, true},
		{map[string]any{"r": raw(maxNesting)}, false},
		{map[string]any{"l": []any{raw(maxNesting - 2)}}, true},
		{map[string]any{"l": []any{raw(maxNesting - 1)}}, false},
	} {
		out, err := Normalize(tc.symbols)
		if !tc.ok {
			assert.Error(err)
			continue
		}
		assert.NoError(err)
		assert.True(isNormalized(out))
		_, err = Eval("true", out)
		assert.NoError(err)
	}

	// An empty collection counts as much as any other
	for _, leaf := range []any{map[string]any{}, []any{}, []any(nil), []int{}, []int(nil), map[string]int{}, struct{}{}, jsontext.Value("[]"), jsontext.Value("{}")} {
		out, err := Normalize(nested(maxNesting-2, leaf))
		assert.NoError(err, "%#v", leaf)
		assert.True(isNormalized(out), "%#v", leaf)
		_, err = Normalize(nested(maxNesting-1, leaf))
		assert.Error(err, "%#v", leaf)
	}

	// A list in the deepest map
	_, err := Normalize(nested(maxNesting-2, []int{1}))
	assert.NoError(err)
	_, err = Normalize(nested(maxNesting-1, []int{1}))
	assert.Error(err)

	// The same value more than once is not a cycle
	shared := []any{5}
	out, err := Normalize(map[string]any{"a": shared, "b": []any{shared, shared}})
	assert.NoError(err)
	assert.Equal(map[string]any{"a": []any{int64(5)}, "b": []any{[]any{int64(5)}, []any{int64(5)}}}, out)
}

// An error names the location of the value.
func TestNormalize_ErrorLocation(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	type obj struct {
		F func()   `json:"f"`
		S []string `json:"s"`
	}
	for location, symbols := range map[string]map[string]any{
		"/user/callback": {"user": map[string]any{"callback": func() {}}},
		"/l/1/f":         {"l": []any{1, obj{F: func() {}}}},
		"/a~1b~0c":       {"a/b~c": func() {}},
		"/l/0/s/1":       {"l": []any{map[string]any{"s": []string{"ok", "a\xff"}}}},
		"/r":             {"r": jsontext.Value(`{"n":1,"n":2}`)},
	} {
		_, err := Normalize(symbols)
		if assert.Error(err, location) {
			assert.Contains(err.Error(), `"`+location+`"`)
		}
	}
}

type errorMarshaler struct{ err error }

func (m errorMarshaler) MarshalJSONTo(*jsontext.Encoder) error { return m.err }

// The error of a custom marshaler is reported with its location, but is not modified.
func TestNormalize_SharedError(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	sentinel := errors.New("sentinel")
	semantic := &jsonv2.SemanticError{JSONPointer: "/original", Err: sentinel}
	syntactic := &jsontext.SyntacticError{JSONPointer: "/original", Err: sentinel}
	for _, shared := range []error{semantic, syntactic, sentinel, fmt.Errorf("wrapped: %w", semantic)} {
		for _, name := range []string{"first", "second"} {
			_, err := Normalize(map[string]any{"in": map[string]any{name: errorMarshaler{shared}}})
			if assert.Error(err) {
				assert.Contains(err.Error(), "/in/"+name)
				assert.True(errors.Is(err, sentinel))
				if name == "second" {
					assert.NotContains(err.Error(), "first")
				}
			}
		}
	}
	assert.Equal(jsontext.Pointer("/original"), semantic.JSONPointer)
	assert.Equal(jsontext.Pointer("/original"), syntactic.JSONPointer)
}

func TestNilSymbols(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	type obj struct{ A int }
	for _, symbols := range []any{nil, (*obj)(nil), map[string]any(nil), map[string]string(nil)} {
		checkEval(t, symbols, []evalCase{
			{"true", true}, {"roles.admin", false}, {"!roles.admin", true}, {"level>=5 || iss=='x'", false},
		})
	}
	assert.NoError(Validate("iss=='x' && (roles.admin || level>=5) && !guest"))
	assert.Error(Validate("level>="))
	_, err := Eval("level>=", nil)
	assert.Error(err)
}

const benchExpr = "id==1234567890123456789 && name=='widget' && active && nested.a==1 && tags.b"

type benchNested struct {
	A int    `json:"a"`
	B string `json:"b"`
}

type benchObj struct {
	ID     int64       `json:"id"`
	Name   string      `json:"name"`
	Active bool        `json:"active"`
	Nested benchNested `json:"nested"`
	Tags   []string    `json:"tags"`
}

var (
	benchMap = map[string]any{
		"id":     int64(1234567890123456789),
		"name":   "widget",
		"active": true,
		"nested": map[string]any{"a": int64(1), "b": "B"},
		"tags":   []any{"a", "b", "c"},
	}
	benchStruct = benchObj{
		ID:     1234567890123456789,
		Name:   "widget",
		Active: true,
		Nested: benchNested{A: 1, B: "B"},
		Tags:   []string{"a", "b", "c"},
	}
)

// The Eval benchmarks parse the expression each time, and the Expr benchmarks once.
// The map is already normalized, and the struct forces a round trip through JSON.
func benchmarkEval(b *testing.B, symbols any) {
	for b.Loop() {
		_, _ = Eval(benchExpr, symbols)
	}
}

func benchmarkExpr(b *testing.B, symbols any) {
	e, err := Parse(benchExpr)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		_, _ = e.Eval(symbols)
	}
}

func BenchmarkEval_PreNormalizedMap(b *testing.B) { benchmarkEval(b, benchMap) }
func BenchmarkEval_Struct(b *testing.B)           { benchmarkEval(b, benchStruct) }
func BenchmarkExpr_PreNormalizedMap(b *testing.B) { benchmarkExpr(b, benchMap) }
func BenchmarkExpr_Struct(b *testing.B)           { benchmarkExpr(b, benchStruct) }

func BenchmarkParse(b *testing.B) {
	for b.Loop() {
		_, _ = Parse(benchExpr)
	}
}

// Only the values that need it are converted.
func BenchmarkExpr_MixedMap(b *testing.B) {
	benchmarkExpr(b, map[string]any{
		"id":     int64(1234567890123456789),
		"name":   "widget",
		"active": true,
		"nested": map[string]any{"a": 1, "b": "B"},
		"tags":   []string{"a", "b", "c"},
	})
}
