// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package ext

import (
	"encoding/json"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	proto3pb "cel.dev/cel-go/test/proto3pb"
)

// adversarialEnv returns an environment with variables holding values that cannot be written as
// CEL literals, such as strings containing invalid UTF-8.
func adversarialEnv(t *testing.T) (*cel.Env, map[string]any) {
	t.Helper()
	env, err := cel.NewEnv(
		Encoders(),
		cel.OptionalTypes(),
		cel.Container("google.expr.proto3.test"),
		cel.Types(&proto3pb.TestAllTypes{}),
		cel.Variable("badStr", cel.StringType),
		cel.Variable("badBytes", cel.BytesType),
		cel.Variable("badKeyMap", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("ts", cel.TimestampType),
		cel.Variable("dur", cel.DurationType),
		cel.Variable("text", cel.StringType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	vars := map[string]any{
		"badStr":    "a\xffb",
		"badBytes":  []byte("\"\xff\""),
		"badKeyMap": map[string]any{"k\xff": 1},
		"ts":        types.Timestamp{},
		"dur":       types.Duration{},
		"text":      "",
	}
	return env, vars
}

func evalAdversarial(t *testing.T, env *cel.Env, vars map[string]any, expr string) (any, error) {
	t.Helper()
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("env.Program(%q) failed: %v", expr, err)
	}
	out, _, err := prg.Eval(vars)
	if err != nil {
		return nil, err
	}
	return out.Value(), nil
}

// TestJSONEncodeAdversarial checks that json.encode either produces valid JSON with the expected
// text, or fails, for inputs chosen to break escaping, number formatting, and object construction.
func TestJSONEncodeAdversarial(t *testing.T) {
	env, vars := adversarialEnv(t)
	tests := []struct {
		expr string
		want string
	}{
		// Characters which are valid in JSON strings but often mishandled.
		{expr: `json.encode('\u2028\u2029')`, want: `"\u2028\u2029"`},
		{expr: `json.encode('\ufeff')`, want: "\"\ufeff\""},
		{expr: `json.encode('\x00\x1f\x7f')`, want: "\"\\u0000\\u001f\x7f\""},
		{expr: `json.encode('\\"\b\f\n\r\t')`, want: `"\\\"\b\f\n\r\t"`},
		{expr: `json.encode('</script>')`, want: `"\u003c/script\u003e"`},
		{expr: `json.encode('\U0001F600')`, want: "\"\U0001F600\""},
		{expr: `json.encode('e\u0301')`, want: "\"e\u0301\""},
		{expr: `json.encode('` + strings.Repeat("a", 200) + `"')`, want: `"` + strings.Repeat("a", 200) + `\""`},
		// Object member names which need escaping or are otherwise unusual.
		{expr: `json.encode({'': 1})`, want: `{"":1}`},
		{expr: `json.encode({'"\n<': 1})`, want: `{"\"\n\u003c":1}`},
		{expr: `json.encode({-1: 'a'})`, want: `{"-1":"a"}`},
		{expr: `json.encode({-9223372036854775808: 'a'})`, want: `{"-9223372036854775808":"a"}`},
		{expr: `json.encode({1: 'a', 'x': 'b'}).size() == 17`, want: ``},
		// Integer boundaries around the float64 exact range, 2^53.
		{expr: `json.encode(9007199254740991)`, want: `9007199254740991`},
		{expr: `json.encode(-9007199254740991)`, want: `-9007199254740991`},
		{expr: `json.encode(9007199254740992)`, want: `"9007199254740992"`},
		{expr: `json.encode(-9007199254740992)`, want: `"-9007199254740992"`},
		{expr: `json.encode(9007199254740991u)`, want: `9007199254740991`},
		{expr: `json.encode(9007199254740992u)`, want: `"9007199254740992"`},
		// Double formatting boundaries: subnormals, the largest double, and where encoding/json
		// switches between decimal and exponent notation (1e21 and 1e-6).
		{expr: `json.encode(5e-324)`, want: `5e-324`},
		{expr: `json.encode(1.7976931348623157e308)`, want: `1.7976931348623157e+308`},
		{expr: `json.encode(1e20)`, want: `100000000000000000000`},
		{expr: `json.encode(1e21)`, want: `1e+21`},
		{expr: `json.encode(1e-6)`, want: `0.000001`},
		{expr: `json.encode(1e-7)`, want: `1e-7`},
		{expr: `json.encode(0.1 + 0.2)`, want: `0.30000000000000004`},
		{expr: `json.encode(-0.0)`, want: `-0`},
		// Non-finite doubles at any depth use the proto3 JSON strings.
		{expr: `json.encode([[[double('NaN')]]])`, want: `[[["NaN"]]]`},
		{expr: `json.encode({'a': {'b': double('-Infinity')}})`, want: `{"a":{"b":"-Infinity"}}`},
		{expr: `json.encode(TestAllTypes{single_double: double('NaN')})`, want: `{"singleDouble":"NaN"}`},
		{expr: `json.encode(TestAllTypes{repeated_double: [double('Infinity'), 1.5]})`, want: `{"repeatedDouble":["Infinity",1.5]}`},
		// Nested optionals collapse to their innermost value or null.
		{expr: `json.encode([optional.none(), optional.of(optional.none()), optional.of(optional.of(1))])`, want: `[null,null,1]`},
		{expr: `json.encode({'a': optional.none()})`, want: `{"a":null}`},
		// Bytes are base64 with padding, including bytes which are not valid UTF-8.
		{expr: `json.encode(b'')`, want: `""`},
		{expr: `json.encode(b'\x00\xff\xfe')`, want: `"AP/+"`},
		{expr: `json.encode(b'\xfb\xff')`, want: `"+/8="`},
		// Timestamp and duration extremes use the proto3 JSON format, with 0, 3, 6, or 9 fractional
		// digits, and keep nanosecond precision for long durations.
		{expr: `json.encode(timestamp('0001-01-01T00:00:00Z'))`, want: `"0001-01-01T00:00:00Z"`},
		{expr: `json.encode(timestamp('9999-12-31T23:59:59.999999999Z'))`, want: `"9999-12-31T23:59:59.999999999Z"`},
		{expr: `json.encode(timestamp('2023-01-01T00:00:00.5Z'))`, want: `"2023-01-01T00:00:00.500Z"`},
		{expr: `json.encode(duration('-1.5s'))`, want: `"-1.500s"`},
		{expr: `json.encode(duration('1ns'))`, want: `"0.000000001s"`},
		{expr: `json.encode(duration('0s'))`, want: `"0s"`},
		{expr: `json.encode(duration('1000000.000000001s'))`, want: `"1000000.000000001s"`},
		{expr: `json.encode(duration('9223372036.854775807s'))`, want: `"9223372036.854775807s"`},
		// Protos with maps, Any, and empty messages.
		{expr: `json.encode(TestAllTypes{})`, want: `{}`},
		{expr: `json.encode(TestAllTypes{map_int64_nested_type: {1: NestedTestAllTypes{}}})`, want: `{"mapInt64NestedType":{"1":{}}}`},
		{
			expr: `json.encode(TestAllTypes{single_any: TestAllTypes{single_int32: 1}})`,
			want: `{"singleAny":{"@type":"type.googleapis.com/google.expr.proto3.test.TestAllTypes","singleInt32":1}}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			out, err := evalAdversarial(t, env, vars, tc.expr)
			if err != nil {
				t.Fatalf("eval failed: %v", err)
			}
			if b, isBool := out.(bool); isBool {
				if !b {
					t.Fatal("got false, wanted true")
				}
				return
			}
			got := out.(string)
			if got != tc.want {
				t.Errorf("got %s, wanted %s", got, tc.want)
			}
			if !json.Valid([]byte(got)) {
				t.Errorf("output %q is not valid JSON", got)
			}
		})
	}
}

// TestJSONEncodeAdversarialErrors checks that json.encode fails rather than producing invalid or
// ambiguous JSON.
func TestJSONEncodeAdversarialErrors(t *testing.T) {
	env, vars := adversarialEnv(t)
	for _, expr := range []string{
		// Invalid UTF-8 at the top level, nested, as a member name, and inside a proto.
		`json.encode(badStr)`,
		`json.encode([badStr])`,
		`json.encode({'a': [badStr]})`,
		`json.encode({badStr: 1})`,
		`json.encode(badKeyMap)`,
		`json.encode(TestAllTypes{single_string: badStr})`,
		// Keys which would produce duplicate member names.
		`json.encode({1: 'a', '1': 'b'})`,
		`json.encode({-1: 'a', '-1': 'b'})`,
		`json.encode({1u: 'a', '1': 'b'})`,
		`json.encode({false: 'a', 'false': 'b'})`,
		`json.encode({'x': {1: 'a', '1': 'b'}})`,
		// Values with no JSON form, at any depth.
		`json.encode([1, [2, [int]]])`,
		`json.encode({'a': {'b': type(1)}})`,
		`json.encode({1.5: 'a'})`,
	} {
		t.Run(expr, func(t *testing.T) {
			if out, err := evalAdversarial(t, env, vars, expr); err == nil {
				t.Errorf("got %v, wanted error", out)
			}
		})
	}
}

// TestJSONParseAdversarial checks how json.parse handles inputs which are close to valid JSON, or
// valid JSON which is easy to mishandle.
func TestJSONParseAdversarial(t *testing.T) {
	env, vars := adversarialEnv(t)
	for _, expr := range []string{
		// Only space, tab, line feed, and carriage return are JSON whitespace.
		`json.parse(' \t\n\r1 \t\n\r') == optional.of(1)`,
		`json.parse('\f1') == optional.none()`,
		`json.parse('1\f') == optional.none()`,
		`json.parse('\u00a01') == optional.none()`,
		`json.parse('\u00a0true') == optional.none()`,
		`json.parse('\u2003null') == optional.none()`,
		`json.parse('\u00a0"a"', string) == optional.none()`,
		`json.parse('\ftrue', bool) == optional.none()`,
		`json.parse('\fnull', null_type) == optional.none()`,
		`json.parse('\fnull', type(optional.none())) == optional.none()`,
		`json.parse('\f1', int) == optional.none()`,
		`json.parse('\ufeff1') == optional.none()`,
		// Comments, JavaScript literals, and malformed numbers.
		`json.parse('1 // c') == optional.none()`,
		`json.parse('/* c */ 1') == optional.none()`,
		`json.parse('NaN') == optional.none()`,
		`json.parse('-Infinity') == optional.none()`,
		`json.parse('undefined') == optional.none()`,
		`json.parse('--1') == optional.none()`,
		`json.parse('-01') == optional.none()`,
		`json.parse('1e+') == optional.none()`,
		`json.parse('1.e1') == optional.none()`,
		`json.parse('0x10') == optional.none()`,
		`json.parse('1E-0') == optional.of(1.0)`,
		`json.parse('1e-400') == optional.of(0.0)`,
		// Untyped numbers beyond the range of a double become +/-Infinity at any depth, as with
		// JavaScript's JSON.parse. Typed doubles follow protojson, which rejects them.
		`json.parse('1e400') == optional.of(double('Infinity'))`,
		`json.parse('-1e400') == optional.of(double('-Infinity'))`,
		`json.parse('[1e400, -1e400]') == optional.of([double('Infinity'), double('-Infinity')])`,
		`json.parse('{"a": {"b": 1e400}}').value().a.b == double('Infinity')`,
		`dyn(json.parse('[1e400]', type([1])).value()[0]) == double('Infinity')`,
		`json.parse('1e400', double) == optional.none()`,
		`json.parse('"1e400"', double) == optional.none()`,
		// Integers beyond int64 and uint64 lose precision as doubles when untyped, and are rejected
		// when typed.
		`json.parse('9223372036854775808') == optional.of(9223372036854775808.0)`,
		`json.parse('123456789012345678901234567890') == optional.of(1.2345678901234568e29)`,
		`json.parse('9223372036854775808', int) == optional.none()`,
		`json.parse('-9223372036854775809', int) == optional.none()`,
		`json.parse('"9223372036854775808"', int) == optional.none()`,
		`json.parse('18446744073709551616', uint) == optional.none()`,
		`json.parse('1e19', int) == optional.none()`,
		`json.parse('-1', uint) == optional.none()`,
		// Negative zero.
		`json.parse('-0') == optional.of(0)`,
		`string(json.parse('-0', double).value()) == '-0'`,
		`string(json.parse('-0.0').value()) == '-0'`,
		`json.parse('-0', uint) == optional.of(0u)`,
		// Quoted non-finite doubles are case and whitespace sensitive.
		`json.parse('"nan"', double) == optional.none()`,
		`json.parse('"-NaN"', double) == optional.none()`,
		`json.parse('"Infinity "', double) == optional.none()`,
		`json.parse('"+Infinity"', double) == optional.none()`,
		// String escapes: surrogate pairs, lone surrogates, NUL, and invalid escapes.
		`json.parse('"\\ud83d\\ude00"') == optional.of('\U0001F600')`,
		`json.parse('"\\u0000"') == optional.of('\x00')`,
		`json.parse('"\\/"') == optional.of('/')`,
		`json.parse('"\\ud800"') == optional.of('\ufffd')`,
		`json.parseStrict('"\\ud800"') == optional.none()`,
		`json.parseStrict('"\\udc00\\ud800"') == optional.none()`,
		`json.parse('"\\x41"') == optional.none()`,
		`json.parse('"\\u12"') == optional.none()`,
		`json.parse('"\\U0001F600"') == optional.none()`,
		`json.parse('"a\nb"') == optional.none()`,
		`json.parse("'a'") == optional.none()`,
		// Invalid UTF-8 inside a JSON document supplied as bytes.
		`json.parse(badBytes) == optional.none()`,
		`json.parse(badBytes, string) == optional.none()`,
		`json.parseStrict(badBytes) == optional.none()`,
		// Trailing data and structural errors.
		`json.parse('"a" "b"') == optional.none()`,
		`json.parse('"a", "b"', string) == optional.none()`,
		`json.parse('"a"x', string) == optional.none()`,
		`json.parse('1 2', int) == optional.none()`,
		`json.parse('[1] [2]') == optional.none()`,
		`json.parse('{"a":1}}') == optional.none()`,
		`json.parse('[1,,2]') == optional.none()`,
		`json.parse('[1,]') == optional.none()`,
		`json.parse('{"a":1,}') == optional.none()`,
		`json.parse('{a:1}') == optional.none()`,
		`json.parse('{1:1}') == optional.none()`,
		`json.parse('{"a"}') == optional.none()`,
		// Duplicate member names: the last wins unless strict.
		`json.parse('{"a":1,"a":2}') == optional.of({'a': 2})`,
		`json.parseStrict('{"a":1,"a":2}') == optional.none()`,
		`json.parseStrict('{"a":{"b":1,"b":2}}') == optional.none()`,
		`json.parseStrict('[{"a":1},{"a":1}]') != optional.none()`,
		// Typed scalars must be exactly one value of the right JSON type.
		`json.parse(' "a" ', string) == optional.of('a')`,
		`json.parse('null', string) == optional.none()`,
		`json.parse('"true"', bool) == optional.none()`,
		`json.parse('True', bool) == optional.none()`,
		`json.parse('"null"', null_type) == optional.none()`,
		`json.parse('"null"', type(optional.none())) == optional.of(optional.of('null'))`,
		`json.parse('nul', type(optional.none())) == optional.none()`,
		`json.parse('[null]', type(optional.none())) == optional.of(optional.of([null]))`,
		// Bytes use standard base64, with or without padding, and nothing else.
		`json.parse('"aGk"', bytes) == optional.of(b'hi')`,
		`json.parse('"aGk="', bytes) == optional.of(b'hi')`,
		`json.parse('"aGk=="', bytes) == optional.none()`,
		`json.parse('"aG k="', bytes) == optional.none()`,
		`json.parse('"-_8="', bytes) == optional.none()`,
		`json.parse('null', bytes) == optional.none()`,
		// Timestamps are RFC 3339 within years 0001-9999.
		`json.parse('"2023-01-01T00:00:00+05:30"', type(ts)) == optional.of(timestamp('2022-12-31T18:30:00Z'))`,
		`json.parse('"2023-01-01t00:00:00z"', type(ts)) == optional.none()`,
		`json.parse('"2023-12-31T23:59:60Z"', type(ts)) == optional.none()`,
		`json.parse('"10000-01-01T00:00:00Z"', type(ts)) == optional.none()`,
		`json.parse('"2023-02-30T00:00:00Z"', type(ts)) == optional.none()`,
		`json.parse('1672531200', type(ts)) == optional.none()`,
		// Durations require a unit and must fit in a duration.
		`json.parse('"-1.5s"', type(dur)) == optional.of(duration('-1.5s'))`,
		`json.parse('"1.5"', type(dur)) == optional.none()`,
		`json.parse('"10000000000h"', type(dur)) == optional.none()`,
		`json.parse('1.5', type(dur)) == optional.none()`,
		// Typed protos use protojson rules: int64 range, unknown fields, and duplicate fields under
		// different names.
		`json.parse('{"single_int64": "9223372036854775808"}', TestAllTypes) == optional.none()`,
		`json.parse('{"unknown": 1}', TestAllTypes) == optional.none()`,
		`json.parse('{"single_int32": 1, "singleInt32": 2}', TestAllTypes) == optional.none()`,
		`string(json.parse('{"single_double": "NaN"}', TestAllTypes).value().single_double) == 'NaN'`,
	} {
		t.Run(expr, func(t *testing.T) {
			out, err := evalAdversarial(t, env, vars, expr)
			if err != nil {
				t.Fatalf("eval failed: %v", err)
			}
			if out != true {
				t.Errorf("got %v, wanted true", out)
			}
		})
	}
}

// TestJSONAdversarialNesting checks that deeply nested input is handled without exhausting the
// stack: encoding/json limits nesting to 10000 levels, and json.parse reports deeper input as
// invalid rather than failing.
func TestJSONAdversarialNesting(t *testing.T) {
	env, vars := adversarialEnv(t)
	for _, tc := range []struct {
		depth int
		valid bool
	}{
		{depth: 1000, valid: true},
		{depth: 10001, valid: false},
	} {
		doc := strings.Repeat("[", tc.depth) + strings.Repeat("]", tc.depth)
		vars["text"] = doc
		out, err := evalAdversarial(t, env, vars, `json.parse(text)`)
		if err != nil {
			t.Fatalf("json.parse(depth %d) failed: %v", tc.depth, err)
		}
		if got := out != types.OptionalNone.Value(); got != tc.valid {
			t.Errorf("json.parse(depth %d) got %v, wanted valid=%v", tc.depth, out, tc.valid)
		}
		if !tc.valid {
			continue
		}
		enc, err := evalAdversarial(t, env, vars, `json.encode(json.parse(text).value())`)
		if err != nil {
			t.Fatalf("json.encode(depth %d) failed: %v", tc.depth, err)
		}
		if enc != doc {
			t.Errorf("json.encode(depth %d) did not round trip", tc.depth)
		}
	}
	// Deep objects round trip as well.
	doc := strings.Repeat(`{"a":`, 1000) + `1` + strings.Repeat(`}`, 1000)
	vars["text"] = doc
	enc, err := evalAdversarial(t, env, vars, `json.encode(json.parse(text).value())`)
	if err != nil || enc != doc {
		t.Errorf("json.encode(deep object) got %.40v..., %v, wanted round trip", enc, err)
	}
}

// TestJSONAdversarialRoundTrip checks that values at the edges of each type survive
// json.parse(json.encode(x), type(x)) unchanged, and always encode to valid JSON.
func TestJSONAdversarialRoundTrip(t *testing.T) {
	env, vars := adversarialEnv(t)
	for _, x := range []string{
		`''`,
		`'\x00\x1f\x7f\u2028\ufeff\U0001F600"\\</'`,
		`9007199254740991`,
		`9007199254740992`,
		`9223372036854775807`,
		`-9223372036854775808`,
		`0u`,
		`18446744073709551615u`,
		`5e-324`,
		`1.7976931348623157e308`,
		`-1.7976931348623157e308`,
		`0.1`,
		`1e21`,
		`double('Infinity')`,
		`double('-Infinity')`,
		`b''`,
		`b'\x00\xff\xfe\xfb'`,
		`timestamp('0001-01-01T00:00:00Z')`,
		`timestamp('9999-12-31T23:59:59.999999999Z')`,
		`duration('-1.5s')`,
		`duration('1ns')`,
		`duration('9223372036.854775807s')`,
		`duration('-9223372036.854775808s')`,
		`TestAllTypes{single_int64: -9223372036854775808, single_uint64: 18446744073709551615u, single_double: double('-Infinity')}`,
		`TestAllTypes{single_bytes: b'\xff', single_string: '\u2028'}`,
	} {
		t.Run(x, func(t *testing.T) {
			enc, err := evalAdversarial(t, env, vars, `json.encode(`+x+`)`)
			if err != nil {
				t.Fatalf("json.encode failed: %v", err)
			}
			if !json.Valid([]byte(enc.(string))) {
				t.Errorf("json.encode got invalid JSON %q", enc)
			}
			expr := `json.parse(json.encode(` + x + `), type(` + x + `)) == optional.of(` + x + `)`
			if out, err := evalAdversarial(t, env, vars, expr); err != nil || out != true {
				t.Errorf("round trip of %s via %s got %v, %v", x, enc, out, err)
			}
		})
	}
	// NaN never equals itself, so check its round trip by its string form.
	expr := `string(json.parse(json.encode(double('NaN')), double).value()) == 'NaN'`
	if out, err := evalAdversarial(t, env, vars, expr); err != nil || out != true {
		t.Errorf("NaN round trip got %v, %v", out, err)
	}
}
