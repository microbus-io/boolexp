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
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/microbus-io/errors"
)

var (
	identifierRegexp = regexp.MustCompile(`^\w+(\.\w+)*$`)
)

// Eval evaluates a boolean expression against a set of key-value pairs which can be provided as a map or a struct.
func Eval(boolExp string, symbols any) (bool, error) {
	normalized, err := Normalize(symbols)
	if err != nil {
		return false, errors.Trace(err)
	}
	b, err := evaluateBoolExp(boolExp, flattenSymbolsMap(normalized))
	return b, errors.Trace(err)
}

// Validate validates that a boolean expression is syntactically correct.
func Validate(boolExp string) (err error) {
	_, err = evaluateBoolExp(boolExp, nil)
	return errors.Trace(err)
}

// Normalize decodes symbols into the map[string]any shape Eval evaluates against: numbers keep their
// exact integer value where possible instead of always becoming a float64, and arrays and maps normalize
// to []any and map[string]any. It is a no-op - returns symbols unchanged - when symbols is already in
// this shape.
//
// Eval calls Normalize on every call, so passing it an already-normalized map skips the normalization
// there too. A caller evaluating several expressions against one symbol set can call Normalize once and
// reuse the result across every Eval call, paying the decode cost once instead of once per call.
func Normalize(symbols any) (map[string]any, error) {
	if m, ok := symbols.(map[string]any); ok && isNormalized(m) {
		return m, nil
	}
	// UseNumber avoids the default float64 decode, which loses precision above 2^53 and would collapse
	// two different 64-bit ids onto the same value.
	j, err := json.Marshal(symbols)
	if err != nil {
		return nil, errors.Trace(err)
	}
	dec := json.NewDecoder(bytes.NewReader(j))
	dec.UseNumber()
	var mappedSymbols map[string]any
	if err := dec.Decode(&mappedSymbols); err != nil {
		return nil, errors.Trace(err)
	}
	normalizeNumbers(mappedSymbols)
	return mappedSymbols, nil
}

// flattenSymbolsMap flattens an already-normalized symbols map into a shallow dot-notated map.
func flattenSymbolsMap(mappedSymbols map[string]any) map[string]any {
	flattenedSymbols := map[string]any{}
	var flatten func(obj map[string]any, prefix string)
	flatten = func(obj map[string]any, prefix string) {
		for k, v := range obj {
			flattenedSymbols[prefix+k] = v
			switch vv := v.(type) {
			case map[string]any:
				flatten(vv, prefix+k+".")
			case []any:
				for _, a := range vv {
					flattenedSymbols[fmt.Sprintf("%s%s.%v", prefix, k, a)] = true
				}
			default:
				flattenedSymbols[prefix+k] = vv
			}
		}
	}
	flatten(mappedSymbols, "")
	return flattenedSymbols
}

// isNormalized reports whether v is already in the shape Normalize would produce, so Normalize can skip
// re-marshaling and re-decoding it.
func isNormalized(v any) bool {
	switch vv := v.(type) {
	case nil, bool, string, int64, float64, json.Number:
		return true
	case map[string]any:
		for _, e := range vv {
			if !isNormalized(e) {
				return false
			}
		}
		return true
	case []any:
		for _, e := range vv {
			if !isNormalized(e) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// normalizeNumbers replaces every json.Number in a decoded tree with an int64 (an integer literal that
// fits) or a float64 (anything else), in place. A number too large for even a float64 is left as a
// json.Number rather than rounded to infinity; asNumber still reads it.
func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		if n, ok := parseNumber(t.String()); ok {
			if n.isInt {
				return n.i
			}
			return n.f
		}
		return t
	case map[string]any:
		for k, e := range t {
			t[k] = normalizeNumbers(e)
		}
	case []any:
		for i, e := range t {
			t[i] = normalizeNumbers(e)
		}
	}
	return v
}

// evaluateBoolExp evaluates the boolean expressing, assuming that the input symbols have been flattened and normalized.
func evaluateBoolExp(boolExp string, flattenedSymbols map[string]any) (bool, error) {
	// Resolve parenthesized sub-expressions
	parenLoop := true
	for parenLoop {
		parenStart := -1
		parenDepth := 0
		var quote byte
		for i := range boolExp {
			if boolExp[i] == '\'' || boolExp[i] == '"' || boolExp[i] == '`' {
				if boolExp[i] == quote {
					// Close quote
					quote = 0
				} else {
					// Open quote
					quote = boolExp[i]
				}
				continue
			}
			if quote != 0 {
				continue
			}
			if boolExp[i] == '(' {
				parenDepth++
				if parenStart < 0 {
					parenStart = i
				}
			} else if boolExp[i] == ')' {
				parenDepth--
				if parenDepth < 0 {
					// A close paren before any matching open. Without this, the depth nets back to 0
					// via a later '(' so the end-of-scan guard misses it, parenStart stays set, and the
					// outer loop re-runs on the unchanged string forever (e.g. ")(").
					return false, errors.New("invalid parenthesis pattern")
				}
				if parenDepth == 0 {
					subEval, err := evaluateBoolExp(boolExp[parenStart+1:i], flattenedSymbols)
					if err != nil {
						return false, errors.Trace(err)
					}
					boolExp = boolExp[:parenStart] + " " + strconv.FormatBool(subEval) + " " + boolExp[i+1:]
					break
				}
			}
		}
		if parenDepth != 0 {
			return false, errors.New("invalid parenthesis pattern")
		}
		if parenStart < 0 {
			break
		}
	}

	// True/false constants
	boolExp = strings.TrimSpace(boolExp)
	if boolExp == "true" {
		return true, nil
	}
	if boolExp == "false" {
		return false, nil
	}

	// Split by ||
	parts := strings.Split(boolExp, "||")
	if len(parts) > 1 {
		for _, part := range parts {
			subEval, err := evaluateBoolExp(part, flattenedSymbols)
			if err != nil {
				return false, errors.Trace(err)
			}
			if subEval {
				return true, nil
			}
		}
		return false, nil
	}

	// Split by &&
	parts = strings.Split(boolExp, "&&")
	if len(parts) > 1 {
		for _, part := range parts {
			subEval, err := evaluateBoolExp(part, flattenedSymbols)
			if err != nil {
				return false, errors.Trace(err)
			}
			if !subEval {
				return false, nil
			}
		}
		return true, nil
	}

	// Binary operators
	var before, after, operator string
	for _, op := range []string{"==", "!=", "<=", ">=", "=~", "!~", "<", ">"} {
		var found bool
		if before, after, found = strings.Cut(boolExp, op); found {
			operator = op
			break
		}
	}
	if operator != "" {
		if err := validateOperand(before); err != nil {
			return false, errors.Trace(err)
		}
		if err := validateOperand(after); err != nil {
			return false, errors.Trace(err)
		}
		x := evalValue(before, flattenedSymbols)
		y := evalValue(after, flattenedSymbols)
		switch operator {
		case "==":
			return sameType(x, y) && eq(x, y), nil
		case "!=":
			return !sameType(x, y) || !eq(x, y), nil
		case "<=":
			return sameType(x, y) && (eq(x, y) || lt(x, y)), nil
		case ">=":
			return sameType(x, y) && (eq(x, y) || lt(y, x)), nil
		case "=~": // regexp
			xs, ok := x.(string)
			if !ok {
				return false, nil
			}
			ys, ok := y.(string)
			if !ok {
				return false, nil
			}
			matched, err := regexp.MatchString(ys, xs)
			if err != nil {
				return false, errors.New("invalid regexp '%s'", y)
			}
			return matched, nil
		case "!~": // negative regexp
			xs, ok := x.(string)
			if !ok {
				return false, nil
			}
			ys, ok := y.(string)
			if !ok {
				return false, nil
			}
			matched, err := regexp.MatchString(ys, xs)
			if err != nil {
				return false, errors.New("invalid regexp '%s'", y)
			}
			return !matched, nil
		case "<":
			return sameType(x, y) && lt(x, y), nil
		case ">":
			return sameType(x, y) && lt(y, x), nil
		}
	}

	// Operator !
	not := false
	for strings.HasPrefix(boolExp, "!") {
		not = !not
		boolExp = strings.TrimSpace(boolExp[1:])
	}
	// Existence
	v := evalValue(boolExp, flattenedSymbols)
	if isNil(v) {
		// Verify it's an identifier x.y.z
		matched := identifierRegexp.MatchString(boolExp)
		if !matched {
			return false, errors.New("invalid identifier '%s'", boolExp)
		}
	}
	b, ok := v.(bool)
	if !ok {
		b = !empty(v)
	}
	if not {
		return !b, nil
	}
	return b, nil
}

// validateOperand checks that a binary operator operand is syntactically valid:
// an identifier, a quoted string, a number, or a boolean.
func validateOperand(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return errors.New("empty operand")
	}
	// Quoted string - must have matching closing quote
	if v[0] == '\'' || v[0] == '"' || v[0] == '`' {
		if len(v) < 2 || v[len(v)-1] != v[0] {
			return errors.New("unterminated string '%s'", v)
		}
		return nil
	}
	// Number
	if _, ok := parseNumber(v); ok {
		return nil
	}
	// Boolean
	if isBoolLiteral(v) {
		return nil
	}
	// Identifier (e.g. foo, foo.bar)
	if identifierRegexp.MatchString(v) {
		return nil
	}
	return errors.New("invalid operand '%s'", v)
}

// num is a numeric operand carried without precision loss: an integer keeps its exact int64 value, and
// everything else is a float64. Two integers are compared as integers, so identifiers beyond 2^53 (a
// 64-bit database key, a Snowflake id) compare exactly rather than through a float64 that rounds
// neighboring values onto each other. A comparison mixing an integer and a fractional number falls back
// to float64 - the widest common ground, and the only one that can express both.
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
	case json.Number: // beyond float64's range, so normalizeNumbers kept the literal
		return parseNumber(v.String())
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

// isBoolLiteral reports whether s is a boolean literal. Only the exact spellings "true" and "false" are:
// strconv.ParseBool also accepts "t", "T", "TRUE", "True" and their false twins, which would otherwise
// shadow an absent symbol of that name.
func isBoolLiteral(s string) bool {
	return s == "true" || s == "false"
}

func (n num) float() float64 {
	if n.isInt {
		return float64(n.i)
	}
	return n.f
}

func (n num) eq(m num) bool {
	if n.isInt && m.isInt {
		return n.i == m.i
	}
	return n.float() == m.float()
}

func (n num) lt(m num) bool {
	if n.isInt && m.isInt {
		return n.i < m.i
	}
	return n.float() < m.float()
}

func (n num) zero() bool {
	if n.isInt {
		return n.i == 0
	}
	return n.f == 0
}

// sameType returns true if x and y are of the same type. All numbers are ONE type here: an integer
// symbol and a fractional literal (or vice versa) are comparable, so `qty >= 1.5` works whether qty
// arrived as an int64 or a float64. Without this, every comparison gates on how the number happened to
// be spelled.
func sameType(x any, y any) bool {
	if _, ok := asNumber(x); ok {
		_, ok := asNumber(y)
		return ok
	}
	return reflect.TypeOf(x) == reflect.TypeOf(y)
}

// empty returns true if x is nil or the zero value for its type.
func empty(x any) bool {
	if isNil(x) {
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
	if reflect.TypeOf(x) != reflect.TypeOf(y) {
		return false
	}
	if isNil(x) && isNil(y) {
		return true
	}
	switch v := x.(type) {
	case string:
		return v == y.(string)
	case bool:
		return v == y.(bool)
	default:
		return false
	}
}

// lt returns true if x and y are of the same type and x<y.
func lt(x any, y any) bool {
	if nx, ok := asNumber(x); ok {
		ny, ok := asNumber(y)
		return ok && nx.lt(ny)
	}
	if reflect.TypeOf(x) != reflect.TypeOf(y) {
		return false
	}
	switch v := x.(type) {
	case string:
		return v < y.(string)
	default:
		return false
	}
}

// evalValue returns the value of a terminal expression.
func evalValue(v string, symbols map[string]any) any {
	v = strings.TrimSpace(v)

	// Symbol
	if symbols != nil {
		if s, ok := symbols[v]; ok {
			return s
		}
	}
	// String
	if strings.HasPrefix(v, `"`) && strings.HasSuffix(v, `"`) && len(v) >= 2 {
		return v[1 : len(v)-1]
	}
	if strings.HasPrefix(v, `'`) && strings.HasSuffix(v, `'`) && len(v) >= 2 {
		return v[1 : len(v)-1]
	}
	if strings.HasPrefix(v, "`") && strings.HasSuffix(v, "`") && len(v) >= 2 {
		return v[1 : len(v)-1]
	}
	// Number. An integer literal is read exactly (int64), not through a float64 - otherwise the literal
	// side of `id == 1234567890123456789` rounds, and the expression matches a DIFFERENT id.
	if n, ok := parseNumber(v); ok {
		if n.isInt {
			return n.i
		}
		return n.f
	}
	// Boolean
	if isBoolLiteral(v) {
		return v == "true"
	}
	return nil
}

// isNil returns true if x is nil or an interface holding nil.
func isNil(x any) bool {
	defer func() { recover() }()
	return x == nil || reflect.ValueOf(x).IsNil()
}
