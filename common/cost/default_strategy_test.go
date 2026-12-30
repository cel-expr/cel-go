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

package cost

import (
	"fmt"
	"math"
	"testing"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

func TestDefaultSizingStrategy_TrackSize(t *testing.T) {
	strat := DefaultSizingStrategy()
	adapter := types.DefaultTypeAdapter

	tests := []struct {
		name     string
		val      ref.Val
		wantSize uint64
		wantOk   bool
	}{
		{
			name:     "nil_value",
			val:      nil,
			wantSize: 0,
			wantOk:   false,
		},
		{
			name:     "string_scalar",
			val:      types.String("hello"),
			wantSize: 5,
			wantOk:   true,
		},
		{
			name:     "list_flat_length",
			val:      adapter.NativeToValue([]int{1, 2, 3}),
			wantSize: 3,
			wantOk:   true,
		},
		{
			name:     "map_flat_length",
			val:      adapter.NativeToValue(map[string]int{"a": 1, "b": 2}),
			wantSize: 2,
			wantOk:   true,
		},
		{
			name:     "int_scalar",
			val:      types.Int(42),
			wantSize: 1,
			wantOk:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotSize, gotOk := strat.TrackSize(nil, tc.val)
			if gotOk != tc.wantOk || gotSize != tc.wantSize {
				t.Errorf("TrackSize(%v) = (%d, %t), want (%d, %t)", tc.val, gotSize, gotOk, tc.wantSize, tc.wantOk)
			}
		})
	}
}

func TestDefaultSizingStrategy_EstimateSize_List(t *testing.T) {
	strat := DefaultSizingStrategy()
	evalCtx := &testEvalContext{strategy: strat}
	fac := ast.NewExprFactory()

	listType := types.NewListType(types.StringType)
	elemExpr1 := fac.NewLiteral(1, types.String("first"))
	elemExpr2 := fac.NewLiteral(2, types.String("second"))
	listExpr := fac.NewList(3, []ast.Expr{elemExpr1, elemExpr2}, []int32{})
	emptyListExpr := fac.NewList(4, []ast.Expr{}, []int32{})
	addCallExpr := fac.NewCall(5, operators.Add, listExpr, listExpr)
	condCallExpr := fac.NewCall(6, operators.Conditional, fac.NewLiteral(7, types.True), listExpr, emptyListExpr)

	listCtx := &testEvalContext{
		estimator: testHintsEstimator{
			hints: map[string]uint64{
				"my_list":        10,
				"my_list.@items": 25,
			},
		},
		strategy: strat,
	}

	intListCtx := &testEvalContext{
		estimator: testHintsEstimator{hints: map[string]uint64{"int_list": 7}},
		strategy:  strat,
	}

	elemOnlyCtx := &testEvalContext{
		estimator: testHintsEstimator{hints: map[string]uint64{"elem_only.@items": 15}},
		strategy:  strat,
	}

	tests := []struct {
		name   string
		ctx    EstimateContext
		node   AstNode
		wantOk bool
		check  func(t *testing.T, sz SizeEstimate)
	}{
		{
			name:   "literal_list_elements",
			ctx:    evalCtx,
			node:   NewAstNode(listExpr, nil, listType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Min != 2 || sz.Max != 2 {
					t.Errorf("got [%d, %d], want [2, 2]", sz.Min, sz.Max)
				}
			},
		},
		{
			name:   "empty_literal_list",
			ctx:    evalCtx,
			node:   NewAstNode(emptyListExpr, nil, listType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Min != 0 || sz.Max != 0 {
					t.Errorf("got [%d, %d], want [0, 0]", sz.Min, sz.Max)
				}
			},
		},
		{
			name:   "add_call_list",
			ctx:    evalCtx,
			node:   NewAstNode(addCallExpr, nil, listType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Min != 4 || sz.Max != 4 {
					t.Errorf("got [%d, %d], want [4, 4]", sz.Min, sz.Max)
				}
			},
		},
		{
			name:   "conditional_call_list",
			ctx:    evalCtx,
			node:   NewAstNode(condCallExpr, nil, listType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Min != 0 || sz.Max != 2 {
					t.Errorf("got [%d, %d], want [0, 2]", sz.Min, sz.Max)
				}
			},
		},
		{
			name:   "one_level_items_path_hint",
			ctx:    listCtx,
			node:   NewAstNode(nil, []string{"my_list"}, listType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Max != 10 || sz.Elem == nil || sz.Elem.Max != 25 {
					t.Errorf("got %v, want Max 10, Elem.Max 25", sz)
				}
			},
		},
		{
			name:   "compute_type_size_element",
			ctx:    intListCtx,
			node:   NewAstNode(nil, []string{"int_list"}, types.NewListType(types.IntType), nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Max != 7 || sz.Elem == nil || sz.Elem.Max != 1 {
					t.Errorf("got %v, want Max 7, Elem.Max 1", sz)
				}
			},
		},
		{
			name:   "elem_size_only_hint",
			ctx:    elemOnlyCtx,
			node:   NewAstNode(nil, []string{"elem_only"}, listType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Elem == nil || sz.Elem.Max != 15 {
					t.Errorf("got %v, want Elem.Max 15", sz)
				}
			},
		},
		{
			name:   "unknown_list_without_hints",
			ctx:    evalCtx,
			node:   NewAstNode(nil, []string{"unknown_list"}, types.NewListType(types.DynType), nil),
			wantOk: false,
		},
		{
			name:   "unparameterized_list_type",
			ctx:    evalCtx,
			node:   NewAstNode(nil, []string{"unparam_list"}, types.NewListType(nil), nil),
			wantOk: false,
		},
		{
			name:   "nil_type_list_node",
			ctx:    evalCtx,
			node:   NewAstNode(nil, []string{"nil_type_list"}, nil, nil),
			wantOk: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := strat.EstimateSize(tc.ctx, tc.node)
			if ok != tc.wantOk {
				t.Fatalf("EstimateSize() ok = %t, want %t", ok, tc.wantOk)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func TestDefaultSizingStrategy_EstimateSize_Map(t *testing.T) {
	strat := DefaultSizingStrategy()
	evalCtx := &testEvalContext{strategy: strat}
	fac := ast.NewExprFactory()

	mapType := types.NewMapType(types.StringType, types.IntType)
	entry1 := fac.NewMapEntry(8, fac.NewLiteral(9, types.String("k1")), fac.NewLiteral(10, types.Int(100)), false)
	entry2 := fac.NewMapEntry(11, fac.NewLiteral(12, types.String("k2")), fac.NewLiteral(13, types.Int(200)), false)
	mapExpr := fac.NewMap(14, []ast.EntryExpr{entry1, entry2})
	emptyMapExpr := fac.NewMap(15, []ast.EntryExpr{})
	condMapExpr := fac.NewCall(16, operators.Conditional, fac.NewLiteral(17, types.True), mapExpr, emptyMapExpr)

	mapCtx := &testEvalContext{
		estimator: testHintsEstimator{
			hints: map[string]uint64{
				"my_map":         8,
				"my_map.@keys":   12,
				"my_map.@values": 30,
			},
		},
		strategy: strat,
	}

	scalarMapCtx := &testEvalContext{
		estimator: testHintsEstimator{hints: map[string]uint64{"scalar_map": 5}},
		strategy:  strat,
	}

	keyOnlyCtx := &testEvalContext{
		estimator: testHintsEstimator{hints: map[string]uint64{"key_only.@keys": 10}},
		strategy:  strat,
	}

	tests := []struct {
		name   string
		ctx    EstimateContext
		node   AstNode
		wantOk bool
		check  func(t *testing.T, sz SizeEstimate)
	}{
		{
			name:   "literal_map_entries",
			ctx:    evalCtx,
			node:   NewAstNode(mapExpr, nil, mapType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Min != 2 || sz.Max != 2 {
					t.Errorf("got [%d, %d], want [2, 2]", sz.Min, sz.Max)
				}
			},
		},
		{
			name:   "empty_literal_map",
			ctx:    evalCtx,
			node:   NewAstNode(emptyMapExpr, nil, mapType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Min != 0 || sz.Max != 0 {
					t.Errorf("got [%d, %d], want [0, 0]", sz.Min, sz.Max)
				}
			},
		},
		{
			name:   "conditional_call_map",
			ctx:    evalCtx,
			node:   NewAstNode(condMapExpr, nil, mapType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Min != 0 || sz.Max != 2 {
					t.Errorf("got [%d, %d], want [0, 2]", sz.Min, sz.Max)
				}
			},
		},
		{
			name:   "one_level_keys_and_values_path_hints",
			ctx:    mapCtx,
			node:   NewAstNode(nil, []string{"my_map"}, mapType, nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Max != 8 || sz.Key == nil || sz.Key.Max != 12 || sz.Elem == nil || sz.Elem.Max != 30 {
					t.Errorf("got %v, want Max 8, Key 12, Elem 30", sz)
				}
			},
		},
		{
			name:   "compute_type_size_key_and_val",
			ctx:    scalarMapCtx,
			node:   NewAstNode(nil, []string{"scalar_map"}, types.NewMapType(types.IntType, types.BoolType), nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Max != 5 || sz.Key == nil || sz.Key.Max != 1 || sz.Elem == nil || sz.Elem.Max != 1 {
					t.Errorf("got %v, want Max 5, Key 1, Elem 1", sz)
				}
			},
		},
		{
			name:   "key_only_hint",
			ctx:    keyOnlyCtx,
			node:   NewAstNode(nil, []string{"key_only"}, types.NewMapType(types.StringType, types.DynType), nil),
			wantOk: true,
			check: func(t *testing.T, sz SizeEstimate) {
				if sz.Key == nil || sz.Key.Max != 10 {
					t.Errorf("got %v, want Key.Max 10", sz)
				}
			},
		},
		{
			name:   "unknown_map_without_hints",
			ctx:    evalCtx,
			node:   NewAstNode(nil, []string{"unknown_map"}, types.NewMapType(types.DynType, types.DynType), nil),
			wantOk: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := strat.EstimateSize(tc.ctx, tc.node)
			if ok != tc.wantOk {
				t.Fatalf("EstimateSize() ok = %t, want %t", ok, tc.wantOk)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func TestDefaultSizingStrategy_EstimateSize_ScalarAndFallback(t *testing.T) {
	strat := DefaultSizingStrategy()
	evalCtx := &testEvalContext{strategy: strat}

	compSz := FixedSizeEstimate(99)
	compNode := NewAstNode(nil, nil, types.StringType, &compSz)
	hintCtx := &testEvalContext{
		estimator: testHintsEstimator{hints: map[string]uint64{"custom_var": 77, "untyped": 42}},
		strategy:  strat,
	}

	tests := []struct {
		name     string
		ctx      EstimateContext
		node     AstNode
		wantSize SizeEstimate
		wantOk   bool
	}{
		{
			name:     "nil_node",
			ctx:      evalCtx,
			node:     nil,
			wantSize: SizeEstimate{},
			wantOk:   false,
		},
		{
			name:     "computed_size_node",
			ctx:      evalCtx,
			node:     compNode,
			wantSize: compSz,
			wantOk:   true,
		},
		{
			name:     "untyped_node_nil_ctx",
			ctx:      nil,
			node:     NewAstNode(nil, []string{"untyped"}, nil, nil),
			wantSize: SizeEstimate{},
			wantOk:   false,
		},
		{
			name:     "untyped_node_with_hint",
			ctx:      hintCtx,
			node:     NewAstNode(nil, []string{"untyped"}, nil, nil),
			wantSize: FixedSizeEstimate(42),
			wantOk:   true,
		},
		{
			name:     "int_scalar",
			ctx:      evalCtx,
			node:     NewAstNode(nil, nil, types.IntType, nil),
			wantSize: FixedSizeEstimate(1),
			wantOk:   true,
		},
		{
			name:     "string_with_hint",
			ctx:      hintCtx,
			node:     NewAstNode(nil, []string{"custom_var"}, types.StringType, nil),
			wantSize: FixedSizeEstimate(77),
			wantOk:   true,
		},
		{
			name:     "string_scalar_no_hints",
			ctx:      evalCtx,
			node:     NewAstNode(nil, nil, types.StringType, nil),
			wantSize: SizeEstimate{},
			wantOk:   false,
		},
		{
			name:     "dyn_scalar_without_hints",
			ctx:      evalCtx,
			node:     NewAstNode(nil, []string{"dyn_var"}, types.DynType, nil),
			wantSize: SizeEstimate{},
			wantOk:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := strat.EstimateSize(tc.ctx, tc.node)
			if ok != tc.wantOk || got != tc.wantSize {
				t.Errorf("EstimateSize() = (%v, %t), want (%v, %t)", got, ok, tc.wantSize, tc.wantOk)
			}
		})
	}
}

func TestDefaultSizingStrategy_EstimateSize_Dyn(t *testing.T) {
	strat := DefaultSizingStrategy()
	hintCtx := &testEvalContext{
		estimator: testHintsEstimator{
			hints: map[string]uint64{
				"dyn_scalar":                    12,
				"dyn_list":                      3,
				"dyn_list.@items":               4,
				"dyn_list.@items.@items":        8,
				"dyn_map":                       2,
				"dyn_map.@keys":                 5,
				"dyn_map.@values":               6,
				"dyn_map.@values.@items":        9,
				"dyn_elem_only.@items":          7,
				"list_of_dyn":                   2,
				"list_of_dyn.@items":            3,
				"list_of_dyn.@items.@items":     10,
			},
		},
		strategy: strat,
	}

	t.Run("scalar_dyn_has_no_child_estimates", func(t *testing.T) {
		got, ok := strat.EstimateSize(hintCtx, NewAstNode(nil, []string{"dyn_scalar"}, types.DynType, nil))
		if !ok || got.Max != 12 || got.Elem != nil || got.Key != nil {
			t.Fatalf("EstimateSize(dyn_scalar) = (%+v, %t), want Max=12 with nil Key/Elem", got, ok)
		}
	})

	t.Run("nested_list_dyn_populates_up_to_hint_depth", func(t *testing.T) {
		got, ok := strat.EstimateSize(hintCtx, NewAstNode(nil, []string{"dyn_list"}, types.DynType, nil))
		if !ok || got.Max != 3 || got.Elem == nil || got.Elem.Max != 4 || got.Elem.Elem == nil || got.Elem.Elem.Max != 8 {
			t.Fatalf("EstimateSize(dyn_list) = (%+v, %t), want 3 -> 4 -> 8", got, ok)
		}
		if got.Elem.Elem.Elem != nil {
			t.Errorf("expected Elem beyond hint depth 2 to be nil, got %+v", got.Elem.Elem.Elem)
		}
	})

	t.Run("nested_map_dyn_populates_up_to_hint_depth", func(t *testing.T) {
		got, ok := strat.EstimateSize(hintCtx, NewAstNode(nil, []string{"dyn_map"}, types.DynType, nil))
		if !ok || got.Max != 2 || got.Key == nil || got.Key.Max != 5 || got.Elem == nil || got.Elem.Max != 6 {
			t.Fatalf("EstimateSize(dyn_map) = (%+v, %t), want Max=2, Key=5, Elem=6", got, ok)
		}
		if got.Elem.Elem == nil || got.Elem.Elem.Max != 9 || got.Elem.Elem.Elem != nil {
			t.Errorf("EstimateSize(dyn_map) nested Elem = %+v, want Max=9 with nil child", got.Elem.Elem)
		}
	})

	t.Run("dyn_with_only_items_hint", func(t *testing.T) {
		got, ok := strat.EstimateSize(hintCtx, NewAstNode(nil, []string{"dyn_elem_only"}, types.DynType, nil))
		if !ok || got.Elem == nil || got.Elem.Max != 7 || got.Elem.Elem != nil {
			t.Fatalf("EstimateSize(dyn_elem_only) = (%+v, %t), want Elem.Max=7 with nil child", got, ok)
		}
	})

	t.Run("list_of_dyn_populates_nested_items", func(t *testing.T) {
		got, ok := strat.EstimateSize(hintCtx, NewAstNode(nil, []string{"list_of_dyn"}, types.NewListType(types.DynType), nil))
		if !ok || got.Max != 2 || got.Elem == nil || got.Elem.Max != 3 || got.Elem.Elem == nil || got.Elem.Elem.Max != 10 {
			t.Fatalf("EstimateSize(list_of_dyn) = (%+v, %t), want 2 -> 3 -> 10", got, ok)
		}
		if got.Elem.Elem.Elem != nil {
			t.Errorf("expected Elem beyond hint depth to be nil, got %+v", got.Elem.Elem.Elem)
		}
	})
}

type dynProbeEstimator struct {
	calls           int
	skipItems       bool
	sawNestedKeySub bool
}

func (e *dynProbeEstimator) EstimateSize(node AstNode) *SizeEstimate {
	e.calls++
	path := node.Path()
	for i := 0; i+1 < len(path); i++ {
		if path[i] == "@keys" {
			e.sawNestedKeySub = true
		}
	}
	if e.skipItems && len(path) > 0 && path[len(path)-1] == "@items" {
		return nil
	}
	sz := RangedSizeEstimate(0, 10)
	return &sz
}

func (*dynProbeEstimator) EstimateCallCost(string, string, *AstNode, []AstNode) *CallEstimate {
	return nil
}

func TestDynHintProbingBoundedAndVersioned(t *testing.T) {
	strategies := []struct {
		name string
		s    SizingStrategy
	}{
		{name: "default", s: DefaultSizingStrategy()},
		{name: "aggregate", s: AggregateSizingStrategy()},
	}
	for _, strat := range strategies {
		for _, version := range []uint32{0, 1} {
			for _, skipItems := range []bool{false, true} {
				mode := "all_hints"
				if skipItems {
					mode = "keys_and_values_only"
				}
				t.Run(fmt.Sprintf("%s/v%d/%s", strat.name, version, mode), func(t *testing.T) {
					est := &dynProbeEstimator{skipItems: skipItems}
					ctx := &estimatorEvalContext{
						coster:    &coster{},
						estimator: est,
						strategy:  strat.s,
						version:   version,
					}
					got, ok := strat.s.EstimateSize(ctx, NewAstNode(nil, []string{"d"}, types.DynType, nil))
					if !ok {
						t.Fatal("EstimateSize(d) returned ok=false, want true")
					}
					// 1 probe for the root node "d" plus at most maxDynHintProbes child probes.
					if est.calls > maxDynHintProbes+1 {
						t.Errorf("EstimateSize called %d times, want <= %d", est.calls, maxDynHintProbes+1)
					}
					if est.sawNestedKeySub {
						t.Error("EstimateSize probed a child path beneath @keys; CEL map keys are scalars")
					}
					// At v1 with both @items and @values hinted at every depth, the probe budget is
					// exhausted and the truncated branch must widen to unknown rather than silently
					// reporting a bounded finite element size all the way down.
					if version >= 1 && !skipItems {
						if strat.name == "aggregate" {
							if got.Max != math.MaxUint64 {
								t.Errorf("aggregate EstimateSize(d).Max = %d, want MaxUint64 on budget exhaustion", got.Max)
							}
						} else {
							sawUnknown := false
							for cur := &got; cur != nil; cur = cur.Elem {
								if cur.Max == math.MaxUint64 {
									sawUnknown = true
									break
								}
							}
							if !sawUnknown {
								t.Error("expected truncated dyn branch to widen to unknown on budget exhaustion")
							}
						}
					}
				})
			}
		}
	}

	t.Run("map_of_dyn_does_not_recurse_under_keys", func(t *testing.T) {
		est := &dynProbeEstimator{}
		strat := DefaultSizingStrategy()
		ctx := &estimatorEvalContext{coster: &coster{}, estimator: est, strategy: strat, version: 1}
		if _, ok := strat.EstimateSize(ctx, NewAstNode(nil, []string{"m"}, types.NewMapType(types.DynType, types.DynType), nil)); !ok {
			t.Fatal("EstimateSize(m) returned ok=false, want true")
		}
		if est.sawNestedKeySub {
			t.Error("EstimateSize probed a child path beneath @keys for map(dyn, dyn)")
		}
	})

	t.Run("full_depth_non_branching_list_fits_budget", func(t *testing.T) {
		hints := map[string]uint64{"d": 2}
		p := "d"
		for range maxHintDepth - 1 {
			p += ".@items"
			hints[p] = 3
		}
		strat := DefaultSizingStrategy()
		ctx := &estimatorEvalContext{
			coster:    &coster{},
			estimator: testHintsEstimator{hints: hints},
			strategy:  strat,
			version:   1,
		}
		got, ok := strat.EstimateSize(ctx, NewAstNode(nil, []string{"d"}, types.DynType, nil))
		if !ok {
			t.Fatal("EstimateSize(d) returned ok=false, want true")
		}
		depth := 0
		for cur := &got; cur != nil; cur = cur.Elem {
			if cur.Max == math.MaxUint64 {
				t.Fatalf("depth %d widened to unknown; expected full %d-level chain to fit budget", depth, maxHintDepth)
			}
			depth++
		}
		if depth != maxHintDepth {
			t.Errorf("resolved depth = %d, want %d (hints=%d)", depth, maxHintDepth, len(hints))
		}
	})

	t.Run("v0_preserves_items_early_return_and_v1_unions", func(t *testing.T) {
		est := testHintsEstimator{hints: map[string]uint64{
			"d":         4,
			"d.@items":  5,
			"d.@keys":   100,
			"d.@values": 20,
		}}
		strat := DefaultSizingStrategy()
		v0Ctx := &estimatorEvalContext{coster: &coster{}, estimator: est, strategy: strat, version: 0}
		gotV0, ok := strat.EstimateSize(v0Ctx, NewAstNode(nil, []string{"d"}, types.DynType, nil))
		if !ok || gotV0.Key != nil || gotV0.Elem == nil || gotV0.Elem.Max != 5 {
			t.Errorf("v0 EstimateSize(d) = (%+v, %t), want Key=nil, Elem.Max=5", gotV0, ok)
		}
		v1Ctx := &estimatorEvalContext{coster: &coster{}, estimator: est, strategy: strat, version: 1}
		gotV1, ok := strat.EstimateSize(v1Ctx, NewAstNode(nil, []string{"d"}, types.DynType, nil))
		if !ok || gotV1.Key == nil || gotV1.Key.Max != 100 || gotV1.Elem == nil || gotV1.Elem.Max != 20 {
			t.Errorf("v1 EstimateSize(d) = (%+v, %t), want Key.Max=100, Elem.Max=20", gotV1, ok)
		}
	})

	t.Run("explicit_unknown_sibling_hint_widens_at_v1", func(t *testing.T) {
		est := testHintsEstimator{hints: map[string]uint64{
			"d":         4,
			"d.@items":  5,
			"d.@values": math.MaxUint64,
		}}
		strat := DefaultSizingStrategy()
		v0Ctx := &estimatorEvalContext{coster: &coster{}, estimator: est, strategy: strat, version: 0}
		gotV0, ok := strat.EstimateSize(v0Ctx, NewAstNode(nil, []string{"d"}, types.DynType, nil))
		if !ok || gotV0.Elem == nil || gotV0.Elem.Max != 5 {
			t.Errorf("v0 EstimateSize(d) = (%+v, %t), want Elem.Max=5", gotV0, ok)
		}
		v1Ctx := &estimatorEvalContext{coster: &coster{}, estimator: est, strategy: strat, version: 1}
		gotV1, ok := strat.EstimateSize(v1Ctx, NewAstNode(nil, []string{"d"}, types.DynType, nil))
		if !ok || gotV1.Elem == nil || gotV1.Elem.Max != math.MaxUint64 {
			t.Errorf("v1 EstimateSize(d) = (%+v, %t), want Elem.Max=MaxUint64", gotV1, ok)
		}
	})

	t.Run("root_variable_named_at_keys_still_expands", func(t *testing.T) {
		est := testHintsEstimator{hints: map[string]uint64{
			"@keys":        2,
			"@keys.@items": 9,
		}}
		strat := DefaultSizingStrategy()
		ctx := &estimatorEvalContext{coster: &coster{}, estimator: est, strategy: strat, version: 1}
		got, ok := strat.EstimateSize(ctx, NewAstNode(nil, []string{"@keys"}, types.DynType, nil))
		if !ok || got.Elem == nil || got.Elem.Max != 9 {
			t.Errorf("EstimateSize(@keys) = (%+v, %t), want Elem.Max=9", got, ok)
		}
	})

	t.Run("zero_max_dyn_skips_children_in_default_v1_only", func(t *testing.T) {
		est := testHintsEstimator{hints: map[string]uint64{
			"d":        0,
			"d.@items": 5,
		}}
		def := DefaultSizingStrategy()
		gotDef, ok := def.EstimateSize(&estimatorEvalContext{coster: &coster{}, estimator: est, strategy: def, version: 1}, NewAstNode(nil, []string{"d"}, types.DynType, nil))
		if !ok || gotDef.Max != 0 || gotDef.Elem != nil {
			t.Errorf("default v1 EstimateSize(d) = (%+v, %t), want Max=0, Elem=nil", gotDef, ok)
		}
		agg := AggregateSizingStrategy()
		gotAgg, ok := agg.EstimateSize(&estimatorEvalContext{coster: &coster{}, estimator: est, strategy: agg, version: 1}, NewAstNode(nil, []string{"d"}, types.DynType, nil))
		if !ok || gotAgg.Max != 1 {
			t.Errorf("aggregate v1 EstimateSize(d) = (%+v, %t), want Max=1 (empty container header)", gotAgg, ok)
		}
	})
}

// TestSharedSizeEstimatesNotExposed guards the allocation-free sizing of scalars: computeSize returns
// the shared unitSizeEstimate and zeroSizeEstimate, and no pointer which a caller can retain or
// write through, including one handed to a FunctionEstimator, may alias them.
func TestSharedSizeEstimatesNotExposed(t *testing.T) {
	want := FixedSizeEstimate(1)
	fac := ast.NewExprFactory()
	lit := fac.NewLiteral(1, types.Int(1))
	checked := ast.NewCheckedAST(ast.NewAST(lit, nil), map[int64]*types.Type{1: types.IntType}, nil)
	c := mustNewCoster(t, checked, nil)
	if c.computeSize(lit) != &unitSizeEstimate {
		t.Fatal("computeSize(1) does not return the shared unit estimate; this test no longer guards it")
	}
	defer func() { unitSizeEstimate = want }()

	escaped := map[string]*SizeEstimate{
		"AstNode.ComputedSize": c.newAstNode(lit).ComputedSize(),
		"fallbackElemSize":     fallbackElemSize(nil, types.IntType),
	}
	c.pushLocalVar("x", lit)
	v, _ := c.peekLocalVar("x")
	escaped["local variable size"] = v.size
	for name, sz := range escaped {
		sz.Min, sz.Max = 7, 7
		sz.Elem = &SizeEstimate{Max: 3}
		if unitSizeEstimate.Min != want.Min || unitSizeEstimate.Max != want.Max || unitSizeEstimate.Elem != nil {
			t.Fatalf("writing through %s modified the shared unit estimate: %+v", name, unitSizeEstimate)
		}
	}
}
