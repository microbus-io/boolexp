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

// Package boolexp evaluates boolean expressions, such as x==5 && roles->'admin', against a map or a struct.
package boolexp

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	stderrors "errors"
	"maps"
	"slices"
	"strconv"

	"github.com/microbus-io/errors"
)

var (
	// marshalOptions writes a time.Duration as nanoseconds. It has no representation in JSON otherwise.
	marshalOptions = jsonv1.FormatDurationAsNano(true)
	// unmarshalOptions decodes numbers without the default rounding to a float64.
	unmarshalOptions = json.WithUnmarshalers(json.UnmarshalFromFunc(unmarshalNumber))
)

// maxNesting limits the nesting of maps and lists in symbols, which may contain themselves. The symbols are the first.
const maxNesting = 1024

var errNesting = stderrors.New("symbols are nested too deep, or contain themselves")

// Expr is a parsed boolean expression. It is immutable, and safe for concurrent use.
type Expr struct {
	text string
	root *node
}

// Parse parses a boolean expression. It returns an error if any part of the expression is malformed, including a
// regexp that is a string literal.
//
// A caller evaluating the same expression repeatedly can parse it once and call [Expr.Eval] each time.
func Parse(boolExp string) (*Expr, error) {
	root, err := parse(boolExp)
	if err != nil {
		return nil, errors.Trace(err)
	}
	return &Expr{text: boolExp, root: root}, nil
}

// Eval evaluates the expression against a set of key-value pairs which can be provided as a map or a struct.
// It returns an error if [Normalize] does, or if a regexp that is read from the symbols is malformed.
func (e *Expr) Eval(symbols any) (bool, error) {
	normalized, err := Normalize(symbols)
	if err != nil {
		return false, errors.Trace(err)
	}
	b, err := e.root.test(normalized)
	return b, errors.Trace(err)
}

// String returns the text that the expression was parsed from.
func (e *Expr) String() string {
	return e.text
}

// Eval parses a boolean expression and evaluates it against a set of key-value pairs which can be provided as a map
// or a struct.
func Eval(boolExp string, symbols any) (bool, error) {
	e, err := Parse(boolExp)
	if err != nil {
		return false, errors.Trace(err)
	}
	b, err := e.Eval(symbols)
	return b, errors.Trace(err)
}

// Validate validates that a boolean expression is syntactically correct.
func Validate(boolExp string) (err error) {
	_, err = Parse(boolExp)
	return errors.Trace(err)
}

// Normalize converts symbols, a map or a struct, into the map[string]any that expressions evaluate against. Lists in
// it are []any and objects are map[string]any.
//
// A value is encoded to JSON and decoded with the defaults of encoding/json/v2, except that:
//   - A number is an int64 if it is an integer that fits, or else a float64. An integer in the range of an
//     int64 is therefore exact. A number beyond the range of a float64 is a [jsontext.Value] of its literal.
//   - A [time.Duration] is an integer of nanoseconds.
//
// The list or object of a nil slice or a nil map is empty, not nil, and is false in an expression. A []byte or
// [N]byte is not a list but a base64 string, which is empty for a nil []byte. A value that cannot be encoded, such as
// a []string with a string of invalid UTF-8, is an error. So are symbols that contain themselves, or that nest maps and
// lists over 1024 deep.
//
// In a map[string]any or []any, a value that is already as described above, or a [encoding/json.Number], is kept as it
// is, without a check for invalid UTF-8. Only the others are encoded, each on its own, so that no value depends on
// another. A map[string]any with nothing to encode is returned itself, and otherwise a copy: Normalize does not modify
// symbols. A caller evaluating several expressions against one symbol set can call Normalize once and pass the result
// to every call to Eval.
func Normalize(symbols any) (map[string]any, error) {
	if m, ok := symbols.(map[string]any); ok {
		if isNormalized(m) {
			return m, nil
		}
		v, _, err := normalizeValue(m, 0)
		if err != nil {
			return nil, errors.Trace(err)
		}
		return v.(map[string]any), nil
	}
	var mappedSymbols map[string]any
	if err := convert(symbols, &mappedSymbols); err != nil {
		return nil, errors.Trace(err)
	}
	if !isNormalized(mappedSymbols) {
		return nil, errors.Trace(errNesting)
	}
	return mappedSymbols, nil
}

// normalizeValue normalizes a value in a map[string]any or []any. It copies those that hold a value that changes, and
// reports whether v itself did.
func normalizeValue(v any, depth int) (normalized any, changed bool, err error) {
	switch vv := v.(type) {
	case map[string]any:
		if depth >= maxNesting {
			return nil, false, errNesting
		}
		result := vv
		for k, e := range vv {
			n, elementChanged, err := normalizeValue(e, depth+1)
			if err != nil {
				return nil, false, within(err, k)
			}
			if elementChanged {
				if !changed {
					result, changed = maps.Clone(vv), true
				}
				result[k] = n
			}
		}
		return result, changed, nil
	case []any:
		if depth >= maxNesting {
			return nil, false, errNesting
		}
		result := vv
		for i, e := range vv {
			n, elementChanged, err := normalizeValue(e, depth+1)
			if err != nil {
				return nil, false, within(err, strconv.Itoa(i))
			}
			if elementChanged {
				if !changed {
					result, changed = slices.Clone(vv), true
				}
				result[i] = n
			}
		}
		return result, changed, nil
	case int: // As the conversion would, but faster
		return int64(vv), true, nil
	default:
		if isNormalized(v) {
			return v, false, nil
		}
		var converted any // Not the result itself, which would then be allocated on every call
		if err := convert(v, &converted); err != nil {
			return nil, false, err
		}
		if !isNormalizedAt(converted, depth) { // The only reason, since the types are those of convert
			return nil, false, errNesting
		}
		return converted, true, nil
	}
}

// convert encodes v to JSON and decodes it into result.
func convert(v any, result any) error {
	j, err := json.Marshal(v, marshalOptions)
	if err != nil {
		return err
	}
	return json.Unmarshal(j, result, unmarshalOptions)
}

// within returns the error of converting a value with the key or the position that holds the value added to its
// location. It copies the error, since a custom marshaler may have returned one that it shares.
func within(err error, token string) error {
	location := jsontext.Pointer("").AppendToken(token)
	switch e := err.(type) {
	case *json.SemanticError:
		located := *e
		located.JSONPointer = location + e.JSONPointer
		return &located
	case *jsontext.SyntacticError:
		located := *e
		located.JSONPointer = location + e.JSONPointer
		return &located
	default:
		if err == errNesting {
			return err
		}
		return &json.SemanticError{JSONPointer: location, Err: err}
	}
}

// unmarshalNumber decodes a number into an int64 (an integer literal that fits) or a float64 (anything
// else). A number too large for even a float64 is kept as a jsontext.Value of its literal. Values other than
// numbers are left to the default decoding, which calls back here for each element of a list or an object.
func unmarshalNumber(dec *jsontext.Decoder, v *any) error {
	if dec.PeekKind() != '0' {
		return stderrors.ErrUnsupported
	}
	literal, err := dec.ReadValue()
	if err != nil {
		return err // Not traced, so that the decoder recognizes its own errors
	}
	n, ok := parseNumber(string(literal))
	switch {
	case !ok:
		*v = literal.Clone() // The decoder reuses the buffer
	case n.isInt:
		*v = n.i
	default:
		*v = n.f
	}
	return nil
}

// isNormalized reports whether v is already in the shape that Normalize produces, so that it can be kept as it is.
func isNormalized(v any) bool {
	return isNormalizedAt(v, 0)
}

// isNormalizedAt is isNormalized for a value that is within depth maps and lists. It is false past maxNesting.
func isNormalizedAt(v any, depth int) bool {
	switch vv := v.(type) {
	case nil, bool, string, int64, float64, jsonv1.Number:
		return true
	case jsontext.Value:
		// Only a number beyond float64's range is kept. Anything else has yet to be decoded.
		if _, ok := parseNumber(string(bytes.TrimSpace(vv))); ok {
			return false
		}
		return vv.Kind() == '0' && vv.IsValid()
	case map[string]any:
		if depth >= maxNesting {
			return false
		}
		for _, e := range vv {
			if !isNormalizedAt(e, depth+1) {
				return false
			}
		}
		return true
	case []any:
		if depth >= maxNesting {
			return false
		}
		for _, e := range vv {
			if !isNormalizedAt(e, depth+1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
