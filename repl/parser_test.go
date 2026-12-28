// Copyright 2022 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package repl

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseCommandSyntaxAccept(t *testing.T) {
	testCases := []string{
		"%exit",
		"%help",
		"%?",
		"%let id = 2",
		"%let .com.google.id = 2",
		"%arbitrary",
		"%arbitrary --flag --another-flag 'string arg'",
		"%arbitrary --flag--second 'a'",
		`%configure """%let foo : int = 42"""`,
		"%configure '''line1\nline2'''",
		// The following two cases only verify string/escape lexing; Parse trims outer
		// quotes without unescaping or stripping raw-string prefixes.
		`%configure r'raw\nstring' R"raw\tstring"`,
		`%configure '\a\b\f\n\r\t\v\"\'\\\?\x41\X42\u0041\U00000041\077\377'`,
		" ",
		"// comment only",
		"// leading comment\n%exit",
		"// leading comment\n1 + 2",
		"%let y : int = [1, 2, 3]",
		"%let y = // inline comment\n42",
		"%let fn (y : int) : int -> y + 10",
		"%let fn () : int -> 10",
		"%let fn (x:int, y : int) : int -> x + y",
		"%let x : Abstract<> = MakeAbstract()",
		"%let x : optional_type<int> = optional.of(42)",
		"%let com.google.fn (x:int, y : int) : int -> x + y",
		"%let my_map(x: map<int, ~T>) : list<map<int, ~T>> -> x.map(k, v, {k: v})",
		"%let int.plus (x: int) : int -> this + x",
		"%delete id",
		"%delete com.google.id",
		"%delete .com.google.id",
		"%delete id : int",
		"%delete int.fn(x:int): int",
		"%declare x : int",
		"%declare fn (x : int) : int",
		"%declare x", // accepted by grammar, rejected by Parse()
		"%compile 1 + 2",
		"%compile -1",
		"%parse 1 + 2",
		"%parse [1, 2, 3]",
		"%eval x + 2",
		"%eval 1 + 2",
		"%eval -1",
		"%eval -x",
		"%eval -- x",
		"%eval [1, 2, 3]",
		"%eval {'a': 1}",
		"%eval !true",
		"%eval true",
		"%eval false",
		"%eval null",
		"%eval (1 + 2)",
		"%eval --parse-only -- 1 + 2",
		"%eval --parse-only -- -1",
		"%eval --parse-only -- --x",
		"x + 2",
		"-1",
		"--x",
		"{'a-b': 1}.`a-b`",
	}
	for _, tc := range testCases {
		t.Run(tc, func(t *testing.T) {
			if _, _, err := parseCommandSyntax(tc); err != nil {
				t.Errorf("parseCommandSyntax(%q) got %v, expected nil", tc, err)
			}
		})
	}
}

func TestParseCommandSyntaxFields(t *testing.T) {
	tests := []struct {
		input string
		want  *parsedCmd
	}{
		{
			input: "%eval -- x",
			want:  &parsedCmd{kind: cmdEval, expr: "-- x"},
		},
		{
			input: "%eval --parse-only -- --x",
			want:  &parsedCmd{kind: cmdEval, flags: []string{"--parse-only"}, expr: "--x"},
		},
		{
			input: "%arbitrary --flag--second 'a'",
			want:  &parsedCmd{kind: cmdSimple, cmd: "arbitrary", args: []string{"--flag", "--second", "'a'"}},
		},
		{
			input: "// leading comment\n1 + 2",
			want:  &parsedCmd{kind: cmdEval, expr: "1 + 2"},
		},
		{
			input: "%let y = // inline comment\n42",
			want:  &parsedCmd{kind: cmdLetVar, id: "y", expr: "42"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			got, _, err := parseCommandSyntax(tc.input)
			if err != nil {
				t.Fatalf("parseCommandSyntax(%q) failed: %v", tc.input, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("parseCommandSyntax(%q) = %+v, want %+v", tc.input, got, tc.want)
			}
		})
	}
}

func TestParseCommandSyntaxReject(t *testing.T) {
	testCases := []string{
		"%",
		"% foo",
		"%1badid",
		"%help extra",
		"%? extra",
		"%declare 1",
		"%declare true : bool",
		"%declare null : null",
		"%declare x : int extra",
		"%declare fn (x: int)",        // return type required
		"%declare fn (x) : int",       // arg type required
		"%declare fn (x: int,) : int", // trailing comma
		"%let 1 = 2",
		"%let in = 1",
		"%let true = 1",
		"%let false = 1",
		"%let null = 1",
		"%let x = ",
		"%let x = // only comment",
		"%let fn(x : ~more_than_a_letter): int -> 1",
		"%let fn x : int : int -> x + 2", // parens required
		"%let fn (x : int) -> x + 2",     // return type required
		"%let fn (x : int,) : int -> x",  // trailing comma
		"%delete 1",
		"%delete x extra",
		"%compile",
		"%parse",
		"%eval",
		"%eval --parse-only",
		"%eval --parse-only --",
		"%eval --parse-only foo",
		"%eval --parse-only 1 + 2",
		"%eval -badflag foo",
		"%eval -parse-only foo",
		"%option -single",
		"%option --flag-123",
		"%option --flag-",
		"%option ---flag",
		"%option 'unterminated",
		"%option 'line1\nline2'",
		`%option """unterminated`,
		`%option '\z'`,
		`%option '\x1'`,
		`%option '\u123'`,
		`%option '\U1234567'`,
		`%option '\08'`,
		`%option '\400'`,
		`%option '\'`,
		"x{{", // won't parse as CEL expr
	}
	for _, tc := range testCases {
		t.Run(tc, func(t *testing.T) {
			if _, _, err := parseCommandSyntax(tc); err == nil {
				t.Errorf("parseCommandSyntax(%q) got nil, expected error", tc)
			}
		})
	}
}

func TestParseTypeSyntaxDepthLimit(t *testing.T) {
	nested := func(n int) string {
		return strings.Repeat("list<", n) + "int" + strings.Repeat(">", n)
	}
	if _, err := parseTypeSyntax(nested(maxTypeNestingDepth)); err != nil {
		t.Errorf("parseTypeSyntax(depth=%d) failed: %v", maxTypeNestingDepth, err)
	}
	_, err := parseTypeSyntax(nested(maxTypeNestingDepth + 1))
	if !errors.Is(err, errTypeNestingDepth) {
		t.Errorf("parseTypeSyntax(depth=%d) got err %v, want %v", maxTypeNestingDepth+1, err, errTypeNestingDepth)
	}
}

func TestParseRejectsSemanticErrors(t *testing.T) {
	for _, input := range []string{
		"%eval --badflag -- foo",
		"%declare x",
		"%declare x : int<string>",
	} {
		t.Run(input, func(t *testing.T) {
			if _, _, err := parseCommandSyntax(input); err != nil {
				t.Fatalf("parseCommandSyntax(%q) failed unexpectedly: %v", input, err)
			}
			if _, err := Parse(input); err == nil {
				t.Errorf("Parse(%q) succeeded, want semantic error", input)
			}
		})
	}
	for _, input := range []string{
		"int<>",
		"int<string>",
		"timestamp<>",
		"list",
		"map<int>",
	} {
		t.Run("type/"+input, func(t *testing.T) {
			if _, err := parseTypeSyntax(input); err != nil {
				t.Fatalf("parseTypeSyntax(%q) failed unexpectedly: %v", input, err)
			}
			if _, err := ParseType(input); err == nil {
				t.Errorf("ParseType(%q) succeeded, want semantic error", input)
			}
		})
	}
}

func TestUsageAttribution(t *testing.T) {
	// A command whose name starts with "%let" must not receive %let usage.
	_, err := Parse("%letter 123")
	if err == nil {
		t.Fatal("Parse(\"%letter 123\") got nil, expected error")
	}
	if strings.Contains(err.Error(), letUsage) {
		t.Errorf("Parse(\"%%letter 123\") unexpectedly included letUsage:\n%v", err)
	}

	// Leading comments before %let should still report %let usage on syntax errors.
	_, err = Parse("// comment\n%let 1 = 2")
	if err == nil {
		t.Fatal("Parse(\"// comment\\n%let 1 = 2\") got nil, expected error")
	}
	if !strings.Contains(err.Error(), letUsage) {
		t.Errorf("Parse(\"// comment\\n%%let 1 = 2\") missing letUsage:\n%v", err)
	}
}
