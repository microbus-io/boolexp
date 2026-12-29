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
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/microbus-io/testarossa"
)

func TestUnknown(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	admin := map[string]any{"roles": []any{"admin"}}
	user := map[string]any{"roles": []any{"user"}, "tid": "a", "uid": "me", "limit": 5, "dcs": []any{"x", "y"}}
	nobody := map[string]any{}
	for _, tc := range []struct {
		expr   string
		claims map[string]any
		expect bool
	}{
		{"roles->'admin' || tid==in.tid", admin, true},
		{"roles->'admin' || tid==in.tid", user, true},
		{"roles->'admin' || tid==in.tid", nobody, false},
		{"roles->'admin' && tid==in.tid", user, false},
		// A condition that can go either way is true with a negation too
		{"in.dryRun", nobody, true},
		{"!in.dryRun", nobody, true},
		{"!(in.dryRun)", nobody, true},
		{"!(tid==in.tid)", user, true},
		{"!(roles->'user' && in.x)", user, true},
		{"!(roles->'user' || in.x)", user, false},
		// A missing symbol
		{"tid==in.tid", user, true},
		{"in.tid==tid", nobody, false},
		{"tid!=in.tid", user, true},
		{"tid!=in.tid", nobody, true},
		{"in.amount<=limit", user, true},
		{"in.amount<=limit", nobody, false},
		{"in.tid==nil", nobody, true},
		// Lists
		{"dcs->in.dc", user, true},
		{"dcs->in.dc", nobody, false},
		{"tid->in.dc", user, false},
		{"in.list->tid", user, true},
		{"in.list->tid", nobody, false},
		// Other operators, and all that is under it
		{"in.name=~'^a'", nobody, true},
		{"tid=~in.pattern", user, true},
		{"len(in.items)<3", nobody, true},
		{"in['a b'][0].c==1", nobody, true},
		{"in==1", nobody, true},
		// A condition as an operand
		{"(in.x=='p')==false", nobody, true},
		{"(in.x=='p')==true", nobody, true},
		{"(roles->'user')==false", user, false},
		// Each comparison on its own
		{"in.x==1 && in.x==2", nobody, true},
	} {
		symbols := map[string]any{"in": Unknown}
		for k, v := range tc.claims {
			symbols[k] = v
		}
		got, err := Eval(tc.expr, symbols)
		assert.NoError(err, tc.expr)
		assert.Equal(tc.expect, got, tc.expr, tc.claims)
	}

	// In a list, and in place of one argument
	checkEval(t, map[string]any{"list": []any{"a", Unknown}, "in": map[string]any{"x": Unknown, "y": 1}}, []evalCase{
		{"list->'a'", true}, {"list->'b'", true}, {"!(list->'a')", false}, {"!(list->'b')", true}, {"list.b", true},
		{"list[1]==5", true}, {"list[0]=='b'", false}, {"in.x==5", true}, {"in.y==5", false},
	})

	// It has no meaning in JSON
	_, err := Eval("in.x==1", struct {
		In any `json:"in"`
	}{Unknown})
	if assert.Error(err) {
		assert.Contains(err.Error(), "Unknown")
	}
}

// TestUnknown_Sound checks random expressions against all combinations of a few values: if any of them makes an expression true,
// Unknown has to as well.
func TestUnknown_Sound(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	pick := func(from ...string) string { return from[r.IntN(len(from))] }
	operand := func() string {
		return pick("a", "b", "in.x", "in.y", "list", "len(list)", "len(a)", "len(in.x)", "bad", "'p'", "'q'", "1", "2", "true", "nil")
	}
	var generate func(depth int) string
	generate = func(depth int) string {
		k := r.IntN(9)
		if depth == 0 {
			k = 4 + r.IntN(5)
		}
		switch k {
		case 0:
			return "(" + generate(depth-1) + " && " + generate(depth-1) + ")"
		case 1:
			return "(" + generate(depth-1) + " || " + generate(depth-1) + ")"
		case 2:
			return "!(" + generate(depth-1) + ")"
		case 3:
			return "(" + generate(depth-1) + ")" + pick("==", "!=") + pick("true", "false", "a", "in.x")
		case 4:
			return pick("", "!") + pick("a", "in.x", "in.y", "list.p", "in.x.p")
		case 5:
			return pick("list", "in.x", "a") + "->" + operand()
		default:
			return operand() + pick("==", "!=", "<", "<=", ">", ">=", "=~", "!~") + operand()
		}
	}
	values := []any{nil, "p", "q", "", 0.0, 1.0, 2.0, true, false, []any{"p", 1.0}, []any{}}
	for range 40000 {
		text := generate(3)
		expr, err := Parse(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		symbols := map[string]any{"a": values[r.IntN(len(values))], "b": values[r.IntN(len(values))], "list": values[r.IntN(len(values))], "bad": "("}
		isPossible := false
		for _, x := range values {
			for _, y := range values {
				symbols["in"] = map[string]any{"x": x, "y": y}
				isTrue, err := expr.Eval(symbols)
				isPossible = isPossible || err == nil && isTrue
			}
		}
		symbols["in"] = Unknown
		got, err := expr.Eval(symbols)
		if isPossible && (err != nil || !got) {
			t.Fatalf("%s is %v with Unknown, and the error is %v, though it can be true with %v", text, got, err, symbols)
		}
	}
}

// TestUnknown_Error checks that a malformed regexp is not an error if the expression can be true without it.
func TestUnknown_Error(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	symbols := map[string]any{"in": Unknown, "a": "s", "bad": "("}
	for _, text := range []string{"in.x || a=~bad", "(in.x || a=~bad)==true", "!(in.x && a=~bad)", "(in.x && a=~bad)==false", "!((in.x && a=~bad)==true)"} {
		got, err := Eval(text, symbols)
		assert.NoError(err, text)
		assert.True(got, text)
	}
	for _, text := range []string{"a=~bad || in.x", "in.x && a=~bad", "(in.x && a=~bad)==true", "!(in.x || a=~bad)"} {
		_, err := Eval(text, symbols)
		assert.Error(err, text)
	}
}

// TestEval_NestedConditions checks that the time to evaluate is not exponential in the nesting: it would not finish.
func TestEval_NestedConditions(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	text := strings.Repeat("(", maxDepth) + "a==1" + strings.Repeat(")==true", maxDepth)
	for _, tc := range []struct {
		a      any
		expect bool
	}{{1, true}, {2, false}, {Unknown, true}} {
		got, err := Eval(text, map[string]any{"a": tc.a})
		assert.NoError(err)
		assert.Equal(tc.expect, got)
	}
}

// TestMissingSymbols checks that two symbols that are missing do not compare.
func TestMissingSymbols(t *testing.T) {
	t.Parallel()
	checkEval(t, map[string]any{"a": 1, "null": nil, "obj": map[string]any{}}, []evalCase{
		{"x==y", false}, {"x!=y", false}, {"x<=y", false}, {"x>=y", false}, {"x==x", false}, {"x==null", false}, {"obj.x==obj.y", false},
		{"!(x==y)", true},
		{"a==y", false}, {"a!=y", true},
		{"x==nil", true}, {"null==nil", true}, {"nil==nil", true}, {"x!=nil", false}, {"a==a", true},
	})
	// The len of a value that has no length is nil, but the symbol is not missing
	checkEval(t, map[string]any{"a": "hello", "b": 5, "in": Unknown}, []evalCase{
		{"len(a)==len(b)", true}, {"len(a)<=len(b)", true}, {"len(a)!=len(b)", false}, {"len(a)==nil", true}, {"len(a)==x", true},
		{"len(a)==len(in.x)", true}, {"x==len(in.x)", true}, {"x==in.x", false},
	})
}

func TestExpr_Symbols(t *testing.T) {
	t.Parallel()
	assert := testarossa.For(t)

	for text, symbols := range map[string][]string{
		"roles->'admin' || tid==in.tid":  {"roles", "tid", "in.tid"},
		"b==1 && (a || !b) && a==b":      {"b", "a"},
		"in['tid']==1 && in.tid":         {"in.tid"},
		"in['a b'].c[0]['d']":            {"in['a b'].c[0].d"},
		"x['it`s']==\"in.stock\"":        {"x['it`s']"},
		"x[\"it's\"]":                    {"x[\"it's\"]"},
		"['true'] && ['true'].x":         {"['true']", "true.x"},
		"['5']==1 && ['1'].5==1":         {"['5']", "['1'].5"},
		"['99999999999999999999'] && 5x": {"['99999999999999999999']", "['5x']"},
		"x['5']":                         {"x.5"},
		"len(items)>1":                   {"items"},
		"x=~'^in.y$'":                    {"x"},
		"true || 1==nil":                 nil,
	} {
		expr, err := Parse(text)
		if !assert.NoError(err, text) {
			continue
		}
		assert.Equal(symbols, expr.Symbols(), text)
		for _, symbol := range expr.Symbols() {
			again, err := Parse(symbol)
			if assert.NoError(err, symbol) {
				assert.Equal([]string{symbol}, again.Symbols())
			}
		}
	}
}
