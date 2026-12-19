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

package ext

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"

	proto3pb "cel.dev/cel-go/test/proto3pb"
)

func TestSets(t *testing.T) {
	tests := []struct {
		expr          string
		vars          []cel.EnvOption
		in            map[string]any
		hints         map[string]uint64
		estimatedCost cost.CostEstimate
		// estimatedCostV0 is the estimate under cost.ModelVersion0, set only where the revision moved it.
		estimatedCostV0 *cost.CostEstimate
		actualCost      uint64
	}{
		// set containment
		{
			expr:  `sets.contains(x, [1, 2, 3])`,
			vars:  []cel.EnvOption{cel.Variable("x", cel.ListType(cel.IntType))},
			in:    map[string]any{"x": []int64{5, 4, 3, 2, 1}},
			hints: map[string]uint64{"x": 10},
			// min cost is input 'x' length 0, 10 for list creation, 2 for arg costs
			// max cost is input 'x' length 10, 10 for list creation, 2 for arg costs
			estimatedCost: cost.RangedCostEstimate(12, 42),
			// actual cost is 'x' length 5 * list literal length 3, 10 for list creation, 2 for arg cost
			actualCost: 27,
		},
		{
			expr: `sets.contains(x, [1, 1, 1, 1, 1])`,
			vars: []cel.EnvOption{cel.Variable("x", cel.ListType(cel.IntType))},
			in:   map[string]any{"x": []int64{5, 4, 3, 2, 1}},
			// min cost is input 'x' length 0, 10 for list creation, 2 for arg costs
			// max cost is effectively infinite due to missing size hint for 'x'
			estimatedCost: cost.RangedCostEstimate(12, math.MaxUint64),
			// actual cost is 'x' length 5 * list literal length 5, 10 for list creation, 2 for arg cost
			actualCost: 37,
		},
		{
			expr:          `sets.contains([], [])`,
			estimatedCost: cost.FixedCostEstimate(21),
			actualCost:    21,
		},
		{
			expr:          `sets.contains([1], [])`,
			estimatedCost: cost.FixedCostEstimate(21),
			actualCost:    21,
		},
		{
			expr:          `sets.contains([1], [1])`,
			estimatedCost: cost.FixedCostEstimate(22),
			actualCost:    22,
		},
		{
			expr:          `sets.contains([1], [1, 1])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.contains([1, 1], [1])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.contains([2, 1], [1])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.contains([1, 2, 3, 4], [2, 3])`,
			estimatedCost: cost.FixedCostEstimate(29),
			actualCost:    29,
		},
		{
			expr:          `sets.contains([1], [1.0, 1])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.contains([1, 2], [2u, 2.0])`,
			estimatedCost: cost.FixedCostEstimate(25),
			actualCost:    25,
		},
		{
			expr:          `sets.contains([1, 2u], [2, 2.0])`,
			estimatedCost: cost.FixedCostEstimate(25),
			actualCost:    25,
		},
		{
			expr:          `sets.contains([1, 2.0, 3u], [1.0, 2u, 3])`,
			estimatedCost: cost.FixedCostEstimate(30),
			actualCost:    30,
		},
		{
			expr: `sets.contains([[1], [2, 3]], [[2, 3.0]])`,
			// 10 for each list creation, top-level list sizes are 2, 1
			estimatedCost: cost.FixedCostEstimate(53),
			actualCost:    53,
		},
		{
			expr:          `!sets.contains([1], [2])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `!sets.contains([1], [1, 2])`,
			estimatedCost: cost.FixedCostEstimate(24),
			actualCost:    24,
		},
		{
			expr:          `!sets.contains([1], ["1", 1])`,
			estimatedCost: cost.FixedCostEstimate(24),
			actualCost:    24,
		},
		{
			expr:          `!sets.contains([1], [1.1, 1u])`,
			estimatedCost: cost.FixedCostEstimate(24),
			actualCost:    24,
		},

		// set equivalence (note the cost factor is higher as it's basically two contains checks)
		{
			expr:          `sets.equivalent([], [])`,
			estimatedCost: cost.FixedCostEstimate(21),
			actualCost:    21,
		},
		{
			expr:          `sets.equivalent([1], [1])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.equivalent([1], [1, 1])`,
			estimatedCost: cost.FixedCostEstimate(25),
			actualCost:    25,
		},
		{
			expr:          `sets.equivalent([1, 1], [1])`,
			estimatedCost: cost.FixedCostEstimate(25),
			actualCost:    25,
		},
		{
			expr:          `sets.equivalent([1], [1u, 1.0])`,
			estimatedCost: cost.FixedCostEstimate(25),
			actualCost:    25,
		},
		{
			expr:          `sets.equivalent([1], [1u, 1.0])`,
			estimatedCost: cost.FixedCostEstimate(25),
			actualCost:    25,
		},
		{
			expr:          `sets.equivalent([1, 2, 3], [3u, 2.0, 1])`,
			estimatedCost: cost.FixedCostEstimate(39),
			actualCost:    39,
		},
		{
			expr:          `sets.equivalent([[1.0], [2, 3]], [[1], [2, 3.0]])`,
			estimatedCost: cost.FixedCostEstimate(69),
			actualCost:    69,
		},
		{
			expr:          `!sets.equivalent([2, 1], [1])`,
			estimatedCost: cost.FixedCostEstimate(26),
			actualCost:    26,
		},
		{
			expr:          `!sets.equivalent([1], [1, 2])`,
			estimatedCost: cost.FixedCostEstimate(26),
			actualCost:    26,
		},
		{
			expr:          `!sets.equivalent([1, 2], [2u, 2, 2.0])`,
			estimatedCost: cost.FixedCostEstimate(34),
			actualCost:    34,
		},
		{
			expr:          `!sets.equivalent([1, 2], [1u, 2, 2.3])`,
			estimatedCost: cost.FixedCostEstimate(34),
			actualCost:    34,
		},

		// set intersection
		{
			expr:          `sets.intersects([1], [1])`,
			estimatedCost: cost.FixedCostEstimate(22),
			actualCost:    22,
		},
		{
			expr:          `sets.intersects([1], [1, 1])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.intersects([1, 1], [1])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.intersects([2, 1], [1])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.intersects([1], [1, 2])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.intersects([1], [1.0, 2])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `sets.intersects([1, 2], [2u, 2, 2.0])`,
			estimatedCost: cost.FixedCostEstimate(27),
			actualCost:    27,
		},
		{
			expr:          `sets.intersects([1, 2], [1u, 2, 2.3])`,
			estimatedCost: cost.FixedCostEstimate(27),
			actualCost:    27,
		},
		{
			expr:          `sets.intersects([[1], [2, 3]], [[1, 2], [2, 3.0]])`,
			estimatedCost: cost.FixedCostEstimate(65),
			actualCost:    65,
		},
		{
			expr:          `!sets.intersects([], [])`,
			estimatedCost: cost.FixedCostEstimate(22),
			actualCost:    22,
		},
		{
			expr:          `!sets.intersects([1], [])`,
			estimatedCost: cost.FixedCostEstimate(22),
			actualCost:    22,
		},
		{
			expr:          `!sets.intersects([1], [2])`,
			estimatedCost: cost.FixedCostEstimate(23),
			actualCost:    23,
		},
		{
			expr:          `!sets.intersects([1], ["1", 2])`,
			estimatedCost: cost.FixedCostEstimate(24),
			actualCost:    24,
		},
		{
			expr:          `!sets.intersects([1], [1.1, 2u])`,
			estimatedCost: cost.FixedCostEstimate(24),
			actualCost:    24,
		},
	}

	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			env := testSetsEnv(t, tc.vars...)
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
				testEvalWithCost(t, env, ast, tc.in, tc.actualCost)
			}
		})
	}
}

func TestSetsMembershipRewriter(t *testing.T) {
	tests := []struct {
		expr      string
		optimized string
		opts      []cel.EnvOption
		in        map[string]any
		out       ref.Val
	}{
		{
			expr:      `a in [1, 2, 3, 4]`,
			optimized: `a in {1: true, 2: true, 3: true, 4: true}`,
			opts: []cel.EnvOption{
				cel.Variable("a", cel.IntType),
			},
			in: map[string]any{
				"a": 3,
			},
			out: types.True,
		},
		{
			expr:      `a in ['1', '2', '3', 4]`,
			optimized: `a in {"1": true, "2": true, "3": true, 4: true}`,
			opts: []cel.EnvOption{
				cel.Variable("a", cel.IntType),
			},
			in: map[string]any{
				"a": 3,
			},
			out: types.False,
		},
		{
			expr:      `a in [1u, '2', '3', 4]`,
			optimized: `a in {1u: true, "2": true, "3": true, 4: true}`,
			opts: []cel.EnvOption{
				cel.Variable("a", cel.IntType),
			},
			in: map[string]any{
				"a": 4,
			},
			out: types.True,
		},
		{
			expr:      `a in [1u, 2.0, '3', 4]`,
			optimized: `a in [1u, 2.0, "3", 4]`,
			opts: []cel.EnvOption{
				cel.Variable("a", cel.IntType),
			},
			in: map[string]any{
				"a": 4,
			},
			out: types.True,
		},
		{
			expr:      `a in [b, 32]`,
			optimized: `a in [b, 32]`,
			opts: []cel.EnvOption{
				cel.Variable("a", cel.IntType),
				cel.Variable("b", cel.IntType),
			},
			in: map[string]any{
				"a": 4,
				"b": 4,
			},
			out: types.True,
		},
		{
			expr:      `a in {b: c}`,
			optimized: `a in {b: c}`,
			opts: []cel.EnvOption{
				cel.Variable("a", cel.IntType),
				cel.Variable("b", cel.IntType),
				cel.Variable("c", cel.IntType),
			},
			in: map[string]any{
				"a": 4,
				"b": 42,
				"c": 123,
			},
			out: types.False,
		},
		{
			expr:      `a in {3: true}`,
			optimized: `a in {3: true}`,
			opts: []cel.EnvOption{
				cel.Variable("a", cel.IntType),
			},
			in: map[string]any{
				"a": 4,
			},
			out: types.False,
		},
		{
			expr:      `a in ["hello", "world"].map(i, i in ["goodbye", "world"], i + i)`,
			optimized: `a in ["hello", "world"].map(i, i in {"goodbye": true, "world": true}, i + i)`,
			opts: []cel.EnvOption{
				cel.Variable("a", cel.StringType),
			},
			in: map[string]any{
				"a": "worldworld",
			},
			out: types.True,
		},
		{
			expr:      `a in [test.GlobalEnum.GOO, test.GlobalEnum.GAR, test.GlobalEnum.GAZ]`,
			optimized: `a in {0: true, 1: true, 2: true}`,
			opts: []cel.EnvOption{
				cel.Container("google.expr.proto3"),
				cel.Variable("a", cel.IntType),
				cel.Types(&proto3pb.TestAllTypes{}),
			},
			in: map[string]any{
				"a": proto3pb.GlobalEnum_GAZ,
			},
			out: types.True,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			env := testSetsEnv(t, tc.opts...)
			var asts []*cel.Ast
			a, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
			asts = append(asts, a)
			setsOpt, err := NewSetMembershipOptimizer()
			if err != nil {
				t.Fatalf("NewSetMembershipOptimizer() failed with error: %v", err)
			}
			opt, err := cel.NewStaticOptimizer(setsOpt)
			if err != nil {
				t.Fatalf("cel.NewStaticOptimizer() failed with error: %v", err)
			}
			optAST, iss := opt.Optimize(env, a)
			if iss.Err() != nil {
				t.Fatalf("opt.Optimize() failed: %v", iss.Err())
			}
			optExpr, err := cel.AstToString(optAST)
			if err != nil {
				t.Fatalf("cel.AstToString() failed :%v", err)
			}
			if tc.optimized != optExpr {
				t.Errorf("got %v, wanted optimized expr %v", optExpr, tc.optimized)
			}
			asts = append(asts, optAST)

			for _, ast := range asts {
				prg, err := env.Program(ast)
				if err != nil {
					t.Fatalf("env.Program() failed: %v", err)
				}
				in := tc.in
				if in == nil {
					in = map[string]any{}
				}
				out, _, err := prg.Eval(in)
				if err != nil {
					t.Fatalf("prg.Eval() failed: %v", err)
				}
				if out != tc.out {
					t.Errorf("prg.Eval() got %v, wanted %v for expr: %s", out, tc.out, tc.expr)
				}
			}
		})
	}
}

func TestSetsVersion(t *testing.T) {
	_, err := cel.NewEnv(Sets(SetsVersion(0)))
	if err != nil {
		t.Fatalf("SetsVersion(0) failed: %v", err)
	}
}

func testSetsEnv(t *testing.T, opts ...cel.EnvOption) *cel.Env {
	t.Helper()
	baseOpts := []cel.EnvOption{cel.EnableMacroCallTracking(), Sets()}
	env, err := cel.NewEnv(append(baseOpts, opts...)...)
	if err != nil {
		t.Fatalf("cel.NewEnv(Sets()) failed: %v", err)
	}
	return env
}

// costV0 records the estimate a case produces under cost.ModelVersion0, for the cost tables'
// estimatedCostV0 fields. It exists because the constructors return values, and a table field of
// pointer type needs something addressable.
func costV0(lo, hi uint64) *cost.CostEstimate {
	est := cost.RangedCostEstimate(lo, hi)
	return &est
}

// actualV0 returns a ModelVersion0 runtime cost expectation for a cost table entry.
//
//go:fix inline
func actualV0(n uint64) *uint64 {
	return new(n)
}

// ledgerV0 passes an optional ModelVersion0 runtime cost expectation to testEvalWithCost.
func ledgerV0(n *uint64) []uint64 {
	if n == nil {
		return nil
	}
	return []uint64{*n}
}

// testCheckCost asserts the estimated cost at the latest cost model revision and at ModelVersion0,
// so that a case the revision moved shows both numbers side by side.
//
// wantEstV0 is nil for the common case where the revision leaves the estimate alone. Nil asserts
// that equivalence rather than skipping the check, which keeps the set of non-nil entries across
// the cost tables an exact ledger of what the revision changed.
func testCheckCost(t *testing.T, env *cel.Env, ast *cel.Ast, hints map[string]uint64, wantEst cost.CostEstimate, wantEstV0 *cost.CostEstimate) {
	t.Helper()
	if len(hints) == 0 {
		hints = map[string]uint64{}
	}
	estimate := func(opts ...cost.CostOption) cost.CostEstimate {
		t.Helper()
		est, err := env.EstimateCost(ast, testCostHintEstimator{hints: hints}, opts...)
		if err != nil {
			t.Fatalf("env.EstimateCost() failed: %v", err)
		}
		return est
	}
	if est := estimate(); !reflect.DeepEqual(est, wantEst) {
		t.Errorf("env.EstimateCost() got %v, wanted %v", est, wantEst)
	}
	wantLegacy := wantEst
	if wantEstV0 != nil {
		wantLegacy = *wantEstV0
	}
	est := estimate(cost.ModelVersion(0))
	if !reflect.DeepEqual(est, wantLegacy) {
		t.Errorf("env.EstimateCost(version 0) got %v, wanted %v", est, wantLegacy)
	}
	checkCostGoldenV0Estimate(t, env, ast, testCostHintEstimator{hints: hints})
}

// testEvalWithCost asserts the tracked cost at the latest cost model revision and, for a checked
// ast, at ModelVersion0.
//
// wantCostV0 is omitted for the common case where the revision leaves the charge alone. Omitting
// it asserts that equivalence, so that the cases which supply it are an exact ledger of the
// charges the revision changed.
func testEvalWithCost(t *testing.T, env *cel.Env, ast *cel.Ast, in any, wantCost uint64, wantCostV0 ...uint64) {
	t.Helper()
	prgOpts := []cel.ProgramOption{}
	if ast.IsChecked() {
		prgOpts = append(prgOpts, cel.CostTracking(nil))
	}
	prg, err := env.Program(ast, prgOpts...)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	var data any = cel.NoVars()
	if in != nil {
		data = in
	}
	out, det, err := prg.Eval(data)
	if err != nil {
		t.Fatal(err)
	} else if out.Value() != true {
		t.Errorf("got %v, wanted true", out.Value())
	}
	if det.ActualCost() != nil && *det.ActualCost() != wantCost {
		t.Errorf("prg.Eval() had cost %v, wanted %v", *det.ActualCost(), wantCost)
	}
	if !ast.IsChecked() {
		return
	}
	wantLegacy := wantCost
	if len(wantCostV0) > 0 {
		wantLegacy = wantCostV0[0]
	}
	envV0, err := env.Extend(cel.CostModelVersion(0))
	if err != nil {
		t.Fatalf("env.Extend(CostModelVersion(0)) failed: %v", err)
	}
	prgV0, err := envV0.Program(ast, cel.CostTracking(nil))
	if err != nil {
		t.Fatalf("env.Program(version 0) failed: %v", err)
	}
	if _, det, err = prgV0.Eval(data); err != nil {
		t.Fatalf("prg.Eval(version 0) failed: %v", err)
	}
	if *det.ActualCost() != wantLegacy {
		t.Errorf("prg.Eval(version 0) had cost %v, wanted %v", *det.ActualCost(), wantLegacy)
	}
	checkCostGoldenV0Actual(t, env, ast, in)
}

type testCostHintEstimator struct {
	hints map[string]uint64
}

func (tc testCostHintEstimator) EstimateSize(element cost.AstNode) *cost.SizeEstimate {
	if l, ok := tc.hints[strings.Join(element.Path(), ".")]; ok {
		est := cost.RangedSizeEstimate(0, l)
		return &est
	}
	return nil
}

func (testCostHintEstimator) EstimateCallCost(function, overloadID string, target *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
	return nil
}

type containsOverrideLister struct {
	traits.Lister
	contains func(ref.Val) ref.Val
}

func (l containsOverrideLister) Contains(elem ref.Val) ref.Val {
	return l.contains(elem)
}

func TestSetsIntersectsPropagatesErrorsAndUnknowns(t *testing.T) {
	listA := types.DefaultTypeAdapter.NativeToValue([]int64{1, 2})
	baseB := types.DefaultTypeAdapter.NativeToValue([]int64{3}).(traits.Lister)

	t.Run("propagates error when no element matches", func(t *testing.T) {
		wantErr := types.NewErr("contains boom")
		listB := containsOverrideLister{
			Lister: baseB,
			contains: func(elem ref.Val) ref.Val {
				if elem == types.Int(1) {
					return wantErr
				}
				return types.False
			},
		}
		if got := setsIntersects(listA, listB); got != wantErr {
			t.Errorf("setsIntersects() = %v; want %v", got, wantErr)
		}
	})

	t.Run("propagates unknown when no element matches", func(t *testing.T) {
		wantUnk := types.NewUnknown(7, nil)
		listB := containsOverrideLister{
			Lister: baseB,
			contains: func(elem ref.Val) ref.Val {
				if elem == types.Int(1) {
					return wantUnk
				}
				return types.False
			},
		}
		if got := setsIntersects(listA, listB); got != wantUnk {
			t.Errorf("setsIntersects() = %v; want %v", got, wantUnk)
		}
	})

	t.Run("true absorbs earlier error", func(t *testing.T) {
		listB := containsOverrideLister{
			Lister: baseB,
			contains: func(elem ref.Val) ref.Val {
				if elem == types.Int(1) {
					return types.NewErr("ignored")
				}
				return types.True
			},
		}
		if got := setsIntersects(listA, listB); got != types.True {
			t.Errorf("setsIntersects() = %v; want true", got)
		}
	})

	t.Run("true absorbs earlier unknown", func(t *testing.T) {
		listB := containsOverrideLister{
			Lister: baseB,
			contains: func(elem ref.Val) ref.Val {
				if elem == types.Int(1) {
					return types.NewUnknown(7, nil)
				}
				return types.True
			},
		}
		if got := setsIntersects(listA, listB); got != types.True {
			t.Errorf("setsIntersects() = %v; want true", got)
		}
	})

	t.Run("unknown takes precedence over earlier error", func(t *testing.T) {
		wantUnk := types.NewUnknown(9, nil)
		listB := containsOverrideLister{
			Lister: baseB,
			contains: func(elem ref.Val) ref.Val {
				if elem == types.Int(1) {
					return types.NewErr("contains boom")
				}
				return wantUnk
			},
		}
		if got := setsIntersects(listA, listB); got != wantUnk {
			t.Errorf("setsIntersects() = %v; want %v", got, wantUnk)
		}
	})

	t.Run("unknown takes precedence over later error", func(t *testing.T) {
		wantUnk := types.NewUnknown(9, nil)
		listB := containsOverrideLister{
			Lister: baseB,
			contains: func(elem ref.Val) ref.Val {
				if elem == types.Int(1) {
					return wantUnk
				}
				return types.NewErr("contains boom")
			},
		}
		if got := setsIntersects(listA, listB); got != wantUnk {
			t.Errorf("setsIntersects() = %v; want %v", got, wantUnk)
		}
	})

	t.Run("merges multiple unknowns", func(t *testing.T) {
		unk1 := types.NewUnknown(7, nil)
		unk2 := types.NewUnknown(8, nil)
		want := types.MergeUnknowns(unk1, unk2)
		listB := containsOverrideLister{
			Lister: baseB,
			contains: func(elem ref.Val) ref.Val {
				if elem == types.Int(1) {
					return unk1
				}
				return unk2
			},
		}
		got := setsIntersects(listA, listB)
		gotUnk, ok := got.(*types.Unknown)
		if !ok || !reflect.DeepEqual(gotUnk.IDs(), want.IDs()) {
			t.Errorf("setsIntersects() = %v; want merged unknown %v", got, want)
		}
	})

	t.Run("keeps first error when multiple errors occur", func(t *testing.T) {
		firstErr := types.NewErr("first")
		listB := containsOverrideLister{
			Lister: baseB,
			contains: func(elem ref.Val) ref.Val {
				if elem == types.Int(1) {
					return firstErr
				}
				return types.NewErr("second")
			},
		}
		if got := setsIntersects(listA, listB); got != firstErr {
			t.Errorf("setsIntersects() = %v; want %v", got, firstErr)
		}
	})

	t.Run("empty list returns false", func(t *testing.T) {
		empty := types.DefaultTypeAdapter.NativeToValue([]int64{})
		if got := setsIntersects(empty, baseB); got != types.False {
			t.Errorf("setsIntersects() = %v; want false", got)
		}
	})
}
