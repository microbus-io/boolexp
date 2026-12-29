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
	"slices"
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

// outcome is the set of the possible results of a condition. It has more than one only if the condition depends on a
// value that is Unknown. An outcome comes with an error if the condition can fail too, and is none if it can only fail.
type outcome int

const (
	none   outcome = 0
	never  outcome = 1              // False
	always outcome = 2              // True
	either outcome = never | always // True or false, depending on what Unknown stands for
)

// outcomeOf returns the outcome of a condition that does not depend on an unknown value.
func outcomeOf(b bool) outcome {
	if b {
		return always
	}
	return never
}

// test evaluates the node as a condition: a value that is not a boolean is true if it is not empty. It visits each node
// once, since evaluating a nested condition more than once would take a time that is exponential in the nesting.
// The outcome is valid also if there is an error.
func (n *node) test(symbols map[string]any) (outcome, error) {
	switch n.op {
	case opOr, opAnd:
		return n.testChain(symbols)
	case opNot:
		o, err := n.left.test(symbols)
		opposite := none
		if o&never != 0 {
			opposite |= always
		}
		if o&always != 0 {
			opposite |= never
		}
		return opposite, err
	case opTruth:
		return n.left.test(symbols)
	case opLiteral, opPath, opLen:
		v, err := n.eval(symbols)
		if err != nil {
			return none, err
		}
		if isUnknown(v) {
			return either, nil
		}
		return outcomeOf(!empty(v)), nil
	default:
		return n.compare(symbols)
	}
}

// testChain evaluates conditions joined by || or by &&. It loops along the chain, which leans to the right.
func (n *node) testChain(symbols map[string]any) (outcome, error) {
	op := n.op
	decisive, neutral := always, never // One true operand makes an || true
	if op == opAnd {
		decisive, neutral = never, always
	}
	result := none
	var firstErr error
	for {
		operand, isLast := n, n.op != op
		if !isLast {
			operand = n.left
		}
		o, err := operand.test(symbols)
		if firstErr == nil {
			firstErr = err
		}
		result |= o & decisive
		if o&neutral == 0 {
			return result, firstErr // The operands after this one are not evaluated
		}
		if isLast {
			return result | neutral, firstErr
		}
		n = n.right
	}
}

// eval evaluates the node as an operand. If there is an error, the value is nil if the node can only fail, and otherwise
// what it is when it does not.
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
		case unknown:
			return v, nil
		case []any:
			return float64(len(v)), nil
		case map[string]any:
			return float64(len(v)), nil
		default:
			return nil, nil
		}
	default:
		// A condition in parentheses
		o, err := n.test(symbols)
		switch o {
		case none:
			return nil, err
		case either:
			return Unknown, err
		default:
			return o == always, err
		}
	}
}

// compare evaluates a binary operator other than && and ||.
func (n *node) compare(symbols map[string]any) (outcome, error) {
	x, xErr := n.left.eval(symbols)
	if xErr != nil && x == nil {
		return none, xErr
	}
	y, yErr := n.right.eval(symbols)
	if yErr != nil && y == nil {
		if xErr != nil {
			return none, xErr
		}
		return none, yErr
	}
	o, err := n.compareValues(x, y)
	if xErr != nil {
		return o, xErr
	}
	if yErr != nil {
		return o, yErr
	}
	return o, err
}

// compareValues evaluates a binary operator other than && and || on the values of its operands.
func (n *node) compareValues(x any, y any) (outcome, error) {
	if n.op == opContains {
		// Only the literal nil finds a null
		return contains(x, y, y == nil && n.right.op != opLiteral), nil
	}
	// The len of a value that has no length is nil too, but is not a missing symbol
	xMissing := x == nil && n.left.op == opPath
	yMissing := y == nil && n.right.op == opPath
	if xMissing && yMissing {
		return never, nil // Two symbols that are missing do not compare
	}
	if isUnknown(x) || isUnknown(y) {
		if n.op != opNE && (xMissing && n.right.op != opLen || yMissing && n.left.op != opLen) {
			return never, nil // No value compares with a missing one, other than that they are not equal. A len can be nil.
		}
		return either, nil
	}
	switch n.op {
	case opEQ:
		return outcomeOf(eq(x, y)), nil
	case opNE:
		return outcomeOf(!eq(x, y)), nil
	case opLE:
		return outcomeOf(eq(x, y) || lt(x, y)), nil
	case opGE:
		return outcomeOf(eq(x, y) || lt(y, x)), nil
	case opLT:
		return outcomeOf(lt(x, y)), nil
	case opGT:
		return outcomeOf(lt(y, x)), nil
	case opMatch, opNotMatch:
		xs, ok := x.(string)
		if !ok {
			return never, nil
		}
		ys, ok := y.(string)
		if !ok {
			return never, nil
		}
		re := n.re
		if re == nil {
			var err error
			re, err = regexp.Compile(ys)
			if err != nil {
				return none, errors.New("invalid regexp '%s'", ys)
			}
		}
		return outcomeOf(re.MatchString(xs) == (n.op == opMatch)), nil
	default:
		return none, errors.New("unknown operator %d", int(n.op))
	}
}

// contains evaluates whether the list x has an element that is equal to y.
func contains(x any, y any, yMissing bool) outcome {
	if yMissing {
		return never // A missing symbol is in no list
	}
	if isUnknown(x) {
		return either
	}
	list, ok := x.([]any)
	if !ok {
		return never
	}
	result := never
	for _, e := range list {
		if isUnknown(e) || isUnknown(y) {
			result = either
		} else if eq(e, y) {
			return always
		}
	}
	return result
}

// lookup returns the value at a path in normalized symbols, or nil if there is none. A dotted key on a list tests
// whether the list contains it, and is true or nil. Anything under Unknown is Unknown too.
func lookup(symbols map[string]any, path []segment) any {
	var v any = symbols
	for i := range path {
		seg := &path[i]
		switch vv := v.(type) {
		case unknown:
			return vv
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
			case seg.kind == segmentDot && slices.ContainsFunc(vv, isUnknown):
				return Unknown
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
