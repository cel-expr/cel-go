// Copyright 2023 Google LLC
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

package cel

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"cel.dev/cel-go/common"
	"cel.dev/cel-go/common/ast"
	celenv "cel.dev/cel-go/common/env"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/test"
)

func TestValidateDurationLiterals(t *testing.T) {
	env, err := NewEnv(
		Variable("x", types.StringType),
		ASTValidators(ValidateDurationLiterals()))
	if err != nil {
		t.Fatalf("NewEnv(ValidateDurationLiterals()) failed: %v", err)
	}

	tests := []struct {
		expr string
		iss  string
	}{
		{
			expr: `duration('1')`,
			iss: `ERROR: <input>:1:10: invalid duration argument: type conversion error from 'string' to 'google.protobuf.Duration'
			| duration('1')
			| .........^`,
		},
		{
			expr: `duration('1d')`,
			iss: `ERROR: <input>:1:10: invalid duration argument: type conversion error from 'string' to 'google.protobuf.Duration'
			| duration('1d')
			| .........^`,
		},
		{
			expr: "duration('1us')\n < duration('1nns')",
			iss: `ERROR: <input>:2:13: invalid duration argument: type conversion error from 'string' to 'google.protobuf.Duration'
			|  < duration('1nns')
			| ............^`,
		},
		{
			expr: `duration('2h3m4s5us')`,
		},
		{
			expr: `duration(x)`,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := env.Compile(tc.expr)
			if tc.iss != "" {
				if iss.Err() == nil {
					t.Fatalf("e.Compile(%v) returned ast, expected error: %v", tc.expr, tc.iss)
				}
				if !test.Compare(iss.Err().Error(), tc.iss) {
					t.Fatalf("e.Compile(%v) returned %v, expected error: %v", tc.expr, iss.Err(), tc.iss)
				}
				return
			}
			if iss.Err() != nil {
				t.Fatalf("e.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
		})
	}
}

func TestValidateTimestampLiterals(t *testing.T) {
	env, err := NewEnv(
		Variable("x", types.StringType),
		ASTValidators(ValidateTimestampLiterals()))
	if err != nil {
		t.Fatalf("NewEnv(ValidateTimestampLiterals()) failed: %v", err)
	}

	tests := []struct {
		expr string
		iss  string
	}{
		{
			expr: `timestamp('1000-00-00T00:00:00Z')`,
			iss: `ERROR: <input>:1:11: invalid timestamp argument: invalid RFC 3339 timestamp "1000-00-00T00:00:00Z"
			| timestamp('1000-00-00T00:00:00Z')
			| ..........^`,
		},
		{
			expr: `timestamp('1000-01-01T00:00:00ZZ')`,
			iss: `ERROR: <input>:1:11: invalid timestamp argument: invalid RFC 3339 timestamp "1000-01-01T00:00:00ZZ"
			| timestamp('1000-01-01T00:00:00ZZ')
			| ..........^`,
		},
		{
			expr: `timestamp('1000-01-01T00:00:00Z')`,
		},
		{
			expr: `timestamp(-6213559680)`, // min unix epoch time.
		},
		{
			expr: `timestamp(-62135596801)`,
			iss: `ERROR: <input>:1:11: invalid timestamp argument: timestamp overflow
			| timestamp(-62135596801)
			| ..........^`,
		},
		{
			expr: `timestamp(x)`,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := env.Compile(tc.expr)
			if tc.iss != "" {
				if iss.Err() == nil {
					t.Fatalf("e.Compile(%v) returned ast, expected error: %v", tc.expr, tc.iss)
				}
				if !test.Compare(iss.Err().Error(), tc.iss) {
					t.Fatalf("e.Compile(%v) returned %v, expected error: %v", tc.expr, iss.Err(), tc.iss)
				}
				return
			}
			if iss.Err() != nil {
				t.Fatalf("e.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
		})
	}
}

func TestValidateRegexLiterals(t *testing.T) {
	env, err := NewEnv(
		Variable("x", types.StringType),
		ASTValidators(ValidateRegexLiterals()))
	if err != nil {
		t.Fatalf("NewEnv(ValidateRegexLiterals()) failed: %v", err)
	}

	tests := []struct {
		expr string
		iss  string
	}{
		{
			expr: `'hello'.matches('el*')`,
		},
		{
			expr: `'hello'.matches('x++')`,
			iss: `
			ERROR: <input>:1:17: invalid matches argument: error parsing regexp: invalid nested repetition operator: ` + "`++`" + `
             | 'hello'.matches('x++')
             | ................^`,
		},
		{
			expr: `'hello'.matches('(?<name%>el*)')`,
			iss: `
			ERROR: <input>:1:17: invalid matches argument: error parsing regexp: invalid named capture: ` + "`(?<name%>`" + `
			 | 'hello'.matches('(?<name%>el*)')
			 | ................^`,
		},
		{
			expr: `'hello'.matches('??el*')`,
			iss: `
			ERROR: <input>:1:17: invalid matches argument: error parsing regexp: missing argument to repetition operator: ` + "`??`" + `
             | 'hello'.matches('??el*')
             | ................^`,
		},
		{
			expr: `'hello'.matches(x)`,
		},
		{
			expr: `matches('(', 'a')`,
		},
		{
			expr: `matches('hello', 'x++')`,
			iss: `
			ERROR: <input>:1:18: invalid matches argument: error parsing regexp: invalid nested repetition operator: ` + "`++`" + `
             | matches('hello', 'x++')
             | .................^`,
		},
		{
			expr: `matches(x, '(')`,
			iss: `
			ERROR: <input>:1:12: invalid matches argument: error parsing regexp: missing closing ): ` + "`(`" + `
             | matches(x, '(')
             | ...........^`,
		},
		{
			expr: `matches('hello', x)`,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := env.Compile(tc.expr)
			if tc.iss != "" {
				if iss.Err() == nil {
					t.Fatalf("e.Compile(%v) returned ast, expected error: %v", tc.expr, tc.iss)
				}
				if !test.Compare(iss.Err().Error(), tc.iss) {
					t.Fatalf("e.Compile(%v) returned %v, expected error: %v", tc.expr, iss.Err(), tc.iss)
				}
				return
			}
			if iss.Err() != nil {
				t.Fatalf("e.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
		})
	}
}

func TestValidateRegexProgramSizeLimit(t *testing.T) {
	opts := []EnvOption{
		Variable("x", types.StringType),
		ASTValidators(ValidateRegexProgramSizeLimit(5)),
	}

	tests := []struct {
		expr string
		iss  string
	}{
		{
			expr: `'hello'.matches('el*')`,
		},
		{
			expr: `'hello'.matches('(a|b)*[0-9]+')`,
			iss: `
			ERROR: <input>:1:17: regex program size 8 exceeds limit of 5
             | 'hello'.matches('(a|b)*[0-9]+')
             | ................^`,
		},
		{
			expr: `'hello'.matches(x)`,
		},
		// Global matches(string, pattern) calls take the pattern as their second argument.
		{
			expr: `matches('hello', 'el*')`,
		},
		{
			expr: `matches('hello', '(a|b)*[0-9]+')`,
			iss: `
			ERROR: <input>:1:18: regex program size 8 exceeds limit of 5
             | matches('hello', '(a|b)*[0-9]+')
             | .................^`,
		},
		{
			// The string being matched is not a pattern, so it is not limited.
			expr: `matches('(a|b)*[0-9]+', x)`,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, err := Compile(tc.expr, opts...)
			if tc.iss != "" {
				if err == nil {
					t.Fatalf("Compile(%v) returned ast, expected error: %v", tc.expr, tc.iss)
				}
				if !test.Compare(err.Error(), tc.iss) {
					t.Fatalf("Compile(%v) returned %v, expected error: %v", tc.expr, err, tc.iss)
				}
				return
			}
			if err != nil {
				t.Fatalf("Compile(%v) failed: %v", tc.expr, err)
			}
		})
	}
}

func TestValidateRegexProgramSizeLimitToConfig(t *testing.T) {
	val := ValidateRegexProgramSizeLimit(5)
	cfg := val.(ConfigurableASTValidator).ToConfig()
	if cfg.Name != regexProgramSizeLimitValidatorName {
		t.Errorf("ToConfig().Name = %s, wanted %s", cfg.Name, regexProgramSizeLimitValidatorName)
	}
	if limit, ok := cfg.ConfigValue("limit"); !ok || limit != 5 {
		t.Errorf("ToConfig().ConfigValue('limit') = %v, wanted 5", limit)
	}
}

func TestValidateRegexProgramSizeLimitFactory(t *testing.T) {
	val := ValidateRegexProgramSizeLimit(5)
	cfg := val.(ConfigurableASTValidator).ToConfig()
	fac, ok := astValidatorFactories()[regexProgramSizeLimitValidatorName]
	if !ok {
		t.Fatalf("missing factory for %s", regexProgramSizeLimitValidatorName)
	}
	vFromCfg, err := fac(cfg)
	if err != nil {
		t.Fatalf("fac(cfg) failed: %v", err)
	}
	if vFromCfg.Name() != regexProgramSizeLimitValidatorName {
		t.Errorf("vFromCfg.Name() = %s, wanted %s", vFromCfg.Name(), regexProgramSizeLimitValidatorName)
	}
}

func TestValidateHomogeneousAggregateLiterals(t *testing.T) {
	env, err := NewCustomEnv(
		Variable("name", StringType),
		Function(operators.In,
			Overload(overloads.InList, []*Type{StringType, ListType(StringType)}, BoolType,
				BinaryBinding(func(lhs, rhs ref.Val) ref.Val {
					return rhs.(traits.Container).Contains(lhs)
				}),
			),
			Overload(overloads.InMap, []*Type{StringType, MapType(StringType, BoolType)}, BoolType,
				BinaryBinding(func(lhs, rhs ref.Val) ref.Val {
					return rhs.(traits.Container).Contains(lhs)
				}),
			),
		),
		OptionalTypes(),
		HomogeneousAggregateLiterals(),
		ASTValidators(ValidateHomogeneousAggregateLiterals()),
	)
	if err != nil {
		t.Fatalf("NewCustomEnv() failed: %v", err)
	}

	tests := []struct {
		expr string
		iss  string
	}{
		{
			expr: `name in ['hello', 0]`,
			iss: `
			ERROR: <input>:1:19: expected type 'string' but found 'int'
             | name in ['hello', 0]
             | ..................^`,
		},
		{
			expr: `{'hello':'world', 1:'!'}`,
			iss: `
			ERROR: <input>:1:19: expected type 'string' but found 'int'
             | {'hello':'world', 1:'!'}
             | ..................^`,
		},
		{
			expr: `name in {'hello':'world', 'goodbye':true}`,
			iss: `
			ERROR: <input>:1:37: expected type 'string' but found 'bool'
             | name in {'hello':'world', 'goodbye':true}
             | ....................................^`,
		},
		{
			expr: `name in ['hello', 'world']`,
		},
		{
			expr: `name in ['hello', ?optional.ofNonZeroValue('')]`,
		},
		{
			expr: `name in [?optional.ofNonZeroValue(''), 'hello', ?optional.of('')]`,
		},
		{
			expr: `name in {'hello': false, 'world': true}`,
		},
		{
			expr: `{'hello': false, ?'world': optional.ofNonZeroValue(true)}`,
		},
		{
			expr: `{?'hello': optional.ofNonZeroValue(false), 'world': true}`,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := env.Compile(tc.expr)
			if tc.iss != "" {
				if iss.Err() == nil {
					t.Fatalf("e.Compile(%v) returned ast, expected error: %v", tc.expr, tc.iss)
				}
				if !test.Compare(iss.Err().Error(), tc.iss) {
					t.Fatalf("e.Compile(%v) returned %v, expected error: %v", tc.expr, iss.Err(), tc.iss)
				}
				return
			}
			if iss.Err() != nil {
				t.Fatalf("e.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
		})
	}
}

func TestValidateHomogeneousAggregateLiteralsOptionalDyn(t *testing.T) {
	env, err := NewEnv(
		Variable("any_val", AnyType),
		OptionalTypes(),
		HomogeneousAggregateLiterals(),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	tests := []struct {
		expr string
		iss  string
	}{
		{
			expr: `[?dyn(1)]`,
		},
		{
			expr: `[?dyn(1), ?dyn('hello')]`,
		},
		{
			expr: `[?dyn(1), dyn('hello')]`,
		},
		{
			expr: `[dyn('hello'), ?dyn(1)]`,
		},
		{
			expr: `{?'k': dyn(1)}`,
		},
		{
			expr: `{?'k1': dyn(1), ?'k2': dyn('hello')}`,
		},
		{
			expr: `{?'k1': dyn(1), 'k2': dyn('hello')}`,
		},
		{
			expr: `{'k1': dyn('hello'), ?'k2': dyn(1)}`,
		},
		{
			expr: `[?any_val]`,
		},
		{
			expr: `{?'k': any_val}`,
		},
		{
			expr: `[?dyn(1), 2]`,
			iss: `
			ERROR: <input>:1:11: expected type 'dyn' but found 'int'
             | [?dyn(1), 2]
             | ..........^`,
		},
		{
			expr: `[1, ?dyn(2)]`,
			iss: `
			ERROR: <input>:1:9: expected type 'int' but found 'dyn'
             | [1, ?dyn(2)]
             | ........^`,
		},
		{
			expr: `[?optional.of(1), ?dyn(2)]`,
			iss: `
			ERROR: <input>:1:23: expected type 'int' but found 'dyn'
             | [?optional.of(1), ?dyn(2)]
             | ......................^`,
		},
		{
			expr: `{?'k1': dyn(1), 'k2': 2}`,
			iss: `
			ERROR: <input>:1:23: expected type 'dyn' but found 'int'
             | {?'k1': dyn(1), 'k2': 2}
             | ......................^`,
		},
		{
			expr: `{'k1': 1, ?'k2': dyn(2)}`,
			iss: `
			ERROR: <input>:1:21: expected type 'int' but found 'dyn'
             | {'k1': 1, ?'k2': dyn(2)}
             | ....................^`,
		},
		{
			expr: `{?'k1': optional.of(1), ?'k2': dyn(2)}`,
			iss: `
			ERROR: <input>:1:35: expected type 'int' but found 'dyn'
             | {?'k1': optional.of(1), ?'k2': dyn(2)}
             | ..................................^`,
		},
		{
			expr: `[?any_val, 1]`,
			iss: `
			ERROR: <input>:1:12: expected type 'any' but found 'int'
             | [?any_val, 1]
             | ...........^`,
		},
		{
			expr: `{?'k1': any_val, 'k2': 1}`,
			iss: `
			ERROR: <input>:1:24: expected type 'any' but found 'int'
             | {?'k1': any_val, 'k2': 1}
             | .......................^`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := env.Compile(tc.expr)
			if tc.iss != "" {
				if iss.Err() == nil {
					t.Fatalf("env.Compile(%q) returned ast, expected error: %v", tc.expr, tc.iss)
				}
				if !test.Compare(iss.Err().Error(), tc.iss) {
					t.Fatalf("env.Compile(%q) returned %v, expected error: %v", tc.expr, iss.Err(), tc.iss)
				}
				return
			}
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
			}
		})
	}
}

func TestValidateHomogeneousAggregateLiteralsNonOptionalASTTypes(t *testing.T) {
	env, err := NewEnv(OptionalTypes())
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	validator := ValidateHomogeneousAggregateLiterals()
	cfg := newValidatorConfig()

	// Unchecked AST has an empty TypeMap (all GetType calls return dyn) and should not panic.
	parsed, iss := env.Parse(`[?1, ?'a'] == [{?'k': 1}]`)
	if iss.Err() != nil {
		t.Fatalf("env.Parse() failed: %v", iss.Err())
	}
	valIss := NewIssuesWithSourceInfo(common.NewErrors(parsed.Source()), parsed.NativeRep().SourceInfo())
	validator.Validate(env, cfg, parsed.NativeRep(), valIss)
	if valIss.Err() != nil {
		t.Fatalf("Validate() on unchecked AST failed: %v", valIss.Err())
	}

	// Non-optional parameterized types at an optional index or map entry in a constructed AST
	// should not be unwrapped as if they were optional_type(T).
	parsedList, iss := env.Parse(`[1, ?[1]]`)
	if iss.Err() != nil {
		t.Fatalf("env.Parse() failed: %v", iss.Err())
	}
	elems := parsedList.NativeRep().Expr().AsList().Elements()
	checkedList := ast.NewCheckedAST(parsedList.NativeRep(), map[int64]*Type{
		elems[0].ID(): IntType,
		elems[1].ID(): ListType(IntType),
	}, map[int64]*ast.ReferenceInfo{})
	valIss = NewIssuesWithSourceInfo(common.NewErrors(parsedList.Source()), checkedList.SourceInfo())
	validator.Validate(env, cfg, checkedList, valIss)
	if valIss.Err() == nil {
		t.Fatal("Validate() on [1, ?[1]] with list(int) at optional index succeeded, wanted type mismatch error")
	}

	parsedMap, iss := env.Parse(`{'a': 1, ?'b': [1]}`)
	if iss.Err() != nil {
		t.Fatalf("env.Parse() failed: %v", iss.Err())
	}
	entries := parsedMap.NativeRep().Expr().AsMap().Entries()
	entry0, entry1 := entries[0].AsMapEntry(), entries[1].AsMapEntry()
	checkedMap := ast.NewCheckedAST(parsedMap.NativeRep(), map[int64]*Type{
		entry0.Key().ID():   StringType,
		entry0.Value().ID(): IntType,
		entry1.Key().ID():   StringType,
		entry1.Value().ID(): ListType(IntType),
	}, map[int64]*ast.ReferenceInfo{})
	valIss = NewIssuesWithSourceInfo(common.NewErrors(parsedMap.Source()), checkedMap.SourceInfo())
	validator.Validate(env, cfg, checkedMap, valIss)
	if valIss.Err() == nil {
		t.Fatal("Validate() on {'a': 1, ?'b': [1]} with list(int) at optional entry succeeded, wanted type mismatch error")
	}

	// An unparameterized optional_type in a constructed AST should not panic.
	bareOptType := OpaqueType("optional_type")
	checkedBareOpt := ast.NewCheckedAST(parsedList.NativeRep(), map[int64]*Type{
		elems[0].ID(): bareOptType,
		elems[1].ID(): bareOptType,
	}, map[int64]*ast.ReferenceInfo{})
	valIss = NewIssuesWithSourceInfo(common.NewErrors(parsedList.Source()), checkedBareOpt.SourceInfo())
	validator.Validate(env, cfg, checkedBareOpt, valIss)
	if valIss.Err() != nil {
		t.Fatalf("Validate() on unparameterized optional_type failed: %v", valIss.Err())
	}
}

func TestValidateComprehensionNestingLimit(t *testing.T) {
	env, err := NewEnv(
		ASTValidators(ValidateComprehensionNestingLimit(2)),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	tests := []struct {
		expr string
		iss  string
	}{
		{
			expr: `[1, 2, 3].exists(i, i < 1)`,
		},
		{
			expr: `[1, 2, 3].exists(i, [4, 5, 6].filter(j, j % i != 0).size() > 0)`,
		},
		{
			// three comprehensions, but not three levels deep
			expr: `[1, 2, 3].exists(i, [4, 5, 6].filter(j, j % i != 0).size() > 0) && [1, 2, 3].exists(i, i < 1)`,
		},
		{
			// the empty iteration range in [].all(k, k) does not impact the actual runtime complexity,
			// so it does not trip the comprehension limit.
			expr: `[1, 2, 3].exists(i, [4, 5, 6].filter(j, [].all(k, k) && j % i != 0).size() > 0)`,
		},
		{
			// three comprehensions, three levels deep
			expr: `[1, 2, 3].map(i, [4, 5, 6].map(j, [7, 8, 9].map(k, i * j * k)))`,
			iss: `
			ERROR: <input>:1:48: comprehension exceeds nesting and chaining limit
             | [1, 2, 3].map(i, [4, 5, 6].map(j, [7, 8, 9].map(k, i * j * k)))
             | ...............................................^`,
		},
		{
			// four levels deep: only the comprehension where the limit is first exceeded is
			// reported, not the one nested within it.
			expr: `[1].all(a, [1].all(b, [1].all(c, [1].all(d, true))))`,
			iss: `
			ERROR: <input>:1:30: comprehension exceeds nesting and chaining limit
             | [1].all(a, [1].all(b, [1].all(c, [1].all(d, true))))
             | .............................^`,
		},
		{
			// an empty-range comprehension within the offending comprehension is not reported.
			expr: `[1].all(a, [1].all(b, [1].all(c, [].all(d, true))))`,
			iss: `
			ERROR: <input>:1:30: comprehension exceeds nesting and chaining limit
             | [1].all(a, [1].all(b, [1].all(c, [].all(d, true))))
             | .............................^`,
		},
		{
			// separate violations in separate branches are each reported.
			expr: `[1].all(a, [1].all(b, [1].all(c, true)) && [1].all(b, [1].all(c, true)))`,
			iss: `
			ERROR: <input>:1:30: comprehension exceeds nesting and chaining limit
             | [1].all(a, [1].all(b, [1].all(c, true)) && [1].all(b, [1].all(c, true)))
             | .............................^
            ERROR: <input>:1:62: comprehension exceeds nesting and chaining limit
             | [1].all(a, [1].all(b, [1].all(c, true)) && [1].all(b, [1].all(c, true)))
             | .............................................................^`,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := env.Compile(tc.expr)
			if tc.iss != "" {
				if iss.Err() == nil {
					t.Fatalf("e.Compile(%v) returned ast, expected error: %v", tc.expr, tc.iss)
				}
				if !test.Compare(iss.Err().Error(), tc.iss) {
					t.Fatalf("e.Compile(%v) returned %v, expected error: %v", tc.expr, iss.Err(), tc.iss)
				}
				return
			}
			if iss.Err() != nil {
				t.Fatalf("e.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
		})
	}
}

func TestExtendedValidations(t *testing.T) {
	env, err := NewEnv(
		Variable("x", types.StringType),
		ExtendedValidations(),
	)
	if err != nil {
		t.Fatalf("NewEnv(ExtendedValidations()) failed: %v", err)
	}
	tests := []struct {
		expr string
		iss  string
	}{
		{
			expr: `x in ['hello', 0] 
			&& duration(x) < duration('1d') 
			&& timestamp(x) != timestamp('1000-01-00T00:00:00Z')
			&& x.matches('x++')`,
			iss: `
			ERROR: <input>:1:16: expected type 'string' but found 'int'
             | x in ['hello', 0] 
             | ...............^
            ERROR: <input>:2:30: invalid duration argument: type conversion error from 'string' to 'google.protobuf.Duration'
             |    && duration(x) < duration('1d') 
             | .............................^
            ERROR: <input>:3:33: invalid timestamp argument: invalid RFC 3339 timestamp "1000-01-00T00:00:00Z"
             |    && timestamp(x) != timestamp('1000-01-00T00:00:00Z')
             | ................................^
            ERROR: <input>:4:17: invalid matches argument: error parsing regexp: invalid nested repetition operator: ` + "`++`" + `
             |    && x.matches('x++')
             | ................^`,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := env.Compile(tc.expr)
			if tc.iss != "" {
				if iss.Err() == nil {
					t.Fatalf("e.Compile(%v) returned ast, expected error: %v", tc.expr, tc.iss)
				}
				if !test.Compare(iss.Err().Error(), tc.iss) {
					t.Fatalf("e.Compile(%v) returned %v, expected error: %v", tc.expr, iss.Err(), tc.iss)
				}
				return
			}
			if iss.Err() != nil {
				t.Fatalf("e.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
		})
	}
}

func TestValidatorConfig(t *testing.T) {
	config := newValidatorConfig()
	result := config.GetOrDefault("ext.validate.custom", 2)
	if result != 2 {
		t.Errorf("config.GetOrDefault() got %v, wanted default of 2", result)
	}
	result = config.GetOrDefault(HomogeneousAggregateLiteralExemptFunctions, []string{})
	if reflect.TypeOf(result) != reflect.TypeFor[[]string]() {
		t.Errorf("config.GetOrDefault() got %T, wanted type %T", result, []string{})
	}
	err := config.Set(HomogeneousAggregateLiteralExemptFunctions, []string{"_==_"})
	if err != nil {
		t.Errorf("config.Set() failed: %v", err)
	}
	err = config.Set(HomogeneousAggregateLiteralExemptFunctions, map[string]any{})
	if err == nil {
		t.Error("config.Set() with incorrect value type did not fail")
	}
}

func TestOverrideValidator(t *testing.T) {
	// Base environment configured with comprehension nesting limit of 2.
	baseEnv, err := NewEnv(
		ASTValidators(ValidateComprehensionNestingLimit(2)),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	expr := `[1, 2, 3].map(i, [4, 5, 6].map(j, [7, 8, 9].map(k, i * j * k)))`

	// Fails in base environment with limit 2.
	_, iss := baseEnv.Compile(expr)
	if iss.Err() == nil {
		t.Fatalf("baseEnv.Compile() succeeded, expected nesting limit error")
	}

	// Extend environment overriding limit to 3.
	extEnv, err := baseEnv.Extend(
		ASTValidators(ValidateComprehensionNestingLimit(3)),
	)
	if err != nil {
		t.Fatalf("baseEnv.Extend() failed: %v", err)
	}

	// Succeeds in extended environment with limit 3.
	_, iss = extEnv.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("extEnv.Compile() failed: %v", iss.Err())
	}

	// Verify base environment still fails (immutability check).
	_, iss = baseEnv.Compile(expr)
	if iss.Err() == nil {
		t.Fatalf("baseEnv.Compile() succeeded after Extend, expected baseEnv to remain unchanged")
	}

	// Extend environment overriding limit to 1 (stricter limit).
	stricterEnv, err := extEnv.Extend(
		ASTValidators(ValidateComprehensionNestingLimit(1)),
	)
	if err != nil {
		t.Fatalf("extEnv.Extend() failed: %v", err)
	}

	expr2 := `[1, 2, 3].exists(i, [4, 5, 6].filter(j, j % i != 0).size() > 0)`
	// 2 levels deep: succeeds in extEnv (limit 3), fails in stricterEnv (limit 1).
	_, iss = extEnv.Compile(expr2)
	if iss.Err() != nil {
		t.Fatalf("extEnv.Compile() for 2 levels failed: %v", iss.Err())
	}
	_, iss = stricterEnv.Compile(expr2)
	if iss.Err() == nil {
		t.Fatalf("stricterEnv.Compile() for 2 levels succeeded, expected error")
	}
}

func TestOverrideValidatorFromConfig(t *testing.T) {
	baseEnv, err := NewEnv(
		ASTValidators(ValidateComprehensionNestingLimit(2)),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	conf := celenv.NewConfig("override_validator").
		AddValidators(celenv.NewValidator(nestingLimitValidatorName).SetConfig(map[string]any{"limit": 3}))

	extEnv, err := baseEnv.Extend(FromConfig(conf))
	if err != nil {
		t.Fatalf("baseEnv.Extend(FromConfig) failed: %v", err)
	}

	expr := `[1, 2, 3].map(i, [4, 5, 6].map(j, [7, 8, 9].map(k, i * j * k)))`
	_, iss := extEnv.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("extEnv.Compile() failed: %v", iss.Err())
	}
}

func TestOverrideValidatorPreservesOrder(t *testing.T) {
	v1 := ValidateDurationLiterals()
	v2 := ValidateComprehensionNestingLimit(2)
	v3 := ValidateTimestampLiterals()

	env1, err := NewEnv(ASTValidators(v1, v2, v3))
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	v2New := ValidateComprehensionNestingLimit(5)
	env2, err := env1.Extend(ASTValidators(v2New))
	if err != nil {
		t.Fatalf("Extend() failed: %v", err)
	}

	// The default limit validators come first; overriding the comprehension nesting limit replaces
	// the default in place.
	validators := env2.Validators()
	wantNames := []string{
		v2.Name(),
		bindNestingLimitValidatorName,
		v1.Name(),
		v3.Name(),
	}
	if len(validators) != len(wantNames) {
		t.Fatalf("got %d validators, wanted %d", len(validators), len(wantNames))
	}
	for i, want := range wantNames {
		if validators[i].Name() != want {
			t.Errorf("validators[%d].Name() got %q, wanted %q", i, validators[i].Name(), want)
		}
	}
	if val, ok := validators[0].(nestingLimitValidator); !ok || val.limit != 5 {
		t.Fatalf("expected overridden nesting limit validator with limit 5, got %v", validators[0])
	}
}

// testBindMacro mirrors the ext.Bindings() cel.bind() macro, which cannot be imported here.
var testBindMacro = ReceiverMacro("bind", 3,
	func(mef MacroExprFactory, target ast.Expr, args []ast.Expr) (ast.Expr, *common.Error) {
		if target.Kind() != ast.IdentKind || target.AsIdent() != "cel" {
			return nil, nil
		}
		return mef.NewComprehension(
			mef.NewList(),
			unusedIterVar,
			args[0].AsIdent(),
			args[1],
			mef.NewLiteral(types.False),
			mef.NewIdent(args[0].AsIdent()),
			args[2],
		), nil
	})

// nestedAll returns an expression with depth nested comprehensions, each in the loop body of the
// one before it.
func nestedAll(depth int) string {
	expr := "true"
	for i := 0; i < depth; i++ {
		expr = fmt.Sprintf("[1].all(x%d, %s)", i, expr)
	}
	return expr
}

// chainedComprehensions returns an expression with length comprehensions, each the iteration range
// of the one after it.
func chainedComprehensions(length int) string {
	expr := "[1]"
	for i := 0; i < length-1; i++ {
		expr = fmt.Sprintf("%s.map(x%d, x%d + 1)", expr, i, i)
	}
	return fmt.Sprintf("%s.exists(y, y > 0)", expr)
}

// nestedBind returns an expression with depth cel.bind() calls, each in the result of the one
// before it.
func nestedBind(depth int) string {
	expr := "1"
	for i := 0; i < depth; i++ {
		expr = fmt.Sprintf("cel.bind(v%d, %d, %s)", i, i, expr)
	}
	return expr
}

// chainedBind returns an expression with length cel.bind() calls, each in the value bound by the
// one after it.
func chainedBind(length int) string {
	expr := "1"
	for i := 0; i < length; i++ {
		expr = fmt.Sprintf("cel.bind(v%d, %s, v%d + 1)", i, expr, i)
	}
	return expr
}

// chainedOptMap returns an expression with length chained optMap() calls on recv. Each call on a
// computed receiver binds the receiver to a hidden local variable as well as binding x.
func chainedOptMap(recv string, length int) string {
	expr := recv
	for i := 0; i < length; i++ {
		expr = fmt.Sprintf("%s.optMap(x, x + 1)", expr)
	}
	return expr
}

// nestedOptFlatMap returns an expression with depth optFlatMap() calls on recv, each in the
// function of the one before it. Each call on a computed receiver also binds the receiver to a
// hidden local variable.
func nestedOptFlatMap(recv string, depth int) string {
	expr := "optional.of(1)"
	for i := depth - 1; i >= 0; i-- {
		expr = fmt.Sprintf("%s.optFlatMap(v%d, %s)", recv, i, expr)
	}
	return expr
}

func TestDefaultNestingLimits(t *testing.T) {
	const (
		compErr = "comprehension exceeds nesting and chaining limit"
		bindErr = "local variable exceeds nesting and chaining limit"
	)
	tests := []struct {
		name    string
		envOpts []EnvOption
		extOpts []EnvOption
		expr    string
		wantErr string
	}{
		// Comprehensions, nested or chained, share one limit.
		{
			name: "nested comprehensions at default limit",
			expr: nestedAll(DefaultComprehensionNestingLimit),
		},
		{
			name:    "nested comprehensions exceed default limit",
			expr:    nestedAll(DefaultComprehensionNestingLimit + 1),
			wantErr: compErr,
		},
		{
			name: "chained comprehensions at default limit",
			expr: chainedComprehensions(DefaultComprehensionNestingLimit),
		},
		{
			name:    "chained comprehensions exceed default limit",
			expr:    chainedComprehensions(DefaultComprehensionNestingLimit + 1),
			wantErr: compErr,
		},
		{
			name: "nested and chained comprehensions at default limit",
			expr: fmt.Sprintf("[1].all(a, [1].all(b, %s))",
				chainedComprehensions(DefaultComprehensionNestingLimit-2)),
		},
		{
			name: "nested and chained comprehensions exceed default limit",
			expr: fmt.Sprintf("[1].all(a, [1].all(b, %s))",
				chainedComprehensions(DefaultComprehensionNestingLimit-1)),
			wantErr: compErr,
		},
		{
			name: "comprehensions in separate branches count separately",
			expr: fmt.Sprintf("%s && %s",
				nestedAll(DefaultComprehensionNestingLimit),
				chainedComprehensions(DefaultComprehensionNestingLimit)),
		},
		{
			name: "binds do not count toward comprehension limit",
			expr: fmt.Sprintf("cel.bind(a, 1, cel.bind(b, 2, %s))",
				nestedAll(DefaultComprehensionNestingLimit)),
		},
		{
			name:    "comprehension limit raised via extend",
			extOpts: []EnvOption{ASTValidators(ValidateComprehensionNestingLimit(10))},
			expr:    chainedComprehensions(DefaultComprehensionNestingLimit + 1),
		},
		{
			name:    "comprehension limit lowered via extend",
			extOpts: []EnvOption{ASTValidators(ValidateComprehensionNestingLimit(1))},
			expr:    nestedAll(2),
			wantErr: compErr,
		},
		{
			name:    "comprehension limit disabled",
			extOpts: []EnvOption{ASTValidators(ValidateComprehensionNestingLimit(-1))},
			expr:    nestedAll(20) + " && " + chainedComprehensions(20),
		},
		{
			name:    "comprehension limit zero disallows comprehensions",
			extOpts: []EnvOption{ASTValidators(ValidateComprehensionNestingLimit(0))},
			expr:    nestedAll(1),
			wantErr: compErr,
		},
		{
			name:    "comprehension limit set at construction",
			envOpts: []EnvOption{ASTValidators(ValidateComprehensionNestingLimit(2))},
			expr:    chainedComprehensions(3),
			wantErr: compErr,
		},

		// Local variables, nested or chained, share one limit.
		{
			name: "nested binds at default limit",
			expr: nestedBind(DefaultBindNestingLimit),
		},
		{
			name:    "nested binds exceed default limit",
			expr:    nestedBind(DefaultBindNestingLimit + 1),
			wantErr: bindErr,
		},
		{
			name: "chained binds at default limit",
			expr: chainedBind(DefaultBindNestingLimit),
		},
		{
			name:    "chained binds exceed default limit",
			expr:    chainedBind(DefaultBindNestingLimit + 1),
			wantErr: bindErr,
		},
		{
			name: "nested and chained binds at default limit",
			expr: fmt.Sprintf("cel.bind(a, 1, cel.bind(b, 2, %s))", chainedBind(DefaultBindNestingLimit-2)),
		},
		{
			name:    "nested and chained binds exceed default limit",
			expr:    fmt.Sprintf("cel.bind(a, 1, cel.bind(b, 2, %s))", chainedBind(DefaultBindNestingLimit-1)),
			wantErr: bindErr,
		},
		{
			name:    "local variable limit raised via extend",
			extOpts: []EnvOption{ASTValidators(ValidateBindNestingLimit(20))},
			expr:    nestedBind(DefaultBindNestingLimit + 1),
		},
		{
			name:    "local variable limit disabled",
			extOpts: []EnvOption{ASTValidators(ValidateBindNestingLimit(-1))},
			expr:    fmt.Sprintf("%s + %s", nestedBind(30), chainedBind(30)),
		},
		{
			name:    "local variable limit set at construction",
			envOpts: []EnvOption{ASTValidators(ValidateBindNestingLimit(2))},
			expr:    chainedBind(3),
			wantErr: bindErr,
		},

		// Each optMap() or optFlatMap() call counts once, whether or not its receiver is computed,
		// even though a call on a computed receiver also binds the receiver to a hidden variable.
		{
			name: "chained optMap calls at default limit",
			expr: chainedOptMap("optional.of(1)", DefaultBindNestingLimit),
		},
		{
			name:    "chained optMap calls exceed default limit",
			expr:    chainedOptMap("optional.of(1)", DefaultBindNestingLimit+1),
			wantErr: bindErr,
		},
		{
			name: "chained optMap calls on an identifier at default limit",
			expr: chainedOptMap("o", DefaultBindNestingLimit),
		},
		{
			name:    "chained optMap calls on an identifier exceed default limit",
			expr:    chainedOptMap("o", DefaultBindNestingLimit+1),
			wantErr: bindErr,
		},
		{
			name: "nested optFlatMap calls on a computed receiver at default limit",
			expr: nestedOptFlatMap("optional.of(1)", DefaultBindNestingLimit),
		},
		{
			name:    "nested optFlatMap calls on a computed receiver exceed default limit",
			expr:    nestedOptFlatMap("optional.of(1)", DefaultBindNestingLimit+1),
			wantErr: bindErr,
		},
		{
			name: "nested optFlatMap calls on an identifier at default limit",
			expr: nestedOptFlatMap("o", DefaultBindNestingLimit),
		},
		{
			name:    "nested optFlatMap calls on an identifier exceed default limit",
			expr:    nestedOptFlatMap("o", DefaultBindNestingLimit+1),
			wantErr: bindErr,
		},
		{
			name: "optFlatMap calls count once alongside cel.bind",
			expr: fmt.Sprintf("cel.bind(a, 1, cel.bind(b, 2, %s))",
				nestedOptFlatMap("optional.of(a + b)", DefaultBindNestingLimit-2)),
		},
		{
			name: "optFlatMap calls exceed the limit alongside cel.bind",
			expr: fmt.Sprintf("cel.bind(a, 1, cel.bind(b, 2, %s))",
				nestedOptFlatMap("optional.of(a + b)", DefaultBindNestingLimit-1)),
			wantErr: bindErr,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]EnvOption{
				Macros(testBindMacro), OptionalTypes(), Variable("o", OptionalType(IntType)),
			}, tc.envOpts...)
			e, err := NewEnv(opts...)
			if err != nil {
				t.Fatalf("NewEnv() failed: %v", err)
			}
			if len(tc.extOpts) > 0 {
				e, err = e.Extend(tc.extOpts...)
				if err != nil {
					t.Fatalf("Extend() failed: %v", err)
				}
			}
			_, iss := e.Compile(tc.expr)
			if tc.wantErr == "" {
				if iss.Err() != nil {
					t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
				}
				return
			}
			if iss.Err() == nil || !strings.Contains(iss.Err().Error(), tc.wantErr) {
				t.Fatalf("Compile(%q) got %v, wanted error containing %q", tc.expr, iss.Err(), tc.wantErr)
			}
		})
	}
}

func TestDefaultNestingLimitsOptionalMacroErrors(t *testing.T) {
	e, err := NewEnv(OptionalTypes(), Variable("o", OptionalType(IntType)))
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	tests := []struct {
		expr string
		iss  string
	}{
		{
			// Six chained calls exceed the limit of five. The error points at the call which begins
			// the chain, the same as for chained cel.bind() calls and comprehensions.
			expr: chainedOptMap("o", DefaultBindNestingLimit+1),
			iss: `
			ERROR: <input>:1:9: local variable exceeds nesting and chaining limit
			 | o.optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1)
			 | ........^`,
		},
		{
			// Eight chained calls are reported once, at the call where the chain first exceeds the
			// limit of five: the sixth from the end of the chain.
			expr: chainedOptMap("o", DefaultBindNestingLimit+3),
			iss: `
			ERROR: <input>:1:43: local variable exceeds nesting and chaining limit
			 | o.optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1).optMap(x, x + 1)
			 | ..........................................^`,
		},
		{
			// Six nested calls exceed the limit of five, and the error points at the sixth,
			// even though the computed receivers introduce hidden local variables as well.
			expr: nestedOptFlatMap("optional.of(1)", DefaultBindNestingLimit+1),
			iss: `
			ERROR: <input>:1:176: local variable exceeds nesting and chaining limit
			 | optional.of(1).optFlatMap(v0, optional.of(1).optFlatMap(v1, optional.of(1).optFlatMap(v2, optional.of(1).optFlatMap(v3, optional.of(1).optFlatMap(v4, optional.of(1).optFlatMap(v5, optional.of(1)))))))
			 | ...............................................................................................................................................................................^`,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := e.Compile(tc.expr)
			if iss.Err() == nil {
				t.Fatalf("e.Compile(%v) returned ast, expected error: %v", tc.expr, tc.iss)
			}
			if !test.Compare(iss.Err().Error(), tc.iss) {
				t.Fatalf("e.Compile(%v) returned %v, expected error: %v", tc.expr, iss.Err(), tc.iss)
			}
		})
	}
}

// TestBindNestingLimitHiddenVariables verifies that bindings of hidden variables, which a macro
// introduces, count toward the local variable limit like any other, so an AST built with hidden
// variable names, rather than parsed, cannot use them to avoid the limit.
func TestBindNestingLimitHiddenVariables(t *testing.T) {
	fac := ast.NewExprFactory()
	id := int64(0)
	nextID := func() int64 {
		id++
		return id
	}
	// Nest depth bindings of hidden variables, each in the result of the one before it.
	nested := func(depth int) ast.Expr {
		var build func(i int) ast.Expr
		build = func(i int) ast.Expr {
			if i == depth {
				return fac.NewLiteral(nextID(), types.True)
			}
			name := fmt.Sprintf("@v%d", i)
			return fac.NewComprehension(nextID(),
				fac.NewList(nextID(), []ast.Expr{}, []int32{}),
				unusedIterVar,
				name,
				fac.NewLiteral(nextID(), types.Int(i)),
				fac.NewLiteral(nextID(), types.False),
				fac.NewIdent(nextID(), name),
				build(i+1))
		}
		return build(0)
	}
	e, err := NewEnv()
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	validator := bindNestingLimitValidator{limit: DefaultBindNestingLimit}
	for _, depth := range []int{DefaultBindNestingLimit, DefaultBindNestingLimit + 1} {
		a := ast.NewAST(nested(depth), nil)
		iss := NewIssuesWithSourceInfo(common.NewErrors(common.NewTextSource("")), a.SourceInfo())
		validator.Validate(e, nil, a, iss)
		wantErr := depth > DefaultBindNestingLimit
		if gotErr := iss.Err() != nil; gotErr != wantErr {
			t.Errorf("depth %d: Validate() got error %v, wanted error: %t", depth, iss.Err(), wantErr)
		}
	}
}

func TestDefaultNestingLimitsCustomEnv(t *testing.T) {
	e, err := NewCustomEnv()
	if err != nil {
		t.Fatalf("NewCustomEnv() failed: %v", err)
	}
	var names []string
	for _, v := range e.Validators() {
		names = append(names, v.Name())
	}
	want := []string{nestingLimitValidatorName, bindNestingLimitValidatorName}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("NewCustomEnv().Validators() got %v, wanted %v", names, want)
	}
}

func TestDefaultNestingLimitsToConfig(t *testing.T) {
	e, err := NewEnv()
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	conf, err := e.ToConfig("defaults")
	if err != nil {
		t.Fatalf("ToConfig() failed: %v", err)
	}
	// The default limits are serialized explicitly so that a config records the limits in effect,
	// and an environment loaded from it keeps them even if the defaults change.
	want := []*celenv.Validator{
		celenv.NewValidator(bindNestingLimitValidatorName).
			SetConfig(map[string]any{"limit": DefaultBindNestingLimit}),
		celenv.NewValidator(nestingLimitValidatorName).
			SetConfig(map[string]any{"limit": DefaultComprehensionNestingLimit}),
	}
	if !reflect.DeepEqual(conf.Validators, want) {
		t.Errorf("ToConfig() validators got %v, wanted %v", conf.Validators, want)
	}

	// A disabled limit must round-trip through the config.
	e, err = e.Extend(ASTValidators(ValidateComprehensionNestingLimit(-1)))
	if err != nil {
		t.Fatalf("Extend() failed: %v", err)
	}
	conf, err = e.ToConfig("disabled")
	if err != nil {
		t.Fatalf("ToConfig() failed: %v", err)
	}
	e2, err := NewEnv(FromConfig(conf))
	if err != nil {
		t.Fatalf("NewEnv(FromConfig()) failed: %v", err)
	}
	expr := nestedAll(DefaultComprehensionNestingLimit + 2)
	if _, iss := e2.Compile(expr); iss.Err() != nil {
		t.Errorf("Compile(%q) failed after config round-trip: %v", expr, iss.Err())
	}
}

// legacyLimitErrors is an ast.NavigateAST based implementation of comprehensionLimit which walks up
// from each comprehension rather than down from the root. It is retained as a reference to verify
// that the single-pass walk reports identical errors.
func legacyLimitErrors(l comprehensionLimit, a *ast.AST, iss *Issues) {
	if l.limit < 0 {
		return
	}
	root := ast.NavigateAST(a)
	comprehensions := ast.MatchDescendants(root, ast.KindMatcher(ast.ComprehensionKind))
	for _, comp := range comprehensions {
		if !legacyEffective(l, comp) || legacyDepth(l, comp) <= l.limit {
			continue
		}
		// Report only where the limit is first exceeded: skip comprehensions within a counted
		// comprehension which already exceeds it.
		reported := false
		for p, found := comp.Parent(); found; p, found = p.Parent() {
			if p.Kind() == ast.ComprehensionKind && legacyEffective(l, p) && legacyDepth(l, p) > l.limit {
				reported = true
				break
			}
		}
		if !reported {
			iss.ReportErrorAtID(comp.ID(), "%s", l.message)
		}
	}
}

// legacyEffective reports whether the comprehension e counts toward the limit: it is counted, and,
// for local variables, it is not the binding of a user's variable to the value of the hidden
// variable bound by the nearest enclosing comprehension, in whose body e appears.
func legacyEffective(l comprehensionLimit, e ast.NavigableExpr) bool {
	if !l.counted(e) {
		return false
	}
	if !l.localVars {
		return true
	}
	// Find the nearest enclosing comprehension and the child of it which contains e.
	child := e
	parent, hasParent := child.Parent()
	for hasParent && parent.Kind() != ast.ComprehensionKind {
		child = parent
		parent, hasParent = child.Parent()
	}
	if !hasParent {
		return true
	}
	c := parent.AsComprehension()
	inBody := c.IterRange().ID() != child.ID() && c.AccuInit().ID() != child.ID()
	if inBody && isHiddenVariable(c.AccuVar()) && legacyEffective(l, parent) &&
		readsVariable(e.AsComprehension().AccuInit(), c.AccuVar()) {
		return false
	}
	return true
}

// legacyDepth computes the depth of the comprehension e by walking up its ancestors: e itself, plus
// each enclosing comprehension which counts toward the limit.
func legacyDepth(l comprehensionLimit, e ast.NavigableExpr) int {
	depth := 1
	for p, found := e.Parent(); found; p, found = p.Parent() {
		if p.Kind() == ast.ComprehensionKind && legacyEffective(l, p) {
			depth++
		}
	}
	return depth
}

type nestingGen struct {
	r    *rand.Rand
	vars int
}

func (g *nestingGen) expr(depth int) string {
	if depth == 0 {
		return "x"
	}
	g.vars++
	v := fmt.Sprintf("v%d", g.vars)
	switch g.r.Intn(13) {
	case 0:
		return "x"
	case 1:
		return fmt.Sprintf("[%s, %s]", g.expr(depth-1), g.expr(depth-1))
	case 2:
		return fmt.Sprintf("{%s: %s}", g.expr(depth-1), g.expr(depth-1))
	case 3:
		return fmt.Sprintf("(%s).f", g.expr(depth-1))
	case 4:
		return fmt.Sprintf("f(%s, %s)", g.expr(depth-1), g.expr(depth-1))
	case 5:
		return fmt.Sprintf("(%s).exists(%s, %s)", g.expr(depth-1), v, g.expr(depth-1))
	case 6:
		return fmt.Sprintf("(%s).map(%s, %s)", g.expr(depth-1), v, g.expr(depth-1))
	case 7:
		return fmt.Sprintf("cel.bind(%s, %s, %s)", v, g.expr(depth-1), g.expr(depth-1))
	case 8:
		// Empty-range comprehensions which do not bind a local variable.
		return fmt.Sprintf("[].all(%s, %s)", v, g.expr(depth-1))
	case 9:
		return fmt.Sprintf("Msg{f: %s}", g.expr(depth-1))
	case 10:
		// optMap() on a computed receiver binds both the receiver and the variable.
		return fmt.Sprintf("(%s).optMap(%s, %s)", g.expr(depth-1), v, g.expr(depth-1))
	case 11:
		return fmt.Sprintf("(%s).filter(%s, %s)", g.expr(depth-1), v, g.expr(depth-1))
	default:
		return fmt.Sprintf("(%s).g(%s)", g.expr(depth-1), g.expr(depth-1))
	}
}

func limitErrors(a *ast.AST, fn func(*ast.AST, *Issues)) []common.Error {
	iss := NewIssuesWithSourceInfo(common.NewErrors(common.NewTextSource("")), a.SourceInfo())
	fn(a, iss)
	var out []common.Error
	for _, err := range iss.Errors() {
		out = append(out, *err)
	}
	return out
}

// TestLimitWalkerMatchesLegacy verifies that the single-pass nesting limit validators
// report the same errors, in the same order, as the ast.NavigateAST based implementation they
// replaced.
func TestLimitWalkerMatchesLegacy(t *testing.T) {
	e, err := NewEnv(Macros(testBindMacro), OptionalTypes())
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	limits := func(limit int) map[string]comprehensionLimit {
		return map[string]comprehensionLimit{
			"comprehension": {limit: limit, counted: isLoopComprehension,
				message: "comprehension exceeds nesting and chaining limit"},
			"local variable": {limit: limit, counted: isLocalVarBinding, localVars: true,
				message: "local variable exceeds nesting and chaining limit"},
		}
	}
	g := &nestingGen{r: rand.New(rand.NewSource(1))}
	violations := map[string]int{}
	for i := 0; i < 3000; i++ {
		src := g.expr(1 + g.r.Intn(7))
		parsed, iss := e.Parse(src)
		if iss.Err() != nil {
			t.Fatalf("Parse(%q) failed: %v", src, iss.Err())
		}
		a := parsed.NativeRep()
		for limit := 0; limit <= 4; limit++ {
			for name, l := range limits(limit) {
				want := limitErrors(a, func(a *ast.AST, iss *Issues) { legacyLimitErrors(l, a, iss) })
				got := limitErrors(a, func(a *ast.AST, iss *Issues) { l.validate(a, iss) })
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s limit %d on %q: got %v, wanted %v", name, limit, src, got, want)
				}
				violations[name] += len(want)
			}
		}
	}
	// Guard against a generator which never exercises the error paths.
	for name := range limits(0) {
		if violations[name] == 0 {
			t.Errorf("generator produced no %s violations", name)
		}
	}
}

// TestLimitValidatorsNoAllocs verifies that the default limit validators allocate nothing when the
// expression is within the limits.
func TestLimitValidatorsNoAllocs(t *testing.T) {
	e, err := NewEnv(Variable("x", ListType(StringType)), Macros(testBindMacro), OptionalTypes())
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	checked, iss := e.Compile(`cel.bind(y, x.filter(s, s.startsWith('a')),
		y.map(s, s + 'b').exists(s, s.size() > 3) && optional.of(y).optMap(z, z.size()).hasValue())`)
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	a := checked.NativeRep()
	issues := NewIssuesWithSourceInfo(common.NewErrors(checked.Source()), a.SourceInfo())
	validators := defaultValidators()
	allocs := testing.AllocsPerRun(100, func() {
		for _, v := range validators {
			v.Validate(e, nil, a, issues)
		}
	})
	if allocs != 0 {
		t.Errorf("limit validators allocated %v times per run, wanted 0", allocs)
	}
	if len(issues.Errors()) != 0 {
		t.Errorf("limit validators reported errors: %v", issues.Errors())
	}
}

func TestValidateLiteralsInAsyncEnv(t *testing.T) {
	env, err := NewEnv(
		ExtendedValidations(),
		Function("async_call",
			Overload("async_call_string", []*Type{StringType}, StringType,
				AsyncBinding(func(ctx context.Context, args ...ref.Val) ref.Val { return args[0] }))),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	// Duration and timestamp literal validations should succeed even in an async env.
	_, iss := env.Compile(`duration('1h') < duration('2h') && timestamp('2023-01-01T00:00:00Z') < timestamp('2023-01-02T00:00:00Z')`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() valid literals failed: %v", iss.Err())
	}

	// Invalid literals should still report validation errors.
	_, iss = env.Compile(`duration('invalid_duration')`)
	if iss.Err() == nil {
		t.Fatal("env.Compile() invalid duration expected error, got nil")
	}

	_, iss = env.Compile(`timestamp('invalid_timestamp')`)
	if iss.Err() == nil {
		t.Fatal("env.Compile() invalid timestamp expected error, got nil")
	}
}
