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
	"bytes"
	"cmp"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/microbus-io/errors"
)

// decimalRegexp matches a decimal number.
var decimalRegexp = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// Limits on a number in an expression that is an integer, or that a float64 rounds to one. They are beyond the exponent
// and the digits of any float64.
const (
	maxExponent = 400
	maxDigits   = 1024
)

// operator is what a node of the tree does.
type operator int

const (
	// Operands
	opLiteral operator = iota // value
	opPath                    // The symbol at path
	opLen                     // The length of the list or the object at path

	// Unary operators, on left
	opNot
	opTruth // Whether left is not empty, for an operand in parentheses

	// Binary operators, on left and right
	opOr
	opAnd
	opEQ
	opNE
	opLE
	opGE
	opLT
	opGT
	opMatch
	opNotMatch
	opContains
)

// node is a node in the tree of an expression: an operand, or an operator on one or two nodes.
type node struct {
	op          operator
	left, right *node
	value       any            // The value of a literal: nil, bool, string, int64 or float64
	path        []segment      // The path of a symbol
	re          *regexp.Regexp // The compiled right side of =~ and !~, if it is a string literal
}

// segment is a step in the path of a symbol.
type segment struct {
	kind  segmentKind
	key   string // The key of an object
	index int    // The position in a list
	rest  string // The text of the path from a dotted key to its end, if all of it is dotted
}

type segmentKind int

const (
	segmentDot   segmentKind = iota // x.key
	segmentKey                      // x['key']
	segmentIndex                    // x[0]
)

// test evaluates the node as a condition: a value that is not a boolean is true if it is not empty.
func (n *node) test(symbols map[string]any) (bool, error) {
	for {
		switch n.op {
		case opOr:
			b, err := n.left.test(symbols)
			if err != nil || b {
				return b, err
			}
			n = n.right
		case opAnd:
			b, err := n.left.test(symbols)
			if err != nil || !b {
				return false, err
			}
			n = n.right
		case opNot:
			b, err := n.left.test(symbols)
			return err == nil && !b, err
		case opTruth:
			n = n.left
		case opLiteral, opPath, opLen:
			v, err := n.eval(symbols)
			return err == nil && !empty(v), err
		default:
			return n.compare(symbols)
		}
	}
}

// eval evaluates the node as an operand.
func (n *node) eval(symbols map[string]any) (any, error) {
	switch n.op {
	case opLiteral:
		return n.value, nil
	case opPath:
		return lookup(symbols, n.path), nil
	case opLen:
		switch v := lookup(symbols, n.path).(type) {
		case nil:
			return int64(0), nil
		case []any:
			return int64(len(v)), nil
		case map[string]any:
			return int64(len(v)), nil
		default:
			return nil, nil
		}
	default:
		return n.test(symbols)
	}
}

// compare evaluates a binary operator other than && and ||.
func (n *node) compare(symbols map[string]any) (bool, error) {
	x, err := n.left.eval(symbols)
	if err != nil {
		return false, err
	}
	y, err := n.right.eval(symbols)
	if err != nil {
		return false, err
	}
	switch n.op {
	case opEQ:
		return eq(x, y), nil
	case opNE:
		return !eq(x, y), nil
	case opLE:
		return eq(x, y) || lt(x, y), nil
	case opGE:
		return eq(x, y) || lt(y, x), nil
	case opLT:
		return lt(x, y), nil
	case opGT:
		return lt(y, x), nil
	case opMatch, opNotMatch:
		xs, ok := x.(string)
		if !ok {
			return false, nil
		}
		ys, ok := y.(string)
		if !ok {
			return false, nil
		}
		re := n.re
		if re == nil {
			re, err = regexp.Compile(ys)
			if err != nil {
				return false, errors.New("invalid regexp '%s'", ys)
			}
		}
		return re.MatchString(xs) == (n.op == opMatch), nil
	case opContains:
		list, ok := x.([]any)
		if !ok {
			return false, nil
		}
		if y == nil && n.right.op != opLiteral {
			return false, nil // An absent symbol is in no list. Only the literal nil finds a null.
		}
		for _, e := range list {
			if eq(e, y) {
				return true, nil
			}
		}
		return false, nil
	default:
		return false, errors.New("unknown operator %d", int(n.op))
	}
}

// lookup returns the value at a path in normalized symbols, or nil if there is none. A dotted key on a list tests
// whether the list contains it, and is true or nil.
func lookup(symbols map[string]any, path []segment) any {
	var v any = symbols
	for i := range path {
		seg := &path[i]
		switch vv := v.(type) {
		case map[string]any:
			if seg.kind == segmentIndex {
				return nil
			}
			v = vv[seg.key]
		case []any:
			switch {
			case seg.kind == segmentIndex && seg.index < len(vv):
				v = vv[seg.index]
			case seg.kind == segmentDot && seg.rest != "" && containsText(vv, seg.rest):
				return true
			default:
				return nil
			}
		default:
			return nil
		}
	}
	return v
}

// containsText returns true if the list has an element that text spells: a string, a number or a boolean.
func containsText(list []any, text string) bool {
	var textNum num
	textIsNum, textParsed := false, false // Text is parsed only if the list has a number
	for _, e := range list {
		switch v := e.(type) {
		case string:
			if v == text {
				return true
			}
		case bool:
			if strconv.FormatBool(v) == text {
				return true
			}
		default:
			if n, ok := asNumber(e); ok {
				if !textParsed {
					textNum, textIsNum = parseLiteral(text)
					textParsed = true
				}
				if textIsNum && n.eq(textNum) {
					return true
				}
				continue
			}
			// A number beyond float64's range is matched by its literal
			switch literal := e.(type) {
			case jsontext.Value:
				if string(bytes.TrimSpace(literal)) == text {
					return true
				}
			case jsonv1.Number:
				if literal.String() == text {
					return true
				}
			}
		}
	}
	return false
}

// num is a numeric operand: an int64 or a float64. Numbers compare by their exact values, also one of each kind.
// Converting an integer to a float64 to compare them would round one beyond 2^53, such as a 64-bit database key or a
// Snowflake id, onto its neighbors.
type num struct {
	i     int64
	f     float64
	isInt bool
}

// asNumber reports whether x is a number, and reads it exactly.
func asNumber(x any) (num, bool) {
	switch v := x.(type) {
	case int64:
		return num{i: v, isInt: true}, true
	case float64:
		return num{f: v}, true
	case jsonv1.Number: // in a map that the caller decoded with UseNumber
		return parseNumber(v.String())
	case jsontext.Value: // beyond float64's range
		return parseNumber(string(v))
	default:
		return num{}, false
	}
}

// parseNumber reads a numeric literal, preferring an exact integer. Only finite numbers are literals:
// strconv.ParseFloat also accepts "inf", "infinity" and "nan", which would otherwise shadow an absent
// symbol of that name, and which no JSON-decoded symbol can ever equal.
func parseNumber(s string) (num, bool) {
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return num{i: i, isInt: true}, true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
		return num{f: f}, true
	}
	return num{}, false
}

// parseLiteral reads a decimal number in an expression, exactly or not at all. Any integer that fits is an int64, also if
// it is spelled as 5.0 or 1e3. A number that a float64 rounds to an integer in the range of an int64 is not accepted,
// such as 9007199254740991.1, since it would be equal to an integer that it is not.
func parseLiteral(s string) (num, bool) {
	n, ok := parseNumber(s)
	if !ok || n.isInt {
		return n, ok
	}
	if !decimalRegexp.MatchString(s) {
		return num{}, false // ParseFloat also accepts hexadecimal numbers and underscores
	}
	if n.f != math.Trunc(n.f) {
		return n, true
	}
	// The float64 is an integer. Check whether the literal is, within limits that keep the arithmetic small.
	if _, exponent, ok := strings.Cut(strings.ToLower(s), "e"); ok {
		if exp, err := strconv.Atoi(exponent); err != nil || exp < -maxExponent || exp > maxExponent {
			return num{}, false
		}
	}
	if len(s) > maxDigits {
		return num{}, false
	}
	exact, ok := new(big.Rat).SetString(s)
	if !ok || !exact.IsInt() {
		return num{}, false
	}
	if exact.Num().IsInt64() {
		return num{i: exact.Num().Int64(), isInt: true}, true
	}
	return n, n.f < -1<<63 || n.f >= 1<<63 // -9223372036854775809 rounds into the range of an int64
}

func (n num) eq(m num) bool {
	switch {
	case n.isInt && m.isInt:
		return n.i == m.i
	case n.isInt:
		return compareIntFloat(n.i, m.f) == 0 && !math.IsNaN(m.f)
	case m.isInt:
		return compareIntFloat(m.i, n.f) == 0 && !math.IsNaN(n.f)
	default:
		return n.f == m.f
	}
}

func (n num) lt(m num) bool {
	switch {
	case n.isInt && m.isInt:
		return n.i < m.i
	case n.isInt:
		return compareIntFloat(n.i, m.f) < 0 && !math.IsNaN(m.f)
	case m.isInt:
		return compareIntFloat(m.i, n.f) > 0 && !math.IsNaN(n.f)
	default:
		return n.f < m.f
	}
}

// compareIntFloat compares the exact values of i and f, which is not a NaN: it is negative if i<f, zero if i==f and
// positive if i>f.
func compareIntFloat(i int64, f float64) int {
	if f >= 1<<63 {
		return -1
	}
	if f < -1<<63 {
		return 1
	}
	whole := math.Trunc(f) // Fits an int64
	if c := cmp.Compare(i, int64(whole)); c != 0 {
		return c
	}
	return cmp.Compare(whole, f)
}

func (n num) zero() bool {
	if n.isInt {
		return n.i == 0
	}
	return n.f == 0
}

// empty returns true if x is nil, the zero value for its type, or a list or an object with no elements.
func empty(x any) bool {
	if x == nil {
		return true
	}
	if n, ok := asNumber(x); ok {
		return n.zero()
	}
	switch v := x.(type) {
	case string:
		return v == ""
	case bool:
		return !v
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		return false
	}
}

// eq returns true if x and y are of the same type and x==y.
func eq(x any, y any) bool {
	if nx, ok := asNumber(x); ok {
		ny, ok := asNumber(y)
		return ok && nx.eq(ny)
	}
	switch v := x.(type) {
	case nil:
		return y == nil // A nil list or object is not nil here, but the same as an empty one
	case string:
		ys, ok := y.(string)
		return ok && v == ys
	case bool:
		yb, ok := y.(bool)
		return ok && v == yb
	default: // Lists and objects do not compare
		return false
	}
}

// lt returns true if x and y are of the same type and x<y.
func lt(x any, y any) bool {
	if nx, ok := asNumber(x); ok {
		ny, ok := asNumber(y)
		return ok && nx.lt(ny)
	}
	xs, ok := x.(string)
	if !ok {
		return false
	}
	ys, ok := y.(string)
	return ok && xs < ys
}
