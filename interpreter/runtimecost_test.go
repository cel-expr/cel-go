// Copyright 2022 Google LLC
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

package interpreter

import (
	"reflect"
	"strconv"
	"testing"

	"cel.dev/cel-go/checker"
	"cel.dev/cel-go/common"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/containers"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/common/functions"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/parser"
)

func TestCostTrackerForwarding(t *testing.T) {
	tracker, err := NewCostTracker(nil,
		CostTrackerLimit(100),
		PresenceTestHasCost(true),
		OverloadCostTracker(overloads.ContainsString, func(args []ref.Val, result ref.Val) *uint64 {
			c := uint64(5)
			return &c
		}),
	)
	if err != nil {
		t.Fatalf("NewCostTracker() failed: %v", err)
	}

	clone, err := tracker.Clone()
	if err != nil {
		t.Fatalf("tracker.Clone() failed: %v", err)
	}

	clone.CreateList(1, nil)
	if clone.ActualCost() != 10 {
		t.Errorf("clone.ActualCost() = %d, wanted 10", clone.ActualCost())
	}
	if !clone.PresenceTestHasCost() {
		t.Errorf("clone.PresenceTestHasCost() = false, wanted true")
	}
}

func TestCostObserverIntegration(t *testing.T) {
	p, err := parser.NewParser(parser.Macros(parser.AllMacros...))
	if err != nil {
		t.Fatalf("NewParser() failed: %v", err)
	}
	src := common.NewTextSource("a + b")
	parsed, errs := p.Parse(src)
	if len(errs.GetErrors()) != 0 {
		t.Fatalf("Parse() failed: %v", errs.ToDisplayString())
	}

	cont := containers.DefaultContainer
	reg := newTestRegistry(t)
	attrs := NewAttributeFactory(cont, reg, reg)
	env := newTestEnv(t, cont, reg)
	err = env.AddIdents(
		decls.NewVariable("a", types.IntType),
		decls.NewVariable("b", types.IntType),
	)
	if err != nil {
		t.Fatalf("AddIdents() failed: %v", err)
	}

	checked, errs := checker.Check(parsed, src, env)
	if len(errs.GetErrors()) != 0 {
		t.Fatalf("Check() failed: %v", errs.ToDisplayString())
	}

	tracker, err := NewCostTracker(nil)
	if err != nil {
		t.Fatalf("NewCostTracker() failed: %v", err)
	}

	interp := newStandardInterpreter(t, cont, reg, reg, attrs)
	prg, err := interp.NewInterpretable(checked,
		CostObserver(CostTrackerFactory(func() (*CostTracker, error) {
			return tracker, nil
		})))
	if err != nil {
		t.Fatalf("NewInterpretable() failed: %v", err)
	}

	act, err := NewActivation(map[string]any{"a": 1, "b": 2})
	if err != nil {
		t.Fatalf("NewActivation() failed: %v", err)
	}
	frame, err := NewExecutionFrame(act)
	if err != nil {
		t.Fatalf("NewExecutionFrame() failed: %v", err)
	}
	prg.Exec(frame)

	if tracker.ActualCost() != 3 {
		t.Errorf("tracker.ActualCost() = %d, wanted 3", tracker.ActualCost())
	}
}

func TestCostLimitExceededPanic(t *testing.T) {
	tracker, err := NewCostTracker(nil, CostTrackerLimit(5))
	if err != nil {
		t.Fatalf("NewCostTracker() failed: %v", err)
	}

	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic on cost limit exceeded")
		}
		if cancelledErr, ok := r.(EvalCancelledError); !ok || cancelledErr.Cause != CostLimitExceeded {
			t.Errorf("got panic %v, wanted EvalCancelledError with CostLimitExceeded", r)
		}
	}()

	tracker.CreateList(1, nil) // base cost = 10 > 5 -> triggers limitExceededHandler -> panics EvalCancelledError
}

func TestListMapAccessCost(t *testing.T) {
	obj := map[string]any{
		"listMap": []any{
			map[string]any{"k": "a1", "v": "b1"},
			map[string]any{"k": "a2", "v": "b2"},
			map[string]any{"k": "a3", "v": "b3", "v2": "z"},
		},
	}
	expectCost := map[string]uint64{
		"has(self.listMap[0].v)":                           3,
		"self.listMap.all(m, m.k.startsWith('a'))":         21,
		"self.listMap.all(m, !has(m.v2) || m.v2 == 'z')":   21,
		"self.listMap.exists(m, m.k.endsWith('1'))":        13,
		"self.listMap.exists_one(m, m.k == 'a3')":          15,
		"!self.listMap.all(m, m.k.endsWith('1'))":          18,
		"!self.listMap.exists(m, m.v == 'x')":              25,
		"!self.listMap.exists_one(m, m.k.startsWith('a'))": 20,
		// In v0.28.1, filter and map did not incur a +10 base creation cost on empty accumulator init.
		// In HEAD, evaluating the empty list literal in accu_init incurs +10 per comprehension:
		// - size(filter) == 1 was 27 in v0.28.1, currently 37
		"size(self.listMap.filter(m, m.k == 'a1')) == 1":     37,
		"self.listMap.exists(m, m.k == 'a1' && m.v == 'b1')": 16,
		// - map.exists was 55 in v0.28.1, currently 65
		"self.listMap.map(m, m.v).exists(v, v == 'b1')": 65,

		// test comprehensions where the field used in predicates is unset on all but one of the elements:
		// - with has checks:

		"self.listMap.exists(m, has(m.v2) && m.v2 == 'z')":     21,
		"!self.listMap.all(m, has(m.v2) && m.v2 != 'z')":       10,
		"self.listMap.exists_one(m, has(m.v2) && m.v2 == 'z')": 12,
		// - filter.size == 1 was 24 in v0.28.1, currently 34
		"self.listMap.filter(m, has(m.v2) && m.v2 == 'z').size() == 1": 34,
		// - map(filter, transform).size == 1 was 25 in v0.28.1, currently 35
		"self.listMap.map(m, has(m.v2) && m.v2 == 'z', m.v2).size() == 1": 35,
		// - filter.map.size == 1 was 39 in v0.28.1 (two comprehensions), currently 59 (+20)
		"self.listMap.filter(m, has(m.v2) && m.v2 == 'z').map(m, m.v2).size() == 1": 59,
		// - without has checks:

		// all() and exists() macros ignore errors from predicates so long as the condition holds for at least one element
		"self.listMap.exists(m, m.v2 == 'z')": 24,
		"!self.listMap.all(m, m.v2 != 'z')":   22,
	}

	p, err := parser.NewParser(parser.Macros(parser.AllMacros...))
	if err != nil {
		t.Fatalf("NewParser() failed: %v", err)
	}
	cont := containers.DefaultContainer
	reg := newTestRegistry(t)
	attrs := NewAttributeFactory(cont, reg, reg)
	env := newTestEnv(t, cont, reg)
	err = env.AddIdents(decls.NewVariable("self", types.DynType))
	if err != nil {
		t.Fatalf("AddIdents() failed: %v", err)
	}

	for expr, expected := range expectCost {
		t.Run(expr, func(t *testing.T) {
			src := common.NewTextSource(expr)
			parsed, errs := p.Parse(src)
			if len(errs.GetErrors()) != 0 {
				t.Fatalf("Parse(%q) failed: %v", expr, errs.ToDisplayString())
			}
			checked, errs := checker.Check(parsed, src, env)
			if len(errs.GetErrors()) != 0 {
				t.Fatalf("Check(%q) failed: %v", expr, errs.ToDisplayString())
			}
			tracker, err := NewCostTracker(nil,
				PresenceTestHasCost(false),
			)
			if err != nil {
				t.Fatalf("NewCostTracker() failed: %v", err)
			}
			interp := newStandardInterpreter(t, cont, reg, reg, attrs)
			prg, err := interp.NewInterpretable(checked,
				CostObserver(CostTrackerFactory(func() (*CostTracker, error) {
					return tracker, nil
				})))
			if err != nil {
				t.Fatalf("NewInterpretable(%q) failed: %v", expr, err)
			}
			act, err := NewActivation(map[string]any{"self": obj})
			if err != nil {
				t.Fatalf("NewActivation() failed: %v", err)
			}
			frame, err := NewExecutionFrame(act)
			if err != nil {
				t.Fatalf("NewExecutionFrame() failed: %v", err)
			}
			res := prg.Exec(frame)
			actual := tracker.ActualCost()
			t.Logf("expr: %s => res: %v, actual cost: %d, expected: %d", expr, res, actual, expected)
			if actual != expected {
				t.Errorf("expr %q actual cost = %d, wanted %d (res: %v)", expr, actual, expected, res)
			}
		})
	}
}

func TestBindSkipsIterRangeInit(t *testing.T) {
	fac := ast.NewExprFactory()
	tests := []struct {
		name              string
		expr              ast.Expr
		wantNilIterRange  bool
		wantCost          uint64
		wantCostV0        uint64
		wantResult        ref.Val
	}{
		{
			name: "bind skips iterRange list init",
			expr: fac.NewComprehension(1,
				fac.NewList(2, []ast.Expr{}, []int32{}),
				"#unused",
				"a",
				fac.NewLiteral(3, types.Int(42)),
				fac.NewLiteral(4, types.False),
				fac.NewIdent(5, "a"),
				fac.NewCall(6, operators.Add, fac.NewIdent(7, "a"), fac.NewLiteral(8, types.Int(1))),
			),
			wantNilIterRange: true,
			wantCost:         2,
			wantCostV0:       12,
			wantResult:       types.Int(43),
		},
		{
			name: "non-bind empty list comprehension with user iterVar retains iterRange",
			expr: fac.NewComprehension(1,
				fac.NewList(2, []ast.Expr{}, []int32{}),
				"x",
				"a",
				fac.NewLiteral(3, types.Int(42)),
				fac.NewLiteral(4, types.False),
				fac.NewIdent(5, "a"),
				fac.NewIdent(6, "a"),
			),
			wantNilIterRange: false,
			wantCost:         11,
			wantCostV0:       11,
			wantResult:       types.Int(42),
		},
		{
			name: "non-bind comprehension with true loopCondition retains iterRange",
			expr: fac.NewComprehension(1,
				fac.NewList(2, []ast.Expr{}, []int32{}),
				"#unused",
				"a",
				fac.NewLiteral(3, types.Int(42)),
				fac.NewLiteral(4, types.True),
				fac.NewIdent(5, "a"),
				fac.NewIdent(6, "a"),
			),
			wantNilIterRange: false,
			wantCost:         11,
			wantCostV0:       11,
			wantResult:       types.Int(42),
		},
		{
			name: "non-bind comprehension with non-identity loopStep retains iterRange",
			expr: fac.NewComprehension(1,
				fac.NewList(2, []ast.Expr{}, []int32{}),
				"#unused",
				"a",
				fac.NewLiteral(3, types.Int(42)),
				fac.NewLiteral(4, types.False),
				fac.NewLiteral(5, types.Int(0)),
				fac.NewIdent(6, "a"),
			),
			wantNilIterRange: false,
			wantCost:         11,
			wantCostV0:       11,
			wantResult:       types.Int(42),
		},
		{
			name: "non-bind two-var comprehension retains iterRange",
			expr: fac.NewComprehensionTwoVar(1,
				fac.NewList(2, []ast.Expr{}, []int32{}),
				"#unused",
				"v",
				"a",
				fac.NewLiteral(3, types.Int(42)),
				fac.NewLiteral(4, types.False),
				fac.NewIdent(5, "a"),
				fac.NewIdent(6, "a"),
			),
			wantNilIterRange: false,
			wantCost:         11,
			wantCostV0:       11,
			wantResult:       types.Int(42),
		},
	}

	cont := containers.DefaultContainer
	reg := newTestRegistry(t)
	attrs := NewAttributeFactory(cont, reg, reg)
	interp := newStandardInterpreter(t, cont, reg, reg, attrs)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			checked := ast.NewCheckedAST(ast.NewAST(tc.expr, nil), map[int64]*types.Type{}, map[int64]*ast.ReferenceInfo{})
			plan, err := interp.NewInterpretable(checked)
			if err != nil {
				t.Fatalf("NewInterpretable() failed: %v", err)
			}
			fold := unwrapEvalFold(plan)
			if fold == nil {
				t.Fatalf("plan got %T, wanted *evalFold", plan)
			}
			if (fold.iterRange == nil) != tc.wantNilIterRange {
				t.Errorf("fold.iterRange == nil got %v, wanted %v", fold.iterRange == nil, tc.wantNilIterRange)
			}

			for _, ver := range []struct {
				opts []cost.TrackerOption
				want uint64
			}{
				{opts: nil, want: tc.wantCost},
				{opts: []cost.TrackerOption{cost.ModelVersion(0)}, want: tc.wantCostV0},
			} {
				tracker, err := NewCostTracker(nil, ver.opts...)
				if err != nil {
					t.Fatalf("NewCostTracker() failed: %v", err)
				}
				prg, err := interp.NewInterpretable(checked,
					CostObserver(CostTrackerFactory(func() (*CostTracker, error) {
						return tracker, nil
					})))
				if err != nil {
					t.Fatalf("NewInterpretable() with cost tracker failed: %v", err)
				}
				frame, err := NewExecutionFrame(EmptyActivation())
				if err != nil {
					t.Fatalf("NewExecutionFrame() failed: %v", err)
				}
				res := prg.Exec(frame)
				if res.Equal(tc.wantResult) != types.True {
					t.Errorf("prg.Exec() got %v, wanted %v", res, tc.wantResult)
				}
				if got := tracker.ActualCost(); got != ver.want {
					t.Errorf("tracker.ActualCost() got %d, wanted %d", got, ver.want)
				}
			}
		})
	}
}

// recordingEstimator records the function and overload id of every call it is asked to price.
type recordingEstimator struct {
	calls []string
}

func (r *recordingEstimator) CallCost(function, overloadID string, args []ref.Val, result ref.Val) *uint64 {
	r.calls = append(r.calls, function+"/"+overloadID)
	return nil
}

func newRecordingFrame(t *testing.T, vars map[string]any, opts ...CostTrackerOption) (*ExecutionFrame, *recordingEstimator) {
	t.Helper()
	est := &recordingEstimator{}
	tracker, err := NewCostTracker(est, opts...)
	if err != nil {
		t.Fatalf("NewCostTracker() failed: %v", err)
	}
	act, err := NewActivation(vars)
	if err != nil {
		t.Fatalf("NewActivation() failed: %v", err)
	}
	frame, err := NewExecutionFrame(act)
	if err != nil {
		t.Fatalf("NewExecutionFrame() failed: %v", err)
	}
	frame.SetCostTracker(tracker)
	return frame, est
}

// TestDynamicDispatchCostAttribution checks that, when costs are tracked, unary, binary and
// variadic calls without an overload id are computed by the binding's Attribution ops, and charge
// the overload they report.
func TestDynamicDispatchCostAttribution(t *testing.T) {
	var dynCalls []int
	factoryCalls := 0
	report := func(args ...ref.Val) (ref.Val, *functions.ResolvedOverload) {
		dynCalls = append(dynCalls, len(args))
		res := types.Int(len(args))
		if _, isString := args[0].(types.String); isString {
			return res, nil
		}
		return res, functions.NewResolvedOverload("f", "f_"+strconv.Itoa(len(args)))
	}
	// f is bound only by function name, as a function with several overloads is. Its
	// Attribution reports f_<arity>, or nothing when the first argument is a string.
	f := &functions.Overload{
		Operator: "f",
		Unary:    func(arg ref.Val) ref.Val { return types.Int(1) },
		Binary:   func(lhs, rhs ref.Val) ref.Val { return types.Int(2) },
		Function: func(args ...ref.Val) ref.Val { return types.Int(len(args)) },
		Attribution: func() *functions.AttributedOverload {
			factoryCalls++
			return &functions.AttributedOverload{
				Unary:    func(arg ref.Val) (ref.Val, *functions.ResolvedOverload) { return report(arg) },
				Binary:   func(lhs, rhs ref.Val) (ref.Val, *functions.ResolvedOverload) { return report(lhs, rhs) },
				Function: report,
			}
		},
	}
	disp := NewDispatcher()
	if err := disp.Add(f); err != nil {
		t.Fatalf("Add() failed: %v", err)
	}
	cont := containers.DefaultContainer
	reg := newTestRegistry(t)
	interp := NewInterpreter(disp, cont, reg, reg, NewAttributeFactory(cont, reg, reg))
	p, err := parser.NewParser()
	if err != nil {
		t.Fatalf("NewParser() failed: %v", err)
	}

	tests := []struct {
		expr string
		// overloadID is the id the type-checker resolved the call to, if any.
		overloadID string
		// untracked evaluates the program without a cost tracker.
		untracked bool
		want      ref.Val
		wantDyn   []int
		wantCalls []string
	}{
		{expr: "f(1)", want: types.Int(1), wantDyn: []int{1}, wantCalls: []string{"f/f_1"}},
		{expr: "1.f()", want: types.Int(1), wantDyn: []int{1}, wantCalls: []string{"f/f_1"}},
		{expr: "f(1, 2)", want: types.Int(2), wantDyn: []int{2}, wantCalls: []string{"f/f_2"}},
		{expr: "1.f(2)", want: types.Int(2), wantDyn: []int{2}, wantCalls: []string{"f/f_2"}},
		{expr: "f(1, 2, 3)", want: types.Int(3), wantDyn: []int{3}, wantCalls: []string{"f/f_3"}},
		{expr: "1.f(2, 3)", want: types.Int(3), wantDyn: []int{3}, wantCalls: []string{"f/f_3"}},
		// When no overload is reported, the call is charged as before.
		{expr: "f('a')", want: types.Int(1), wantDyn: []int{1}, wantCalls: []string{"f/"}},
		{expr: "f('a', 2)", want: types.Int(2), wantDyn: []int{2}, wantCalls: []string{"f/"}},
		{expr: "f('a', 2, 3)", want: types.Int(3), wantDyn: []int{3}, wantCalls: []string{"f/"}},
		// A call the type-checker resolved is charged to its overload, even when the overload
		// is implemented by the function-level binding.
		{expr: "f(1)", overloadID: "f_int", want: types.Int(1), wantCalls: []string{"f/f_int"}},
		{expr: "f(1, 2)", overloadID: "f_int_int", want: types.Int(2), wantCalls: []string{"f/f_int_int"}},
		{expr: "f(1, 2, 3)", overloadID: "f_int_int_int", want: types.Int(3), wantCalls: []string{"f/f_int_int_int"}},
		// Without a cost tracker, the plain implementation computes the result and
		// Attribution is never called.
		{expr: "f(1)", untracked: true, want: types.Int(1)},
		{expr: "f(1, 2)", untracked: true, want: types.Int(2)},
		{expr: "f(1, 2, 3)", untracked: true, want: types.Int(3)},
	}
	for _, tc := range tests {
		name := tc.expr
		if tc.overloadID != "" {
			name += "/checked"
		}
		if tc.untracked {
			name += "/untracked"
		}
		t.Run(name, func(t *testing.T) {
			dynCalls, factoryCalls = nil, 0
			parsed, errs := p.Parse(common.NewTextSource(tc.expr))
			if len(errs.GetErrors()) != 0 {
				t.Fatalf("Parse(%q) failed: %v", tc.expr, errs.ToDisplayString())
			}
			if tc.overloadID != "" {
				parsed = ast.NewCheckedAST(parsed, map[int64]*types.Type{},
					map[int64]*ast.ReferenceInfo{parsed.Expr().ID(): ast.NewFunctionReference(tc.overloadID)})
			}
			prg, err := interp.NewInterpretable(parsed)
			if err != nil {
				t.Fatalf("NewInterpretable(%q) failed: %v", tc.expr, err)
			}
			// Planning never calls Attribution; it is called when a call is evaluated with
			// costs tracked.
			if factoryCalls != 0 {
				t.Errorf("NewInterpretable() called Attribution %d times, wanted 0", factoryCalls)
			}
			frame, est := newRecordingFrame(t, map[string]any{})
			if tc.untracked {
				frame.SetCostTracker(nil)
			}
			if got := prg.Exec(frame); got.Equal(tc.want) != types.True {
				t.Errorf("Exec() = %v, wanted %v", got, tc.want)
			}
			if factoryCalls != len(tc.wantDyn) {
				t.Errorf("Attribution calls = %d, wanted %d", factoryCalls, len(tc.wantDyn))
			}
			if !reflect.DeepEqual(dynCalls, tc.wantDyn) {
				t.Errorf("attributed calls by arity = %v, wanted %v", dynCalls, tc.wantDyn)
			}
			if !reflect.DeepEqual(est.calls, tc.wantCalls) {
				t.Errorf("charged calls = %v, wanted %v", est.calls, tc.wantCalls)
			}
		})
	}
}

// TestLateBoundCostAttribution checks that a late-bound call without an overload id is charged
// to the overload its dispatcher matched, at every arity.
func TestLateBoundCostAttribution(t *testing.T) {
	dispatch := func(member bool, args ...ref.Val) (string, bool) {
		if len(args) > 0 {
			if _, isInt := args[0].(types.Int); !isInt {
				return "", false
			}
		}
		return "late_" + strconv.Itoa(len(args)), true
	}
	argsOf := func(vals ...ref.Val) []InterpretableV2 {
		var args []InterpretableV2
		for i, v := range vals {
			args = append(args, NewConstValue(int64(i+2), v))
		}
		return args
	}
	tests := []struct {
		name      string
		overload  string
		args      []InterpretableV2
		wantCalls []string
	}{
		{name: "zero arity", wantCalls: []string{"late/late_0"}},
		{name: "unary", args: argsOf(types.Int(1)), wantCalls: []string{"late/late_1"}},
		{name: "binary", args: argsOf(types.Int(1), types.Int(2)), wantCalls: []string{"late/late_2"}},
		{name: "varargs", args: argsOf(types.Int(1), types.Int(2), types.Int(3)), wantCalls: []string{"late/late_3"}},
		{name: "no matching overload", args: argsOf(types.String("a")), wantCalls: []string{"late/"}},
		{name: "checked", overload: "late_checked", args: argsOf(types.Int(1)), wantCalls: []string{"late/late_checked"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fn := &evalLateBoundFunc{
				id:       1,
				function: "late",
				overload: tc.overload,
				args:     tc.args,
				dispatch: dispatch,
			}
			vars, err := NewFunctionActivation(map[string]any{}, map[string]functions.LateBoundOp{
				"late": func(overloadID string, args ...ref.Val) ref.Val { return types.String(overloadID) },
			})
			if err != nil {
				t.Fatalf("NewFunctionActivation() failed: %v", err)
			}
			frame, err := NewExecutionFrame(vars)
			if err != nil {
				t.Fatalf("NewExecutionFrame() failed: %v", err)
			}
			est := &recordingEstimator{}
			tracker, err := NewCostTracker(est)
			if err != nil {
				t.Fatalf("NewCostTracker() failed: %v", err)
			}
			frame.SetCostTracker(tracker)
			fn.Exec(frame)
			if !reflect.DeepEqual(est.calls, tc.wantCalls) {
				t.Errorf("charged calls = %v, wanted %v", est.calls, tc.wantCalls)
			}
		})
	}
}

// TestLateBoundResolvedOverload checks that the planner gives a late-bound call whose overload the
// type-checker could not determine a single ResolvedOverload per overload id.
func TestLateBoundResolvedOverload(t *testing.T) {
	late, err := decls.NewFunction("late",
		decls.Overload("late_int", []*types.Type{types.IntType}, types.IntType, decls.LateFunctionBinding()),
		decls.Overload("late_string", []*types.Type{types.StringType}, types.IntType, decls.LateFunctionBinding()),
	)
	if err != nil {
		t.Fatalf("NewFunction() failed: %v", err)
	}
	cont := containers.DefaultContainer
	reg := newTestRegistry(t)
	interp := newStandardInterpreter(t, cont, reg, reg, NewAttributeFactory(cont, reg, reg), late)
	p, err := parser.NewParser()
	if err != nil {
		t.Fatalf("NewParser() failed: %v", err)
	}
	parsed, errs := p.Parse(common.NewTextSource("late(1)"))
	if len(errs.GetErrors()) != 0 {
		t.Fatalf("Parse() failed: %v", errs.ToDisplayString())
	}
	plan := func(a *ast.AST) *evalLateBoundFunc {
		t.Helper()
		prg, err := interp.NewInterpretable(a)
		if err != nil {
			t.Fatalf("NewInterpretable() failed: %v", err)
		}
		fn, ok := prg.(*evalLateBoundFunc)
		if !ok {
			t.Fatalf("NewInterpretable() planned %T, wanted *evalLateBoundFunc", prg)
		}
		return fn
	}
	unchecked := plan(parsed)
	if unchecked.resolved == nil {
		t.Fatal("unchecked late-bound call has no resolved overloads, wanted one per overload id")
	}
	first := unchecked.resolvedOverload("late_int")
	if first.Function() != "late" || first.OverloadID() != "late_int" {
		t.Errorf("resolvedOverload() = %s/%s, wanted late/late_int", first.Function(), first.OverloadID())
	}
	if again := unchecked.resolvedOverload("late_int"); again != first {
		t.Errorf("resolvedOverload() returned %p then %p, wanted a single value", first, again)
	}
	checked := plan(ast.NewCheckedAST(parsed, map[int64]*types.Type{},
		map[int64]*ast.ReferenceInfo{parsed.Expr().ID(): ast.NewFunctionReference("late_int")}))
	if checked.resolved != nil {
		t.Error("checked late-bound call has resolved overloads, wanted none")
	}
}

// TestListAppendCostAttribution checks that an elided accumulator append is charged to list add
// when the type-checker did not determine its overload and the accumulator is a list.
func TestListAppendCostAttribution(t *testing.T) {
	cont := containers.DefaultContainer
	reg := newTestRegistry(t)
	attrs := NewAttributeFactory(cont, reg, reg)
	listAdd := functions.NewResolvedOverload(operators.Add, overloads.AddList)
	tests := []struct {
		name      string
		overload  string
		listAdd   *functions.ResolvedOverload
		accu      ref.Val
		wantCalls []string
	}{
		{name: "unchecked list", listAdd: listAdd, accu: reg.NativeToValue([]int64{1}), wantCalls: []string{"_+_/add_list"}},
		{name: "unchecked non-list", listAdd: listAdd, accu: types.String("a"), wantCalls: []string{"_+_/"}},
		{name: "checked", overload: overloads.AddList, accu: reg.NativeToValue([]int64{1}), wantCalls: []string{"_+_/add_list"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			appendNode := &evalListAppend{
				id:       3,
				listID:   4,
				overload: tc.overload,
				accu:     &evalAttr{adapter: reg, attr: attrs.MaybeAttribute(1, "accu")},
				elem:     NewConstValue(2, types.Int(42)),
				adapter:  reg,
				listAdd:  tc.listAdd,
			}
			frame, est := newRecordingFrame(t, map[string]any{"accu": tc.accu})
			appendNode.Exec(frame)
			if !reflect.DeepEqual(est.calls, tc.wantCalls) {
				t.Errorf("charged calls = %v, wanted %v", est.calls, tc.wantCalls)
			}
		})
	}

	// A custom tracker for list add receives the appended element as a list when the append is
	// attributed to list add, including when the element is appended to a mutable accumulator
	// in place. The tracker has no estimator, which would otherwise always request the element.
	var trackedArgs []ref.Val
	tracker, err := NewCostTracker(nil,
		OverloadCostTracker(overloads.AddList, func(args []ref.Val, result ref.Val) *uint64 {
			trackedArgs = append([]ref.Val{}, args...)
			c := uint64(7)
			return &c
		}))
	if err != nil {
		t.Fatalf("NewCostTracker() failed: %v", err)
	}
	act, err := NewActivation(map[string]any{"accu": types.NewMutableList(reg)})
	if err != nil {
		t.Fatalf("NewActivation() failed: %v", err)
	}
	frame, err := NewExecutionFrame(act)
	if err != nil {
		t.Fatalf("NewExecutionFrame() failed: %v", err)
	}
	frame.SetCostTracker(tracker)
	appendNode := &evalListAppend{
		id:      3,
		listID:  4,
		accu:    &evalAttr{adapter: reg, attr: attrs.MaybeAttribute(1, "accu")},
		elem:    NewConstValue(2, types.Int(42)),
		adapter: reg,
		listAdd: listAdd,
	}
	appendNode.Exec(frame)
	if len(trackedArgs) != 2 || trackedArgs[1] == nil || trackedArgs[1].Equal(reg.NativeToValue([]int64{42})) != types.True {
		t.Errorf("list add tracker args = %v, wanted [accu, [42]]", trackedArgs)
	}
}

// TestElidedAppendPlannedWithListAdd checks that the planner attributes an elided append in an
// unchecked expression to list add.
func TestElidedAppendPlannedWithListAdd(t *testing.T) {
	cont := containers.DefaultContainer
	reg := newTestRegistry(t)
	attrs := NewAttributeFactory(cont, reg, reg)
	interp := newStandardInterpreter(t, cont, reg, reg, attrs)
	p, err := parser.NewParser(parser.Macros(parser.AllMacros...))
	if err != nil {
		t.Fatalf("NewParser() failed: %v", err)
	}
	parsed, errs := p.Parse(common.NewTextSource("[1, 2].map(x, x)"))
	if len(errs.GetErrors()) != 0 {
		t.Fatalf("Parse() failed: %v", errs.ToDisplayString())
	}
	prg, err := interp.NewInterpretable(parsed)
	if err != nil {
		t.Fatalf("NewInterpretable() failed: %v", err)
	}
	if _, ok := unwrapEvalFold(prg).step.(*evalListAppend); !ok {
		t.Fatalf("map step planned as %T, wanted *evalListAppend", unwrapEvalFold(prg).step)
	}
	frame, est := newRecordingFrame(t, map[string]any{})
	prg.Exec(frame)
	want := []string{"_+_/add_list", "_+_/add_list"}
	if !reflect.DeepEqual(est.calls, want) {
		t.Errorf("charged calls = %v, wanted %v", est.calls, want)
	}
}
