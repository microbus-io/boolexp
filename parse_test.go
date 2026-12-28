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
	"strings"
	"sync"
	"testing"

	"github.com/microbus-io/testarossa"
)

func TestParse_Tree(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	// && binds tighter than ||
	e, err := Parse("x==5 && c==8 || t")
	assert.NoError(err)
	assert.Equal("x==5 && c==8 || t", e.String())
	assert.Equal(opOr, e.root.op)
	assert.Equal(opAnd, e.root.left.op)
	assert.Equal(opEQ, e.root.left.left.op)
	assert.Equal(opPath, e.root.left.left.left.op)
	assert.Equal(any(float64(5)), e.root.left.left.right.value)
	assert.Equal(opEQ, e.root.left.right.op)
	assert.Equal(opPath, e.root.right.op)
	checkEval(t, map[string]any{"x": 5, "c": 8}, []evalCase{
		{"x==5 && c==8 || t", true}, {"x==5 && c==9 || t", false},
		{"!t || x==5 && c==9", true}, {"(!t || x==5) && c==9", false},
	})
}

func TestExpr_Reuse(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	e, err := Parse("n>=5 && name=~'^w' && tags->'a'")
	assert.NoError(err)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			v, err := e.Eval(map[string]any{"n": i, "name": "widget", "tags": []string{"a"}})
			assert.NoError(err)
			assert.Equal(i >= 5, v)
		})
	}
	wg.Wait()
	_, err = e.Eval(9999)
	assert.Error(err)
	v, err := e.Eval(nil)
	assert.Expect(err, nil, v, false)
}

// Operators and parentheses in a string are part of it.
func TestParse_QuotedOperators(t *testing.T) {
	t.Parallel()

	for _, str := range []string{"a&&b", "a||b", "a==b", "->", "(", ")", "it's", `"`, "[0]", " x ", ""} {
		quote := "'"
		if strings.Contains(str, "'") {
			quote = "`"
		}
		checkEval(t, map[string]any{"s": str, "m": map[string]any{str: 1}, "l": []string{str}}, []evalCase{
			{"s==" + quote + str + quote, true},
			{"(s!=" + quote + str + quote + ")", false},
			{"m[" + quote + str + quote + "]==1 && true", true},
			{"l->" + quote + str + quote, true},
		})
	}
}

func TestParse_Brackets(t *testing.T) {
	t.Parallel()

	checkEval(t, map[string]any{
		"m": map[string]any{
			"x y": "v", "x-y": "v", "https://a.co/r": "v", "a.b": "v", "ok": "v", "5": "v", "len": "v",
			"in": map[string]any{"x y": []any{1, 2}},
		},
		"arr":                []any{7, 8, []any{9}},
		"objs":               []any{map[string]any{"id": 1, "tags": []any{"a"}}},
		"https://a.co/roles": []any{"admin"},
		"a.b":                1,
		"a":                  map[string]any{"b": 2},
	}, []evalCase{
		{"m['x y']=='v'", true}, {`m["x-y"]=='v'`, true}, {"m[`https://a.co/r`]=='v'", true}, {"m[ 'ok' ]=='v'", true},
		{"m['no no']", false}, {"!m['no no']", true}, {"m['no no']==nil", true},
		{"m.in['x y'][1]==2", true}, {"m['in']['x y'].2", true}, {"m['in']['x y'].3", false},
		{"['https://a.co/roles']->'admin'", true}, {"['https://a.co/roles'].admin", true}, {"['none']", false},
		{"['m'].ok=='v'", true},
		// A position reads a list only, and a key an object only
		{"arr[0]==7", true}, {"arr[1]==8", true}, {"arr[ 2 ][0]==9", true}, {"arr[3]==nil", true}, {"arr[3]", false},
		{"objs[0].id==1", true}, {"objs[0].tags.a", true}, {"objs[0].tags->'a'", true}, {"objs[1].id==nil", true},
		{"m[5]==nil", true}, {"m['5']=='v'", true}, {"m.5=='v'", true}, {"arr['0']==nil", true},
		{"m.ok[0]==nil", true}, {"m.ok.x==nil", true}, {"none[0].x['y']==nil", true},
		// A dot separates keys, and is never part of one
		{"a.b==2", true}, {"['a.b']==1", true}, {"m.a.b==nil", true}, {"m['a.b']=='v'", true},
	})
}

func TestContains(t *testing.T) {
	t.Parallel()

	checkEval(t, map[string]any{
		"roles":  []any{"admin", "read:orders", "5"},
		"nums":   []any{5, 2.5, json.Number("3.0")},
		"mixed":  []any{nil, true, []any{"x"}, map[string]any{"k": "x"}},
		"role":   "admin",
		"other":  "guest",
		"nested": map[string]any{"roles": []string{"a"}},
		"empty":  []any{},
		"null":   nil,
	}, []evalCase{
		{"roles->'admin'", true}, {"roles -> 'admin'", true}, {"roles->'guest'", false}, {"roles->'read:orders'", true},
		{"!(roles->'guest')", true}, {"roles->'guest' || roles->'admin'", true},
		{"nested.roles->'a'", true}, {"empty->'a'", false},
		// The right side is a value, so an unquoted name is a symbol
		{"roles->role", true}, {"roles->other", false}, {"roles->admin", false},
		// Elements compare as with ==
		{"roles->5", false}, {"roles->'5'", true}, {"nums->5", true}, {"nums->'5'", false}, {"nums->5.0", true},
		{"nums->3", true}, {"nums->2.5", true}, {"nums->-5", false},
		{"mixed->true", true}, {"mixed->false", false}, {"mixed->'x'", false},
		// An absent symbol is in no list
		{"mixed->none", false}, {"roles->none", false},
		// The literal nil finds a null, but a symbol that is null is the same as an absent one
		{"mixed->nil", true}, {"roles->nil", false}, {"empty->nil", false}, {"mixed->null", false}, {"mixed[0]==nil", true},
		// Not a list
		{"role->'admin'", false}, {"nested->'roles'", false}, {"none->'a'", false}, {"none->none", false},
	})
}

// The dotted notation matches the text of an element, with a number by its value.
func TestContains_Dotted(t *testing.T) {
	t.Parallel()

	symbols := map[string]any{
		"ids":   []any{json.Number("3.0"), "4", "a.b", true, nil},
		"roles": []any{"admin", "len"},
	}
	cases := []evalCase{
		{"ids.3", true}, {"ids.3.0", true}, {"ids.4", true}, {"ids.4.0", false}, {"ids.a.b", true}, {"ids.a", false},
		{"ids.true", true}, {"ids.false", false}, {"ids.nil", false}, {"ids.1e400", false}, {"ids.5", false},
		{"ids['4']", false}, {"roles.admin==true", true}, {"roles.guest==nil", true}, {"!roles.guest", true},
		{"roles.len", true}, {"roles.admin.x", false},
	}
	checkEval(t, symbols, cases)
	symbols["unrelated"] = 5
	checkEval(t, symbols, cases)
}

func TestLen(t *testing.T) {
	t.Parallel()

	checkEval(t, map[string]any{
		"arr": []any{1, 2, 3}, "m": map[string]any{"a": 1, "len": 7, "in": []any{1}}, "empty": []string{}, "null": nil,
		"s": "hello", "n": 5, "len": 9, "lens": []any{1},
	}, []evalCase{
		{"len(arr)==3", true}, {"len( arr )>2", true}, {"len(m)==3", true}, {"len(m.in)==1", true}, {"len(m['in'])==1", true},
		{"len(arr)", true}, {"!len(empty)", true}, {"len(empty)==0", true}, {"3==len(arr)", true}, {"len(arr)>len(m.in)", true},
		{"len(none)==0", true}, {"len(none)<1", true}, {"len(null)==0", true},
		// Not a list or an object
		{"len(s)==5", false}, {"len(s)==nil", true}, {"len(n)==5", false},
		// Not reserved
		{"len==9", true}, {"m.len==7", true}, {"len(lens)==1", true},
	})
}

// The value is on the left and the pattern on the right.
func TestRegexp(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	symbols := map[string]any{"s": "abc", "re": "^a.c$", "bad": "[", "n": 5}
	checkEval(t, symbols, []evalCase{
		{"s=~'^a.c$'", true}, {"s!~'^a.c$'", false}, {"'^a.c$'=~s", false}, {`s=~'a\w+'`, true},
		// A pattern read from a symbol
		{"s=~re", true}, {"s!~re", false}, {"re=~s", false}, {"'axc'=~re", true},
		// Both operators are false if a side is not a string
		{"n=~'5'", false}, {"n!~'5'", false}, {"none=~'x'", false}, {"none!~'x'", false}, {"s=~5", false}, {"s=~none", false},
		{"none=~bad", false},
	})

	// A literal pattern is compiled by Parse, and one from a symbol by Eval.
	e, err := Parse("s=~'^a'")
	assert.NoError(err)
	assert.NotNil(e.root.re)
	assert.Error(Validate("s=~'['"))
	assert.Error(Validate("false && s!~'['"))
	assert.NoError(Validate("s=~bad"))
	_, err = Eval("s=~bad", symbols)
	assert.Error(err)
}

// A symbol cannot redefine a literal.
func TestLiteralsAreNotSymbols(t *testing.T) {
	t.Parallel()

	checkEval(t, map[string]any{
		"5": 7, "true": false, "false": true, "nil": "x", "'admin'": "guest", "1.5": 0,
	}, []evalCase{
		{"5==5", true}, {"5==7", false}, {"true", true}, {"false", false}, {"none==nil", true}, {"nil", false},
		{"'admin'=='admin'", true}, {"1.5", true},
		{"['5']==7", true}, {"['true']==false", true}, {"['nil']=='x'", true},
	})
}

func TestParse_Numbers(t *testing.T) {
	t.Parallel()

	checkEval(t, map[string]any{"x": -5, "y": 1e-5, "1abc": 1, "2": map[string]any{"b": 3}}, []evalCase{
		{"x==-5", true}, {"x>-6", true}, {"x<-4", true}, {"x<+4", true}, {"y==1e-5", true}, {"y==1E-05", true}, {"y==.00001", true},
		{"-5==x", true}, {"1abc==1", true}, {"2.b==3", true}, {"5.", true}, {"1e3==1000", true}, {"1e+3==1000", true},
	})
}

func TestParse_Whitespace(t *testing.T) {
	t.Parallel()

	checkEval(t, map[string]any{"x": 5, "m": map[string]any{"a": []any{1}}}, []evalCase{
		{"\u00a0true\u00a0", true}, {"x\u2003==\u20035", true}, {"\t(\r\nx\v==\f5 )\n", true},
		{"!\u00a0x", false}, {"m[\u00a0'a'\u00a0]", true}, {"len(\u00a0m.a )==1", true},
	})
}

func TestParse_Parentheses(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	checkEval(t, map[string]any{"x": 5, "y": 0}, []evalCase{
		{"(x)", true}, {"!(y)", true}, {"!!(x)", true}, {"!((x==5))", false}, {"(x==5)==(y==0)", true}, {"(x==5)==true", true},
		{"(x)==5", false}, // Parentheses give a boolean
		{"((x==5) && (y==0 || (y==1)))", true},
	})

	nested := func(n int) string { return strings.Repeat("(", n) + "true" + strings.Repeat(")", n) }
	assert.NoError(Validate(nested(maxDepth)))
	assert.Error(Validate(nested(maxDepth + 1)))
	assert.Error(Validate(strings.Repeat("(", 1000000)))
	assert.Error(Validate(strings.Repeat("len(", 8000000))) // Enough to exhaust the stack if it recursed
	// Side by side is not nested
	assert.NoError(Validate(strings.Repeat("(true) && ", 2*maxDepth) + "true"))

	// A long chain
	v, err := Eval(strings.Repeat("y || ", 100000)+"x", map[string]any{"x": 5, "y": 0})
	assert.Expect(err, nil, v, true)
}

// A syntax error is found wherever it is, even if evaluation would not reach it.
func TestParse_Errors(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	for _, expr := range []string{
		"", " ", "!", "()", "a &&", "a && b ||", "&& a", "|| a", "a && && b", "false && a & b", "true || a | b", "roles.admin && x>=",
		"a b", "a==b==c", "a<b<c", "a=b", "a===b", "a= =b", "==", "a==", "==a", "a->", "->a", "a- >b", "a->b->c",
		"!a==b", "!roles->'admin'", "!(a)==b", "a==!b",
		"a.", ".a", "a..b", "a. b", "a .b", "a.[0]", "a.'b'",
		"a[", "a[]", "a[0", "a['b'", "a['b", "a[b]", "a[-1]", "a[1.5]", "a[0 1]", "a [0]", "[0]", "[0].a", "[]", "a[99999999999999999999]",
		"len(", "len()", "len(a", "len('a')", "len(5)", "len(true)", "len(a==b)", "len((a))", "len(len(a))", "len(a,b)", "len (a)", "size(a)",
		"'a", "'a\"", "a=='b", "'a'b'", "x==1e400", "x<-1e400", "1e400", "x==9007199254740992", "x==-9007199254740992", "x==9007199254740993.0", "x==9007199254740991.9", "x==1e16",
		"0x1p3", "x==0x1.4p+2", "x==0x20000000000001p0", "x==1_000", "x==9_007_199_254_740_993.0", "-", "+", "-a", "--5", "5-3", "+inf", "a+b", "a@b", "\u00e9", "a\x00",
	} {
		_, err := Parse(expr)
		assert.Error(err, "%q", expr)
		assert.Error(Validate(expr), "%q", expr)
		_, err = Eval(expr, nil)
		assert.Error(err, "%q", expr)
	}
}

func TestParseLiteral(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	for text, want := range map[string]float64{
		"5": 5, "5.0": 5, "5.": 5, "+5.00": 5, "-5.0": -5, "1e3": 1000, "1.5E+1": 15, "1200e-2": 12, "2.5": 2.5, ".5": 0.5,
		"1e-3": 0.001, "0": 0, "0e400": 0, "1e-400": 0, "9007199254740991": 1<<53 - 1, "-9007199254740991.0": -(1<<53 - 1),
	} {
		f, ok := parseLiteral(text)
		assert.True(ok, text)
		assert.Equal(want, f, text)
	}
	for _, text := range []string{
		"9007199254740992", "-9007199254740992", "9007199254740993", "9223372036854775807", "1e16", "1e400", "-1e400",
		"", "x", "inf", "nan", "0x1p3", "1_000",
	} {
		_, ok := parseLiteral(text)
		assert.False(ok, text)
	}
}
