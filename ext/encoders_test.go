// Copyright 2020 Google LLC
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
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/checker"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"

	"google.golang.org/protobuf/proto"

	proto2pb "cel.dev/cel-go/test/proto2pb"
	proto3pb "cel.dev/cel-go/test/proto3pb"
	descpb "google.golang.org/protobuf/types/descriptorpb"
	anypb "google.golang.org/protobuf/types/known/anypb"
	durationpb "google.golang.org/protobuf/types/known/durationpb"
	emptypb "google.golang.org/protobuf/types/known/emptypb"
	structpb "google.golang.org/protobuf/types/known/structpb"
	timestamppb "google.golang.org/protobuf/types/known/timestamppb"
	wrapperspb "google.golang.org/protobuf/types/known/wrapperspb"
)

func TestEncoders(t *testing.T) {
	var tests = []struct {
		expr      string
		err       string
		parseOnly bool
	}{
		// Base64 Positive & Edge Cases
		{expr: "base64.decode('aGVsbG8=') == b'hello'"},
		{expr: "base64.decode('aGVsbG8') == b'hello'"},
		{expr: "base64.decode('') == b''"},
		{expr: "base64.decode('AQIDBAU=') == b'\\x01\\x02\\x03\\x04\\x05'"},
		{expr: "base64.encode(b'hello') == 'aGVsbG8='"},
		{expr: "base64.encode(b'') == ''"},
		{expr: "base64.encode(b'\\x01\\x02\\x03\\x04\\x05') == 'AQIDBAU='"},
		// Base64 Overload Errors
		{
			expr:      "base64.decode(b'aGVsbG8=') == b'hello'",
			err:       "no such overload",
			parseOnly: true,
		},
		{
			expr:      "base64.encode('hello') == b'aGVsbG8='",
			err:       "no such overload",
			parseOnly: true,
		},
		{expr: "base64.decodeUrl('aGVsbG8=') == b'hello'"},
		{expr: "base64.decodeUrl('aGVsbG8') == b'hello'"},
		{expr: "base64.decodeUrl('____') == b'\\xff\\xff\\xff'"},
		{expr: "base64.decodeUrl('-_==') == b'\\xfb'"},
		{
			expr:      "base64.decodeUrl(b'aGVsbG8=') == b'hello'",
			err:       "no such overload",
			parseOnly: true,
		},
		{expr: "base64.encodeUrl(b'hello') == 'aGVsbG8='"},
		{expr: "base64.encodeUrl(b'\\xff\\xff\\xff') == '____'"},
		{
			expr:      "base64.encodeUrl('hello') == b'aGVsbG8='",
			err:       "no such overload",
			parseOnly: true,
		},
		// Differences between standard Base64 and Base64URL encoding and decoding
		{expr: "base64.encode(b'\\xff\\xff\\xff') == '////'"},
		{expr: "base64.encode(b'\\xff\\xff\\xff') != base64.encodeUrl(b'\\xff\\xff\\xff')"},
		{expr: "base64.encode(b'\\xfb') == '+w=='"},
		{expr: "base64.encodeUrl(b'\\xfb') == '-w=='"},
		{expr: "base64.encode(b'\\xfb') != base64.encodeUrl(b'\\xfb')"},
		{expr: "base64.encode(b'\\xfb\\xef\\xbe') == '++++'"},
		{expr: "base64.encodeUrl(b'\\xfb\\xef\\xbe') == '----'"},
		{expr: "base64.encode(b'\\xfb\\xef\\xbe') != base64.encodeUrl(b'\\xfb\\xef\\xbe')"},
		{expr: "base64.encode(b'\\xfb\\xff\\xfe') == '+//+'"},
		{expr: "base64.encodeUrl(b'\\xfb\\xff\\xfe') == '-__-'"},
		{expr: "base64.encode(b'\\xfb\\xff\\xfe') != base64.encodeUrl(b'\\xfb\\xff\\xfe')"},
		// Base64 decoding fails for characters unique to Base64URL (- and _)
		{
			expr: "base64.decode('____')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decode('----')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decode('-__-')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decode('-w==')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decode('-w')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decode(base64.encodeUrl(b'\\xff\\xff\\xff'))",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decode(base64.encodeUrl(b'\\xfb'))",
			err:  "illegal base64 data",
		},
		// Base64URL decoding fails for characters unique to standard Base64 (+ and /)
		{
			expr: "base64.decodeUrl('////')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decodeUrl('++++')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decodeUrl('+//+')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decodeUrl('+w==')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decodeUrl('+w')",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decodeUrl(base64.encode(b'\\xff\\xff\\xff'))",
			err:  "illegal base64 data",
		},
		{
			expr: "base64.decodeUrl(base64.encode(b'\\xfb'))",
			err:  "illegal base64 data",
		},
		// Respective decoders produce matching byte results for equivalent inputs
		{expr: "base64.decode('////') == b'\\xff\\xff\\xff'"},
		{expr: "base64.decode('+w==') == b'\\xfb'"},
		{expr: "base64.decode('+w') == b'\\xfb'"},
		{expr: "base64.decode('++++') == b'\\xfb\\xef\\xbe'"},
		{expr: "base64.decodeUrl('-w==') == b'\\xfb'"},
		{expr: "base64.decodeUrl('-w') == b'\\xfb'"},
		{expr: "base64.decodeUrl('----') == b'\\xfb\\xef\\xbe'"},
		{expr: "base64.decode('+//+') == b'\\xfb\\xff\\xfe'"},
		{expr: "base64.decodeUrl('-__-') == b'\\xfb\\xff\\xfe'"},
		{expr: "base64.decode('////') == base64.decodeUrl('____')"},
		{expr: "base64.decode('+w==') == base64.decodeUrl('-w==')"},
		{expr: "base64.decode('++++') == base64.decodeUrl('----')"},
		{expr: "base64.decode('+//+') == base64.decodeUrl('-__-')"},
		// JSON Encode Positive & Edge Cases
		{expr: "json.encode('hello') == '\"hello\"'"},
		{expr: "json.encode(123) == '123'"},
		{expr: "json.encode(-42) == '-42'"},
		{expr: "json.encode(0) == '0'"},
		{expr: "json.encode(true) == 'true'"},
		{expr: "json.encode(false) == 'false'"},
		{expr: "json.encode(null) == 'null'"},
		{expr: `json.encode(timestamp('2023-01-01T00:00:00+05:30')) == '"2022-12-31T18:30:00Z"'`},
		{expr: "json.encode([]) == '[]'"},
		{expr: "json.encode({}) == '{}'"},
		{expr: "json.parse(json.encode([1, 'two', true])) == optional.of([1, 'two', true])"},
		{expr: "json.parse(json.encode({'items': [1, 'two', false]})) == optional.of({'items': [1, 'two', false]})"},
		{expr: "json.parse(json.encode({'a': 1, 'b': 2})) == optional.of({'a': 1, 'b': 2})"},
		{expr: `json.parse(json.encode('hello\nworld\t"')) == optional.of("hello\nworld\t\"")`},
		// JSON Parse Dynamic Positive & Edge Cases
		{expr: `json.parse('"hello"') == optional.of('hello')`},
		{expr: `json.parse('123') == optional.of(123)`},
		{expr: `json.parse('-42') == optional.of(-42)`},
		{expr: `json.parse('0') == optional.of(0)`},
		{expr: `json.parse('123.5') == optional.of(123.5)`},
		{expr: `json.parse('-3.14') == optional.of(-3.14)`},
		{expr: `json.parse('1e2') == optional.of(100.0)`},
		{expr: `json.parse('1.25e2') == optional.of(125.0)`},
		{expr: `json.parse('true') == optional.of(true)`},
		{expr: `json.parse('false') == optional.of(false)`},
		{expr: `json.parse('null') == optional.of(null)`},
		{expr: `json.parse('[]') == optional.of([])`},
		{expr: `json.parse('{}') == optional.of({})`},
		{expr: `json.parse('[1, "two", true]') == optional.of([1, 'two', true])`},
		{expr: `json.parse('{"items":[1,"two",false]}') == optional.of({'items': [1, 'two', false]})`},
		{expr: `json.parse('{"a": [1, {"b": true}, "three"]}') == optional.of({'a': [1, {'b': true}, 'three']})`},
		{expr: `json.parse('"hello\\nworld\\t\\\""') == optional.of("hello\nworld\t\"")`},
		{expr: `json.parse('"\\u003chello\\u003e"') == optional.of('<hello>')`},
		{expr: `json.parse('"🚀"') == optional.of('🚀')`},
		{expr: `json.parse('  \n\t {"a": 1} \r\n ') == optional.of({'a': 1})`},
		{expr: `json.parse('  \t 42 \n ') == optional.of(42)`},
		{expr: `json.parse(json.encode({'a': 1, 'b': 2})) == optional.of({'a': 1, 'b': 2})`},
		// JSON Parse Typed Positive & Edge Cases
		{expr: `json.parse('123', int) == optional.of(123)`},
		{expr: `json.parse('-100', int) == optional.of(-100)`},
		{expr: `json.parse('0', int) == optional.of(0)`},
		{expr: `json.parse('9223372036854775807', int) == optional.of(9223372036854775807)`},
		{expr: `json.parse('-9223372036854775808', int) == optional.of(-9223372036854775808)`},
		{expr: `json.parse('123', uint) == optional.of(123u)`},
		{expr: `json.parse('0', uint) == optional.of(0u)`},
		{expr: `json.parse('18446744073709551615', uint) == optional.of(18446744073709551615u)`},
		{expr: `json.parse('1.5', double) == optional.of(1.5)`},
		{expr: `json.parse('-2.5', double) == optional.of(-2.5)`},
		{expr: `json.parse('42', double) == optional.of(42.0)`},
		{expr: `json.parse('true', bool) == optional.of(true)`},
		{expr: `json.parse('false', bool) == optional.of(false)`},
		{expr: `json.parse('"hello"', string) == optional.of('hello')`},
		{expr: `json.parse('""', string) == optional.of('')`},
		{expr: `json.parse('"aGVsbG8="', bytes) == optional.of(b'hello')`},
		{expr: `json.parse('"AQID"', bytes) == optional.of(b'\x01\x02\x03')`},
		{expr: `json.parse('""', bytes) == optional.of(b'')`},
		{expr: `json.parse('null', null_type) == optional.of(null)`},
		{expr: `json.parse('"2023-01-01T00:00:00Z"', type(timestamp('2023-01-01T00:00:00Z'))) == optional.of(timestamp('2023-01-01T00:00:00Z'))`},
		{expr: `json.parse('"5s"', type(duration('5s'))) == optional.of(duration('5s'))`},
		{expr: `json.parse('"1h30m"', type(duration('5s'))) == optional.of(duration('1h30m'))`},
		{expr: `json.parse('[1, 2, 3]', type([1])) == optional.of([1, 2, 3])`},
		{expr: `json.parse('[]', type([1])) == optional.of([])`},
		{expr: `json.parse('{"a": 1}', type({'': 1})) == optional.of({'a': 1})`},
		{expr: `json.parse('{}', type({'': 1})) == optional.of({})`},
		{expr: `json.parse('  \t 42 \n ', int) == optional.of(42)`},
		// JSON Parse Negative Cases (Malformed Syntax)
		{expr: `json.parse('invalid') == optional.none()`},
		{expr: `json.parse('') == optional.none()`},
		{expr: `json.parse('   ') == optional.none()`},
		{expr: `json.parse('{') == optional.none()`},
		{expr: `json.parse('[1, 2') == optional.none()`},
		{expr: `json.parse('"unterminated') == optional.none()`},
		{expr: `json.parse('{key: "value"}') == optional.none()`},
		{expr: `json.parse("'single_quote'") == optional.none()`},
		{expr: `json.parse('[1, 2,]') == optional.none()`},
		{expr: `json.parse('{"a": 1,}') == optional.none()`},
		{expr: `json.parse('123 abc') == optional.none()`},
		{expr: `json.parse('{"a": 1} {"b": 2}') == optional.none()`},
		{expr: `json.parse('true false') == optional.none()`},
		// Top-level scalars must follow RFC 8259 grammar, same as nested values.
		{expr: `json.parse('"a", "b"') == optional.none()`},
		{expr: `json.parse('"a", "b"', string) == optional.none()`},
		{expr: `json.parse('"a\tb"') == optional.none()`},
		{expr: `json.parse('0123') == optional.none()`},
		{expr: `json.parse('[0123]') == optional.none()`},
		{expr: `json.parse('0x1p4') == optional.none()`},
		{expr: `json.parse('1_0') == optional.none()`},
		{expr: `json.parse('+1') == optional.none()`},
		{expr: `json.parse('.5') == optional.none()`},
		{expr: `json.parse('1.') == optional.none()`},
		{expr: `json.parse('1e') == optional.none()`},
		{expr: `json.parse('-') == optional.none()`},
		{expr: `json.parse('Infinity') == optional.none()`},
		{expr: `json.parse('NaN') == optional.none()`},
		{expr: `json.parse('+1', int) == optional.none()`},
		{expr: `json.parse('0123', int) == optional.none()`},
		{expr: `json.parse('1_0', int) == optional.none()`},
		{expr: `json.parse('+1', uint) == optional.none()`},
		{expr: `json.parse('0123', uint) == optional.none()`},
		{expr: `json.parse('0x1p4', double) == optional.none()`},
		{expr: `json.parse('0123', double) == optional.none()`},
		{expr: `json.parse('1_0', double) == optional.none()`},
		{expr: `json.parse('+1.5', double) == optional.none()`},
		{expr: `json.parse('NaN', double) == optional.none()`},
		{expr: `json.parse('Inf', double) == optional.none()`},
		// Valid number forms parse.
		{expr: `json.parse('0') == optional.of(0)`},
		{expr: `json.parse('-0', int) == optional.of(0)`},
		{expr: `json.parse('0.5') == optional.of(0.5)`},
		{expr: `json.parse('-1.25e+2') == optional.of(-125.0)`},
		{expr: `json.parse('1E2', double) == optional.of(100.0)`},
		{expr: `json.parse(' 42 ', int) == optional.of(42)`},
		{expr: `json.parse('"a\\"b"') == optional.of('a"b')`},
		// Typed numbers follow the proto3 JSON mapping: quoted integers and NaN/Infinity strings.
		{expr: `json.parse('"9223372036854775807"', int) == optional.of(9223372036854775807)`},
		{expr: `json.parse('"-9223372036854775808"', int) == optional.of(-9223372036854775808)`},
		{expr: `json.parse('"18446744073709551615"', uint) == optional.of(18446744073709551615u)`},
		{expr: `json.parse('"9223372036854775808"', int) == optional.none()`},
		{expr: `json.parse('"0123"', int) == optional.none()`},
		{expr: `json.parse('" 1"', int) == optional.none()`},
		{expr: `json.parse('"abc"', int) == optional.none()`},
		{expr: `json.parse('"-1"', uint) == optional.none()`},
		{expr: `string(json.parse('"NaN"', double).value()) == 'NaN'`},
		{expr: `json.parse('"Infinity"', double) == optional.of(double('Infinity'))`},
		{expr: `json.parse('"-Infinity"', double) == optional.of(double('-Infinity'))`},
		{expr: `json.parse('"inf"', double) == optional.none()`},
		{expr: `json.parse('"NaN"') == optional.of('NaN')`},
		// json.encode / json.parse round trips
		{expr: `json.encode(double('NaN')) == '"NaN"'`},
		{expr: `json.encode(double('Infinity')) == '"Infinity"'`},
		{expr: `json.encode(double('-Infinity')) == '"-Infinity"'`},
		{expr: `json.encode([1.5, double('NaN')]) == '[1.5,"NaN"]'`},
		{expr: `json.encode({'a': double('-Infinity')}) == '{"a":"-Infinity"}'`},
		{expr: `string(json.parse(json.encode(double('NaN')), double).value()) == 'NaN'`},
		{expr: `json.parse(json.encode(double('-Infinity')), double) == optional.of(double('-Infinity'))`},
		{expr: `json.parse(json.encode(9223372036854775807), int) == optional.of(9223372036854775807)`},
		{expr: `json.parse(json.encode(-9223372036854775808), int) == optional.of(-9223372036854775808)`},
		{expr: `json.parse(json.encode(18446744073709551615u), uint) == optional.of(18446744073709551615u)`},
		{expr: `json.encode(optional.of(1)) == '1'`},
		{expr: `json.encode(optional.none()) == 'null'`},
		{expr: `json.encode([optional.of('a'), optional.none()]) == '["a",null]'`},
		{expr: `json.encode({9223372036854775807: 'a'}) == '{"9223372036854775807":"a"}'`},
		{expr: `json.encode({18446744073709551615u: 'a'}) == '{"18446744073709551615":"a"}'`},
		{expr: `json.encode({true: 1}) == '{"true":1}'`},
		// Strings are always escaped by encoding/json, so the output is valid JSON.
		{expr: `json.encode('\x7f') == '"\x7f"'`},
		{expr: `json.encode('a\u2028b') == '"a\\u2028b"'`},
		{expr: `json.encode('<a&b>') == '"\\u003ca\\u0026b\\u003e"'`},
		{expr: `json.parse(json.encode('\x7f\u00ad\U0001F600')) == optional.of('\x7f\u00ad\U0001F600')`},
		// Map member order is unspecified; duplicate member names are an error.
		{expr: `json.parse(json.encode({'b': 1, 'a': 2, 'c': {'z': 1, 'y': 2}})) == optional.of({'a': 2, 'b': 1, 'c': {'y': 2, 'z': 1}})`},
		{expr: `json.parse(json.encode({1: 'a', 2: 'b', 10: 'c'})) == optional.of({'1': 'a', '2': 'b', '10': 'c'})`},
		// Optional target types: null is optional.none(), any other value is optional.of(value).
		{expr: `json.parse('null', type(optional.none())) == optional.of(optional.none())`},
		{expr: `json.parse('1', type(optional.none())) == optional.of(optional.of(1))`},
		{expr: `json.parse('{"a": [1]}', type(optional.none())) == optional.of(optional.of({'a': [1]}))`},
		{expr: `json.parse('nope', type(optional.none())) == optional.none()`},
		{expr: `json.parse(json.encode(optional.of('x')), type(optional.none())) == optional.of(optional.of('x'))`},
		{expr: `json.parse(json.encode(optional.none()), type(optional.none())) == optional.of(optional.none())`},
		// JSON Parse Negative Cases (Type Mismatches)
		{expr: `json.parse('"not_an_int"', int) == optional.none()`},
		{expr: `json.parse('1.5', int) == optional.none()`},
		{expr: `json.parse('"123"', int) == optional.of(123)`},
		{expr: `json.parse('true', int) == optional.none()`},
		{expr: `json.parse('null', int) == optional.none()`},
		{expr: `json.parse('{"a": 1}', int) == optional.none()`},
		{expr: `json.parse('-1', uint) == optional.none()`},
		{expr: `json.parse('1.5', uint) == optional.none()`},
		{expr: `json.parse('"123"', uint) == optional.of(123u)`},
		{expr: `json.parse('null', uint) == optional.none()`},
		{expr: `json.parse('"1.5"', double) == optional.of(1.5)`},
		{expr: `json.parse('true', double) == optional.none()`},
		{expr: `json.parse('null', double) == optional.none()`},
		{expr: `json.parse('123', bool) == optional.none()`},
		{expr: `json.parse('"true"', bool) == optional.none()`},
		{expr: `json.parse('null', bool) == optional.none()`},
		{expr: `json.parse('123', string) == optional.none()`},
		{expr: `json.parse('true', string) == optional.none()`},
		{expr: `json.parse('null', string) == optional.none()`},
		{expr: `json.parse('123', bytes) == optional.none()`},
		{expr: `json.parse('"not valid base64 %%%"', bytes) == optional.none()`},
		{expr: `json.parse('123', null_type) == optional.none()`},
		{expr: `json.parse('"null"', null_type) == optional.none()`},
		{expr: `json.parse('123', type(timestamp('2023-01-01T00:00:00Z'))) == optional.none()`},
		{expr: `json.parse('"invalid-time"', type(timestamp('2023-01-01T00:00:00Z'))) == optional.none()`},
		{expr: `json.parse('123', type(duration('5s'))) == optional.none()`},
		{expr: `json.parse('"10x"', type(duration('5s'))) == optional.none()`},
		{expr: `json.parse('123', type([1])) == optional.none()`},
		{expr: `json.parse('{"a": 1}', type([1])) == optional.none()`},
		{expr: `json.parse('123', type({'': 1})) == optional.none()`},
		{expr: `json.parse('[1, 2]', type({'': 1})) == optional.none()`},
		// YAML Encode Positive & Edge Cases
		{expr: "yaml.encode('hello') == 'hello\\n'"},
		{expr: "yaml.encode(123) == '123\\n'"},
		{expr: "yaml.encode(-42) == '-42\\n'"},
		{expr: "yaml.encode(0) == '0\\n'"},
		{expr: "yaml.encode(true) == 'true\\n'"},
		{expr: "yaml.encode(false) == 'false\\n'"},
		{expr: "yaml.encode(null) == 'null\\n'"},
		{expr: "yaml.encode([]) == '[]\\n'"},
		{expr: "yaml.encode({}) == '{}\\n'"},
		{expr: "yaml.parse(yaml.encode([1, 'two', true])) == optional.of([1, 'two', true])"},
		{expr: "yaml.parse(yaml.encode({'items': [1, 'two', false]})) == optional.of({'items': [1, 'two', false]})"},
		{expr: "yaml.parse(yaml.encode({'a': 1, 'b': 2})) == optional.of({'a': 1, 'b': 2})"},
		{expr: `yaml.parse(yaml.encode('hello\nworld\t"')) == optional.of("hello\nworld\t\"")`},
		// YAML Parse Dynamic Positive & Edge Cases
		{expr: `yaml.parse('hello') == optional.of('hello')`},
		{expr: `yaml.parse('"hello"') == optional.of('hello')`},
		{expr: `yaml.parse('123') == optional.of(123)`},
		{expr: `yaml.parse('-42') == optional.of(-42)`},
		{expr: `yaml.parse('0') == optional.of(0)`},
		{expr: `yaml.parse('123.5') == optional.of(123.5)`},
		{expr: `yaml.parse('-3.14') == optional.of(-3.14)`},
		{expr: `yaml.parse('1e2') == optional.of(100.0)`},
		{expr: `yaml.parse('1.25e2') == optional.of(125.0)`},
		{expr: `yaml.parse('true') == optional.of(true)`},
		{expr: `yaml.parse('false') == optional.of(false)`},
		{expr: `yaml.parse('null') == optional.of(null)`},
		{expr: `yaml.parse('~') == optional.of(null)`},
		{expr: `yaml.parse('[]') == optional.of([])`},
		{expr: `yaml.parse('{}') == optional.of({})`},
		{expr: "yaml.parse('- 1\\n- two\\n- true') == optional.of([1, 'two', true])"},
		{expr: "yaml.parse('items:\\n  - 1\\n  - two\\n  - false') == optional.of({'items': [1, 'two', false]})"},
		{expr: "yaml.parse('a: 1\\nb: 2') == optional.of({'a': 1, 'b': 2})"},
		{expr: `yaml.parse('{"a": 1, "b": 2}') == optional.of({'a': 1, 'b': 2})`},
		{expr: "yaml.parse('  \\n a: 1 \\r\\n ') == optional.of({'a': 1})"},
		{expr: "yaml.parse('    42 \\n ') == optional.of(42)"},
		// YAML Parse Typed Positive & Edge Cases
		{expr: `yaml.parse('123', int) == optional.of(123)`},
		{expr: `yaml.parse('-100', int) == optional.of(-100)`},
		{expr: `yaml.parse('0', int) == optional.of(0)`},
		{expr: `yaml.parse('9223372036854775807', int) == optional.of(9223372036854775807)`},
		{expr: `yaml.parse('-9223372036854775808', int) == optional.of(-9223372036854775808)`},
		{expr: `yaml.parse('123', uint) == optional.of(123u)`},
		{expr: `yaml.parse('0', uint) == optional.of(0u)`},
		{expr: `yaml.parse('18446744073709551615', uint) == optional.of(18446744073709551615u)`},
		{expr: `yaml.parse('1.5', double) == optional.of(1.5)`},
		{expr: `yaml.parse('-2.5', double) == optional.of(-2.5)`},
		{expr: `yaml.parse('42', double) == optional.of(42.0)`},
		{expr: `yaml.parse('true', bool) == optional.of(true)`},
		{expr: `yaml.parse('false', bool) == optional.of(false)`},
		{expr: `yaml.parse('hello', string) == optional.of('hello')`},
		{expr: `yaml.parse('""', string) == optional.of('')`},
		{expr: `yaml.parse('"aGVsbG8="', bytes) == optional.of(b'hello')`},
		{expr: `yaml.parse('null', null_type) == optional.of(null)`},
		{expr: `yaml.parse('~', null_type) == optional.of(null)`},
		{expr: `yaml.parse('"2023-01-01T00:00:00Z"', type(timestamp('2023-01-01T00:00:00Z'))) == optional.of(timestamp('2023-01-01T00:00:00Z'))`},
		{expr: `yaml.parse('2023-01-01T00:00:00Z', type(timestamp('2023-01-01T00:00:00Z'))) == optional.of(timestamp('2023-01-01T00:00:00Z'))`},
		{expr: `yaml.parse('"5s"', type(duration('5s'))) == optional.of(duration('5s'))`},
		{expr: `yaml.parse('5s', type(duration('5s'))) == optional.of(duration('5s'))`},
		{expr: "yaml.parse('- 1\\n- 2\\n- 3', type([1])) == optional.of([1, 2, 3])"},
		{expr: "yaml.parse('a: 1\\nb: 2', type({'': 1})) == optional.of({'a': 1, 'b': 2})"},
		// YAML Parse Negative Cases
		{expr: `yaml.parse(': invalid') == optional.none()`},
		{expr: `yaml.parse('[1, 2') == optional.none()`},
		{expr: `yaml.parse('') == optional.none()`},
		{expr: `yaml.parse('   ') == optional.none()`},
		{expr: "yaml.parse('doc1\\n---\\ndoc2') == optional.none()"},
		{expr: `yaml.parse('"not_an_int"', int) == optional.none()`},
		{expr: `yaml.parse('1.5', int) == optional.none()`},
		{expr: `yaml.parse('"123"', int) == optional.of(123)`},
		{expr: `yaml.parse('true', int) == optional.none()`},
		{expr: `yaml.parse('null', int) == optional.none()`},
		{expr: "yaml.parse('a: 1', int) == optional.none()"},
		{expr: `yaml.parse('-1', uint) == optional.none()`},
		{expr: `yaml.parse('1.5', uint) == optional.none()`},
		{expr: `yaml.parse('null', uint) == optional.none()`},
		{expr: `yaml.parse('"1.5"', double) == optional.of(1.5)`},
		{expr: `yaml.parse('123', bool) == optional.none()`},
		{expr: `yaml.parse('null', bool) == optional.none()`},
		{expr: `yaml.parse('123', string) == optional.none()`},
		{expr: `yaml.parse('true', string) == optional.none()`},
		{expr: `yaml.parse('null', string) == optional.none()`},
		{expr: `yaml.parse('123', bytes) == optional.none()`},
		{expr: `yaml.parse('"not valid base64 %%%"', bytes) == optional.none()`},
		{expr: `yaml.parse('123', null_type) == optional.none()`},
		{expr: `yaml.parse('123', type([1])) == optional.none()`},
		{expr: "yaml.parse('a: 1', type([1])) == optional.none()"},
		{expr: `yaml.parse('123', type({'': 1})) == optional.none()`},
		{expr: "yaml.parse('- 1\\n- 2', type({'': 1})) == optional.none()"},
	}

	env, err := cel.NewEnv(cel.OptionalTypes(), Encoders())
	if err != nil {
		t.Fatalf("cel.NewEnv(Encoders()) failed: %v", err)
	}
	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("[%d]", i), func(t *testing.T) {
			var asts []*cel.Ast
			pAst, iss := env.Parse(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Parse(%v) failed: %v", tc.expr, iss.Err())
			}
			asts = append(asts, pAst)
			if !tc.parseOnly {
				cAst, iss := env.Check(pAst)
				if iss.Err() != nil {
					t.Fatalf("env.Check(%v) failed: %v", tc.expr, iss.Err())
				}
				asts = append(asts, cAst)
			}
			for _, ast := range asts {
				prg, err := env.Program(ast)
				if err != nil {
					t.Fatalf("env.Program(%s) failed: %v", tc.expr, err)
				}
				out, _, err := prg.Eval(cel.NoVars())
				if tc.err != "" {
					if err == nil {
						t.Fatalf("got %v, wanted error %s for expr: %s",
							out.Value(), tc.err, tc.expr)
					}
					if !strings.Contains(err.Error(), tc.err) {
						t.Errorf("got error %v, wanted error %s for expr: %s", err, tc.err, tc.expr)
					}
				} else if err != nil {
					t.Fatalf("prg.Eval() failed for expr %q: %v", tc.expr, err)
				} else if out.Value() != true {
					t.Errorf("got %v, wanted true for expr %q", out.Value(), tc.expr)
				}
			}
		})
	}
}

func TestEncodersVersion(t *testing.T) {
	// Each expression uses a function or overload introduced at the given library version.
	features := []struct {
		expr       string
		introduced uint32
	}{
		{expr: `base64.encode(b'hello')`, introduced: 0},
		{expr: `base64.decode('aGVsbG8=')`, introduced: 0},
		{expr: `json.encode('hello')`, introduced: 1},
		{expr: `base64.encodeUrl(b'hello')`, introduced: 2},
		{expr: `base64.decodeUrl('aGVsbG8=')`, introduced: 2},
		{expr: `json.parse('"hello"')`, introduced: 2},
		{expr: `json.parse('123', int)`, introduced: 2},
		{expr: `yaml.encode('hello')`, introduced: 2},
		{expr: `yaml.parse('hello')`, introduced: 2},
		{expr: `yaml.parse('123', int)`, introduced: 2},
		{expr: `json.parse(b'"hello"')`, introduced: 3},
		{expr: `json.parse(b'123', int)`, introduced: 3},
		{expr: `json.parseStrict('"hello"')`, introduced: 3},
		{expr: `json.parseStrict('123', int)`, introduced: 3},
		{expr: `yaml.parse(b'hello')`, introduced: 3},
		{expr: `yaml.parse(b'123', int)`, introduced: 3},
	}
	versions := []struct {
		name    string
		opts    []EncodersOption
		version uint32
	}{
		{name: "v0", opts: []EncodersOption{EncodersVersion(0)}, version: 0},
		{name: "v1", opts: []EncodersOption{EncodersVersion(1)}, version: 1},
		{name: "v2", opts: []EncodersOption{EncodersVersion(2)}, version: 2},
		{name: "v3", opts: []EncodersOption{EncodersVersion(3)}, version: 3},
		{name: "latest", version: math.MaxUint32},
	}
	for _, v := range versions {
		env, err := cel.NewEnv(cel.OptionalTypes(), Encoders(v.opts...))
		if err != nil {
			t.Fatalf("cel.NewEnv(Encoders(%s)) failed: %v", v.name, err)
		}
		for _, f := range features {
			t.Run(v.name+"/"+f.expr, func(t *testing.T) {
				_, iss := env.Compile(f.expr)
				if available := v.version >= f.introduced; available && iss.Err() != nil {
					t.Errorf("got %v, wanted no error", iss.Err())
				} else if !available && iss.Err() == nil {
					t.Errorf("got no error, wanted function introduced at version %d to be unavailable", f.introduced)
				}
			})
		}
	}
}

func TestEncodersYAMLWithoutOptionalTypes(t *testing.T) {
	env, err := cel.NewEnv(Encoders(EncodersVersion(2)))
	if err != nil {
		t.Fatalf("cel.NewEnv(Encoders(EncodersVersion(2))) failed: %v", err)
	}

	tests := []struct {
		name       string
		expr       string
		wantType   *cel.Type
		wantResult ref.Val
		wantErr    string
	}{
		{
			name:       "dynamic_parse",
			expr:       "yaml.parse('hello')",
			wantType:   cel.OptionalType(cel.DynType),
			wantResult: types.OptionalOf(types.String("hello")),
		},
		{
			name:       "typed_parse_int",
			expr:       "yaml.parse('123', int)",
			wantType:   cel.OptionalType(cel.IntType),
			wantResult: types.OptionalOf(types.Int(123)),
		},
		{
			name:       "typed_parse_bool",
			expr:       "yaml.parse('true', bool)",
			wantType:   cel.OptionalType(cel.BoolType),
			wantResult: types.OptionalOf(types.True),
		},
		{
			name:       "equality_between_parses",
			expr:       "yaml.parse('hello') == yaml.parse('hello')",
			wantType:   cel.BoolType,
			wantResult: types.True,
		},
		{
			name:       "inequality_between_parses",
			expr:       "yaml.parse('hello') == yaml.parse('world')",
			wantType:   cel.BoolType,
			wantResult: types.False,
		},
		{
			name:    "undeclared_optional_of",
			expr:    "yaml.parse('hello') == optional.of('hello')",
			wantErr: "undeclared reference to 'optional.of'",
		},
		{
			name:    "undeclared_optional_none",
			expr:    "yaml.parse(': invalid') == optional.none()",
			wantErr: "undeclared reference to 'optional.none'",
		},
		{
			name:    "unsupported_hasValue",
			expr:    "yaml.parse('hello').hasValue()",
			wantErr: "undeclared reference to 'hasValue'",
		},
		{
			name:    "unsupported_value",
			expr:    "yaml.parse('hello').value()",
			wantErr: "undeclared reference to 'value'",
		},
		{
			name:    "unsupported_orValue",
			expr:    "yaml.parse('hello').orValue('default')",
			wantErr: "undeclared reference to 'orValue'",
		},
		{
			name:    "unsupported_field_selection",
			expr:    "yaml.parse('123', int).field",
			wantErr: "does not support field selection",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if tc.wantErr != "" {
				if iss.Err() == nil {
					t.Fatalf("env.Compile(%q) succeeded, wanted error containing %q", tc.expr, tc.wantErr)
				}
				if !strings.Contains(iss.Err().Error(), tc.wantErr) {
					t.Errorf("env.Compile(%q) error = %v, wanted error containing %q", tc.expr, iss.Err(), tc.wantErr)
				}
				return
			}
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			if tc.wantType != nil && !ast.OutputType().IsExactType(tc.wantType) {
				t.Errorf("ast.OutputType() = %v, want %v", ast.OutputType(), tc.wantType)
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			val, _, err := prg.Eval(cel.NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if tc.wantResult != nil && val.Equal(tc.wantResult) != types.True {
				t.Errorf("got %v, want %v", val, tc.wantResult)
			}
		})
	}
}

func testEncodersCostsEnv(t *testing.T, version int, opts ...cel.EnvOption) *cel.Env {
	t.Helper()
	baseOpts := []cel.EnvOption{
		cel.OptionalTypes(),
		Encoders(EncodersVersion(uint32(version))),
		cel.EnableMacroCallTracking(),
	}
	env, err := cel.NewEnv(append(baseOpts, opts...)...)
	if err != nil {
		t.Fatalf("cel.NewEnv(Encoders()) failed: %v", err)
	}
	return env
}

func TestEncodersCosts(t *testing.T) {
	tests := []struct {
		name          string
		expr          string
		vars          []cel.EnvOption
		in            map[string]any
		hints         map[string]uint64
		estimatedCost cost.CostEstimate
		// estimatedCostV0 is the estimate under cost.ModelVersion0, set only where the revision moved it.
		estimatedCostV0 *cost.CostEstimate
		actualCost      uint64
		// actualCostV0 is the tracked cost under cost.ModelVersion0, set only where the revision moved it.
		actualCostV0 *uint64
		version      int
	}{
		{
			name: "encode_bytes_v0",
			expr: "base64.encode(x) == 'aGVsbG8='",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.BytesType),
			},
			in: map[string]any{
				"x": []byte("hello"),
			},
			hints: map[string]uint64{
				"x": 100,
			},
			// Max: x lookup (1) + encode (1) + == (1) = 3. The Min drops the
			// comparison traversal, which is zero when both operands are empty.
			estimatedCost: cost.FixedCostEstimate(3),
			actualCost:    3,
			version:       0,
		},
		{
			name: "encode_bytes_v1",
			expr: "base64.encode(x) == 'aGVsbG8='",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.BytesType),
			},
			in: map[string]any{
				"x": []byte("hello"),
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost: cost.RangedCostEstimate(3, 13),
			actualCost:    4, // x lookup (1) + encode (ceil(5 * 0.1) + 1 = 2) + == (1) = 4
			version:       1,
		},
		{
			name: "decode_string_v0",
			expr: "base64.decode(x) == b'hello'",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.StringType),
			},
			in: map[string]any{
				"x": "aGVsbG8=",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost: cost.FixedCostEstimate(3),
			actualCost:    3,
			version:       0,
		},
		{
			name: "decode_string_v1",
			expr: "base64.decode(x) == b'hello'",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.StringType),
			},
			in: map[string]any{
				"x": "aGVsbG8=",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost: cost.RangedCostEstimate(3, 13),
			actualCost:    4, // x lookup (1) + decode (ceil(8 * 0.1) + 1 = 2) + == (1) = 4
			version:       1,
		},
		{
			name:          "encode_bytes_v1_literal",
			expr:          "base64.encode(b'hello') == 'aGVsbG8='",
			estimatedCost: cost.FixedCostEstimate(3),
			actualCost:    3,
			version:       1,
		},
		{
			name:          "decode_string_v1_literal",
			expr:          "base64.decode('aGVsbG8=') == b'hello'",
			estimatedCost: cost.FixedCostEstimate(3),
			actualCost:    3,
			version:       1,
		},
		{
			name:            "encode_empty_bytes_v1_literal",
			expr:            "base64.encode(b'') == ''",
			estimatedCost:   cost.FixedCostEstimate(2),
			estimatedCostV0: costV0(1, 1),
			actualCost:      2,
			actualCostV0:    actualV0(1),
			version:         1,
		},
		{
			name:            "decode_empty_string_v1_literal",
			expr:            "base64.decode('') == b''",
			estimatedCost:   cost.FixedCostEstimate(2),
			estimatedCostV0: costV0(1, 1),
			actualCost:      2,
			actualCostV0:    actualV0(1),
			version:         1,
		},
		{
			name:          "encode_non_utf8_bytes_v1_literal",
			expr:          "base64.encode(b'\xff\xfe\xfd') != '////'",
			estimatedCost: cost.FixedCostEstimate(3),
			actualCost:    3,
			version:       1,
		},
		{
			name: "json_encode_dyn",
			expr: "json.encode(x) == '\"hello\"'",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.DynType),
			},
			in: map[string]any{
				"x": "hello",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost:   cost.RangedCostEstimate(3, math.MaxUint64),
			estimatedCostV0: costV0(2, math.MaxUint64),
			actualCost:      math.MaxUint64,
			version:         1,
		},
		{
			name: "encode_url_bytes_v2",
			expr: "base64.encodeUrl(x) == '____'",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.BytesType),
			},
			in: map[string]any{
				"x": []byte("\xff\xff\xff"),
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost: cost.RangedCostEstimate(3, 13),
			actualCost:    4,
			version:       2,
		},
		{
			name: "decode_url_string_v2",
			expr: "base64.decodeUrl(x) == b'hello'",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.StringType),
			},
			in: map[string]any{
				"x": "aGVsbG8=",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost: cost.RangedCostEstimate(3, 13),
			actualCost:    4,
			version:       2,
		},
		{
			name: "json_parse_string",
			expr: "json.parse(x) == optional.of('hello')",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.StringType),
			},
			in: map[string]any{
				"x": "\"hello\"",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost:   cost.RangedCostEstimate(4, math.MaxUint64),
			estimatedCostV0: costV0(3, math.MaxUint64),
			actualCost:      math.MaxUint64,
			version:         2,
		},
		{
			// json.parse deliberately charges the maximum cost, so actualCost here is the real
			// expected value rather than a placeholder. See trackJSONParse.
			name: "json_parse_string_type",
			expr: "json.parse(x, string) == optional.of('hello')",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.StringType),
			},
			in: map[string]any{
				"x": "\"hello\"",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost:   cost.RangedCostEstimate(5, math.MaxUint64),
			estimatedCostV0: costV0(4, math.MaxUint64),
			actualCost:      math.MaxUint64,
			version:         2,
		},
		{
			name: "yaml_encode_dyn",
			expr: "yaml.encode(x) == 'hello\\n'",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.DynType),
			},
			in: map[string]any{
				"x": "hello",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost:   cost.RangedCostEstimate(3, math.MaxUint64),
			estimatedCostV0: costV0(2, math.MaxUint64),
			actualCost:      math.MaxUint64,
			version:         2,
		},
		{
			name: "yaml_parse_string",
			expr: "yaml.parse(x) == optional.of('hello')",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.StringType),
			},
			in: map[string]any{
				"x": "hello",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost:   cost.RangedCostEstimate(4, math.MaxUint64),
			estimatedCostV0: costV0(3, math.MaxUint64),
			actualCost:      math.MaxUint64,
			version:         2,
		},
		{
			name: "yaml_parse_string_type",
			expr: "yaml.parse(x, string) == optional.of('hello')",
			vars: []cel.EnvOption{
				cel.Variable("x", cel.StringType),
			},
			in: map[string]any{
				"x": "hello",
			},
			hints: map[string]uint64{
				"x": 100,
			},
			estimatedCost:   cost.RangedCostEstimate(5, math.MaxUint64),
			estimatedCostV0: costV0(4, math.MaxUint64),
			actualCost:      math.MaxUint64,
			version:         2,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := testEncodersCostsEnv(t, tc.version, tc.vars...)
			var asts []*cel.Ast
			pAst, iss := env.Parse(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Parse(%v) failed: %v", tc.expr, iss.Err())
			}
			asts = append(asts, pAst)
			cAst, iss := env.Check(pAst)
			if iss.Err() != nil {
				t.Fatalf("env.Check(%v) failed: %v", tc.expr, iss.Err())
			}
			testCheckCost(t, env, cAst, tc.hints, tc.estimatedCost, tc.estimatedCostV0)
			asts = append(asts, cAst)
			for _, ast := range asts {
				testEvalWithCost(t, env, ast, tc.in, tc.actualCost, ledgerV0(tc.actualCostV0)...)
			}
		})
	}
}

func TestDecodeNonBase64Error(t *testing.T) {
	env := testEncodersCostsEnv(t, 1)
	pAst, iss := env.Parse("base64.decode('abc-') == b''")
	if iss.Err() != nil {
		t.Fatalf("env.Parse() failed: %v", iss.Err())
	}
	cAst, iss := env.Check(pAst)
	if iss.Err() != nil {
		t.Fatalf("env.Check() failed: %v", iss.Err())
	}
	testCheckCost(t, env, cAst, nil, cost.FixedCostEstimate(3), costV0(2, 2))
	prgOpts := []cel.ProgramOption{}
	if cAst.IsChecked() {
		prgOpts = append(prgOpts, cel.CostTracking(nil))
	}
	prg, err := env.Program(cAst, prgOpts...)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	_, _, err = prg.Eval(cel.NoVars())
	if err == nil {
		t.Fatal("expected eval error for non-base64 string decoding, got nil")
	}
}

func TestDecodeNonBase64UrlError(t *testing.T) {
	env := testEncodersCostsEnv(t, 2)
	pAst, iss := env.Parse("base64.decodeUrl('abc!') == b''")
	if iss.Err() != nil {
		t.Fatalf("env.Parse() failed: %v", iss.Err())
	}
	cAst, iss := env.Check(pAst)
	if iss.Err() != nil {
		t.Fatalf("env.Check() failed: %v", iss.Err())
	}
	testCheckCost(t, env, cAst, nil, cost.FixedCostEstimate(3), costV0(2, 2))
	prgOpts := []cel.ProgramOption{}
	if cAst.IsChecked() {
		prgOpts = append(prgOpts, cel.CostTracking(nil))
	}
	prg, err := env.Program(cAst, prgOpts...)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	_, _, err = prg.Eval(cel.NoVars())
	if err == nil {
		t.Fatal("expected eval error for non-base64url string decoding, got nil")
	}
}

func TestJSONEncodeCostUnbounded(t *testing.T) {
	env, err := cel.NewEnv(Encoders(EncodersVersion(1)))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("json.encode('hello')")
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}

	// 1. Check Cost Estimate is unbounded: Max is MaxUint64
	est, err := env.EstimateCost(ast, testCostHintEstimator{})
	if err != nil {
		t.Fatalf("env.EstimateCost() failed: %v", err)
	}
	wantEst := cost.RangedCostEstimate(1, math.MaxUint64)
	if est != wantEst {
		t.Errorf("env.EstimateCost() got %v, wanted %v", est, wantEst)
	}

	// 2. Check Actual Cost is math.MaxUint64
	prg, err := env.Program(ast, cel.CostTracking(nil))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	_, det, err := prg.Eval(cel.NoVars())
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if det.ActualCost() == nil {
		t.Fatal("det.ActualCost() got nil, wanted a value")
	}
	if *det.ActualCost() != math.MaxUint64 {
		t.Errorf("det.ActualCost() got %d, wanted %d", *det.ActualCost(), uint64(math.MaxUint64))
	}
	checkCostGoldenV0Estimate(t, env, ast, testCostHintEstimator{})
	checkCostGoldenV0Actual(t, env, ast, nil)
}

func TestJSONParseCostUnbounded(t *testing.T) {
	env, err := cel.NewEnv(cel.OptionalTypes(), Encoders(EncodersVersion(2)))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("json.parse('\"hello\"')")
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}

	// 1. Check Cost Estimate is unbounded: Max is MaxUint64
	est, err := env.EstimateCost(ast, testCostHintEstimator{})
	if err != nil {
		t.Fatalf("env.EstimateCost() failed: %v", err)
	}
	wantEst := cost.RangedCostEstimate(1, math.MaxUint64)
	if est != wantEst {
		t.Errorf("env.EstimateCost() got %v, wanted %v", est, wantEst)
	}

	// 2. Check Actual Cost is math.MaxUint64
	prg, err := env.Program(ast, cel.CostTracking(nil))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	_, det, err := prg.Eval(cel.NoVars())
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if det.ActualCost() == nil {
		t.Fatal("det.ActualCost() got nil, wanted a value")
	}
	if *det.ActualCost() != math.MaxUint64 {
		t.Errorf("det.ActualCost() got %d, wanted %d", *det.ActualCost(), uint64(math.MaxUint64))
	}
}

func TestYAMLEncodeCostUnbounded(t *testing.T) {
	env, err := cel.NewEnv(cel.OptionalTypes(), Encoders(EncodersVersion(2)))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("yaml.encode('hello')")
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}

	// 1. Check Cost Estimate is unbounded: Max is MaxUint64
	est, err := env.EstimateCost(ast, testCostHintEstimator{})
	if err != nil {
		t.Fatalf("env.EstimateCost() failed: %v", err)
	}
	wantEst := checker.CostEstimate{Min: 1, Max: math.MaxUint64}
	if est != wantEst {
		t.Errorf("env.EstimateCost() got %v, wanted %v", est, wantEst)
	}

	// 2. Check Actual Cost is math.MaxUint64
	prg, err := env.Program(ast, cel.CostTracking(nil))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	_, det, err := prg.Eval(cel.NoVars())
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if det.ActualCost() == nil {
		t.Fatal("det.ActualCost() got nil, wanted a value")
	}
	if *det.ActualCost() != math.MaxUint64 {
		t.Errorf("det.ActualCost() got %d, wanted %d", *det.ActualCost(), uint64(math.MaxUint64))
	}
}

func TestYAMLParseCostUnbounded(t *testing.T) {
	env, err := cel.NewEnv(cel.OptionalTypes(), Encoders(EncodersVersion(2)))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("yaml.parse('hello')")
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}

	// 1. Check Cost Estimate is unbounded: Max is MaxUint64
	est, err := env.EstimateCost(ast, testCostHintEstimator{})
	if err != nil {
		t.Fatalf("env.EstimateCost() failed: %v", err)
	}
	wantEst := checker.CostEstimate{Min: 1, Max: math.MaxUint64}
	if est != wantEst {
		t.Errorf("env.EstimateCost() got %v, wanted %v", est, wantEst)
	}

	// 2. Check Actual Cost is math.MaxUint64
	prg, err := env.Program(ast, cel.CostTracking(nil))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	_, det, err := prg.Eval(cel.NoVars())
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if det.ActualCost() == nil {
		t.Fatal("det.ActualCost() got nil, wanted a value")
	}
	if *det.ActualCost() != math.MaxUint64 {
		t.Errorf("det.ActualCost() got %d, wanted %d", *det.ActualCost(), uint64(math.MaxUint64))
	}
}

func TestYAMLParseLimits(t *testing.T) {
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Variable("largeYaml", cel.StringType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("yaml.parse(largeYaml)")
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	largeStr := strings.Repeat("a", maxYAMLSize+1)
	_, _, err = prg.Eval(map[string]any{
		"largeYaml": largeStr,
	})
	if err == nil {
		t.Fatal("expected size limit error, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds maximum allowed limit") {
		t.Errorf("expected exceeds limit error, got: %v", err)
	}
}

type testNativeUser struct {
	Username string `json:"user_name" cel:"username"`
	Age      int    `json:"age,omitempty" cel:"age"`
	Secret   string `json:"-" cel:"secret"`
}

func TestYAMLParseNativeTypes(t *testing.T) {
	nativeType, err := types.NewNativeType(reflect.TypeFor[testNativeUser](), types.ParseStructTag("cel"))
	if err != nil {
		t.Fatalf("types.NewNativeType failed: %v", err)
	}
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Types(nativeType),
		cel.Variable("userYaml", cel.StringType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv failed: %v", err)
	}
	tests := []struct {
		expr string
		vars map[string]any
	}{
		{
			expr: "yaml.parse(userYaml, ext.testNativeUser).value().username == 'Alice' && yaml.parse(userYaml, ext.testNativeUser).value().age == 25",
			vars: map[string]any{
				"userYaml": "user_name: Alice\nage: 25\nsecret: supersecret",
			},
		},
		{
			expr: "yaml.parse(userYaml, ext.testNativeUser).value().secret == ''",
			vars: map[string]any{
				"userYaml": "user_name: Alice\nage: 25\nsecret: supersecret",
			},
		},
		{
			expr: "yaml.parse(yaml.encode(yaml.parse(userYaml, ext.testNativeUser).value()), ext.testNativeUser).value().username == 'Alice' && yaml.parse(yaml.encode(yaml.parse(userYaml, ext.testNativeUser).value()), ext.testNativeUser).value().age == 25",
			vars: map[string]any{
				"userYaml": "user_name: Alice\nage: 25\nsecret: supersecret",
			},
		},
		{
			expr: "yaml.encode(yaml.parse(userYaml, ext.testNativeUser).value()) == 'user_name: Alice\\n'",
			vars: map[string]any{
				"userYaml": "user_name: Alice",
			},
		},
	}
	for i, tc := range tests {
		t.Run(fmt.Sprintf("[%d]", i), func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(tc.vars)
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out.Value() != true {
				t.Errorf("got %v, wanted true for expr: %s", out.Value(), tc.expr)
			}
		})
	}
}

func TestJSONParseNativeTypes(t *testing.T) {
	nativeType, err := types.NewNativeType(reflect.TypeFor[testNativeUser](), types.ParseStructTag("cel"))
	if err != nil {
		t.Fatalf("types.NewNativeType failed: %v", err)
	}
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Types(nativeType),
		cel.Variable("userJson", cel.StringType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv failed: %v", err)
	}
	tests := []struct {
		expr string
		vars map[string]any
	}{
		{
			expr: "json.parse(userJson, ext.testNativeUser).value().username == 'Alice' && json.parse(userJson, ext.testNativeUser).value().age == 25",
			vars: map[string]any{
				"userJson": `{"user_name":"Alice","age":25,"secret":"supersecret"}`,
			},
		},
		{
			expr: "json.parse(userJson, ext.testNativeUser).value().secret == ''",
			vars: map[string]any{
				"userJson": `{"user_name":"Alice","age":25,"secret":"supersecret"}`,
			},
		},
		{
			expr: "json.parse(json.encode(json.parse(userJson, ext.testNativeUser).value()), ext.testNativeUser).value().username == 'Alice' && json.parse(json.encode(json.parse(userJson, ext.testNativeUser).value()), ext.testNativeUser).value().age == 25",
			vars: map[string]any{
				"userJson": `{"user_name":"Alice","age":25,"secret":"supersecret"}`,
			},
		},
		{
			expr: "json.encode(json.parse(userJson, ext.testNativeUser).value()) == '{\"user_name\":\"Alice\"}'",
			vars: map[string]any{
				"userJson": `{"user_name":"Alice"}`,
			},
		},
	}
	for i, tc := range tests {
		t.Run(fmt.Sprintf("[%d]", i), func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(tc.vars)
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out.Value() != true {
				t.Errorf("got %v, wanted true for expr: %s", out.Value(), tc.expr)
			}
		})
	}
}

func TestJSONParseLimits(t *testing.T) {
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Variable("largeJson", cel.StringType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("json.parse(largeJson)")
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	largeStr := `"` + strings.Repeat("a", maxJSONSize) + `"`
	_, _, err = prg.Eval(map[string]any{
		"largeJson": largeStr,
	})
	if err == nil {
		t.Fatal("expected size limit error, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds maximum allowed limit") {
		t.Errorf("expected exceeds limit error, got: %v", err)
	}
}

func TestJSONParseProtobufTypes(t *testing.T) {
	envProto3, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Container("google.expr.proto3.test"),
		cel.Types(
			&structpb.Struct{},
			&structpb.ListValue{},
			&proto3pb.TestAllTypes{},
		),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv failed: %v", err)
	}

	proto3Tests := []string{
		`json.parse('{"k": "v"}', type(google.protobuf.Struct{})).hasValue()`,
		`json.parse('{"hello": "world"}', type(google.protobuf.Struct{})).value().hello == 'world'`,
		`json.parse('[1, "two"]', type(google.protobuf.ListValue{})).value()[0] == 1`,
		`json.parse('[1, "two"]', type(google.protobuf.ListValue{})).value()[1] == 'two'`,
		`json.parse('invalid', type(google.protobuf.Struct{})) == optional.none()`,
		`json.parse('{"single_int32": 42, "single_string": "cel"}', TestAllTypes).value().single_int32 == 42`,
		`json.parse('{"single_int32": 42, "single_string": "cel"}', TestAllTypes).value().single_string == 'cel'`,
		`json.parse('{"single_int32": 42, "single_string": "cel"}', TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
		`json.parse('{"single_int32": 42, "single_string": "cel", "single_bool": false, "single_int64": 0}', TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
		`json.parse('{"single_int32": 42, "single_string": "cel", "single_bool": false, "single_int64": 0}', TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel', single_bool: false, single_int64: 0}`,
		`json.parse('invalid', TestAllTypes) == optional.none()`,
		`json.parse(json.encode(TestAllTypes{single_int32: 42, single_string: 'cel'}), TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
	}
	for i, expr := range proto3Tests {
		t.Run(fmt.Sprintf("proto3[%d]", i), func(t *testing.T) {
			ast, iss := envProto3.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			prg, err := envProto3.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(cel.NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out.Value() != true {
				t.Errorf("got %v, wanted true for expr: %s", out.Value(), expr)
			}
		})
	}

	envProto2, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Container("google.expr.proto2.test"),
		cel.Types(
			&proto2pb.TestAllTypes{},
		),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv failed: %v", err)
	}

	proto2Tests := []string{
		`json.parse('{"single_int32": 42, "single_string": "cel"}', TestAllTypes).value().single_int32 == 42`,
		`json.parse('{"single_int32": 42, "single_string": "cel"}', TestAllTypes).value().single_string == 'cel'`,
		`json.parse('{"single_int32": 42, "single_string": "cel"}', TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
		`json.parse('{"single_int32": 42, "single_string": "cel", "single_bool": false, "single_int64": 0}', TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel', single_bool: false, single_int64: 0}`,
		`json.parse('invalid', TestAllTypes) == optional.none()`,
		`json.parse(json.encode(TestAllTypes{single_int32: 42, single_string: 'cel'}), TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
	}
	for i, expr := range proto2Tests {
		t.Run(fmt.Sprintf("proto2[%d]", i), func(t *testing.T) {
			ast, iss := envProto2.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			prg, err := envProto2.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(cel.NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out.Value() != true {
				t.Errorf("got %v, wanted true for expr: %s", out.Value(), expr)
			}
		})
	}
}

func TestYAMLParseProtobufTypes(t *testing.T) {
	envProto3, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Container("google.expr.proto3.test"),
		cel.Types(
			&structpb.Struct{},
			&structpb.ListValue{},
			&proto3pb.TestAllTypes{},
		),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv failed: %v", err)
	}

	proto3Tests := []string{
		`yaml.parse('k: v', type(google.protobuf.Struct{})).hasValue()`,
		`yaml.parse('hello: world', type(google.protobuf.Struct{})).value().hello == 'world'`,
		`yaml.parse('- 1\n- two', type(google.protobuf.ListValue{})).value()[0] == 1`,
		`yaml.parse('- 1\n- two', type(google.protobuf.ListValue{})).value()[1] == 'two'`,
		`yaml.parse('invalid: :', type(google.protobuf.Struct{})) == optional.none()`,
		`yaml.parse('single_int32: 42\nsingle_string: cel', TestAllTypes).value().single_int32 == 42`,
		`yaml.parse('single_int32: 42\nsingle_string: cel', TestAllTypes).value().single_string == 'cel'`,
		`yaml.parse('single_int32: 42\nsingle_string: cel', TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
		`yaml.parse('invalid: :', TestAllTypes) == optional.none()`,
		`yaml.parse(yaml.encode(TestAllTypes{single_int32: 42, single_string: 'cel'}), TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
	}
	for i, expr := range proto3Tests {
		t.Run(fmt.Sprintf("proto3[%d]", i), func(t *testing.T) {
			ast, iss := envProto3.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			prg, err := envProto3.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(cel.NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out.Value() != true {
				t.Errorf("got %v, wanted true for expr: %s", out.Value(), expr)
			}
		})
	}

	envProto2, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Container("google.expr.proto2.test"),
		cel.Types(
			&proto2pb.TestAllTypes{},
		),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv failed: %v", err)
	}

	proto2Tests := []string{
		`yaml.parse('single_int32: 42\nsingle_string: cel', TestAllTypes).value().single_int32 == 42`,
		`yaml.parse('single_int32: 42\nsingle_string: cel', TestAllTypes).value().single_string == 'cel'`,
		`yaml.parse('single_int32: 42\nsingle_string: cel', TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
		`yaml.parse('invalid: :', TestAllTypes) == optional.none()`,
		`yaml.parse(yaml.encode(TestAllTypes{single_int32: 42, single_string: 'cel'}), TestAllTypes).value() == TestAllTypes{single_int32: 42, single_string: 'cel'}`,
	}
	for i, expr := range proto2Tests {
		t.Run(fmt.Sprintf("proto2[%d]", i), func(t *testing.T) {
			ast, iss := envProto2.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			prg, err := envProto2.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(cel.NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out.Value() != true {
				t.Errorf("got %v, wanted true for expr: %s", out.Value(), expr)
			}
		})
	}
}

func TestEncodersRoundtrip(t *testing.T) {
	nativeType, err := types.NewNativeType(reflect.TypeFor[testNativeUser](), types.ParseStructTag("cel"))
	if err != nil {
		t.Fatalf("types.NewNativeType failed: %v", err)
	}
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Container("google.expr.proto3.test"),
		cel.Types(
			nativeType,
			&proto3pb.TestAllTypes{},
		),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv failed: %v", err)
	}

	tests := []struct {
		name string
		expr string
	}{
		{name: "string_simple", expr: `json.parse(json.encode('hello world')) == optional.of('hello world')`},
		{name: "string_escapes", expr: `json.parse(json.encode("hello\n\t\"\\world")) == optional.of("hello\n\t\"\\world")`},
		{name: "string_unicode", expr: `json.parse(json.encode('<hello>&"world"')) == optional.of('<hello>&"world"')`},
		{name: "string_emoji", expr: `json.parse(json.encode('🎉 🚀 CEL')) == optional.of('🎉 🚀 CEL')`},
		{name: "string_empty", expr: `json.parse(json.encode('')) == optional.of('')`},
		{name: "int_zero", expr: `json.parse(json.encode(0)) == optional.of(0)`},
		{name: "int_pos", expr: `json.parse(json.encode(42)) == optional.of(42)`},
		{name: "int_neg", expr: `json.parse(json.encode(-42)) == optional.of(-42)`},
		{name: "int_safe_max", expr: `json.parse(json.encode(9007199254740991)) == optional.of(9007199254740991)`},
		{name: "int_safe_min", expr: `json.parse(json.encode(-9007199254740991)) == optional.of(-9007199254740991)`},
		{name: "int_64bit_overflow", expr: `json.encode(9223372036854775807) == '"9223372036854775807"' && int(json.parse(json.encode(9223372036854775807)).value()) == 9223372036854775807`},
		{name: "uint_zero", expr: `json.parse(json.encode(0u), uint) == optional.of(0u)`},
		{name: "uint_val", expr: `json.parse(json.encode(42u), uint) == optional.of(42u)`},
		{name: "uint_safe_max", expr: `json.parse(json.encode(9007199254740991u), uint) == optional.of(9007199254740991u)`},
		{name: "uint_64bit_overflow", expr: `json.encode(18446744073709551615u) == '"18446744073709551615"' && uint(json.parse(json.encode(18446744073709551615u)).value()) == 18446744073709551615u`},
		{name: "double_zero", expr: `json.parse(json.encode(0.0), double) == optional.of(0.0)`},
		{name: "double_pos", expr: `json.parse(json.encode(1.5), double) == optional.of(1.5)`},
		{name: "double_neg", expr: `json.parse(json.encode(-3.14), double) == optional.of(-3.14)`},
		{name: "bool_true", expr: `json.parse(json.encode(true)) == optional.of(true)`},
		{name: "bool_false", expr: `json.parse(json.encode(false)) == optional.of(false)`},
		{name: "null_val", expr: `json.parse(json.encode(null)) == optional.of(null)`},
		{name: "bytes_empty", expr: `json.parse(json.encode(b''), bytes) == optional.of(b'')`},
		{name: "bytes_val", expr: `json.parse(json.encode(b'hello'), bytes) == optional.of(b'hello')`},
		{name: "bytes_binary", expr: `json.parse(json.encode(b'\x00\x01\x02\xff'), bytes) == optional.of(b'\x00\x01\x02\xff')`},
		{name: "timestamp_val", expr: `json.parse(json.encode(timestamp('2023-01-01T00:00:00Z')), type(timestamp('2023-01-01T00:00:00Z'))) == optional.of(timestamp('2023-01-01T00:00:00Z'))`},
		{name: "duration_val", expr: `json.parse(json.encode(duration('5s')), type(duration('5s'))) == optional.of(duration('5s'))`},
		{name: "list_empty", expr: `json.parse(json.encode([])) == optional.of([])`},
		{name: "list_primitives", expr: `json.parse(json.encode([1, 2, 3])) == optional.of([1, 2, 3])`},
		{name: "list_heterogeneous", expr: `json.parse(json.encode([1, 'two', true, null])) == optional.of([1, 'two', true, null])`},
		{name: "list_nested", expr: `json.parse(json.encode([[1, 2], [3, 4]])) == optional.of([[1, 2], [3, 4]])`},
		{name: "map_empty", expr: `json.parse(json.encode({})) == optional.of({})`},
		{name: "map_simple", expr: `json.parse(json.encode({'a': 1, 'b': 2})) == optional.of({'a': 1, 'b': 2})`},
		{name: "map_nested", expr: `json.parse(json.encode({'items': [1, {'nested': true}], 'count': 42})) == optional.of({'items': [1, {'nested': true}], 'count': 42})`},
		{name: "base64_roundtrip_empty", expr: `base64.decode(base64.encode(b'')) == b''`},
		{name: "base64_roundtrip_simple", expr: `base64.decode(base64.encode(b'hello world')) == b'hello world'`},
		{name: "proto_roundtrip", expr: `json.parse(json.encode(TestAllTypes{single_int32: 42, single_string: 'cel'}), TestAllTypes).value().single_int32 == 42`},
		{name: "proto_enum_roundtrip", expr: `json.parse(json.encode(TestAllTypes{single_nested_enum: TestAllTypes.NestedEnum.BAR}), TestAllTypes).value().single_nested_enum == TestAllTypes.NestedEnum.BAR`},
		{name: "proto_nested_roundtrip", expr: `json.parse(json.encode(TestAllTypes{single_nested_message: TestAllTypes.NestedMessage{bb: 100}}), TestAllTypes).value().single_nested_message.bb == 100`},
		{name: "proto_repeated_roundtrip", expr: `json.parse(json.encode(TestAllTypes{repeated_int32: [1, 2, 3]}), TestAllTypes).value().repeated_int32 == [1, 2, 3]`},
		{name: "proto_map_roundtrip", expr: `json.parse(json.encode(TestAllTypes{map_string_string: {'k': 'v'}}), TestAllTypes).value().map_string_string['k'] == 'v'`},
		{name: "proto_structpb_roundtrip", expr: `json.parse(json.encode(TestAllTypes{single_struct: {'hello': 'world'}}), TestAllTypes).value().single_struct['hello'] == 'world'`},
		{name: "yaml_string_simple", expr: `yaml.parse(yaml.encode('hello world')) == optional.of('hello world')`},
		{name: "yaml_string_escapes", expr: `yaml.parse(yaml.encode("hello\n\t\"\\world")) == optional.of("hello\n\t\"\\world")`},
		{name: "yaml_int_pos", expr: `yaml.parse(yaml.encode(42)) == optional.of(42)`},
		{name: "yaml_int_neg", expr: `yaml.parse(yaml.encode(-42)) == optional.of(-42)`},
		{name: "yaml_double_pos", expr: `yaml.parse(yaml.encode(1.5), double) == optional.of(1.5)`},
		{name: "yaml_bool_true", expr: `yaml.parse(yaml.encode(true)) == optional.of(true)`},
		{name: "yaml_null_val", expr: `yaml.parse(yaml.encode(null)) == optional.of(null)`},
		{name: "yaml_bytes_val", expr: `yaml.parse(yaml.encode(b'hello'), bytes) == optional.of(b'hello')`},
		{name: "yaml_timestamp_val", expr: `yaml.parse(yaml.encode(timestamp('2023-01-01T00:00:00Z')), type(timestamp('2023-01-01T00:00:00Z'))) == optional.of(timestamp('2023-01-01T00:00:00Z'))`},
		{name: "yaml_duration_val", expr: `yaml.parse(yaml.encode(duration('5s')), type(duration('5s'))) == optional.of(duration('5s'))`},
		{name: "yaml_list_primitives", expr: `yaml.parse(yaml.encode([1, 2, 3])) == optional.of([1, 2, 3])`},
		{name: "yaml_map_nested", expr: `yaml.parse(yaml.encode({'items': [1, {'nested': true}], 'count': 42})) == optional.of({'items': [1, {'nested': true}], 'count': 42})`},
		{name: "yaml_proto_roundtrip", expr: `yaml.parse(yaml.encode(TestAllTypes{single_int32: 42, single_string: 'cel'}), TestAllTypes).value().single_int32 == 42`},
		{name: "yaml_native_roundtrip", expr: `yaml.parse(yaml.encode(ext.testNativeUser{username: 'Alice', age: 25}), ext.testNativeUser).value().username == 'Alice'`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(cel.NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out.Value() != true {
				t.Errorf("got %v, wanted true for expr: %s", out.Value(), tc.expr)
			}
		})
	}
}

func BenchmarkJSONEncode(b *testing.B) {
	nativeType, _ := types.NewNativeType(reflect.TypeFor[testNativeUser](), types.ParseStructTag("cel"))
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Types(
			nativeType,
			&proto3pb.TestAllTypes{},
			types.NewObjectType("google.expr.proto3.test.TestAllTypes"),
		),
	)
	if err != nil {
		b.Fatalf("cel.NewEnv failed: %v", err)
	}

	cases := []struct {
		name string
		expr string
	}{
		{name: "ScalarInt", expr: "json.encode(42)"},
		{name: "ScalarString", expr: "json.encode('hello world')"},
		{name: "ListSmall", expr: "json.encode([1, 'two', true, null])"},
		{name: "MapSmall", expr: "json.encode({'a': 1, 'b': 'two', 'c': true})"},
		{name: "MapNested", expr: "json.encode({'items': [1, {'nested': true}], 'count': 42})"},
		{name: "ProtoMessage", expr: "json.encode(google.expr.proto3.test.TestAllTypes{single_int32: 42, single_string: 'cel'})"},
		{name: "NativeStruct", expr: "json.encode(ext.testNativeUser{username: 'Alice', age: 25})"},
	}

	for _, c := range cases {
		ast, iss := env.Compile(c.expr)
		if iss.Err() != nil {
			b.Fatalf("env.Compile(%q) failed: %v", c.expr, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			b.Fatalf("env.Program() failed: %v", err)
		}
		b.Run(c.name, func(b *testing.B) {
			b.ResetTimer()
			b.ReportAllocs()
			for b.Loop() {
				_, _, err := prg.Eval(cel.NoVars())
				if err != nil {
					b.Fatalf("prg.Eval() failed: %v", err)
				}
			}
		})
	}
}

func BenchmarkJSONParse(b *testing.B) {
	nativeType, _ := types.NewNativeType(reflect.TypeFor[testNativeUser](), types.ParseStructTag("cel"))
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Types(
			nativeType,
			&proto3pb.TestAllTypes{},
			types.NewObjectType("google.expr.proto3.test.TestAllTypes"),
		),
	)
	if err != nil {
		b.Fatalf("cel.NewEnv failed: %v", err)
	}

	cases := []struct {
		name string
		expr string
	}{
		{name: "DynamicScalar", expr: "json.parse('42')"},
		{name: "DynamicString", expr: "json.parse('\"hello world\"')"},
		{name: "DynamicMap", expr: "json.parse('{\"a\": 1, \"b\": \"two\", \"c\": true}')"},
		{name: "DynamicNested", expr: "json.parse('{\"items\": [1, {\"nested\": true}], \"count\": 42}')"},
		{name: "TypedInt", expr: "json.parse('42', int)"},
		{name: "TypedString", expr: "json.parse('\"hello world\"', string)"},
		{name: "TypedList", expr: "json.parse('[1, 2, 3, 4, 5]', type([1]))"},
		{name: "TypedMap", expr: "json.parse('{\"a\": 1, \"b\": 2}', type({'': 1}))"},
		{name: "TypedProto", expr: "json.parse('{\"single_int32\": 42, \"single_string\": \"cel\"}', google.expr.proto3.test.TestAllTypes)"},
		{name: "TypedNativeStruct", expr: "json.parse('{\"user_name\": \"Alice\", \"age\": 25}', ext.testNativeUser)"},
	}

	for _, c := range cases {
		ast, iss := env.Compile(c.expr)
		if iss.Err() != nil {
			b.Fatalf("env.Compile(%q) failed: %v", c.expr, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			b.Fatalf("env.Program() failed: %v", err)
		}
		b.Run(c.name, func(b *testing.B) {
			b.ResetTimer()
			b.ReportAllocs()
			for b.Loop() {
				_, _, err := prg.Eval(cel.NoVars())
				if err != nil {
					b.Fatalf("prg.Eval() failed: %v", err)
				}
			}
		})
	}
}

func BenchmarkBase64(b *testing.B) {
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
	)
	if err != nil {
		b.Fatalf("cel.NewEnv failed: %v", err)
	}

	cases := []struct {
		name string
		expr string
	}{
		{name: "EncodeShort", expr: "base64.encode(b'hello world')"},
		{name: "EncodeBinary", expr: "base64.encode(b'\\x00\\x01\\x02\\x03\\x04\\x05\\x06\\x07\\x08\\x09')"},
		{name: "DecodeShort", expr: "base64.decode('aGVsbG8gd29ybGQ=')"},
		{name: "DecodeBinary", expr: "base64.decode('AAECAwQFBgcICQ==')"},
	}

	for _, c := range cases {
		ast, iss := env.Compile(c.expr)
		if iss.Err() != nil {
			b.Fatalf("env.Compile(%q) failed: %v", c.expr, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			b.Fatalf("env.Program() failed: %v", err)
		}
		b.Run(c.name, func(b *testing.B) {
			b.ResetTimer()
			b.ReportAllocs()
			for b.Loop() {
				_, _, err := prg.Eval(cel.NoVars())
				if err != nil {
					b.Fatalf("prg.Eval() failed: %v", err)
				}
			}
		})
	}
}

func TestEncodersStringConformance(t *testing.T) {
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv failed: %v", err)
	}

	tests := []struct {
		name string
		expr string
	}{
		// Valid escapes in json.parse
		{name: "escaped_quote", expr: `json.parse('"hello \\"world\\""') == optional.of('hello "world"')`},
		{name: "escaped_backslash", expr: `json.parse('"hello\\\\world"') == optional.of('hello\\world')`},
		{name: "escaped_slash", expr: `json.parse('"hello\\/world"') == optional.of('hello/world')`},
		{name: "escaped_backspace", expr: `json.parse('"hello\\bworld"') == optional.of("hello\bworld")`},
		{name: "escaped_formfeed", expr: `json.parse('"hello\\fworld"') == optional.of("hello\fworld")`},
		{name: "escaped_newline", expr: `json.parse('"hello\\nworld"') == optional.of("hello\nworld")`},
		{name: "escaped_carriage_return", expr: `json.parse('"hello\\rworld"') == optional.of("hello\rworld")`},
		{name: "escaped_tab", expr: `json.parse('"hello\\tworld"') == optional.of("hello\tworld")`},
		{name: "escaped_unicode_ascii", expr: `json.parse('"\\u0041\\u0042\\u0043"') == optional.of('ABC')`},
		{name: "escaped_unicode_cjk", expr: `json.parse('"\\u4e16\\u754c"') == optional.of('世界')`},
		{name: "escaped_unicode_surrogates", expr: `json.parse('"\\ud83d\\ude80"') == optional.of('🚀')`},
		{name: "escaped_null_byte", expr: `json.parse('"hello\\u0000world"') == optional.of("hello\x00world")`},
		// Typed string variants
		{name: "typed_escaped_quote", expr: `json.parse('"hello \\"world\\""', string) == optional.of('hello "world"')`},
		{name: "typed_escaped_unicode", expr: `json.parse('"\\u4e16\\u754c"', string) == optional.of('世界')`},
		{name: "typed_escaped_surrogates", expr: `json.parse('"\\ud83d\\ude80"', string) == optional.of('🚀')`},
		// Roundtrip with json.encode
		{name: "encode_quotes", expr: `json.parse(json.encode('"hello"')) == optional.of('"hello"')`},
		{name: "encode_backslashes", expr: `json.parse(json.encode('a\\b\\c')) == optional.of('a\\b\\c')`},
		{name: "encode_newlines_tabs", expr: `json.parse(json.encode("line1\nline2\ttab")) == optional.of("line1\nline2\ttab")`},
		{name: "encode_unicode_cjk", expr: `json.parse(json.encode('你好世界')) == optional.of('你好世界')`},
		{name: "encode_unicode_emojis", expr: `json.parse(json.encode('👋 🌍 🚀')) == optional.of('👋 🌍 🚀')`},
		// Negative / Malformed string parsing
		{name: "invalid_hex_escape", expr: `json.parse('"\\x41"') == optional.none()`},
		{name: "invalid_alert_escape", expr: `json.parse('"\\a"') == optional.none()`},
		{name: "invalid_vertical_tab", expr: `json.parse('"\\v"') == optional.none()`},
		{name: "incomplete_unicode_escape", expr: `json.parse('"\\u123"') == optional.none()`},
		{name: "unclosed_string", expr: `json.parse('"unclosed') == optional.none()`},
		{name: "trailing_data", expr: `json.parse('"valid" trailing') == optional.none()`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(cel.NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out.Value() != true {
				t.Errorf("got %v, wanted true for expr: %s", out.Value(), tc.expr)
			}
		})
	}
}

func TestPublicAPI(t *testing.T) {
	// Base64 Encode & Decode
	encodedB64 := Base64Encode([]byte("hello world"))
	if encodedB64 != "aGVsbG8gd29ybGQ=" {
		t.Errorf("got %q, wanted %q", encodedB64, "aGVsbG8gd29ybGQ=")
	}
	decodedB64, err := Base64Decode(encodedB64)
	if err != nil || string(decodedB64) != "hello world" {
		t.Errorf("Base64Decode failed: %v, got %q", err, string(decodedB64))
	}

	// JSON Encode
	intVal := types.Int(42)
	encodedInt, err := JSONEncode(intVal)
	if err != nil || encodedInt != "42" {
		t.Errorf("JSONEncode(42) failed: %v, got %q", err, encodedInt)
	}

	mapVal := types.DefaultTypeAdapter.NativeToValue(map[string]any{"hello": "world"})
	encodedMap, err := JSONEncode(mapVal)
	if err != nil || encodedMap != `{"hello":"world"}` {
		t.Errorf("JSONEncode(map) failed: %v, got %q", err, encodedMap)
	}

	// JSON Parse Dynamic
	decodedVal, err := JSONParse(nil, `{"a": 1, "b": "two"}`)
	if err != nil {
		t.Fatalf("JSONParse failed: %v", err)
	}
	if mapper, ok := decodedVal.(traits.Mapper); !ok || mapper.Size().(types.Int) != 2 {
		t.Errorf("unexpected decodedVal: %v", decodedVal)
	}

	// JSON Parse Typed
	typedVal, err := JSONParseWithType(nil, nil, `[1, 2, 3]`, types.NewListType(types.IntType))
	if err != nil {
		t.Fatalf("JSONParseWithType failed: %v", err)
	}
	if lister, ok := typedVal.(traits.Lister); !ok || lister.Size().(types.Int) != 3 {
		t.Errorf("unexpected typedVal: %v", typedVal)
	}

	// JSON Parse with Proto
	reg, err := types.NewRegistry(&proto3pb.TestAllTypes{})
	if err != nil {
		t.Fatalf("types.NewRegistry failed: %v", err)
	}
	protoVal, err := JSONParseWithType(nil, reg, `{"single_int32": 42}`, types.NewObjectType("google.expr.proto3.test.TestAllTypes"))
	if err != nil {
		t.Fatalf("JSONParseWithType proto failed: %v", err)
	}
	if fieldVal := protoVal.(traits.Indexer).Get(types.String("single_int32")); fieldVal != types.Int(42) {
		t.Errorf("got %v, wanted 42", fieldVal)
	}
	pbMsgAny, err := protoVal.ConvertToNative(reflect.TypeFor[*proto3pb.TestAllTypes]())
	if err != nil {
		t.Fatalf("ConvertToNative failed: %v", err)
	}
	if pbMsg, ok := pbMsgAny.(*proto3pb.TestAllTypes); !ok || pbMsg.GetSingleInt32() != 42 {
		t.Errorf("unexpected pbMsg: %v", pbMsgAny)
	}

	// Max size error checks
	hugeStr := strings.Repeat("x", maxJSONSize+1)
	if _, err := JSONParse(nil, hugeStr); err == nil {
		t.Errorf("expected error on huge string in JSONParse, got nil")
	}
	if _, err := JSONParseWithType(nil, nil, hugeStr, types.IntType); err == nil {
		t.Errorf("expected error on huge string in JSONParseWithType, got nil")
	}

	// Double NaN and Inf use the proto3 JSON string encoding
	for _, tc := range []struct {
		in   float64
		want string
	}{
		{in: math.NaN(), want: `"NaN"`},
		{in: math.Inf(1), want: `"Infinity"`},
		{in: math.Inf(-1), want: `"-Infinity"`},
	} {
		if enc, err := JSONEncode(types.Double(tc.in)); err != nil || enc != tc.want {
			t.Errorf("JSONEncode(%v) got %q, %v, wanted %q", tc.in, enc, err, tc.want)
		}
	}

	// Map with non-string keys
	intKeyMapVal := types.DefaultTypeAdapter.NativeToValue(map[int]string{1: "one"})
	if enc, err := JSONEncode(intKeyMapVal); err != nil || enc != `{"1":"one"}` {
		t.Errorf("JSONEncode int key map failed: %v, got %q", err, enc)
	}

	// Base64 invalid decode
	if _, err := Base64Decode("!!!"); err == nil {
		t.Errorf("expected Base64Decode error on invalid input, got nil")
	}

	// Unmarshal native struct errors
	if _, ok := jsonUnmarshalNativeMode("{}", reflect.TypeFor[int](), false); ok {
		t.Errorf("expected jsonUnmarshalNative to fail on non-struct int type")
	}
	if _, ok := jsonUnmarshalNativeMode("invalid", reflect.TypeFor[testNativeUser](), false); ok {
		t.Errorf("expected jsonUnmarshalNative to fail on invalid JSON")
	}
}

func TestEncodersTypedCollections(t *testing.T) {
	reg, err := types.NewRegistry(&proto3pb.TestAllTypes{})
	if err != nil {
		t.Fatalf("types.NewRegistry() failed: %v", err)
	}
	listOf := types.NewListType
	mapOf := func(v *types.Type) *types.Type { return types.NewMapType(types.StringType, v) }
	msgType := types.NewObjectType("google.expr.proto3.test.TestAllTypes")
	tests := []struct {
		name string
		in   string
		t    *types.Type
		// want is compared to the result with CEL equality, or nil if parsing must fail.
		want any
		// goType, when set, is the Go type which the result's Value() must have, as callers of
		// JSONParseWithType may type-assert on it.
		goType reflect.Type
	}{
		// Typed lists of scalars produce typed Go slices.
		{name: "list(uint)", in: `[1, 2]`, t: listOf(types.UintType), want: []uint64{1, 2}, goType: reflect.TypeFor[[]uint64]()},
		{name: "list(double)", in: `[1.5, 2.5]`, t: listOf(types.DoubleType), want: []float64{1.5, 2.5}, goType: reflect.TypeFor[[]float64]()},
		{name: "list(bool)", in: `[true, false]`, t: listOf(types.BoolType), want: []bool{true, false}, goType: reflect.TypeFor[[]bool]()},
		{name: "list(string)", in: `["a", "b"]`, t: listOf(types.StringType), want: []string{"a", "b"}, goType: reflect.TypeFor[[]string]()},
		{name: "list(dyn)", in: `[1, "two"]`, t: listOf(types.DynType), want: []any{1, "two"}, goType: reflect.TypeFor[[]any]()},
		{name: "list(uint) string element", in: `["bad"]`, t: listOf(types.UintType)},
		{name: "list(double) string element", in: `["bad"]`, t: listOf(types.DoubleType)},
		{name: "list(bool) string element", in: `["bad"]`, t: listOf(types.BoolType)},
		{name: "list(int) string element", in: `["bad"]`, t: listOf(types.IntType)},
		{name: "list(dyn) invalid JSON", in: `invalid`, t: listOf(types.DynType)},

		// Typed maps of scalars produce typed Go maps.
		{name: "map(string, uint)", in: `{"a": 1, "b": 2}`, t: mapOf(types.UintType), want: map[string]uint64{"a": 1, "b": 2}, goType: reflect.TypeFor[map[string]uint64]()},
		{name: "map(string, double)", in: `{"a": 1.5}`, t: mapOf(types.DoubleType), want: map[string]float64{"a": 1.5}, goType: reflect.TypeFor[map[string]float64]()},
		{name: "map(string, bool)", in: `{"a": true}`, t: mapOf(types.BoolType), want: map[string]bool{"a": true}, goType: reflect.TypeFor[map[string]bool]()},
		{name: "map(string, string)", in: `{"a": "b"}`, t: mapOf(types.StringType), want: map[string]string{"a": "b"}, goType: reflect.TypeFor[map[string]string]()},
		{name: "map(string, dyn)", in: `{"a": 1}`, t: mapOf(types.DynType), want: map[string]any{"a": 1}, goType: reflect.TypeFor[map[string]any]()},
		{name: "map(string, uint) string value", in: `{"a": "bad"}`, t: mapOf(types.UintType)},
		{name: "map(string, double) string value", in: `{"a": "bad"}`, t: mapOf(types.DoubleType)},
		{name: "map(string, bool) string value", in: `{"a": "bad"}`, t: mapOf(types.BoolType)},
		{name: "map(string, int) string value", in: `{"a": "bad"}`, t: mapOf(types.IntType)},
		{name: "map(string, dyn) invalid JSON", in: `invalid`, t: mapOf(types.DynType)},

		// Typed scalar elements follow the same proto3 JSON rules as top-level values: quoted
		// 64-bit integers and non-finite doubles are accepted, and null is rejected rather than
		// becoming a zero value.
		{name: "list(int) quoted element", in: `[1, "9223372036854775807"]`, t: listOf(types.IntType), want: []int64{1, math.MaxInt64}, goType: reflect.TypeFor[[]int64]()},
		{name: "map(string, uint) quoted value", in: `{"a": "18446744073709551615"}`, t: mapOf(types.UintType), want: map[string]uint64{"a": math.MaxUint64}},
		{name: "list(double) infinity", in: `["-Infinity", 1.5]`, t: listOf(types.DoubleType), want: []float64{math.Inf(-1), 1.5}},
		{name: "list(string) null element", in: `["a", null]`, t: listOf(types.StringType)},
		{name: "list(bool) null element", in: `[true, null]`, t: listOf(types.BoolType)},
		{name: "list(int) null element", in: `[1, null]`, t: listOf(types.IntType)},
		{name: "map(string, string) null value", in: `{"a": null}`, t: mapOf(types.StringType)},
		{name: "map(string, bool) null value", in: `{"a": null}`, t: mapOf(types.BoolType)},

		// Dynamic elements keep integer precision beyond the float64 exact range.
		{name: "list(dyn) precision", in: `[9007199254740993]`, t: listOf(types.DynType), want: []int64{9007199254740993}},
		{name: "map(string, dyn) precision", in: `{"a": 9007199254740993}`, t: mapOf(types.DynType), want: map[string]int64{"a": 9007199254740993}},

		// Proto elements are parsed with protojson.
		{name: "list(proto)", in: `[{"single_int32": 42}]`, t: listOf(msgType), want: []any{&proto3pb.TestAllTypes{SingleInt32: 42}}},
		{name: "list(proto) bad field", in: `[{"single_int32": "bad"}]`, t: listOf(msgType)},
		{name: "list(proto) invalid JSON", in: `invalid`, t: listOf(msgType)},
		{name: "map(string, proto)", in: `{"a": {"single_int32": 42}}`, t: mapOf(msgType), want: map[string]any{"a": &proto3pb.TestAllTypes{SingleInt32: 42}}},
		{name: "map(string, proto) bad field", in: `{"a": {"single_int32": "bad"}}`, t: mapOf(msgType)},
		{name: "map(string, proto) invalid JSON", in: `invalid`, t: mapOf(msgType)},

		// JSON well-known types.
		{name: "Value", in: `"hello"`, t: types.NewObjectType("google.protobuf.Value"), want: "hello"},
		{name: "Value null", in: `null`, t: types.NewObjectType("google.protobuf.Value"), want: types.NullValue},
		{name: "Struct", in: `{"k": "v"}`, t: types.NewObjectType("google.protobuf.Struct"), want: map[string]any{"k": "v"}},
		{name: "ListValue", in: `[1, 2]`, t: types.NewObjectType("google.protobuf.ListValue"), want: []any{1.0, 2.0}},
		{name: "Value malformed", in: `{"bad":}`, t: types.NewObjectType("google.protobuf.Value")},
		{name: "Struct malformed", in: `{"bad":}`, t: types.NewObjectType("google.protobuf.Struct")},
		{name: "ListValue malformed", in: `{"bad":}`, t: types.NewObjectType("google.protobuf.ListValue")},
		{name: "Struct null rejected", in: `null`, t: types.NewObjectType("google.protobuf.Struct")},
		{name: "ListValue null rejected", in: `null`, t: types.NewObjectType("google.protobuf.ListValue")},

		// Other protobuf well-known types via NewObjectType (CEL-mapped types) and NewTypeValue
		// (raw protobuf type names routed through jsonParseStructNativeMode).
		{name: "Duration", in: `"1.5s"`, t: types.NewObjectType("google.protobuf.Duration"), want: 1500 * time.Millisecond},
		{name: "Duration null rejected", in: `null`, t: types.NewObjectType("google.protobuf.Duration")},
		{name: "Duration malformed", in: `"bad"`, t: types.NewObjectType("google.protobuf.Duration")},
		{name: "Duration raw WKT", in: `"1.5s"`, t: types.NewTypeValue("google.protobuf.Duration"), want: 1500 * time.Millisecond},
		{name: "Duration raw WKT null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.Duration")},
		{name: "Timestamp", in: `"2023-01-01T00:00:00.5Z"`, t: types.NewObjectType("google.protobuf.Timestamp"), want: time.Date(2023, 1, 1, 0, 0, 0, 500000000, time.UTC)},
		{name: "Timestamp null rejected", in: `null`, t: types.NewObjectType("google.protobuf.Timestamp")},
		{name: "Timestamp malformed", in: `"bad"`, t: types.NewObjectType("google.protobuf.Timestamp")},
		{name: "Timestamp raw WKT", in: `"2023-01-01T00:00:00.5Z"`, t: types.NewTypeValue("google.protobuf.Timestamp"), want: time.Date(2023, 1, 1, 0, 0, 0, 500000000, time.UTC)},
		{name: "Timestamp raw WKT null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.Timestamp")},
		{name: "Empty", in: `{}`, t: types.NewObjectType("google.protobuf.Empty"), want: &emptypb.Empty{}},
		{name: "Empty null rejected", in: `null`, t: types.NewObjectType("google.protobuf.Empty")},
		{name: "Empty unknown field rejected", in: `{"a": 1}`, t: types.NewObjectType("google.protobuf.Empty")},
		{name: "Any proto message", in: `{"@type":"type.googleapis.com/google.expr.proto3.test.TestAllTypes","singleInt32":7}`, t: types.NewObjectType("google.protobuf.Any"), want: &proto3pb.TestAllTypes{SingleInt32: 7}},
		{name: "Any string wrapper", in: `{"@type":"type.googleapis.com/google.protobuf.StringValue","value":"hi"}`, t: types.NewObjectType("google.protobuf.Any"), want: "hi"},
		{name: "Any null rejected", in: `null`, t: types.NewObjectType("google.protobuf.Any")},
		{name: "Any empty object rejected", in: `{}`, t: types.NewObjectType("google.protobuf.Any")},
		{name: "Any unregistered type rejected", in: `{"@type":"type.googleapis.com/google.expr.proto2.test.TestAllTypes","singleInt32":1}`, t: types.NewObjectType("google.protobuf.Any")},
		{name: "Struct raw WKT null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.Struct")},
		{name: "ListValue raw WKT null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.ListValue")},
		{name: "BoolValue", in: `true`, t: types.NewTypeValue("google.protobuf.BoolValue"), want: true},
		{name: "BoolValue null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.BoolValue")},
		{name: "BytesValue", in: `"aGk="`, t: types.NewTypeValue("google.protobuf.BytesValue"), want: []byte("hi")},
		{name: "BytesValue null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.BytesValue")},
		{name: "DoubleValue", in: `"-Infinity"`, t: types.NewTypeValue("google.protobuf.DoubleValue"), want: math.Inf(-1)},
		{name: "DoubleValue null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.DoubleValue")},
		{name: "FloatValue", in: `1.5`, t: types.NewTypeValue("google.protobuf.FloatValue"), want: float64(1.5)},
		{name: "FloatValue overflow rejected", in: `1e300`, t: types.NewTypeValue("google.protobuf.FloatValue")},
		{name: "FloatValue null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.FloatValue")},
		{name: "Int32Value", in: `42`, t: types.NewTypeValue("google.protobuf.Int32Value"), want: int64(42)},
		{name: "Int32Value overflow rejected", in: `2147483648`, t: types.NewTypeValue("google.protobuf.Int32Value")},
		{name: "Int32Value null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.Int32Value")},
		{name: "Int64Value", in: `"9223372036854775807"`, t: types.NewTypeValue("google.protobuf.Int64Value"), want: int64(math.MaxInt64)},
		{name: "Int64Value null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.Int64Value")},
		{name: "StringValue", in: `"hi"`, t: types.NewTypeValue("google.protobuf.StringValue"), want: "hi"},
		{name: "StringValue null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.StringValue")},
		{name: "UInt32Value", in: `42`, t: types.NewTypeValue("google.protobuf.UInt32Value"), want: uint64(42)},
		{name: "UInt32Value negative rejected", in: `-1`, t: types.NewTypeValue("google.protobuf.UInt32Value")},
		{name: "UInt32Value null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.UInt32Value")},
		{name: "UInt64Value", in: `"18446744073709551615"`, t: types.NewTypeValue("google.protobuf.UInt64Value"), want: uint64(math.MaxUint64)},
		{name: "UInt64Value null rejected", in: `null`, t: types.NewTypeValue("google.protobuf.UInt64Value")},
		{name: "proto null rejected", in: `null`, t: msgType},

		// Null is rejected for non-optional lists and maps, at top level and when nested,
		// while optional targets and dyn elements continue to accept null.
		{name: "list(int) null rejected", in: `null`, t: listOf(types.IntType)},
		{name: "list(dyn) null rejected", in: `null`, t: listOf(types.DynType)},
		{name: "list(proto) null rejected", in: `null`, t: listOf(msgType)},
		{name: "nested list(list(int)) null element rejected", in: `[null]`, t: listOf(listOf(types.IntType))},
		{name: "map(string, int) null rejected", in: `null`, t: mapOf(types.IntType)},
		{name: "map(string, dyn) null rejected", in: `null`, t: mapOf(types.DynType)},
		{name: "map(int, string) null rejected", in: `null`, t: types.NewMapType(types.IntType, types.StringType)},
		{name: "nested map(string, map(string, int)) null value rejected", in: `{"a": null}`, t: mapOf(mapOf(types.IntType))},
		{name: "list(dyn) null element allowed", in: `[null]`, t: listOf(types.DynType), want: []any{nil}},
		{name: "map(string, dyn) null value allowed", in: `{"a": null}`, t: mapOf(types.DynType), want: map[string]any{"a": nil}},
		{name: "optional(list(int)) null allowed", in: `null`, t: types.NewOptionalType(listOf(types.IntType)), want: types.OptionalNone},
		{name: "optional(map(string, int)) null allowed", in: `null`, t: types.NewOptionalType(mapOf(types.IntType)), want: types.OptionalNone},

		// Non-string map key types (int, uint, bool).
		{name: "map(int, string)", in: `{"1": "a", "-2": "b"}`, t: types.NewMapType(types.IntType, types.StringType), want: map[int64]string{1: "a", -2: "b"}, goType: reflect.TypeFor[map[int64]string]()},
		{name: "map(int, int) extremes", in: `{"9223372036854775807": "-9223372036854775808"}`, t: types.NewMapType(types.IntType, types.IntType), want: map[int64]int64{math.MaxInt64: math.MinInt64}, goType: reflect.TypeFor[map[int64]int64]()},
		{name: "map(int, dyn)", in: `{"1": "a", "2": null}`, t: types.NewMapType(types.IntType, types.DynType), want: map[int64]any{1: "a", 2: types.NullValue}, goType: reflect.TypeFor[map[int64]any]()},
		{name: "map(int, list(int))", in: `{"1": [2, 3]}`, t: types.NewMapType(types.IntType, listOf(types.IntType)), want: map[int64]any{1: []int64{2, 3}}},
		{name: "map(uint, int)", in: `{"18446744073709551615": 1}`, t: types.NewMapType(types.UintType, types.IntType), want: map[uint64]int64{math.MaxUint64: 1}, goType: reflect.TypeFor[map[uint64]int64]()},
		{name: "map(uint, string)", in: `{"0": "zero"}`, t: types.NewMapType(types.UintType, types.StringType), want: map[uint64]string{0: "zero"}, goType: reflect.TypeFor[map[uint64]string]()},
		{name: "map(bool, string)", in: `{"true": "yes", "false": "no"}`, t: types.NewMapType(types.BoolType, types.StringType), want: map[bool]string{true: "yes", false: "no"}, goType: reflect.TypeFor[map[bool]string]()},
		{name: "map(bool, uint)", in: `{"true": "18446744073709551615"}`, t: types.NewMapType(types.BoolType, types.UintType), want: map[bool]uint64{true: math.MaxUint64}, goType: reflect.TypeFor[map[bool]uint64]()},
		{name: "map(int, string) invalid key", in: `{"bad": "a"}`, t: types.NewMapType(types.IntType, types.StringType)},
		{name: "map(int, string) overflow key", in: `{"9223372036854775808": "a"}`, t: types.NewMapType(types.IntType, types.StringType)},
		{name: "map(int, string) colliding keys", in: `{"1": "a", "01": "b"}`, t: types.NewMapType(types.IntType, types.StringType)},
		{name: "map(int, string) colliding zero keys", in: `{"0": "a", "-0": "b"}`, t: types.NewMapType(types.IntType, types.StringType)},
		{name: "map(uint, string) negative key", in: `{"-1": "a"}`, t: types.NewMapType(types.UintType, types.StringType)},
		{name: "map(uint, string) colliding keys", in: `{"1": "a", "01": "b"}`, t: types.NewMapType(types.UintType, types.StringType)},
		{name: "map(bool, string) numeric key rejected", in: `{"1": "yes"}`, t: types.NewMapType(types.BoolType, types.StringType)},
		{name: "map(bool, string) capitalized key rejected", in: `{"True": "yes"}`, t: types.NewMapType(types.BoolType, types.StringType)},
		{name: "map(double, string) unsupported key type", in: `{"1.5": "a"}`, t: types.NewMapType(types.DoubleType, types.StringType)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			val, err := JSONParseWithType(nil, reg, tc.in, tc.t)
			if tc.want == nil {
				if err == nil {
					t.Fatalf("JSONParseWithType(%s, %v) got %v, wanted error", tc.in, tc.t, val)
				}
				return
			}
			if err != nil {
				t.Fatalf("JSONParseWithType(%s, %v) failed: %v", tc.in, tc.t, err)
			}
			if want := reg.NativeToValue(tc.want); val.Equal(want) != types.True {
				t.Errorf("JSONParseWithType(%s, %v) got %v, wanted %v", tc.in, tc.t, val, want)
			}
			if tc.goType != nil && reflect.TypeOf(val.Value()) != tc.goType {
				t.Errorf("JSONParseWithType(%s, %v).Value() got type %T, wanted %v", tc.in, tc.t, val.Value(), tc.goType)
			}
		})
	}
}

func TestEncodersEstimators(t *testing.T) {
	tests := []struct {
		name  string
		holds func() bool
	}{
		{name: "estimateEncode with no args", holds: func() bool { return estimateEncode(nil, nil, []checker.AstNode{}) == nil }},
		{name: "estimateDecode with no args", holds: func() bool { return estimateDecode(nil, nil, []checker.AstNode{}) == nil }},
		{name: "estimateEncodeSize overflow", holds: func() bool {
			return estimateEncodeSize(cost.RangedSizeEstimate(0, math.MaxUint64)).Max == math.MaxUint64
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.holds() {
				t.Error("got false, wanted true")
			}
		})
	}
}

func TestEncodersEncodeEdgeCases(t *testing.T) {
	invalidProto := &proto3pb.TestAllTypes{SingleString: "\xff\xff"}
	tests := []struct {
		name   string
		encode func() (string, error)
		// want is the expected output, or empty if encoding must fail.
		want string
	}{
		// protojson output is compacted, and protojson errors are returned.
		{name: "proto null", encode: func() (string, error) { return jsonMarshalProto(structpb.NewNullValue()) }, want: `null`},
		{name: "proto bool", encode: func() (string, error) { return jsonMarshalProto(structpb.NewBoolValue(true)) }, want: `true`},
		{name: "proto string", encode: func() (string, error) { return jsonMarshalProto(structpb.NewStringValue("a")) }, want: `"a"`},
		{name: "proto empty list", encode: func() (string, error) { return jsonMarshalProto(structpb.NewListValue(&structpb.ListValue{})) }, want: `[]`},
		{name: "proto empty struct", encode: func() (string, error) { return jsonMarshalProto(structpb.NewStructValue(&structpb.Struct{})) }, want: `{}`},
		{name: "proto nested struct", encode: func() (string, error) {
			return jsonMarshalProto(structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
				"b": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{structpb.NewNumberValue(1), structpb.NewNumberValue(1.5)}}),
			}}))
		}, want: `{"b":[1,1.5]}`},
		{name: "proto NaN Value", encode: func() (string, error) { return jsonMarshalProto(structpb.NewNumberValue(math.NaN())) }},
		{name: "proto with invalid UTF-8", encode: func() (string, error) { return jsonEncodeValue(mockProtoVal{TestAllTypes: invalidProto}) }},
		{name: "adapted proto with invalid UTF-8", encode: func() (string, error) {
			return jsonEncodeValue(types.DefaultTypeAdapter.NativeToValue(invalidProto))
		}},

		// Lists.
		{name: "list with non-int size", encode: func() (string, error) { return jsonEncodeList(mockInvalidList{}) }},
		{name: "list with NaN element", encode: func() (string, error) {
			return jsonEncodeList(types.DefaultTypeAdapter.NativeToValue([]any{math.NaN()}).(traits.Lister))
		}, want: `["NaN"]`},
		{name: "list with type element", encode: func() (string, error) {
			return jsonEncodeList(types.NewDynamicList(types.DefaultTypeAdapter, []ref.Val{types.IntType}).(traits.Lister))
		}},

		// Maps.
		{name: "map with non-int size", encode: func() (string, error) { return jsonEncodeMap(mockInvalidMap{}) }},
		{name: "map with NaN value", encode: func() (string, error) {
			return jsonEncodeMap(types.DefaultTypeAdapter.NativeToValue(map[string]any{"a": math.NaN()}).(traits.Mapper))
		}, want: `{"a":"NaN"}`},
		{name: "map with type value", encode: func() (string, error) {
			return jsonEncodeMap(types.NewStringInterfaceMap(types.DefaultTypeAdapter, map[string]any{"a": types.IntType}).(traits.Mapper))
		}},
		{name: "map with unconvertible key", encode: func() (string, error) { return jsonEncodeMap(mockKeyErrMap{}) }},
		{name: "map with colliding int and uint keys", encode: func() (string, error) {
			return jsonEncodeMap(types.DefaultTypeAdapter.NativeToValue(map[any]any{int64(1): "a", uint64(1): "b"}).(traits.Mapper))
		}},
		{name: "map with colliding ref.Val int and uint keys", encode: func() (string, error) {
			return jsonEncodeMap(types.NewRefValMap(types.DefaultTypeAdapter, map[ref.Val]ref.Val{
				types.Int(1):  types.String("a"),
				types.Uint(1): types.String("b"),
			}))
		}},

		// Values converted through ConvertToNative(JSONValueType).
		{name: "ConvertToNative error", encode: func() (string, error) { return jsonEncodeValue(&mockErrVal{}) }},
		{name: "ConvertToNative non-Value result", encode: func() (string, error) { return jsonEncodeValue(mockNonStructPBVal{}) }},
		{name: "ConvertToNative Value with invalid UTF-8", encode: func() (string, error) { return jsonEncodeValue(mockInvalidUTF8PBVal{}) }},

		// YAML encoding.
		{name: "YAMLEncode", encode: func() (string, error) { return YAMLEncode(types.String("hello")) }, want: "hello\n"},
		{name: "YAMLEncode error", encode: func() (string, error) { return YAMLEncode(&mockErrVal{}) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.encode()
			if tc.want == "" {
				if err == nil {
					t.Fatalf("got %q, wanted error", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("got %q, %v, wanted %q", got, err, tc.want)
			}
		})
	}
}

func TestEncodersParseEdgeCases(t *testing.T) {
	userReg, err := types.NewRegistry()
	if err != nil {
		t.Fatalf("types.NewRegistry() failed: %v", err)
	}
	if err := userReg.RegisterNativeType(reflect.TypeFor[testNativeUser](), types.ParseStructTag("cel")); err != nil {
		t.Fatalf("RegisterNativeType() failed: %v", err)
	}
	hugeJSON := strings.Repeat("a", maxJSONSize+1)
	hugeYAML := strings.Repeat("a", maxYAMLSize+1)
	msgType := types.NewObjectType("google.expr.proto3.test.TestAllTypes")
	ok := func(v any, err error) (any, bool) { return v, err == nil }
	tests := []struct {
		name  string
		parse func() (any, bool)
		// wantOK reports whether parsing must succeed.
		wantOK bool
		// check, when set, must hold for the parsed value.
		check func(any) bool
	}{
		// String and number helpers.
		{name: "string with trailing data", parse: func() (any, bool) { return jsonUnmarshalString(`"a" trailing`) }},
		{name: "unterminated string", parse: func() (any, bool) { return jsonUnmarshalString(`"unterminated`) }},
		{name: "string from number", parse: func() (any, bool) { return jsonUnmarshalString(`123`) }},
		{name: "string from null", parse: func() (any, bool) { return jsonUnmarshalString(`null`) }},
		{name: "string from empty input", parse: func() (any, bool) { return jsonUnmarshalString(``) }},
		{name: "two strings", parse: func() (any, bool) { return jsonUnmarshalString(`"a", "b"`) }},
		{name: "string with escapes and whitespace", parse: func() (any, bool) { return jsonUnmarshalString(` "a\nb" `) }, wantOK: true,
			check: func(v any) bool { return v == "a\nb" }},
		{name: "dynamic uint64 max", parse: func() (any, bool) { return jsonParseDynamic("18446744073709551615") }, wantOK: true,
			check: func(v any) bool { return v == json.Number("18446744073709551615") }},
		{name: "exact decode with trailing data", parse: func() (any, bool) {
			var obj any
			return obj, jsonUnmarshalExact("123 trailing", &obj) == nil
		}},

		// Struct parsing by type name.
		{name: "unknown struct type without provider", parse: func() (any, bool) {
			return jsonParseStructNativeMode(nil, nil, "{}", "non.existent.Type", false)
		}},
		{name: "struct type with erroring provider", parse: func() (any, bool) {
			return jsonParseStructNativeMode(nil, &mockErrorProvider{}, "{}", "error.Type", false)
		}},
		{name: "struct type with nil provider value", parse: func() (any, bool) {
			return jsonParseStructNativeMode(nil, &mockNilProvider{}, "{}", "nil.Type", false)
		}},
		{name: "Value well-known type", parse: func() (any, bool) {
			return jsonParseStructNativeMode(nil, nil, `"hello"`, "google.protobuf.Value", false)
		}, wantOK: true},
		{name: "Struct well-known type", parse: func() (any, bool) {
			return jsonParseStructNativeMode(nil, nil, `{"k":"v"}`, "google.protobuf.Struct", false)
		}, wantOK: true},
		{name: "ListValue well-known type", parse: func() (any, bool) {
			return jsonParseStructNativeMode(nil, nil, `[1, 2]`, "google.protobuf.ListValue", false)
		}, wantOK: true},

		// Native and proto unmarshalling.
		{name: "native pointer type", parse: func() (any, bool) {
			return jsonUnmarshalNativeMode(`{"user_name":"Carol","age":35}`, reflect.TypeFor[*testNativeUser](), false)
		}, wantOK: true, check: func(v any) bool { return v.(*testNativeUser).Username == "Carol" }},
		{name: "native pointer type invalid JSON", parse: func() (any, bool) {
			return jsonUnmarshalNativeMode(`invalid`, reflect.TypeFor[*testNativeUser](), false)
		}},
		{name: "native pointer type null rejected", parse: func() (any, bool) {
			return jsonUnmarshalNativeMode(`null`, reflect.TypeFor[*testNativeUser](), false)
		}},
		{name: "native pointer type strict null rejected", parse: func() (any, bool) {
			return jsonUnmarshalNativeMode(`null`, reflect.TypeFor[*testNativeUser](), true)
		}},
		{name: "strict struct keys null rejected", parse: func() (any, bool) {
			return nil, jsonVerifyStrictStructKeys(`null`, reflect.TypeFor[testNativeUser]())
		}},
		{name: "proto", parse: func() (any, bool) { return jsonUnmarshalProto(`{"single_int32": 99}`, &proto3pb.TestAllTypes{}) }, wantOK: true,
			check: func(v any) bool { return v.(*proto3pb.TestAllTypes).GetSingleInt32() == 99 }},
		{name: "proto invalid field", parse: func() (any, bool) { return jsonUnmarshalProto(`{"single_int32": "bad"}`, &proto3pb.TestAllTypes{}) }},

		// Typed parsing with scalar targets which do not match the JSON value.
		{name: "bytes from invalid base64", parse: func() (any, bool) { return jsonParseValue(nil, nil, `"not-bytes"`, types.BytesType) }},
		{name: "timestamp from invalid string", parse: func() (any, bool) { return jsonParseValue(nil, nil, `"not-timestamp"`, types.TimestampType) }},
		{name: "duration from invalid string", parse: func() (any, bool) { return jsonParseValue(nil, nil, `"not-duration"`, types.DurationType) }},
		{name: "string from number token", parse: func() (any, bool) { return jsonParseValue(nil, nil, `123`, types.StringType) }},
		{name: "bytes from number token", parse: func() (any, bool) { return jsonParseValue(nil, nil, `123`, types.BytesType) }},
		{name: "timestamp from number token", parse: func() (any, bool) { return jsonParseValue(nil, nil, `123`, types.TimestampType) }},
		{name: "duration from number token", parse: func() (any, bool) { return jsonParseValue(nil, nil, `123`, types.DurationType) }},
		{name: "null type from string", parse: func() (any, bool) { return jsonParseValue(nil, nil, `"not-null"`, types.NullType) }},
		{name: "type from string", parse: func() (any, bool) { return jsonParseValue(nil, nil, `"not-type"`, types.TypeType) }},

		// Unparameterized list and map types.
		{name: "list type", parse: func() (any, bool) { return jsonParseValue(nil, nil, `[1, "two"]`, types.ListType) }, wantOK: true},
		{name: "list type invalid JSON", parse: func() (any, bool) { return jsonParseValue(nil, nil, `invalid`, types.ListType) }},
		{name: "list type null rejected", parse: func() (any, bool) { return jsonParseValue(nil, nil, `null`, types.ListType) }},
		{name: "map type", parse: func() (any, bool) { return jsonParseValue(nil, nil, `{"a": 1}`, types.MapType) }, wantOK: true},
		{name: "map type invalid JSON", parse: func() (any, bool) { return jsonParseValue(nil, nil, `invalid`, types.MapType) }},
		{name: "map type null rejected", parse: func() (any, bool) { return jsonParseValue(nil, nil, `null`, types.MapType) }},

		// Struct type descriptors and custom types.
		{name: "struct type descriptor", parse: func() (any, bool) {
			return jsonParseValue(nil, nil, `{"user_name":"Eve","age":20}`, mockStructTypeDesc{reflectType: reflect.TypeFor[testNativeUser]()})
		}, wantOK: true},
		{name: "custom type name", parse: func() (any, bool) {
			return jsonParseValue(userReg, userReg, `{"user_name":"Eve","age":20}`, mockCustomTypeDesc{typeName: "ext.testNativeUser"})
		}, wantOK: true, check: func(v any) bool { return v.(ref.Val).Value().(*testNativeUser).Username == "Eve" }},
		{name: "custom non-type", parse: func() (any, bool) { return jsonParseValue(nil, nil, `{}`, mockCustomNonType{}) }},
		{name: "list of unknown type with bad JSON", parse: func() (any, bool) {
			return jsonParseTypedListMode(nil, nil, `[{"bad":}]`, types.NewObjectType("non.existent"), false)
		}},
		{name: "map of unknown type with bad JSON", parse: func() (any, bool) {
			return jsonParseTypedMapMode(nil, nil, `{"a": {"bad":}}`, types.StringType, types.NewObjectType("non.existent"), false)
		}},
		{name: "jsonParseWithType Any unregistered type returns OptionalNone", parse: func() (any, bool) {
			res := jsonParseWithType(userReg, userReg, `{"@type":"type.googleapis.com/google.expr.proto2.test.TestAllTypes","singleInt32":1}`, types.NewObjectType("google.protobuf.Any"))
			return res, res == types.OptionalNone
		}, wantOK: true},

		// Exported JSON functions.
		{name: "jsonParseWithType int", parse: func() (any, bool) {
			res := jsonParseWithType(nil, nil, "123", types.IntType)
			return res, !types.IsError(res)
		}, wantOK: true, check: func(v any) bool { return v.(ref.Val).Equal(types.OptionalOf(types.Int(123))) == types.True }},
		{name: "jsonParseWithType oversized input", parse: func() (any, bool) {
			res := jsonParseWithType(nil, nil, hugeJSON, types.IntType)
			return res, !types.IsError(res)
		}},
		{name: "JSONParse invalid JSON", parse: func() (any, bool) { return ok(JSONParse(nil, `{"bad":}`)) }},
		{name: "JSONParseWithType list(string) invalid JSON", parse: func() (any, bool) {
			return ok(JSONParseWithType(nil, nil, "invalid", types.NewListType(types.StringType)))
		}},
		{name: "JSONParseWithType map(string, string) invalid JSON", parse: func() (any, bool) {
			return ok(JSONParseWithType(nil, nil, "invalid", types.NewMapType(types.StringType, types.StringType)))
		}},
		{name: "JSONParseWithType list(int)", parse: func() (any, bool) {
			return ok(JSONParseWithType(nil, nil, `[1, 2]`, types.NewListType(types.IntType)))
		}, wantOK: true, check: func(v any) bool { return reflect.DeepEqual(v.(ref.Val).Value(), []int64{1, 2}) }},
		{name: "JSONParseWithType map(string, int)", parse: func() (any, bool) {
			return ok(JSONParseWithType(nil, nil, `{"a": 1}`, types.NewMapType(types.StringType, types.IntType)))
		}, wantOK: true, check: func(v any) bool { return reflect.DeepEqual(v.(ref.Val).Value(), map[string]int64{"a": 1}) }},
		{name: "JSONParseWithType map(string, proto) from number", parse: func() (any, bool) {
			return ok(JSONParseWithType(nil, nil, `123`, types.NewMapType(types.StringType, msgType)))
		}},
		{name: "Base64Decode padding error", parse: func() (any, bool) { return ok(Base64Decode("=aGVsbG8=")) }},

		// Exported YAML functions.
		{name: "YAMLParse", parse: func() (any, bool) { return ok(YAMLParse(nil, "hello: world")) }, wantOK: true},
		{name: "YAMLParse oversized input", parse: func() (any, bool) { return ok(YAMLParse(nil, hugeYAML)) }},
		{name: "YAMLParse invalid YAML", parse: func() (any, bool) { return ok(YAMLParse(nil, ": invalid")) }},
		{name: "YAMLParseWithType int", parse: func() (any, bool) { return ok(YAMLParseWithType(nil, nil, "123", types.IntType)) }, wantOK: true,
			check: func(v any) bool { return v.(ref.Val).Value() == int64(123) }},
		{name: "YAMLParseWithType oversized input", parse: func() (any, bool) { return ok(YAMLParseWithType(nil, nil, hugeYAML, types.IntType)) }},
		{name: "YAMLParseWithType invalid YAML", parse: func() (any, bool) { return ok(YAMLParseWithType(nil, nil, ": invalid", types.IntType)) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, gotOK := tc.parse()
			if gotOK != tc.wantOK {
				t.Fatalf("got %v, ok=%v, wanted ok=%v", got, gotOK, tc.wantOK)
			}
			if tc.check != nil && !tc.check(got) {
				t.Errorf("got unexpected value %v", got)
			}
		})
	}
}

func TestEncodersCompileOptions(t *testing.T) {
	opts := (&encoderLib{version: 2}).CompileOptions()
	if len(opts) == 0 {
		t.Fatal("CompileOptions() returned no options")
	}
	env, err := cel.NewEnv(append([]cel.EnvOption{cel.OptionalTypes()}, opts...)...)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile(`json.parse("123")`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	if _, _, err := prg.Eval(cel.NoVars()); err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
}

type mockNonStructPBVal struct {
	ref.Val
}

func (mockNonStructPBVal) Type() ref.Type {
	return types.NewObjectType("mock.NonStructPBVal")
}

func (mockNonStructPBVal) Value() any {
	return nil
}

func (mockNonStructPBVal) ConvertToNative(typeDesc reflect.Type) (any, error) {
	return "not-structpb-value", nil
}

type mockInvalidUTF8PBVal struct {
	ref.Val
}

func (mockInvalidUTF8PBVal) Type() ref.Type {
	return types.NewObjectType("mock.InvalidUTF8PBVal")
}

func (mockInvalidUTF8PBVal) Value() any {
	return nil
}

func (mockInvalidUTF8PBVal) ConvertToNative(typeDesc reflect.Type) (any, error) {
	return &structpb.Value{Kind: &structpb.Value_StringValue{StringValue: "\xff\xff"}}, nil
}

type mockInvalidList struct {
	traits.Lister
}

func (mockInvalidList) Size() ref.Val {
	return types.String("invalid-size")
}

type mockInvalidMap struct {
	traits.Mapper
}

func (mockInvalidMap) Size() ref.Val {
	return types.String("invalid-size")
}

type mockKeyErrMap struct {
	traits.Mapper
}

func (mockKeyErrMap) Size() ref.Val {
	return types.Int(1)
}

func (mockKeyErrMap) Iterator() traits.Iterator {
	return &mockKeyErrIterator{first: true}
}

type mockKeyErrIterator struct {
	traits.Iterator
	first bool
}

func (m *mockKeyErrIterator) HasNext() ref.Val {
	if m.first {
		m.first = false
		return types.True
	}
	return types.False
}

func (m *mockKeyErrIterator) Next() ref.Val {
	// Invalid UTF-8 bytes cannot be converted to a string map key.
	return types.Bytes{0xff}
}

type mockStructTypeDesc struct {
	types.StructTypeDescriptor
	reflectType reflect.Type
}

func (m mockStructTypeDesc) ReflectType() reflect.Type {
	return m.reflectType
}

func (m mockStructTypeDesc) TypeName() string {
	return "mock.StructType"
}

func (m mockStructTypeDesc) HasTrait(trait int) bool {
	return false
}

type mockCustomTypeDesc struct {
	ref.Type
	typeName string
}

func (m mockCustomTypeDesc) TypeName() string {
	return m.typeName
}

type mockCustomNonType struct {
	ref.Type
}

func (mockCustomNonType) HasTrait(trait int) bool {
	return false
}

func (mockCustomNonType) TypeName() string {
	return "mock.CustomNonType"
}

type mockErrVal struct {
	ref.Val
}

func (mockErrVal) Type() ref.Type {
	return types.NewObjectType("mock.ErrVal")
}

func (mockErrVal) Value() any {
	return nil
}

func (mockErrVal) ConvertToNative(typeDesc reflect.Type) (any, error) {
	return nil, fmt.Errorf("mock ConvertToNative error")
}

type mockErrorProvider struct {
	types.Provider
}

func (mockErrorProvider) NewValue(typeName string, fields map[string]ref.Val) ref.Val {
	return types.NewErr("mock provider error")
}

type mockNilProvider struct {
	types.Provider
}

type mockNilVal struct {
	ref.Val
}

func (mockNilVal) Value() any {
	return nil
}

func (mockNilProvider) NewValue(typeName string, fields map[string]ref.Val) ref.Val {
	return mockNilVal{}
}

type mockProtoVal struct {
	ref.Val
	*proto3pb.TestAllTypes
}

func TestJSONEncodeTypeError(t *testing.T) {
	env, err := cel.NewEnv(Encoders())
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	errorExprs := []string{
		`json.encode(int)`,
		`json.encode([int])`,
		`json.encode([int, 1])`,
		`json.encode([int] + dyn([1]))`,
		`json.encode(dyn([1]) + dyn([int]))`,
		`json.encode({'a': int})`,
		`json.encode({int: 'a'})`,
		`json.encode({1: 'a', '1': 'b'})`,
		`json.encode({true: 'a', 'true': 'b'})`,
		`yaml.encode(int)`,
		`yaml.encode([int] + dyn([1]))`,
		`yaml.encode(dyn([1]) + dyn([int]))`,
	}
	for _, expr := range errorExprs {
		t.Run(expr, func(t *testing.T) {
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program(%q) failed: %v", expr, err)
			}
			out, _, err := prg.Eval(cel.NoVars())
			if err == nil {
				t.Fatalf("prg.Eval(%q) got %v, wanted error", expr, out)
			}
		})
	}
}

type testNativeProtoHolder struct {
	Name    string                            `json:"name"`
	Msg     *proto3pb.TestAllTypes            `json:"msg"`
	Msgs    []*proto3pb.TestAllTypes          `json:"msgs"`
	Created *timestamppb.Timestamp            `json:"created"`
	Big     int64                             `json:"big"`
	Ratio   float64                           `json:"ratio"`
	Unset   *proto3pb.TestAllTypes            `json:"unset"`
	ByName  map[string]*proto3pb.TestAllTypes `json:"by_name"`
}

func TestJSONEncodeNativeStructWithProtos(t *testing.T) {
	nt, err := types.NewNativeType(reflect.TypeFor[testNativeProtoHolder](), types.ParseStructTag("json"))
	if err != nil {
		t.Fatalf("types.NewNativeType() failed: %v", err)
	}
	env, err := cel.NewEnv(
		Encoders(),
		cel.Types(&proto3pb.TestAllTypes{}, nt),
		cel.Variable("h", cel.ObjectType("ext.testNativeProtoHolder")),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	h := &testNativeProtoHolder{
		Name:    "holder",
		Msg:     &proto3pb.TestAllTypes{SingleInt64: 5, StandaloneEnum: proto3pb.TestAllTypes_BAR},
		Msgs:    []*proto3pb.TestAllTypes{{SingleInt32: 1}},
		Created: timestamppb.New(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)),
		Big:     9007199254740993,
		Ratio:   math.Inf(1),
		ByName:  map[string]*proto3pb.TestAllTypes{"x": {SingleBool: true}},
	}
	// Nested protos use protojson (camelCase names, quoted int64, enum names), well-known types use
	// their JSON form, and members follow struct field order. Unset pointer fields are omitted.
	want := `{"name":"holder","msg":{"singleInt64":"5","standaloneEnum":"BAR"},` +
		`"msgs":[{"singleInt32":1}],"created":"2023-01-01T00:00:00Z","big":"9007199254740993",` +
		`"ratio":"Infinity","by_name":{"x":{"singleBool":true}}}`
	tests := map[string]string{
		`json.encode(h)`:   want,
		`json.encode([h])`: "[" + want + "]",
	}
	for expr, want := range tests {
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("env.Program(%q) failed: %v", expr, err)
		}
		out, _, err := prg.Eval(map[string]any{"h": h})
		if err != nil {
			t.Fatalf("prg.Eval(%q) failed: %v", expr, err)
		}
		if out != types.String(want) {
			t.Errorf("prg.Eval(%q) got %v, wanted %s", expr, out, want)
		}
	}
}

type testNativeRoundTripInner struct {
	N    int64    `json:"n"`
	Tags []string `json:"tags"`
}

type testNativeRoundTripEmbedded struct {
	E string `json:"e"`
}

type testNativeRoundTrip struct {
	testNativeRoundTripEmbedded
	Name   string                            `json:"name"`
	Msg    *proto3pb.TestAllTypes            `json:"msg"`
	Msgs   []*proto3pb.TestAllTypes          `json:"msgs"`
	ByKey  map[string]*proto3pb.TestAllTypes `json:"by_key"`
	TS     *timestamppb.Timestamp            `json:"ts"`
	When   time.Time                         `json:"when"`
	Dur    time.Duration                     `json:"dur"`
	Big    int64                             `json:"big"`
	U      uint64                            `json:"u"`
	F      float64                           `json:"f"`
	Small  int32                             `json:"small"`
	Raw    []byte                            `json:"raw"`
	Inner  testNativeRoundTripInner          `json:"inner"`
	InnerP *testNativeRoundTripInner         `json:"inner_p"`
	Inners []testNativeRoundTripInner        `json:"inners"`
}

// TestJSONNativeStructRoundTrip checks that native structs parse back from json.encode output,
// with each member parsed according to the type of its field.
func TestJSONNativeStructRoundTrip(t *testing.T) {
	env, err := cel.NewEnv(
		Encoders(),
		cel.OptionalTypes(),
		cel.Container("google.expr.proto3.test"),
		cel.Types(&proto3pb.TestAllTypes{}),
		NativeTypes(reflect.TypeFor[testNativeRoundTrip](), ParseStructTag("json")),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	eval := func(t *testing.T, expr string) ref.Val {
		t.Helper()
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("env.Program(%q) failed: %v", expr, err)
		}
		out, _, err := prg.Eval(cel.NoVars())
		if err != nil {
			t.Fatalf("prg.Eval(%q) failed: %v", expr, err)
		}
		return out
	}
	for _, x := range []string{
		// Nested protos are written by protojson, so they must be read by protojson.
		`ext.testNativeRoundTrip{msg: TestAllTypes{single_int32: 1, standalone_enum: TestAllTypes.NestedEnum.BAR}}`,
		`ext.testNativeRoundTrip{msgs: [TestAllTypes{single_int64: 9223372036854775807}], by_key: {'k': TestAllTypes{single_bool: true}}}`,
		// Well-known types and Go time types use their proto3 JSON string forms.
		`ext.testNativeRoundTrip{ts: timestamp('2023-01-01T00:00:00.5Z'), when: timestamp('2023-01-01T00:00:00Z'), dur: duration('1000000.000000001s')}`,
		// Quoted 64-bit integers, non-finite doubles, and base64 bytes.
		`ext.testNativeRoundTrip{big: 9223372036854775807, u: 18446744073709551615u, f: double('-Infinity'), small: -5, raw: b'\xff'}`,
		// Nested native structs, by value, by pointer, and in lists.
		`ext.testNativeRoundTrip{inner: ext.testNativeRoundTripInner{n: 9223372036854775807, tags: ['a']}, inner_p: ext.testNativeRoundTripInner{n: 1}, inners: [ext.testNativeRoundTripInner{n: 2}]}`,
		// Fields promoted from an embedded struct.
		`ext.testNativeRoundTrip{e: 'embedded', name: 'n'}`,
	} {
		t.Run(x, func(t *testing.T) {
			expr := `json.parse(json.encode(` + x + `), ext.testNativeRoundTrip) == optional.of(` + x + `)`
			if out := eval(t, expr); out != types.True {
				t.Errorf("round trip via %v got %v", eval(t, `json.encode(`+x+`)`), out)
			}
		})
	}
	for _, expr := range []string{
		// Unknown members are ignored unless strict, and member names are case-sensitive.
		`json.parse('{"name": "a", "unknown": 1}', ext.testNativeRoundTrip).value().name == 'a'`,
		`json.parseStrict('{"name": "a", "unknown": 1}', ext.testNativeRoundTrip) == optional.none()`,
		`json.parseStrict('{"inner": {"n": 1, "x": 2}}', ext.testNativeRoundTrip) == optional.none()`,
		`json.parse('{"NAME": "a"}', ext.testNativeRoundTrip).value().name == ''`,
		// Null members leave the field unset.
		`json.parse('{"name": null, "msg": null}', ext.testNativeRoundTrip).value().name == ''`,
		// Members are checked against their field type, including the field's integer width.
		`json.parse('{"small": "5"}', ext.testNativeRoundTrip).value().small == 5`,
		`json.parse('{"small": 9999999999}', ext.testNativeRoundTrip) == optional.none()`,
		`json.parse('{"inner": {"n": "bad"}}', ext.testNativeRoundTrip) == optional.none()`,
		`json.parse('{"msg": {"singleInt32": "x"}}', ext.testNativeRoundTrip) == optional.none()`,
		`json.parse('[]', ext.testNativeRoundTrip) == optional.none()`,
		`json.parse('null', ext.testNativeRoundTrip) == optional.none()`,
		`json.parseStrict('null', ext.testNativeRoundTrip) == optional.none()`,
		// Strict mode handles protobuf well-known types such as Timestamp fields.
		`json.parseStrict(json.encode(ext.testNativeRoundTrip{ts: timestamp('2023-01-01T00:00:00.5Z')}), ext.testNativeRoundTrip) == optional.of(ext.testNativeRoundTrip{ts: timestamp('2023-01-01T00:00:00.5Z')})`,
	} {
		t.Run(expr, func(t *testing.T) {
			if out := eval(t, expr); out != types.True {
				t.Errorf("got %v, wanted true", out)
			}
		})
	}
}

type testNativeWellKnownAndMaps struct {
	DurPB     *durationpb.Duration    `json:"dur_pb"`
	TSPB      *timestamppb.Timestamp  `json:"ts_pb"`
	Empty     *emptypb.Empty          `json:"empty"`
	Any       *anypb.Any              `json:"any"`
	Anys      []*anypb.Any            `json:"anys"`
	AnyMap    map[string]*anypb.Any   `json:"any_map"`
	Val       *structpb.Value         `json:"val"`
	Struct    *structpb.Struct        `json:"struct"`
	List      *structpb.ListValue     `json:"list"`
	WBool     *wrapperspb.BoolValue   `json:"w_bool"`
	WBytes    *wrapperspb.BytesValue  `json:"w_bytes"`
	WDouble   *wrapperspb.DoubleValue `json:"w_double"`
	WFloat    *wrapperspb.FloatValue  `json:"w_float"`
	WInt32    *wrapperspb.Int32Value  `json:"w_int32"`
	WInt64    *wrapperspb.Int64Value  `json:"w_int64"`
	WString   *wrapperspb.StringValue `json:"w_string"`
	WUInt32   *wrapperspb.UInt32Value `json:"w_uint32"`
	WUInt64   *wrapperspb.UInt64Value `json:"w_uint64"`
	Int64Map  map[int64]string        `json:"int64_map"`
	IntMap    map[int]string          `json:"int_map"`
	Uint64Map map[uint64]int64        `json:"uint64_map"`
	BoolMap   map[bool]string         `json:"bool_map"`
}

// TestJSONNativeStructWellKnownTypesAndMaps checks that native structs containing protobuf
// well-known types (Duration, Timestamp, Empty, Any, Value/Struct/ListValue, and all wrappers)
// and non-string map keys round trip through both json.parse and json.parseStrict.
func TestJSONNativeStructWellKnownTypesAndMaps(t *testing.T) {
	env, err := cel.NewEnv(
		Encoders(),
		cel.OptionalTypes(),
		cel.Container("google.expr.proto3.test"),
		cel.Types(&proto3pb.TestAllTypes{}),
		NativeTypes(reflect.TypeFor[testNativeWellKnownAndMaps](), ParseStructTag("json")),
		cel.Variable("v", cel.ObjectType("ext.testNativeWellKnownAndMaps")),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	msgAny, err := anypb.New(&proto3pb.TestAllTypes{SingleInt32: 7, SingleString: "wrapped"})
	if err != nil {
		t.Fatalf("anypb.New(TestAllTypes) failed: %v", err)
	}
	strAny, err := anypb.New(wrapperspb.String("hello"))
	if err != nil {
		t.Fatalf("anypb.New(StringValue) failed: %v", err)
	}
	st, err := structpb.NewStruct(map[string]any{"k": "v"})
	if err != nil {
		t.Fatalf("structpb.NewStruct() failed: %v", err)
	}
	lv, err := structpb.NewList([]any{1.0, "two"})
	if err != nil {
		t.Fatalf("structpb.NewList() failed: %v", err)
	}

	cases := []struct {
		name string
		val  *testNativeWellKnownAndMaps
	}{
		{
			name: "all_well_known_types_and_maps",
			val: &testNativeWellKnownAndMaps{
				DurPB:     durationpb.New(1000000*time.Second + time.Nanosecond),
				TSPB:      timestamppb.New(time.Date(2023, 1, 1, 0, 0, 0, 500000000, time.UTC)),
				Empty:     &emptypb.Empty{},
				Any:       msgAny,
				Anys:      []*anypb.Any{msgAny, strAny},
				AnyMap:    map[string]*anypb.Any{"m": msgAny, "s": strAny},
				Val:       structpb.NewStringValue("dyn"),
				Struct:    st,
				List:      lv,
				WBool:     wrapperspb.Bool(true),
				WBytes:    wrapperspb.Bytes([]byte{0x00, 0xff}),
				WDouble:   wrapperspb.Double(math.Inf(-1)),
				WFloat:    wrapperspb.Float(1.5),
				WInt32:    wrapperspb.Int32(-42),
				WInt64:    wrapperspb.Int64(math.MaxInt64),
				WString:   wrapperspb.String("wrap"),
				WUInt32:   wrapperspb.UInt32(42),
				WUInt64:   wrapperspb.UInt64(math.MaxUint64),
				Int64Map:  map[int64]string{-1: "neg", math.MaxInt64: "max"},
				IntMap:    map[int]string{1: "one", 2: "two"},
				Uint64Map: map[uint64]int64{0: -1, math.MaxUint64: math.MinInt64},
				BoolMap:   map[bool]string{true: "yes", false: "no"},
			},
		},
		{
			name: "explicit_null_structpb_value",
			val: &testNativeWellKnownAndMaps{
				Val: structpb.NewNullValue(),
			},
		},
	}

	for _, tc := range cases {
		for _, fn := range []string{"json.parse", "json.parseStrict"} {
			t.Run(tc.name+"/"+fn, func(t *testing.T) {
				expr := fn + `(json.encode(v), ext.testNativeWellKnownAndMaps) == optional.of(v)`
				ast, iss := env.Compile(expr)
				if iss.Err() != nil {
					t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
				}
				prg, err := env.Program(ast)
				if err != nil {
					t.Fatalf("env.Program(%q) failed: %v", expr, err)
				}
				out, _, err := prg.Eval(map[string]any{"v": tc.val})
				if err != nil {
					t.Fatalf("prg.Eval(%q) failed: %v", expr, err)
				}
				if out != types.True {
					encAst, _ := env.Compile(`json.encode(v)`)
					encPrg, _ := env.Program(encAst)
					encOut, _, _ := encPrg.Eval(map[string]any{"v": tc.val})
					t.Errorf("%s round trip via %v got %v, wanted true", fn, encOut, out)
				}
			})
		}
	}

	// Invalid non-string map keys, wrapper overflows, and invalid Any values inside a native struct are rejected.
	for _, expr := range []string{
		`json.parse('{"val": null}', ext.testNativeWellKnownAndMaps).value().val == null`,
		`json.parse('{"w_int32": 2147483648}', ext.testNativeWellKnownAndMaps) == optional.none()`,
		`json.parse('{"int64_map": {"bad": "a"}}', ext.testNativeWellKnownAndMaps) == optional.none()`,
		`json.parse('{"int64_map": {"1": "a", "01": "b"}}', ext.testNativeWellKnownAndMaps) == optional.none()`,
		`json.parse('{"uint64_map": {"-1": 1}}', ext.testNativeWellKnownAndMaps) == optional.none()`,
		`json.parse('{"bool_map": {"1": "yes"}}', ext.testNativeWellKnownAndMaps) == optional.none()`,
		`json.parse('{"any": {}}', ext.testNativeWellKnownAndMaps) == optional.none()`,
	} {
		t.Run(expr, func(t *testing.T) {
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program(%q) failed: %v", expr, err)
			}
			out, _, err := prg.Eval(cel.NoVars())
			if err != nil || out != types.True {
				t.Errorf("got (%v, %v), wanted (true, nil)", out, err)
			}
		})
	}
}

func TestJSONAndYAMLParseBytes(t *testing.T) {
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(),
		cel.Variable("jsonBytes", cel.BytesType),
		cel.Variable("yamlBytes", cel.BytesType),
		cel.Variable("badUTF8", cel.BytesType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	vars := map[string]any{
		"jsonBytes": []byte(`{"count": 42, "active": true}`),
		"yamlBytes": []byte("service: api\nport: 8080\n"),
		"badUTF8":   []byte{0xff, 0xfe},
	}
	tests := []struct {
		expr string
		want any
	}{
		{
			expr: "json.parse(jsonBytes).value().count == 42 && json.parse(jsonBytes).value().active",
			want: true,
		},
		{
			expr: "json.parse(b'123', int).value() == 123",
			want: true,
		},
		{
			expr: "yaml.parse(yamlBytes).value().service == 'api' && yaml.parse(yamlBytes).value().port == 8080",
			want: true,
		},
		{
			expr: "yaml.parse(b'123', int).value() == 123",
			want: true,
		},
		{
			expr: "!json.parse(badUTF8).hasValue()",
			want: true,
		},
		{
			expr: "!json.parse(badUTF8, int).hasValue()",
			want: true,
		},
		{
			expr: "!json.parse(b'{bad').hasValue()",
			want: true,
		},
		{
			expr: "!json.parse(b'\"not_an_int\"', int).hasValue()",
			want: true,
		},
		{
			expr: "!yaml.parse(badUTF8).hasValue()",
			want: true,
		},
		{
			expr: "!yaml.parse(badUTF8, int).hasValue()",
			want: true,
		},
		{
			expr: "!yaml.parse(b': : bad').hasValue()",
			want: true,
		},
		{
			expr: "!yaml.parse(b'not_an_int', int).hasValue()",
			want: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("Program(%q) failed: %v", tc.expr, err)
			}
			out, _, err := prg.Eval(vars)
			if err != nil {
				t.Fatalf("Eval(%q) failed: %v", tc.expr, err)
			}
			got, err := out.ConvertToNative(reflect.TypeOf(tc.want))
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Eval(%q) = %v (%v), want %v", tc.expr, out, err, tc.want)
			}
		})
	}
}

func TestJSONAndYAMLParseBytesCostUnbounded(t *testing.T) {
	env, err := cel.NewEnv(cel.OptionalTypes(), Encoders(EncodersVersion(3)))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	for _, tc := range []struct {
		expr    string
		wantMin uint64
	}{
		{expr: "json.parse(b'\"hello\"')", wantMin: 1},
		{expr: "json.parse(b'123', int)", wantMin: 2},
		{expr: "json.parseStrict('\"hello\"')", wantMin: 1},
		{expr: "json.parseStrict('123', int)", wantMin: 2},
		{expr: "json.parseStrict(b'\"hello\"')", wantMin: 1},
		{expr: "json.parseStrict(b'123', int)", wantMin: 2},
		{expr: "yaml.parse(b'hello: world')", wantMin: 1},
		{expr: "yaml.parse(b'123', int)", wantMin: 2},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			est, err := env.EstimateCost(ast, testCostHintEstimator{})
			if err != nil {
				t.Fatalf("env.EstimateCost(%q) failed: %v", tc.expr, err)
			}
			wantEst := checker.CostEstimate{Min: tc.wantMin, Max: math.MaxUint64}
			if est != wantEst {
				t.Errorf("env.EstimateCost(%q) got %v, wanted %v", tc.expr, est, wantEst)
			}
			prg, err := env.Program(ast, cel.CostTracking(nil))
			if err != nil {
				t.Fatalf("env.Program(%q) failed: %v", tc.expr, err)
			}
			_, det, err := prg.Eval(cel.NoVars())
			if err != nil {
				t.Fatalf("prg.Eval(%q) failed: %v", tc.expr, err)
			}
			if det.ActualCost() == nil {
				t.Fatalf("det.ActualCost() for %q got nil, wanted a value", tc.expr)
			}
			if *det.ActualCost() != math.MaxUint64 {
				t.Errorf("det.ActualCost() for %q got %d, wanted %d", tc.expr, *det.ActualCost(), uint64(math.MaxUint64))
			}
		})
	}
}

func TestEncodersVersion2DoesNotIncludeVersion3Overloads(t *testing.T) {
	env, err := cel.NewEnv(cel.OptionalTypes(), Encoders(EncodersVersion(2)))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	for _, expr := range []string{
		"json.parse(b'{}')",
		"json.parse(b'123', int)",
		"yaml.parse(b'a: 1')",
		"yaml.parse(b'123', int)",
		"json.parseStrict('{}')",
		"json.parseStrict('123', int)",
		"json.parseStrict(b'{}')",
		"json.parseStrict(b'123', int)",
	} {
		if _, iss := env.Compile(expr); iss.Err() == nil {
			t.Errorf("Compile(%q) at EncodersVersion(2) succeeded, wanted error", expr)
		}
	}
}

func TestJSONParseStrictRFC8259(t *testing.T) {
	nativeType, err := types.NewNativeType(reflect.TypeFor[testNativeUser](), types.ParseStructTag("cel"))
	if err != nil {
		t.Fatalf("types.NewNativeType failed: %v", err)
	}
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Encoders(EncodersVersion(3)),
		cel.Types(nativeType),
		cel.Variable("badUTF8Str", cel.StringType),
		cel.Variable("badUTF8Bytes", cel.BytesType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	vars := map[string]any{
		"badUTF8Str":   "\"hello\xffworld\"",
		"badUTF8Bytes": []byte("\"hello\xffworld\""),
	}
	tests := []struct {
		name string
		expr string
		want bool
	}{
		{
			name: "valid_object_string",
			expr: `json.parseStrict('{"a": 1, "b": [true, "ok", {"c": 3}]}').value().b[2].c == 3`,
			want: true,
		},
		{
			name: "valid_object_bytes",
			expr: `json.parseStrict(b'{"a": 1, "b": 2}').value().a == 1`,
			want: true,
		},
		{
			name: "valid_typed_int_string",
			expr: `json.parseStrict('42', int).value() == 42`,
			want: true,
		},
		{
			name: "valid_typed_int_bytes",
			expr: `json.parseStrict(b'42', int).value() == 42`,
			want: true,
		},
		{
			name: "valid_surrogate_pair",
			expr: `json.parseStrict('"\\ud83d\\ude80"') == optional.of('🚀')`,
			want: true,
		},
		{
			name: "reject_duplicate_top_level_key",
			expr: `!json.parseStrict('{"a": 1, "a": 2}').hasValue()`,
			want: true,
		},
		{
			name: "reject_duplicate_escaped_key",
			expr: `!json.parseStrict('{"a": 1, "\\u0061": 2}').hasValue()`,
			want: true,
		},
		{
			name: "reject_duplicate_nested_key_in_array",
			expr: `!json.parseStrict('{"items": [{"k": 1, "k": 2}]}').hasValue()`,
			want: true,
		},
		{
			name: "reject_duplicate_key_bytes",
			expr: `!json.parseStrict(b'{"a": 1, "a": 2}').hasValue()`,
			want: true,
		},
		{
			name: "reject_duplicate_key_typed_map",
			expr: `!json.parseStrict('{"a": 1, "a": 2}', type({'': 1})).hasValue()`,
			want: true,
		},
		{
			name: "reject_unpaired_high_surrogate",
			expr: `!json.parseStrict('"\\ud800"').hasValue()`,
			want: true,
		},
		{
			name: "reject_unpaired_low_surrogate",
			expr: `!json.parseStrict('"\\udc00"').hasValue()`,
			want: true,
		},
		{
			name: "reject_high_surrogate_followed_by_non_low",
			expr: `!json.parseStrict('"\\ud800\\u0041"').hasValue()`,
			want: true,
		},
		{
			name: "reject_invalid_utf8_string",
			expr: `!json.parseStrict(badUTF8Str).hasValue()`,
			want: true,
		},
		{
			name: "reject_invalid_utf8_bytes",
			expr: `!json.parseStrict(badUTF8Bytes).hasValue()`,
			want: true,
		},
		{
			name: "valid_native_struct_exact_case",
			expr: `json.parseStrict('{"user_name": "Alice", "age": 25}', ext.testNativeUser).value().username == 'Alice'`,
			want: true,
		},
		{
			name: "reject_native_struct_case_insensitive_key",
			expr: `!json.parseStrict('{"USER_NAME": "Alice", "age": 25}', ext.testNativeUser).hasValue()`,
			want: true,
		},
		{
			name: "reject_native_struct_unknown_field",
			expr: `!json.parseStrict('{"user_name": "Alice", "age": 25, "extra": true}', ext.testNativeUser).hasValue()`,
			want: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("Program(%q) failed: %v", tc.expr, err)
			}
			out, _, err := prg.Eval(vars)
			if err != nil {
				t.Fatalf("Eval(%q) failed: %v", tc.expr, err)
			}
			if got, ok := out.Value().(bool); !ok || got != tc.want {
				t.Errorf("Eval(%q) = %v, want %v", tc.expr, out, tc.want)
			}
		})
	}

	// Direct Go helper coverage for JSONParseStrict and JSONParseStrictWithType.
	if _, err := JSONParseStrict(nil, `{"a": 1, "a": 2}`); err == nil {
		t.Error("JSONParseStrict with duplicate keys succeeded, wanted error")
	}
	if val, err := JSONParseStrict(nil, `{"a": 1}`); err != nil || val == nil {
		t.Errorf("JSONParseStrict valid input = (%v, %v), wanted value", val, err)
	}
	if _, err := JSONParseStrictWithType(nil, nil, `{"a": 1, "a": 2}`, types.NewMapType(types.StringType, types.IntType)); err == nil {
		t.Error("JSONParseStrictWithType with duplicate keys succeeded, wanted error")
	}
	if val, err := JSONParseStrictWithType(nil, nil, `{"a": 1}`, types.NewMapType(types.StringType, types.IntType)); err != nil || val == nil {
		t.Errorf("JSONParseStrictWithType valid input = (%v, %v), wanted value", val, err)
	}
}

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

// TestJSONRoundTrip documents which values survive json.encode followed by json.parse.
//
// For each value it checks the exact output of json.encode, the value returned by an untyped
// json.parse, and the value returned by json.parse with the type of the original value. Untyped
// results are compared by both value and type, so that a uint parsed back as an int is reported.
func TestJSONRoundTrip(t *testing.T) {
	env, err := cel.NewEnv(
		Encoders(),
		cel.OptionalTypes(),
		cel.Container("google.expr.proto3.test"),
		cel.Types(&proto3pb.TestAllTypes{}),
		NativeTypes(reflect.TypeFor[testNativeUser](), ParseStructTag("cel")),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	tests := []struct {
		name    string
		value   string // the value to encode, as a CEL expression
		encoded string // the expected output of json.encode
		untyped string // the expected result of json.parse, or empty if it equals value
		typed   string // the expected result of json.parse with type(value), or empty if it equals value
	}{
		// Values which round trip with or without a type, because JSON represents them directly.
		{name: "bool", value: `true`, encoded: `true`},
		{name: "null", value: `null`, encoded: `null`},
		{name: "int", value: `-42`, encoded: `-42`},
		{name: "int at 2^53-1", value: `9007199254740991`, encoded: `9007199254740991`},
		{name: "double", value: `1.5`, encoded: `1.5`},
		{name: "large double", value: `1e300`, encoded: `1e+300`},
		{name: "string", value: `'a"\u2028\U0001F600'`, encoded: "\"a\\\"\\u2028\U0001F600\""},
		{name: "empty list", value: `[]`, encoded: `[]`},
		{name: "empty map", value: `{}`, encoded: `{}`},
		{name: "mixed list", value: `[1, 'a', true, null]`, encoded: `[1,"a",true,null]`},
		{name: "nested map", value: `{'a': {'b': [1, 2]}}`, encoded: `{"a":{"b":[1,2]}}`},

		// Values which round trip only with a type, because their JSON form is shared with
		// another type: untyped json.parse returns that other type.
		{name: "uint", value: `42u`, encoded: `42`, untyped: `42`},
		{name: "integral double", value: `1.0`, encoded: `1`, untyped: `1`},
		{name: "negative zero", value: `-0.0`, encoded: `-0`, untyped: `0`},
		{name: "int at 2^53", value: `9007199254740992`, encoded: `"9007199254740992"`, untyped: `'9007199254740992'`},
		{name: "min int", value: `-9223372036854775808`, encoded: `"-9223372036854775808"`, untyped: `'-9223372036854775808'`},
		{name: "max uint", value: `18446744073709551615u`, encoded: `"18446744073709551615"`, untyped: `'18446744073709551615'`},
		{name: "infinity", value: `double('-Infinity')`, encoded: `"-Infinity"`, untyped: `'-Infinity'`},
		{name: "bytes", value: `b'\xff'`, encoded: `"/w=="`, untyped: `'/w=='`},
		{name: "timestamp", value: `timestamp('2023-01-01T00:00:00.5Z')`, encoded: `"2023-01-01T00:00:00.500Z"`, untyped: `'2023-01-01T00:00:00.500Z'`},
		{name: "duration", value: `duration('1000000.000000001s')`, encoded: `"1000000.000000001s"`, untyped: `'1000000.000000001s'`},
		{
			name:    "proto",
			value:   `TestAllTypes{single_int64: 5, standalone_enum: TestAllTypes.NestedEnum.BAR}`,
			encoded: `{"singleInt64":"5","standaloneEnum":"BAR"}`,
			untyped: `{'singleInt64': '5', 'standaloneEnum': 'BAR'}`,
		},
		{
			name:    "native struct",
			value:   `ext.testNativeUser{username: 'a', age: 3}`,
			encoded: `{"user_name":"a","age":3}`,
			untyped: `{'user_name': 'a', 'age': 3}`,
		},
		{name: "optional value", value: `optional.of(1)`, encoded: `1`, untyped: `1`},
		{name: "optional none", value: `optional.none()`, encoded: `null`, untyped: `null`},

		// Values which do not round trip, even with a type.
		//
		// The runtime type of a list or map has no element type, so elements are parsed as dyn.
		// Lists and maps inside protos and native structs do round trip, as their field types
		// declare the element type.
		{
			name:    "list of large ints",
			value:   `[9223372036854775807]`,
			encoded: `["9223372036854775807"]`,
			untyped: `['9223372036854775807']`,
			typed:   `['9223372036854775807']`,
		},
		{name: "list of bytes", value: `[b'hi']`, encoded: `["aGk="]`, untyped: `['aGk=']`, typed: `['aGk=']`},
		{name: "map of durations", value: `{'d': duration('5s')}`, encoded: `{"d":"5s"}`, untyped: `{'d': '5s'}`, typed: `{'d': '5s'}`},
		{
			name:    "list of protos",
			value:   `[TestAllTypes{single_int32: 1}]`,
			encoded: `[{"singleInt32":1}]`,
			untyped: `[{'singleInt32': 1}]`,
			typed:   `[{'singleInt32': 1}]`,
		},
		// JSON object member names are strings, so other map key types become strings.
		{name: "int keys", value: `{1: 'a'}`, encoded: `{"1":"a"}`, untyped: `{'1': 'a'}`, typed: `{'1': 'a'}`},
		{name: "bool keys", value: `{true: 1}`, encoded: `{"true":1}`, untyped: `{'true': 1}`, typed: `{'true': 1}`},
		// Fields tagged `json:"-"` are not encoded, so they are unset when parsed.
		{
			name:    "native struct with json:\"-\" field",
			value:   `ext.testNativeUser{username: 'a', age: 3, secret: 's'}`,
			encoded: `{"user_name":"a","age":3}`,
			untyped: `{'user_name': 'a', 'age': 3}`,
			typed:   `ext.testNativeUser{username: 'a', age: 3}`,
		},
	}
	eval := func(t *testing.T, expr string) ref.Val {
		t.Helper()
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("env.Program(%q) failed: %v", expr, err)
		}
		out, _, err := prg.Eval(cel.NoVars())
		if err != nil {
			t.Fatalf("prg.Eval(%q) failed: %v", expr, err)
		}
		return out
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := eval(t, `json.encode(`+tc.value+`)`); got != types.String(tc.encoded) {
				t.Errorf("json.encode(%s) got %v, wanted %s", tc.value, got, tc.encoded)
			}
			untyped := tc.untyped
			if untyped == "" {
				untyped = tc.value
			}
			parsed := `json.parse(json.encode(` + tc.value + `)).value()`
			untypedExpr := `dyn(` + parsed + `) == dyn(` + untyped + `) && type(` + parsed + `) == type(` + untyped + `)`
			if got := eval(t, untypedExpr); got != types.True {
				t.Errorf("json.parse(json.encode(%s)) got %v, wanted %s", tc.value, eval(t, parsed), untyped)
			}
			typed := tc.typed
			if typed == "" {
				typed = tc.value
			}
			typedParse := `json.parse(json.encode(` + tc.value + `), type(` + tc.value + `))`
			if got := eval(t, `dyn(`+typedParse+`) == dyn(optional.of(`+typed+`))`); got != types.True {
				t.Errorf("json.parse(json.encode(%s), type(%s)) got %v, wanted optional.of(%s)", tc.value, tc.value, eval(t, typedParse), typed)
			}
		})
	}
}

// TestJSONRoundTripNaN checks NaN separately from TestJSONRoundTrip, as NaN is not equal to itself.
// json.encode writes NaN as the proto3 JSON string "NaN"; json.parse reads it back as NaN when
// the target type is a double, and as the string "NaN" otherwise.
func TestJSONRoundTripNaN(t *testing.T) {
	env, err := cel.NewEnv(
		Encoders(),
		cel.OptionalTypes(),
		cel.Container("google.expr.proto3.test"),
		cel.Types(&proto3pb.TestAllTypes{}),
		NativeTypes(reflect.TypeFor[testNativeRoundTrip](), ParseStructTag("json")),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	eval := func(t *testing.T, expr string) ref.Val {
		t.Helper()
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("env.Program(%q) failed: %v", expr, err)
		}
		out, _, err := prg.Eval(cel.NoVars())
		if err != nil {
			t.Fatalf("prg.Eval(%q) failed: %v", expr, err)
		}
		return out
	}
	isNaN := func(v any) bool {
		f, ok := v.(float64)
		return ok && math.IsNaN(f)
	}

	t.Run("encode", func(t *testing.T) {
		for expr, want := range map[string]string{
			`json.encode(double('NaN'))`:                              `"NaN"`,
			`json.encode([double('NaN'), 1.5])`:                       `["NaN",1.5]`,
			`json.encode({'a': double('NaN')})`:                       `{"a":"NaN"}`,
			`json.encode(TestAllTypes{single_double: double('NaN')})`: `{"singleDouble":"NaN"}`,
			`json.encode(TestAllTypes{single_float: double('NaN')})`:  `{"singleFloat":"NaN"}`,
		} {
			if got := eval(t, expr); got != types.String(want) {
				t.Errorf("%s got %v, wanted %s", expr, got, want)
			}
		}
	})
	t.Run("typed double", func(t *testing.T) {
		out := eval(t, `json.parse(json.encode(double('NaN')), double).value()`)
		if !isNaN(out.Value()) {
			t.Errorf("got %v, wanted NaN", out)
		}
	})
	t.Run("untyped", func(t *testing.T) {
		// Without a type, "NaN" is indistinguishable from a string.
		if out := eval(t, `json.parse(json.encode(double('NaN')))`); out.Equal(types.OptionalOf(types.String("NaN"))) != types.True {
			t.Errorf("got %v, wanted optional.of('NaN')", out)
		}
	})
	t.Run("typed list and map", func(t *testing.T) {
		l, err := JSONParseWithType(nil, nil, `["NaN", 1.5]`, types.NewListType(types.DoubleType))
		if err != nil || !isNaN(l.Value().([]float64)[0]) {
			t.Errorf("list(double) got %v, %v, wanted [NaN, 1.5]", l, err)
		}
		m, err := JSONParseWithType(nil, nil, `{"a": "NaN"}`, types.NewMapType(types.StringType, types.DoubleType))
		if err != nil || !isNaN(m.Value().(map[string]float64)["a"]) {
			t.Errorf("map(string, double) got %v, %v, wanted {a: NaN}", m, err)
		}
	})
	t.Run("proto field", func(t *testing.T) {
		msg := `json.parse(json.encode(TestAllTypes{single_double: double('NaN'), single_float: double('NaN')}), TestAllTypes).value()`
		for _, field := range []string{"single_double", "single_float"} {
			if out := eval(t, msg+`.`+field); !isNaN(out.Value()) {
				t.Errorf("%s got %v, wanted NaN", field, out)
			}
		}
	})
	t.Run("native struct field", func(t *testing.T) {
		out := eval(t, `json.parse(json.encode(ext.testNativeRoundTrip{f: double('NaN')}), ext.testNativeRoundTrip).value()`)
		if v := out.Value().(*testNativeRoundTrip); !math.IsNaN(v.F) {
			t.Errorf("got %v, wanted NaN field", v.F)
		}
	})
	t.Run("nan is case-sensitive", func(t *testing.T) {
		for _, in := range []string{`"nan"`, `"NAN"`, `"-NaN"`, `"+NaN"`, `" NaN"`, `NaN`} {
			if _, err := JSONParseWithType(nil, nil, in, types.DoubleType); err == nil {
				t.Errorf("JSONParseWithType(%s, double) got nil error, wanted error", in)
			}
		}
	})
}

func TestEncodersIsolatedProtoDescriptors(t *testing.T) {
	makeFileDesc := func(fileName, fieldName string, fieldType descpb.FieldDescriptorProto_Type) *descpb.FileDescriptorProto {
		return &descpb.FileDescriptorProto{
			Name:    proto.String(fileName),
			Package: proto.String("test.conflict"),
			Syntax:  proto.String("proto3"),
			MessageType: []*descpb.DescriptorProto{
				{
					Name: proto.String("Record"),
					Field: []*descpb.FieldDescriptorProto{
						{
							Name:     proto.String(fieldName),
							Number:   proto.Int32(1),
							Label:    descpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
							Type:     fieldType.Enum(),
							JsonName: proto.String(fieldName),
						},
					},
				},
			},
		}
	}

	fd1 := makeFileDesc("conflict_v1.proto", "alpha", descpb.FieldDescriptorProto_TYPE_STRING)
	fd2 := makeFileDesc("conflict_v2.proto", "beta", descpb.FieldDescriptorProto_TYPE_INT64)

	env1, err := cel.NewEnv(cel.OptionalTypes(), Encoders(), cel.TypeDescs(fd1))
	if err != nil {
		t.Fatalf("cel.NewEnv(fd1) failed: %v", err)
	}
	env2, err := cel.NewEnv(cel.OptionalTypes(), Encoders(), cel.TypeDescs(fd2))
	if err != nil {
		t.Fatalf("cel.NewEnv(fd2) failed: %v", err)
	}

	compile := func(env *cel.Env, expr string) cel.Program {
		t.Helper()
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("Compile(%q) failed: %v", expr, iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("Program(%q) failed: %v", expr, err)
		}
		return prg
	}

	programs := []cel.Program{
		compile(env1, `json.parse('{"alpha": "ok"}', test.conflict.Record).value().alpha == "ok"`),
		compile(env2, `json.parse('{"beta": 42}', test.conflict.Record).value().beta == 42`),
		compile(env1, `json.parseStrict('{"alpha": "ok"}', test.conflict.Record).value().alpha == "ok"`),
		compile(env2, `json.parseStrict('{"beta": 42}', test.conflict.Record).value().beta == 42`),
		compile(env1, `yaml.parse('alpha: ok', test.conflict.Record).value().alpha == "ok"`),
		compile(env2, `yaml.parse('beta: 42', test.conflict.Record).value().beta == 42`),
	}

	// Evaluate all programs concurrently across both environments to verify conflicting proto
	// descriptors stay isolated.
	var wg sync.WaitGroup
	for _, prg := range programs {
		wg.Go(func() {
			for range 20 {
				out, _, err := prg.Eval(cel.NoVars())
				if err != nil || out != types.True {
					t.Errorf("Eval() = (%v, %v), want (true, nil)", out, err)
					return
				}
			}
		})
	}
	wg.Wait()

	// Standalone Go helpers also stay isolated across providers with conflicting proto descriptors.
	recType := types.NewObjectType("test.conflict.Record")
	v1, err := JSONParseWithType(env1.CELTypeAdapter(), env1.CELTypeProvider(), `{"alpha": "ok"}`, recType)
	if err != nil {
		t.Fatalf("JSONParseWithType(env1) failed: %v", err)
	}
	if v1.(traits.Indexer).Get(types.String("alpha")) != types.String("ok") {
		t.Errorf("JSONParseWithType(env1) alpha = %v, want \"ok\"", v1)
	}
	v2, err := JSONParseStrictWithType(env2.CELTypeAdapter(), env2.CELTypeProvider(), `{"beta": 42}`, recType)
	if err != nil {
		t.Fatalf("JSONParseStrictWithType(env2) failed: %v", err)
	}
	if v2.(traits.Indexer).Get(types.String("beta")) != types.Int(42) {
		t.Errorf("JSONParseStrictWithType(env2) beta = %v, want 42", v2)
	}
	v2YAML, err := YAMLParseWithType(env2.CELTypeAdapter(), env2.CELTypeProvider(), "beta: 7", recType)
	if err != nil {
		t.Fatalf("YAMLParseWithType(env2) failed: %v", err)
	}
	if v2YAML.(traits.Indexer).Get(types.String("beta")) != types.Int(7) {
		t.Errorf("YAMLParseWithType(env2) beta = %v, want 7", v2YAML)
	}
}
