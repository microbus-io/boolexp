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
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/microbus-io/errors"
)

// maxNumber is the limit of a number in an expression. A float64 holds every integer below it, but rounds some of those
// above it to their neighbors, so that an ID would be equal to another.
const maxNumber = 1 << 53

// notDecimal are the characters of what strconv.ParseFloat accepts other than decimal numbers: infinity, NaN, hexadecimal
// numbers and underscores.
const notDecimal = "nNxX_"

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
	value       any            // The value of a literal: nil, bool, string or float64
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
			return 0.0, nil
		case []any:
			return float64(len(v)), nil
		case map[string]any:
			return float64(len(v)), nil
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
	if n.op != opContains && x == nil && y == nil && n.left.op == opPath && n.right.op == opPath {
		return false, nil // Two symbols that are missing do not compare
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
	var textNum float64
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
		case float64:
			if !textParsed {
				textNum, textIsNum = parseLiteral(text)
				textParsed = true
			}
			if textIsNum && v == textNum {
				return true
			}
		}
	}
	return false
}

// parseLiteral reads a decimal number in an expression. One that is not below maxNumber is not accepted.
func parseLiteral(s string) (float64, bool) {
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil && math.Abs(f) < maxNumber && !strings.ContainsAny(s, notDecimal)
}

// empty returns true if x is nil, the zero value for its type, or a list or an object with no elements.
func empty(x any) bool {
	if x == nil {
		return true
	}
	switch v := x.(type) {
	case float64:
		return v == 0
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
	switch v := x.(type) {
	case nil:
		return y == nil // A nil list or object is not nil here, but the same as an empty one
	case float64:
		yf, ok := y.(float64)
		return ok && v == yf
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
	switch v := x.(type) {
	case float64:
		yf, ok := y.(float64)
		return ok && v < yf
	case string:
		ys, ok := y.(string)
		return ok && v < ys
	default:
		return false
	}
}
