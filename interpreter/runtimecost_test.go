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
	"cel.dev/cel-go/common/stdlib"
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

func attrContainsUnaryFunc(attr Attribute, fn string) bool {
	switch a := attr.(type) {
	case *relativeAttribute:
		return containsUnaryFunc(a.operand, fn)
	case *conditionalAttribute:
		return containsUnaryFunc(a.expr, fn) ||
			attrContainsUnaryFunc(a.truthy, fn) ||
			attrContainsUnaryFunc(a.falsy, fn)
	}
	return false
}

func containsUnaryFunc(i InterpretableV2, fn string) bool {
	if i == nil {
		return false
	}
	if p, ok := i.(*plannedInterpretable); ok {
		return containsUnaryFunc(p.InterpretableV2, fn)
	}
	if u, ok := i.(*evalUnary); ok && u.function == fn {
		return true
	}
	if call, ok := i.(InterpretableCall); ok {
		for _, arg := range call.Args() {
			if containsUnaryFunc(arg, fn) {
				return true
			}
		}
	}
	if attr, ok := i.(InterpretableAttribute); ok {
		return attrContainsUnaryFunc(attr.Attr(), fn)
	}
	return false
}

func TestDynElision(t *testing.T) {
	cont := containers.DefaultContainer
	reg := newTestRegistry(t)
	attrs := NewAttributeFactory(cont, reg, reg)

	env, err := checker.NewEnv(cont, reg)
	if err != nil {
		t.Fatalf("checker.NewEnv() failed: %v", err)
	}
	if err := env.AddIdents(
		decls.NewVariable("cond", types.BoolType),
		decls.NewVariable("a", types.IntType),
		decls.NewVariable("b", types.IntType),
		decls.NewVariable("l", types.NewListType(types.IntType)),
		decls.NewVariable("m", types.NewMapType(types.StringType, types.IntType)),
	); err != nil {
		t.Fatalf("AddIdents() failed: %v", err)
	}
	customDynDecl, err := decls.NewFunction("dyn",
		decls.MemberOverload("int_dyn", []*types.Type{types.IntType}, types.IntType,
			decls.UnaryBinding(func(val ref.Val) ref.Val { return val }),
		),
	)
	if err != nil {
		t.Fatalf("NewFunction(dyn) failed: %v", err)
	}
	if err := env.AddFunctions(stdlib.Functions()...); err != nil {
		t.Fatalf("AddFunctions(stdlib) failed: %v", err)
	}
	if err := env.AddFunctions(customDynDecl); err != nil {
		t.Fatalf("AddFunctions(customDyn) failed: %v", err)
	}

	disp := NewDispatcher()
	addFunctionBindings(t, disp)
	if err := disp.Add(&functions.Overload{
		Operator: "int_dyn",
		Unary:    func(val ref.Val) ref.Val { return val },
	}); err != nil {
		t.Fatalf("disp.Add(int_dyn) failed: %v", err)
	}
	interp := NewInterpreter(disp, cont, reg, reg, attrs)

	act, err := NewActivation(map[string]any{
		"cond": true,
		"a":    int64(7),
		"b":    int64(9),
		"l":    []int64{7, 8},
		"m":    map[string]int64{"a": 7},
	})
	if err != nil {
		t.Fatalf("NewActivation() failed: %v", err)
	}

	tests := []struct {
		name       string
		expr       string
		wantElided bool
		wantCost   uint64
		wantResult ref.Val
	}{
		{
			name:       "ident wrapped in dyn",
			expr:       `dyn(a)`,
			wantElided: true,
			wantCost:   1,
			wantResult: types.Int(7),
		},
		{
			name:       "nested dyn",
			expr:       `dyn(dyn(a))`,
			wantElided: true,
			wantCost:   1,
			wantResult: types.Int(7),
		},
		{
			name:       "select on dyn map avoids relativeAttribute",
			expr:       `dyn(m).a`,
			wantElided: true,
			wantCost:   2,
			wantResult: types.Int(7),
		},
		{
			name:       "index on dyn list avoids relativeAttribute",
			expr:       `dyn(l)[0]`,
			wantElided: true,
			wantCost:   2,
			wantResult: types.Int(7),
		},
		{
			name:       "dyn list indexed by dyn const",
			expr:       `dyn(l)[dyn(0)]`,
			wantElided: true,
			wantCost:   2,
			wantResult: types.Int(7),
		},
		{
			name:       "presence test on dyn map",
			expr:       `has(dyn(m).a)`,
			wantElided: true,
			wantCost:   2,
			wantResult: types.True,
		},
		{
			name:       "conditional branch wrapped in dyn",
			expr:       `cond ? dyn(a) : b`,
			wantElided: true,
			wantCost:   1,
			wantResult: types.Int(7),
		},
		{
			name:       "member dyn overload is not elided",
			expr:       `a.dyn()`,
			wantElided: false,
			wantCost:   2,
			wantResult: types.Int(7),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := common.NewTextSource(tc.expr)
			parsed, errs := parser.Parse(src)
			if len(errs.GetErrors()) != 0 {
				t.Fatalf("Parse(%q) failed: %v", tc.expr, errs.ToDisplayString())
			}
			checked, errs := checker.Check(parsed, src, env)
			if len(errs.GetErrors()) != 0 {
				t.Fatalf("Check(%q) failed: %v", tc.expr, errs.ToDisplayString())
			}

			// Default plan (no cost tracker) elides standard dyn calls.
			plan, err := interp.NewInterpretable(checked)
			if err != nil {
				t.Fatalf("NewInterpretable(%q) failed: %v", tc.expr, err)
			}
			if gotDyn := containsUnaryFunc(plan, "dyn"); gotDyn == tc.wantElided {
				t.Errorf("default plan containsUnaryFunc(dyn) = %v, wantElided = %v", gotDyn, tc.wantElided)
			}

			for _, ver := range []struct {
				name string
				opts []cost.TrackerOption
			}{
				{name: "v1", opts: []cost.TrackerOption{cost.ModelVersion(1)}},
				{name: "latest", opts: nil},
				{name: "v0", opts: []cost.TrackerOption{cost.ModelVersion(0)}},
			} {
				t.Run(ver.name, func(t *testing.T) {
					tracker, err := NewCostTracker(nil, ver.opts...)
					if err != nil {
						t.Fatalf("NewCostTracker() failed: %v", err)
					}
					factoryCalls := 0
					prg, err := interp.NewInterpretable(checked,
						CostObserver(CostTrackerFactory(func() (*CostTracker, error) {
							factoryCalls++
							return tracker, nil
						})))
					if err != nil {
						t.Fatalf("NewInterpretable(%q) failed: %v", tc.expr, err)
					}
					if factoryCalls != 0 {
						t.Errorf("CostTrackerFactory called %d times during planning, want 0", factoryCalls)
					}
					if gotDyn := containsUnaryFunc(prg, "dyn"); gotDyn == tc.wantElided {
						t.Errorf("containsUnaryFunc(dyn) = %v, wantElided = %v", gotDyn, tc.wantElided)
					}
					frame, err := NewExecutionFrame(act)
					if err != nil {
						t.Fatalf("NewExecutionFrame() failed: %v", err)
					}
					res := prg.Exec(frame)
					if res.Equal(tc.wantResult) != types.True {
						t.Errorf("prg.Exec(%q) = %v, want %v", tc.expr, res, tc.wantResult)
					}
					if got := tracker.ActualCost(); got != tc.wantCost {
						t.Errorf("tracker.ActualCost() = %d, want %d", got, tc.wantCost)
					}
				})
			}
		})
	}

	// Invalid constant qualifier types exposed by eliding dyn(...) must defer to runtime errors
	// so logical operators can absorb them per CEL semantics.
	badKeyTests := []struct {
		expr    string
		wantVal ref.Val
		wantErr bool
	}{
		{expr: `{0: 1, 2: 2, 5: 3}[dyn(b'')]`, wantErr: true},
		{expr: `dyn({0: 1, 2: 2, 5: 3}[dyn(b'')]) || false`, wantErr: true},
		{expr: `dyn({0: 1, 2: 2, 5: 3}[dyn(b'')]) || true`, wantVal: types.True},
		{expr: `dyn({0: 1, 2: 2, 5: 3}[dyn(b'')]) && false`, wantVal: types.False},
		{expr: `dyn({0: 1, 2: 2, 5: 3}[dyn(b'')]) && true`, wantErr: true},
		{expr: `dyn({0: 1}[dyn(null)]) || true`, wantVal: types.True},
	}
	for _, tc := range badKeyTests {
		t.Run("bad_const_key/"+tc.expr, func(t *testing.T) {
			src := common.NewTextSource(tc.expr)
			parsed, errs := parser.Parse(src)
			if len(errs.GetErrors()) != 0 {
				t.Fatalf("Parse(%q) failed: %v", tc.expr, errs.ToDisplayString())
			}
			checked, errs := checker.Check(parsed, src, env)
			if len(errs.GetErrors()) != 0 {
				t.Fatalf("Check(%q) failed: %v", tc.expr, errs.ToDisplayString())
			}
			prg, err := interp.NewInterpretable(checked)
			if err != nil {
				t.Fatalf("NewInterpretable(%q) returned plan-time error: %v", tc.expr, err)
			}
			frame, err := NewExecutionFrame(EmptyActivation())
			if err != nil {
				t.Fatalf("NewExecutionFrame() failed: %v", err)
			}
			res := prg.Exec(frame)
			if tc.wantErr {
				if !types.IsError(res) {
					t.Errorf("prg.Exec(%q) = %v, want runtime error", tc.expr, res)
				}
				return
			}
			if res.Equal(tc.wantVal) != types.True {
				t.Errorf("prg.Exec(%q) = %v, want %v", tc.expr, res, tc.wantVal)
			}
		})
	}
}
