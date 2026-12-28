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

package cost_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/ext"

	proto3pb "cel.dev/cel-go/test/proto3pb"
)

// optionalCostEnv returns an environment with optional types, the regex library, and a few
// variables, at a cost model version and sizing strategy.
func optionalCostEnv(t *testing.T, version uint32, strategy cost.SizingStrategy) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		cel.OptionalTypes(), ext.Regex(),
		cel.Variable("s", cel.StringType),
		cel.Variable("o", cel.OptionalType(cel.StringType)),
		cel.Variable("l", cel.ListType(cel.StringType)),
		cel.CostModelVersion(version),
		cel.CostSizingStrategy(strategy),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	return env
}

// optionalCostHints bounds the variables, so that the estimates below are finite.
type optionalCostHints struct{}

func (optionalCostHints) EstimateSize(node cost.AstNode) *cost.SizeEstimate {
	switch strings.Join(node.Path(), ".") {
	case "s", "l.@items":
		sz := cost.RangedSizeEstimate(0, 20)
		return &sz
	case "l":
		sz := cost.RangedSizeEstimate(0, 5)
		return &sz
	case "o":
		sz := cost.RangedSizeEstimate(1, 21)
		return &sz
	}
	return nil
}

func (optionalCostHints) EstimateCallCost(string, string, *cost.AstNode, []cost.AstNode) *cost.CallEstimate {
	return nil
}

// optionalCost estimates and evaluates expr, and reports the estimate and the tracked cost.
func optionalCost(t *testing.T, env *cel.Env, expr string) (cost.CostEstimate, uint64) {
	t.Helper()
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
	}
	est, err := env.EstimateCost(ast, optionalCostHints{})
	if err != nil {
		t.Fatalf("env.EstimateCost(%q) failed: %v", expr, err)
	}
	prg, err := env.Program(ast, cel.CostTracking(nil))
	if err != nil {
		t.Fatalf("env.Program(%q) failed: %v", expr, err)
	}
	out, det, err := prg.Eval(map[string]any{
		"s": "abcdefghij",
		"o": types.OptionalOf(types.String("abcdefghij")),
		"l": []string{"abc", "defghij"},
	})
	if err != nil {
		t.Fatalf("prg.Eval(%q) failed: %v", expr, err)
	}
	if out.Value() != true {
		t.Fatalf("prg.Eval(%q) = %v, want true", expr, out)
	}
	return est, *det.ActualCost()
}

// TestOptionalCostSoundness checks that, under each strategy at cost model version 1, the tracked
// cost of an expression which creates, reads or compares optionals lies within its estimate.
//
// Version 0 is not checked: it reproduces cel-go v0.29.2, whose estimates were not always sound
// here. v0.29.2 estimated or() and orValue() at 1, as calls it had no model for, but charged them
// nothing, so its lower bound exceeds the cost of an expression whose other parts are exact.
func TestOptionalCostSoundness(t *testing.T) {
	long := strings.Repeat("a", 20)
	exprs := []string{
		`optional.none() == optional.none()`,
		fmt.Sprintf(`optional.of('%s') == optional.of('%s')`, long, long),
		`optional.of('') != optional.none()`,
		`optional.ofNonZeroValue('') == optional.none()`,
		`optional.ofNonZeroValue('abc') == optional.of('abc')`,
		`optional.of(optional.of('ab')) == optional.of(optional.of('ab'))`,
		`optional.of(optional.none()) != optional.none()`,
		`optional.of([1, 2, 3]).value().size() == 3`,
		`optional.of('abcdef').value() == 'abcdef'`,
		`optional.none().orValue('abc') == 'abc'`,
		`optional.of('abcdef').orValue('') == 'abcdef'`,
		`optional.none().or(optional.of('abc')) == optional.of('abc')`,
		`optional.of('abcdef').or(optional.none()) == optional.of('abcdef')`,
		`[1, 2, 3][?1] == optional.of(2)`,
		`[1, 2, 3][?5] == optional.none()`,
		`[1, 2, 3][?1].value() == 2`,
		fmt.Sprintf(`['%s'][?5] != optional.of('%s')`, long, long),
		fmt.Sprintf(`{'a': '%s'}[?'b'] != optional.of('%s')`, long, long),
		fmt.Sprintf(`optional.of(['%s'])[?5] != optional.of('%s')`, long, long),
		fmt.Sprintf(`optional.of({'a': '%s'})[?'b'] != optional.of('%s')`, long, long),
		fmt.Sprintf(`[['%s']][?5][?0] != optional.of('%s')`, long, long),
		fmt.Sprintf(`[['%s']][?0][?5] != optional.of('%s')`, long, long),
		`{'a': 'xyz'}[?'a'].orValue('') == 'xyz'`,
		`{'a': 'xyz'}[?'b'].orValue('default') == 'default'`,
		`[['ab', 'cd']][?0][?1] == optional.of('cd')`,
		`[['ab', 'cd']][?0][?1].value().size() == 2`,
		`l[?1].orValue('').size() == 7`,
		`l[?9].orValue('') == ''`,
		`o.orValue('') == s`,
		`o.value().size() == 10`,
		`o == optional.of(s)`,
		`regex.extract(s, 'c(.*)') == optional.of('defghij')`,
		`regex.extract(s, 'z') == optional.none()`,
		`regex.extract(s, 'c(.*)').orValue('').size() == 7`,
		`regex.extract(s, 'c(.*)').value().contains('j')`,
	}
	strategies := map[string]cost.SizingStrategy{
		"default":   cost.DefaultSizingStrategy(),
		"aggregate": cost.AggregateSizingStrategy(),
	}
	for name, strategy := range strategies {
		env := optionalCostEnv(t, 1, strategy)
		for _, expr := range exprs {
			t.Run(name+"/"+expr, func(t *testing.T) {
				est, actual := optionalCost(t, env, expr)
				if actual < est.Min || actual > est.Max {
					t.Errorf("actual cost %d outside estimate [%d, %d]", actual, est.Min, est.Max)
				}
			})
		}
	}
}

// TestAbsentOptionalCostSoundness checks that absent optional values — from out-of-bounds or
// missing-key optional indexing on hinted containers, optional<scalar> values whose type size is
// derived from computeTypeSize, and short-circuiting qualifiers on empty optional receivers —
// never cause the estimated minimum cost to exceed the tracked runtime cost at cost model
// version 1.
func TestAbsentOptionalCostSoundness(t *testing.T) {
	long := strings.Repeat("a", 20)
	noneInts := make([]any, 15)
	for i := range noneInts {
		noneInts[i] = types.OptionalNone
	}
	hints := map[string]uint64{
		"s":          20,
		"l":          1,
		"l.@items":   20,
		"m":          1,
		"m.@keys":    1,
		"m.@values":  20,
		"ol.@items":  20,
		"om.@values": 20,
		"lo":         15,
	}
	vars := map[string]any{
		"s":   long,
		"l":   []string{long},
		"m":   map[string]string{"a": long},
		"ol":  types.OptionalNone,
		"om":  types.OptionalNone,
		"nm":  map[string]map[string]string{},
		"idx": int64(0),
		"lo":  noneInts,
		"oi":  types.OptionalNone,
		"mi":  map[string]int64{},
	}
	exprs := []string{
		// Compare absent lookups with != against a large optional.of(s) rather than == optional.none():
		// comparison cost scales with min(lhs, rhs), so a size-1 rhs would mask an inflated lhs.Min.
		`l[?0] == optional.of(s)`,
		`l[?5] != optional.of(s)`,
		`m[?'a'] == optional.of(s)`,
		`m[?'missing'] != optional.of(s)`,
		`optional.of(l)[?5] != optional.of(s)`,
		`optional.of(l)[?idx] == optional.of(s)`,
		`optional.of(m)[?'missing'] != optional.of(s)`,
		`ol[?0] != optional.of(s)`,
		`ol[?idx] != optional.of(s)`,
		`ol[0]`,
		`om.?a`,
		`om.a`,
		`om[?'a'] != optional.of(s)`,
		`nm.?a.b`,
		`nm.?a.?b`,
		`nm[?'a'].b`,
		`nm[?'a'][?s]`,
		`lo == lo`,
		`[oi, oi, oi, oi, oi, oi, oi, oi, oi, oi, oi] == [oi, oi, oi, oi, oi, oi, oi, oi, oi, oi, oi]`,
		`[mi.?a, mi.?b, mi.?c, mi.?d, mi.?e, mi.?f, mi.?g, mi.?h, mi.?i, mi.?j, mi.?k] == [mi.?a, mi.?b, mi.?c, mi.?d, mi.?e, mi.?f, mi.?g, mi.?h, mi.?i, mi.?j, mi.?k]`,
		// Present optional indexing still preserves the element's lower bound through value() / orValue().
		`l[?0].value() == s`,
		`l[?0].orValue(s) == s`,
		`l[?5].orValue(s) == s`,
	}
	strategies := map[string]cost.SizingStrategy{
		"default":   cost.DefaultSizingStrategy(),
		"aggregate": cost.AggregateSizingStrategy(),
	}
	for name, strategy := range strategies {
		env, err := cel.NewEnv(
			cel.OptionalTypes(),
			cel.Variable("s", cel.StringType),
			cel.Variable("l", cel.ListType(cel.StringType)),
			cel.Variable("m", cel.MapType(cel.StringType, cel.StringType)),
			cel.Variable("ol", cel.OptionalType(cel.ListType(cel.StringType))),
			cel.Variable("om", cel.OptionalType(cel.MapType(cel.StringType, cel.StringType))),
			cel.Variable("nm", cel.MapType(cel.StringType, cel.MapType(cel.StringType, cel.StringType))),
			cel.Variable("idx", cel.IntType),
			cel.Variable("lo", cel.ListType(cel.OptionalType(cel.IntType))),
			cel.Variable("oi", cel.OptionalType(cel.IntType)),
			cel.Variable("mi", cel.MapType(cel.StringType, cel.IntType)),
			cel.CostModelVersion(1),
			cel.CostSizingStrategy(strategy),
		)
		if err != nil {
			t.Fatalf("cel.NewEnv() failed: %v", err)
		}
		for _, expr := range exprs {
			t.Run(name+"/"+expr, func(t *testing.T) {
				ast, iss := env.Compile(expr)
				if iss.Err() != nil {
					t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
				}
				est, err := env.EstimateCost(ast, exactSizeEstimator{hints: hints})
				if err != nil {
					t.Fatalf("env.EstimateCost(%q) failed: %v", expr, err)
				}
				prg, err := env.Program(ast, cel.CostTracking(nil))
				if err != nil {
					t.Fatalf("env.Program(%q) failed: %v", expr, err)
				}
				out, det, err := prg.Eval(vars)
				if err != nil {
					t.Fatalf("prg.Eval(%q) failed: %v", expr, err)
				}
				if out != types.True && out != types.OptionalNone {
					t.Fatalf("prg.Eval(%q) = %v, want true or optional.none()", expr, out)
				}
				actual := *det.ActualCost()
				if actual < est.Min || actual > est.Max {
					t.Errorf("actual cost %d outside estimate [%d, %d]", actual, est.Min, est.Max)
				}
			})
		}
	}
}

// TestOptionalPresenceTestCostSoundness checks that presence tests (has(...)) on optional
// receivers never overestimate Min at cost model version 1 under either PresenceTestHasCost
// setting, while preserving version 0 estimates.
func TestOptionalPresenceTestCostSoundness(t *testing.T) {
	presentMap := map[string]string{"a": "val"}
	emptyMap := map[string]string{}
	presentNested := map[string]map[string]string{"a": {"b": "val"}}
	emptyInnerNested := map[string]map[string]string{"a": {}}
	emptyNested := map[string]map[string]string{}

	tests := []struct {
		name    string
		expr    string
		vars    map[string]any
		wantVal any
	}{
		{
			name:    "optional map none",
			expr:    `has(om.a)`,
			vars:    map[string]any{"om": types.OptionalNone},
			wantVal: false,
		},
		{
			name:    "optional map empty",
			expr:    `has(om.a)`,
			vars:    map[string]any{"om": types.OptionalOf(types.DefaultTypeAdapter.NativeToValue(emptyMap))},
			wantVal: false,
		},
		{
			name:    "optional map present",
			expr:    `has(om.a)`,
			vars:    map[string]any{"om": types.OptionalOf(types.DefaultTypeAdapter.NativeToValue(presentMap))},
			wantVal: true,
		},
		{
			name:    "optional select then presence test absent",
			expr:    `has(nm.?a.b)`,
			vars:    map[string]any{"nm": emptyNested},
			wantVal: false,
		},
		{
			name:    "optional select then presence test inner absent",
			expr:    `has(nm.?a.b)`,
			vars:    map[string]any{"nm": emptyInnerNested},
			wantVal: false,
		},
		{
			name:    "optional select then presence test present",
			expr:    `has(nm.?a.b)`,
			vars:    map[string]any{"nm": presentNested},
			wantVal: true,
		},
		{
			name:    "chained select on optional none",
			expr:    `has(onm.a.b)`,
			vars:    map[string]any{"onm": types.OptionalNone},
			wantVal: false,
		},
		{
			name:    "chained select on optional outer empty",
			expr:    `has(onm.a.b)`,
			vars:    map[string]any{"onm": types.OptionalOf(types.DefaultTypeAdapter.NativeToValue(emptyNested))},
			wantVal: false,
		},
		{
			name:    "chained select on optional present",
			expr:    `has(onm.a.b)`,
			vars:    map[string]any{"onm": types.OptionalOf(types.DefaultTypeAdapter.NativeToValue(presentNested))},
			wantVal: true,
		},
		{
			name:    "computed optional.none",
			expr:    `has(optional.none().a)`,
			vars:    map[string]any{},
			wantVal: false,
		},
		{
			name:    "computed optional.of present",
			expr:    `has(optional.of({'a': 'val'}).a)`,
			vars:    map[string]any{},
			wantVal: true,
		},
		{
			name:    "conditional optional none branch",
			expr:    `has((cond ? optional.of({'a': 'val'}) : optional.none()).a)`,
			vars:    map[string]any{"cond": false},
			wantVal: false,
		},
		{
			name:    "conditional optional present branch",
			expr:    `has((cond ? optional.of({'a': 'val'}) : optional.none()).a)`,
			vars:    map[string]any{"cond": true},
			wantVal: true,
		},
	}

	strategies := map[string]cost.SizingStrategy{
		"default":   cost.DefaultSizingStrategy(),
		"aggregate": cost.AggregateSizingStrategy(),
	}
	for stratName, strategy := range strategies {
		env, err := cel.NewEnv(
			cel.OptionalTypes(),
			cel.Variable("cond", cel.BoolType),
			cel.Variable("om", cel.OptionalType(cel.MapType(cel.StringType, cel.StringType))),
			cel.Variable("nm", cel.MapType(cel.StringType, cel.MapType(cel.StringType, cel.StringType))),
			cel.Variable("onm", cel.OptionalType(cel.MapType(cel.StringType, cel.MapType(cel.StringType, cel.StringType)))),
			cel.CostModelVersion(1),
			cel.CostSizingStrategy(strategy),
		)
		if err != nil {
			t.Fatalf("cel.NewEnv() failed: %v", err)
		}
		for _, hasCost := range []bool{true, false} {
			for _, tc := range tests {
				name := fmt.Sprintf("%s/hasCost=%t/%s", stratName, hasCost, tc.name)
				t.Run(name, func(t *testing.T) {
					ast, iss := env.Compile(tc.expr)
					if iss.Err() != nil {
						t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
					}
					est, err := env.EstimateCost(ast, optionalCostHints{}, cost.PresenceTestHasCost(hasCost))
					if err != nil {
						t.Fatalf("env.EstimateCost(%q) failed: %v", tc.expr, err)
					}
					prg, err := env.Program(ast,
						cel.CostTracking(nil),
						cel.CostTrackerOptions(cost.TrackerPresenceTestHasCost(hasCost)),
					)
					if err != nil {
						t.Fatalf("env.Program(%q) failed: %v", tc.expr, err)
					}
					out, det, err := prg.Eval(tc.vars)
					if err != nil {
						t.Fatalf("prg.Eval(%q) failed: %v", tc.expr, err)
					}
					if out.Value() != tc.wantVal {
						t.Fatalf("prg.Eval(%q) = %v, want %v", tc.expr, out, tc.wantVal)
					}
					actual := *det.ActualCost()
					if actual < est.Min || actual > est.Max {
						t.Errorf("actual cost %d outside estimate [%d, %d]", actual, est.Min, est.Max)
					}
				})
			}
		}
	}

	// Verify ModelVersion(0) estimates remain unchanged.
	envV0, err := cel.NewEnv(
		cel.OptionalTypes(),
		cel.Variable("om", cel.OptionalType(cel.MapType(cel.StringType, cel.StringType))),
		cel.CostModelVersion(0),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv(v0) failed: %v", err)
	}
	astV0, iss := envV0.Compile(`has(om.a)`)
	if iss.Err() != nil {
		t.Fatalf("envV0.Compile() failed: %v", iss.Err())
	}
	for _, tc := range []struct {
		hasCost bool
		want    cost.CostEstimate
	}{
		{hasCost: true, want: cost.FixedCostEstimate(2)},
		{hasCost: false, want: cost.FixedCostEstimate(1)},
	} {
		est, err := envV0.EstimateCost(astV0, optionalCostHints{}, cost.PresenceTestHasCost(tc.hasCost))
		if err != nil {
			t.Fatalf("envV0.EstimateCost(hasCost=%t) failed: %v", tc.hasCost, err)
		}
		if est != tc.want {
			t.Errorf("ModelVersion(0) has(om.a) (hasCost=%t) = %v, want %v", tc.hasCost, est, tc.want)
		}
	}
}

// TestBindShortCircuitOptionalQualifierCostSoundness checks that a cel.bind variable read only in
// the index of a short-circuiting qualifier on an optional receiver is not treated as unconditionally
// evaluated, so the bound initializer's cost contributes only to Max at cost model version 1.
func TestBindShortCircuitOptionalQualifierCostSoundness(t *testing.T) {
	listVal := types.DefaultTypeAdapter.NativeToValue([]string{"a", "b", "c"})
	nestedHit := map[string]map[string]string{"a": {"a": "hit"}}
	nestedEmpty := map[string]map[string]string{}

	tests := []struct {
		name    string
		expr    string
		vars    map[string]any
		wantVal *types.Optional
	}{
		{
			name:    "opt index on optional none skips bind",
			expr:    `cel.bind(i, 1 + 1, ol[?i])`,
			vars:    map[string]any{"ol": types.OptionalNone},
			wantVal: types.OptionalNone,
		},
		{
			name:    "opt index on optional present reads bind",
			expr:    `cel.bind(i, 1 + 1, ol[?i])`,
			vars:    map[string]any{"ol": types.OptionalOf(listVal)},
			wantVal: types.OptionalOf(types.String("c")),
		},
		{
			name:    "index on optional none skips bind",
			expr:    `cel.bind(i, 1 + 1, ol[i])`,
			vars:    map[string]any{"ol": types.OptionalNone},
			wantVal: types.OptionalNone,
		},
		{
			name:    "index on optional present reads bind",
			expr:    `cel.bind(i, 1 + 1, ol[i])`,
			vars:    map[string]any{"ol": types.OptionalOf(listVal)},
			wantVal: types.OptionalOf(types.String("c")),
		},
		{
			name:    "list init skipped on optional none",
			expr:    `cel.bind(x, ['a', 'b'], ol[?size(x)])`,
			vars:    map[string]any{"ol": types.OptionalNone},
			wantVal: types.OptionalNone,
		},
		{
			name:    "list init evaluated on optional present",
			expr:    `cel.bind(x, ['a', 'b'], ol[?size(x)])`,
			vars:    map[string]any{"ol": types.OptionalOf(listVal)},
			wantVal: types.OptionalOf(types.String("c")),
		},
		{
			name:    "chained optional map index absent skips bind",
			expr:    `cel.bind(x, ['a', 'b'], nm[?'a'][?x[0]])`,
			vars:    map[string]any{"nm": nestedEmpty},
			wantVal: types.OptionalNone,
		},
		{
			name:    "chained optional map index present reads bind",
			expr:    `cel.bind(x, ['a', 'b'], nm[?'a'][?x[0]])`,
			vars:    map[string]any{"nm": nestedHit},
			wantVal: types.OptionalOf(types.String("hit")),
		},
		{
			name:    "nested bind skipped on optional none",
			expr:    `cel.bind(i, 1 + 1, cel.bind(j, i + 0, ol[?j]))`,
			vars:    map[string]any{"ol": types.OptionalNone},
			wantVal: types.OptionalNone,
		},
		{
			name:    "nested bind evaluated on optional present",
			expr:    `cel.bind(i, 1 + 1, cel.bind(j, i + 0, ol[?j]))`,
			vars:    map[string]any{"ol": types.OptionalOf(listVal)},
			wantVal: types.OptionalOf(types.String("c")),
		},
		{
			name:    "bound receiver still evaluated",
			expr:    `cel.bind(x, optional.of(l), x[?0])`,
			vars:    map[string]any{"l": []string{"a", "b"}},
			wantVal: types.OptionalOf(types.String("a")),
		},
	}

	strategies := map[string]cost.SizingStrategy{
		"default":   cost.DefaultSizingStrategy(),
		"aggregate": cost.AggregateSizingStrategy(),
	}
	for stratName, strategy := range strategies {
		env, err := cel.NewEnv(
			cel.OptionalTypes(),
			ext.Bindings(),
			cel.Variable("l", cel.ListType(cel.StringType)),
			cel.Variable("ol", cel.OptionalType(cel.ListType(cel.StringType))),
			cel.Variable("nm", cel.MapType(cel.StringType, cel.MapType(cel.StringType, cel.StringType))),
			cel.CostModelVersion(1),
			cel.CostSizingStrategy(strategy),
		)
		if err != nil {
			t.Fatalf("cel.NewEnv() failed: %v", err)
		}
		for _, tc := range tests {
			t.Run(stratName+"/"+tc.name, func(t *testing.T) {
				ast, iss := env.Compile(tc.expr)
				if iss.Err() != nil {
					t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
				}
				est, err := env.EstimateCost(ast, optionalCostHints{})
				if err != nil {
					t.Fatalf("env.EstimateCost(%q) failed: %v", tc.expr, err)
				}
				prg, err := env.Program(ast, cel.CostTracking(nil))
				if err != nil {
					t.Fatalf("env.Program(%q) failed: %v", tc.expr, err)
				}
				out, det, err := prg.Eval(tc.vars)
				if err != nil {
					t.Fatalf("prg.Eval(%q) failed: %v", tc.expr, err)
				}
				if out.Equal(tc.wantVal) != types.True {
					t.Fatalf("prg.Eval(%q) = %v, want %v", tc.expr, out, tc.wantVal)
				}
				actual := *det.ActualCost()
				if actual < est.Min || actual > est.Max {
					t.Errorf("actual cost %d outside estimate [%d, %d]", actual, est.Min, est.Max)
				}
			})
		}
	}
}

// TestOptionalCharge pins the charges which show that an optional is sized as 1 plus the value it
// holds from cost model version 1, and as 1 at version 0. v0.29.2 sized a non-empty optional by
// the value it holds in core comparisons, so it charged optional.of(long) == optional.of(long) 4,
// one more than version 0.
//
// A comparison charges 0.1 per unit of the smaller operand, rounded up, which makes the size of an
// optional of a 20 character string visible: 21 units cost 3, where the value alone, 20, would cost
// 2, and a size of 1 costs 1.
func TestOptionalCharge(t *testing.T) {
	long := strings.Repeat("a", 20)
	tests := []struct {
		expr            string
		wantV0, wantV1  uint64
		wantV1Aggregate uint64
	}{
		// Two optional.none() calls of 1, and a comparison of two optionals of size 1.
		{expr: `optional.none() == optional.none()`, wantV0: 3, wantV1: 3, wantV1Aggregate: 3},
		// Two optional.of() calls of 1, and a comparison of two optionals of size 21.
		{expr: fmt.Sprintf(`optional.of('%s') == optional.of('%s')`, long, long), wantV0: 3, wantV1: 5, wantV1Aggregate: 5},
		// regex.extract charges CallCost, its search, and its result. The search of the 10
		// character s for the 5 character 'c(.*)' is (10+1)*0.1 * (5+1)*0.25 = 1.65. The result
		// holds 'defghij', so it is 1 + 7 from version 1, and 1 at version 0: ceil(1 + 1.65 + 8) =
		// 11, or ceil(1 + 1.65 + 1) = 4. Reading s and calling hasValue() cost 1 each.
		{expr: `regex.extract(s, 'c(.*)').hasValue()`, wantV0: 6, wantV1: 13, wantV1Aggregate: 13},
	}
	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			for _, c := range []struct {
				version  uint32
				strategy cost.SizingStrategy
				want     uint64
			}{
				{0, cost.DefaultSizingStrategy(), tc.wantV0},
				{1, cost.DefaultSizingStrategy(), tc.wantV1},
				{1, cost.AggregateSizingStrategy(), tc.wantV1Aggregate},
			} {
				if _, actual := optionalCost(t, optionalCostEnv(t, c.version, c.strategy), tc.expr); actual != c.want {
					t.Errorf("version %d, %T: cost %d, want %d", c.version, c.strategy, actual, c.want)
				}
			}
		})
	}
}

type chainedOptionalHints struct{}

func (chainedOptionalHints) EstimateSize(node cost.AstNode) *cost.SizeEstimate {
	switch strings.Join(node.Path(), ".") {
	case "s", "mm.@values.@values", "ml.@values.@items", "nested.payload.single_string":
		sz := cost.RangedSizeEstimate(0, 20)
		return &sz
	case "mm", "mm.@values", "ml", "ml.@values", "mli", "mli.@values":
		sz := cost.RangedSizeEstimate(0, 5)
		return &sz
	}
	return nil
}

func (chainedOptionalHints) EstimateCallCost(string, string, *cost.AstNode, []cost.AstNode) *cost.CallEstimate {
	return nil
}

// TestOptionalQualifiedSoundness checks that optional select/index expressions (including absent
// keys/indices and chained regular .field, [i], and ['k'] operations on optional receivers for
// maps, lists, and messages) produce finite estimates with sound lower and upper bounds under
// both sizing strategies at cost model version 1.
func TestOptionalQualifiedSoundness(t *testing.T) {
	long := strings.Repeat("a", 20)
	presentVars := map[string]any{
		"s":      "abcdefghij",
		"mm":     map[string]map[string]string{"a": {"b": "abcdefghij"}},
		"ml":     map[string][]string{"a": {"abcdefghij"}},
		"mli":    map[string][]int64{"a": {1, 2}},
		"nested": &proto3pb.NestedTestAllTypes{Payload: &proto3pb.TestAllTypes{SingleString: "abcdefghij"}},
	}
	absentPayloadVars := map[string]any{
		"nested": &proto3pb.NestedTestAllTypes{},
	}

	tests := []struct {
		name    string
		expr    string
		vars    map[string]any
		wantVal bool
	}{
		{
			name:    "absent optional select equality",
			expr:    fmt.Sprintf(`{'a': '%s'}.?b == optional.of('%s')`, long, long),
			wantVal: false,
		},
		{
			name:    "present optional select equality",
			expr:    fmt.Sprintf(`{'a': '%s'}.?a == optional.of('%s')`, long, long),
			wantVal: true,
		},
		{
			name:    "chained select on optional absent inner key",
			expr:    fmt.Sprintf(`{'a': {'b': '%s'}}.?a.c == optional.of('%s')`, long, long),
			wantVal: false,
		},
		{
			name:    "chained map index on optional absent inner key",
			expr:    fmt.Sprintf(`{'a': {'b': '%s'}}.?a['c'] == optional.of('%s')`, long, long),
			wantVal: false,
		},
		{
			name:    "chained list index on optional out of bounds",
			expr:    fmt.Sprintf(`{'a': ['%s']}.?a[1] == optional.of('%s')`, long, long),
			wantVal: false,
		},
		{
			name:    "computed map optional select then select",
			expr:    `{'a': {'b': s}}.?a.b.value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "computed map optional select then index",
			expr:    `{'a': {'b': s}}.?a['b'].value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "computed map optional index then select",
			expr:    `{'a': {'b': s}}[?'a'].b.value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "computed map optional index then index",
			expr:    `{'a': {'b': s}}[?'a']['b'].value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "computed list optional select then index",
			expr:    `{'a': [s]}.?a[0].value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "computed list optional index then index",
			expr:    `{'a': [s]}[?'a'][0].value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "named map optional select then select",
			expr:    `mm.?a.b.value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "named map optional index then select",
			expr:    `mm[?'a'].b.value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "named map optional select then index",
			expr:    `mm.?a['b'].value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "named list optional select then index",
			expr:    `ml.?a[0].value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "named list optional index then index",
			expr:    `ml[?'a'][0].value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "named map of scalar list select bounded by map values",
			expr:    `mli.a.exists(x, x > 0)`,
			wantVal: true,
		},
		{
			name:    "message optional select then select present",
			expr:    `nested.?payload.single_string.value().matches('^[a-z]+$')`,
			wantVal: true,
		},
		{
			name:    "message optional select then select equality present",
			expr:    fmt.Sprintf(`nested.?payload.single_string == optional.of('%s')`, long),
			wantVal: false,
		},
		{
			name:    "message optional select then select equality absent",
			expr:    fmt.Sprintf(`nested.?payload.single_string == optional.of('%s')`, long),
			vars:    absentPayloadVars,
			wantVal: false,
		},
	}

	strategies := map[string]cost.SizingStrategy{
		"default":   cost.DefaultSizingStrategy(),
		"aggregate": cost.AggregateSizingStrategy(),
	}
	for stratName, strategy := range strategies {
		env, err := cel.NewEnv(
			cel.OptionalTypes(),
			cel.Types(&proto3pb.NestedTestAllTypes{}),
			cel.Variable("s", cel.StringType),
			cel.Variable("mm", cel.MapType(cel.StringType, cel.MapType(cel.StringType, cel.StringType))),
			cel.Variable("ml", cel.MapType(cel.StringType, cel.ListType(cel.StringType))),
			cel.Variable("mli", cel.MapType(cel.StringType, cel.ListType(cel.IntType))),
			cel.Variable("nested", cel.ObjectType("google.expr.proto3.test.NestedTestAllTypes")),
			cel.CostModelVersion(1),
			cel.CostSizingStrategy(strategy),
		)
		if err != nil {
			t.Fatalf("cel.NewEnv() failed: %v", err)
		}
		for _, tc := range tests {
			t.Run(stratName+"/"+tc.name, func(t *testing.T) {
				ast, iss := env.Compile(tc.expr)
				if iss.Err() != nil {
					t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
				}
				est, err := env.EstimateCost(ast, chainedOptionalHints{})
				if err != nil {
					t.Fatalf("env.EstimateCost(%q) failed: %v", tc.expr, err)
				}
				if est.Max >= math.MaxUint64/16 {
					t.Errorf("env.EstimateCost(%q).Max = %d, want bounded", tc.expr, est.Max)
				}
				prg, err := env.Program(ast, cel.CostTracking(nil))
				if err != nil {
					t.Fatalf("env.Program(%q) failed: %v", tc.expr, err)
				}
				vars := tc.vars
				if vars == nil {
					vars = presentVars
				}
				out, det, err := prg.Eval(vars)
				if err != nil {
					t.Fatalf("prg.Eval(%q) failed: %v", tc.expr, err)
				}
				if out.Value() != tc.wantVal {
					t.Fatalf("prg.Eval(%q) = %v, want %v", tc.expr, out, tc.wantVal)
				}
				actual := *det.ActualCost()
				if actual < est.Min || actual > est.Max {
					t.Errorf("actual cost %d outside estimate [%d, %d]", actual, est.Min, est.Max)
				}
			})
		}
	}
}

type customIndexResultSizeEstimator struct {
	size cost.SizeEstimate
}

func (customIndexResultSizeEstimator) EstimateSize(node cost.AstNode) *cost.SizeEstimate {
	switch strings.Join(node.Path(), ".") {
	case "m", "l":
		sz := cost.RangedSizeEstimate(0, 5)
		return &sz
	case "m.@values", "l.@items":
		sz := cost.RangedSizeEstimate(0, 2)
		return &sz
	}
	return nil
}

func (e customIndexResultSizeEstimator) EstimateCallCost(_, overloadID string, _ *cost.AstNode, _ []cost.AstNode) *cost.CallEstimate {
	switch overloadID {
	case overloads.IndexMap, overloads.IndexList, overloads.OptSelectField:
		sz := e.size
		return cost.NewCallEstimate(cost.FixedCostEstimate(1), &sz)
	}
	return nil
}

// TestIndexCustomFallbackPrecedence verifies that a custom Estimator's ResultSize takes precedence
// consistently for both named and computed containers across index and optional select operations.
func TestIndexCustomFallbackPrecedence(t *testing.T) {
	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		cel.Variable("m", cel.MapType(cel.StringType, cel.StringType)),
		cel.Variable("l", cel.ListType(cel.StringType)),
		cel.CostModelVersion(1),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	// Custom ResultSize(400) makes matches('a') cost ceil((400+1)*0.1 * 0.25) = 11, clearly
	// distinguishable from the container element size of 2 (which makes matches('a') cost 1).
	smallEst := customIndexResultSizeEstimator{size: cost.FixedSizeEstimate(2)}
	largeEst := customIndexResultSizeEstimator{size: cost.FixedSizeEstimate(400)}

	exprs := []string{
		`m['k'].matches('a')`,
		`{'k': 'ab'}['k'].matches('a')`,
		`l[0].matches('a')`,
		`['ab'][0].matches('a')`,
		`m.?k.value().matches('a')`,
		`{'k': 'ab'}.?k.value().matches('a')`,
	}
	for _, expr := range exprs {
		t.Run(expr, func(t *testing.T) {
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			small, err := env.EstimateCost(ast, smallEst)
			if err != nil {
				t.Fatalf("EstimateCost(small) failed: %v", err)
			}
			large, err := env.EstimateCost(ast, largeEst)
			if err != nil {
				t.Fatalf("EstimateCost(large) failed: %v", err)
			}
			// Size 400 vs size 2 raises matches('a') from 1 to 11 (+10) in every case.
			if diff := large.Max - small.Max; diff != 10 {
				t.Errorf("EstimateCost(%q): large.Max (%d) - small.Max (%d) = %d, want 10", expr, large.Max, small.Max, diff)
			}
		})
	}
}
