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
	stderrors "errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/microbus-io/errors"
)

// maxDepth limits the nesting of parentheses, which the parser and the evaluation recurse into.
const maxDepth = 64

// comparisons are the operators between two operands. One that starts with another comes before it.
var comparisons = []struct {
	text string
	op   operator
}{
	{"==", opEQ},
	{"!=", opNE},
	{"<=", opLE},
	{">=", opGE},
	{"=~", opMatch},
	{"!~", opNotMatch},
	{"->", opContains},
	{"<", opLT},
	{">", opGT},
}

// parser is a recursive descent parser of this grammar:
//
//	or         = and { "||" and }
//	and        = condition { "&&" condition }
//	condition  = operand [ comparison operand ] | "!" { "!" } operand
//	operand    = "(" or ")" | "len(" path ")" | string | number | "true" | "false" | "nil" | path
//	path       = ( word | "[" string "]" ) { "." word | "[" string "]" | "[" digits "]" }
//
// Whitespace is allowed between tokens, but not within a path other than inside its brackets.
type parser struct {
	s     string
	i     int // The offset of the next byte
	depth int
}

// parse parses an expression into a tree.
func parse(s string) (*node, error) {
	p := &parser{s: s}
	n, err := p.parseOr()
	if err != nil {
		return nil, errors.Trace(err)
	}
	if p.i < len(p.s) {
		return nil, p.unexpected()
	}
	return n, nil
}

// parseOr parses conditions joined by || and &&.
func (p *parser) parseOr() (*node, error) {
	return p.parseChain("||", opOr, func() (*node, error) {
		return p.parseChain("&&", opAnd, p.parseCondition)
	})
}

// parseChain parses operands joined by an operator. The tree leans to the right, a||(b||c), so that evaluating it
// loops along the chain rather than recursing.
func (p *parser) parseChain(text string, op operator, operand func() (*node, error)) (*node, error) {
	head, err := operand()
	if err != nil {
		return nil, err
	}
	last := &head
	for p.accept(text) {
		n, err := operand()
		if err != nil {
			return nil, err
		}
		*last = &node{op: op, left: *last, right: n}
		last = &(*last).right
	}
	return head, nil
}

// parseCondition parses a comparison, or an operand that stands on its own, which any number of ! can precede.
func (p *parser) parseCondition() (*node, error) {
	negated, not := false, false
	for p.accept("!") {
		negated, not = true, !not
	}
	left, err := p.parseOperand()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	for _, c := range comparisons {
		if !strings.HasPrefix(p.s[p.i:], c.text) {
			continue
		}
		if negated {
			return nil, errors.New("operator ! before a comparison requires parentheses at offset %d in '%s'", p.i, p.s)
		}
		p.i += len(c.text)
		right, err := p.parseOperand()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		n := &node{op: c.op, left: left, right: right}
		if pattern, ok := right.value.(string); ok && (c.op == opMatch || c.op == opNotMatch) {
			n.re, err = regexp.Compile(pattern)
			if err != nil {
				return nil, errors.New("invalid regexp '%s'", pattern)
			}
		}
		return n, nil
	}
	if not {
		return &node{op: opNot, left: left}, nil
	}
	return left, nil
}

// parseOperand parses an operand of a comparison, or one that stands on its own.
func (p *parser) parseOperand() (*node, error) {
	p.skipSpace()
	if p.i == len(p.s) {
		return nil, errors.New("missing operand at the end of '%s'", p.s)
	}
	switch c := p.peek(); {
	case c == '(':
		if p.depth == maxDepth {
			return nil, errors.New("parentheses are nested too deep")
		}
		p.depth++
		p.i++
		n, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if !p.accept(")") {
			return nil, p.unexpected()
		}
		p.depth--
		return &node{op: opTruth, left: n}, nil
	case isQuote(c):
		s, err := p.parseString()
		if err != nil {
			return nil, err
		}
		return &node{op: opLiteral, value: s}, nil
	case isDigit(c) || c == '-' || c == '+' || c == '.':
		n, err := p.parseNumber()
		if n != nil || err != nil {
			return n, err
		}
		return p.parsePath() // A name that starts with a digit
	case strings.HasPrefix(p.s[p.i:], "len("):
		p.i += len("len(")
		p.skipSpace()
		var n *node
		var err error
		if isDigit(p.peek()) {
			n, err = p.parseNumber()
		}
		if n == nil && err == nil {
			n, err = p.parsePath() // Not parseOperand, which would recurse without a limit
		}
		if err != nil {
			return nil, err
		}
		if n.op != opPath {
			return nil, errors.New("len requires a symbol in '%s'", p.s)
		}
		if !p.accept(")") {
			return nil, p.unexpected()
		}
		return &node{op: opLen, path: n.path}, nil
	default:
		return p.parsePath()
	}
}

// parseString parses a quoted string. It ends at the next quote of the same kind: there are no escapes.
func (p *parser) parseString() (string, error) {
	start := p.i + 1
	n := strings.IndexByte(p.s[start:], p.s[p.i])
	if n < 0 {
		return "", errors.New("unterminated string at offset %d in '%s'", p.i, p.s)
	}
	p.i = start + n + 1
	return p.s[start : start+n], nil
}

// parseNumber parses a number. It returns nil if the text is a name that starts with a digit.
func (p *parser) parseNumber() (*node, error) {
	j := p.i + 1
	for ; j < len(p.s); j++ {
		c := p.s[j]
		isSign := (c == '-' || c == '+') && (p.s[j-1] == 'e' || p.s[j-1] == 'E')
		if !isWord(c) && c != '.' && !(isSign && j+1 < len(p.s) && isDigit(p.s[j+1])) {
			break
		}
	}
	text := p.s[p.i:j]
	if f, ok := parseLiteral(text); ok {
		p.i = j
		return &node{op: opLiteral, value: f}, nil
	}
	if _, err := strconv.ParseFloat(text, 64); err == nil || stderrors.Is(err, strconv.ErrRange) {
		if strings.ContainsAny(text, notDecimal) {
			return nil, errors.New("number '%s' is not a decimal", text)
		}
		return nil, errors.New("number '%s' is too large, use a string for an ID of 2^53 or more", text)
	}
	if !isDigit(p.s[p.i]) {
		return nil, p.unexpected()
	}
	return nil, nil
}

// parsePath parses the path of a symbol, or one of the constants true, false and nil.
func (p *parser) parsePath() (*node, error) {
	var path []segment
	start := p.i
	for {
		if p.peek() == '[' {
			seg, err := p.parseBrackets()
			if err != nil {
				return nil, err
			}
			if len(path) == 0 && seg.kind == segmentIndex {
				return nil, errors.New("a position requires a list before it at offset %d in '%s'", start, p.s)
			}
			path = append(path, seg)
		} else {
			from := p.i
			for isWord(p.peek()) {
				p.i++
			}
			if p.i == from {
				return nil, p.unexpected()
			}
			path = append(path, segment{kind: segmentDot, key: p.s[from:p.i]})
		}
		if p.peek() == '.' {
			p.i++
			if p.peek() == '[' {
				return nil, p.unexpected()
			}
		} else if p.peek() != '[' {
			break
		}
	}
	// The dotted keys at the end of the path
	from := p.i
	for i := len(path) - 1; i >= 0 && path[i].kind == segmentDot; i-- {
		from -= len(path[i].key)
		path[i].rest = p.s[from:p.i]
		from-- // The dot
	}
	switch p.s[start:p.i] {
	case "true":
		return &node{op: opLiteral, value: true}, nil
	case "false":
		return &node{op: opLiteral, value: false}, nil
	case "nil":
		return &node{op: opLiteral}, nil
	}
	return &node{op: opPath, path: path}, nil
}

// pathText writes a path as parsePath reads it, with dots where it can.
func pathText(path []segment) string {
	var sb strings.Builder
	for i, seg := range path {
		if seg.kind == segmentIndex {
			sb.WriteString("[")
			sb.WriteString(strconv.Itoa(seg.index))
			sb.WriteString("]")
			continue
		}
		isDotted := seg.key != ""
		for j := range len(seg.key) {
			isDotted = isDotted && isWord(seg.key[j])
		}
		if i == 0 && len(path) == 1 && (seg.key == "true" || seg.key == "false" || seg.key == "nil") {
			isDotted = false // It would be the constant
		}
		if i == 0 && isDotted && isDigit(seg.key[0]) {
			isDotted = false // It could be a number, also together with the next key, as in 1.5
		}
		if isDotted {
			if i > 0 {
				sb.WriteByte('.')
			}
			sb.WriteString(seg.key)
			continue
		}
		quote := "'"
		for _, q := range []string{"'", `"`, "`"} {
			if !strings.Contains(seg.key, q) { // One of them is not in the key, which was read from a string in it
				quote = q
				break
			}
		}
		sb.WriteString("[")
		sb.WriteString(quote)
		sb.WriteString(seg.key)
		sb.WriteString(quote)
		sb.WriteString("]")
	}
	return sb.String()
}

// parseBrackets parses the key or the position in a path, such as ['key'] or [0].
func (p *parser) parseBrackets() (seg segment, err error) {
	p.i++
	p.skipSpace()
	if isQuote(p.peek()) {
		seg.kind = segmentKey
		seg.key, err = p.parseString()
		if err != nil {
			return seg, err
		}
	} else {
		from := p.i
		for isDigit(p.peek()) {
			p.i++
		}
		if p.i == from {
			return seg, p.unexpected()
		}
		seg.kind = segmentIndex
		seg.index, err = strconv.Atoi(p.s[from:p.i])
		if err != nil {
			return seg, errors.New("position '%s' is out of range", p.s[from:p.i])
		}
	}
	if !p.accept("]") {
		return seg, p.unexpected()
	}
	return seg, nil
}

// accept skips whitespace, and then the token if it is next.
func (p *parser) accept(token string) bool {
	p.skipSpace()
	if !strings.HasPrefix(p.s[p.i:], token) {
		return false
	}
	p.i += len(token)
	return true
}

// peek returns the next byte, or 0 at the end.
func (p *parser) peek() byte {
	if p.i == len(p.s) {
		return 0
	}
	return p.s[p.i]
}

func (p *parser) skipSpace() {
	p.i = len(p.s) - len(strings.TrimLeftFunc(p.s[p.i:], unicode.IsSpace))
}

// unexpected returns an error on the text at the current offset.
func (p *parser) unexpected() error {
	if p.i >= len(p.s) {
		return errors.New("unexpected end of '%s'", p.s)
	}
	r, _ := utf8.DecodeRuneInString(p.s[p.i:])
	return errors.New("unexpected %q at offset %d in '%s'", r, p.i, p.s)
}

func isQuote(c byte) bool {
	return c == '\'' || c == '"' || c == '`'
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isWord(c byte) bool {
	return isDigit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}
