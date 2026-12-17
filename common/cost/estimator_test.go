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
	"sync"
	"sync/atomic"
	"testing"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
)

type funcContextualEstimator struct {
	estimate func(ctx SizeContext, node AstNode) *SizeEstimate
}

func (funcContextualEstimator) EstimateSize(AstNode) *SizeEstimate { return nil }

func (funcContextualEstimator) EstimateCallCost(string, string, *AstNode, []AstNode) *CallEstimate {
	return nil
}

func (f funcContextualEstimator) EstimateSizeInContext(ctx SizeContext, node AstNode) *SizeEstimate {
	return f.estimate(ctx, node)
}

func newTestCheckedAST(root ast.Expr, typeMap map[int64]*types.Type) *ast.AST {
	return ast.NewCheckedAST(ast.NewAST(root, nil), typeMap, map[int64]*ast.ReferenceInfo{})
}

func assertSettledSizeEntries(t *testing.T, c *coster) {
	t.Helper()
	for id, entry := range c.computedSizes {
		switch entry.state {
		case sizeKnown:
		case sizeUnknown:
			if entry.size != (SizeEstimate{}) {
				t.Errorf("computedSizes[%d] is sizeUnknown with non-zero size %+v (retains stale data)", id, entry.size)
			}
		default:
			t.Errorf("computedSizes[%d] left in invalid/unsettled state %d", id, entry.state)
		}
	}
}

func TestCosterSizeStateInvariants(t *testing.T) {
	fac := ast.NewExprFactory()

	t.Run("mutual_cycle_terminates_and_settles", func(t *testing.T) {
		a := fac.NewIdent(1, "a")
		b := fac.NewIdent(2, "b")
		checked := newTestCheckedAST(a, map[int64]*types.Type{1: types.StringType, 2: types.StringType})
		var backEdgeNonNil bool
		est := funcContextualEstimator{estimate: func(ctx SizeContext, node AstNode) *SizeEstimate {
			switch node.Expr().ID() {
			case 1:
				return ctx.Size(b)
			case 2:
				if ctx.Size(a) != nil {
					backEdgeNonNil = true
				}
				return nil
			}
			return nil
		}}
		c, err := newCoster(checked, est)
		if err != nil {
			t.Fatalf("newCoster() failed: %v", err)
		}
		if got := c.computeSize(a); got != nil {
			t.Errorf("computeSize(a) = %+v, want nil", got)
		}
		if backEdgeNonNil {
			t.Errorf("back-edge ctx.Size(a) returned non-nil while a was in progress")
		}
		assertSettledSizeEntries(t, c)
	})

	t.Run("recovered_panic_clears_in_progress", func(t *testing.T) {
		a := fac.NewIdent(1, "a")
		checked := newTestCheckedAST(a, map[int64]*types.Type{1: types.StringType})
		shouldPanic := true
		est := funcContextualEstimator{estimate: func(ctx SizeContext, node AstNode) *SizeEstimate {
			if shouldPanic {
				panic("boom")
			}
			sz := FixedSizeEstimate(7)
			return &sz
		}}
		c, err := newCoster(checked, est)
		if err != nil {
			t.Fatalf("newCoster() failed: %v", err)
		}
		func() {
			defer func() { _ = recover() }()
			_ = c.computeSize(a)
		}()
		if entry, ok := c.computedSizes[1]; ok {
			t.Fatalf("after recovered panic, computedSizes[1] = %+v, want absent", entry)
		}
		shouldPanic = false
		if got := c.computeSize(a); got == nil || *got != FixedSizeEstimate(7) {
			t.Errorf("computeSize(a) after recovery = %+v, want 7", got)
		}
		assertSettledSizeEntries(t, c)
	})

	t.Run("local_var_v0_fallback_panic_and_override", func(t *testing.T) {
		x := fac.NewIdent(1, "x")
		checked := newTestCheckedAST(x, map[int64]*types.Type{1: types.StringType})
		mode := "panic"
		var selfNonNil bool
		est := funcContextualEstimator{estimate: func(ctx SizeContext, node AstNode) *SizeEstimate {
			switch mode {
			case "panic":
				panic("boom")
			case "fallback":
				if ctx.Size(node.Expr()) != nil {
					selfNonNil = true
				}
				return nil
			case "override":
				sz := FixedSizeEstimate(9)
				return &sz
			}
			return nil
		}}
		c, err := newCoster(checked, est, ModelVersion(0))
		if err != nil {
			t.Fatalf("newCoster() failed: %v", err)
		}
		bound := FixedSizeEstimate(4)
		c.localVars.push("x", x, nil, &bound)

		func() {
			defer func() { _ = recover() }()
			_ = c.computeSize(x)
		}()
		if entry, ok := c.computedSizes[1]; ok {
			t.Fatalf("after localVar panic, computedSizes[1] = %+v, want absent", entry)
		}

		mode = "fallback"
		if got := c.computeSize(x); got == nil || *got != FixedSizeEstimate(4) {
			t.Errorf("computeSize(x) fallback = %+v, want 4", got)
		}
		if selfNonNil {
			t.Errorf("re-entrant ctx.Size(x) returned non-nil on localVar")
		}
		if entry, ok := c.computedSizes[1]; ok {
			t.Fatalf("after localVar fallback, computedSizes[1] = %+v, want absent", entry)
		}

		mode = "override"
		if got := c.computeSize(x); got == nil || *got != FixedSizeEstimate(9) {
			t.Errorf("computeSize(x) override = %+v, want 9", got)
		}
		if entry := c.computedSizes[1]; entry.state != sizeKnown || entry.size != FixedSizeEstimate(9) {
			t.Errorf("computedSizes[1] = %+v, want sizeKnown(9)", entry)
		}
		assertSettledSizeEntries(t, c)
	})

	t.Run("setSize_nil_does_not_mark_unknown_and_non_nil_upgrades", func(t *testing.T) {
		a := fac.NewIdent(1, "a")
		checked := newTestCheckedAST(a, map[int64]*types.Type{1: types.StringType})
		var hint *SizeEstimate
		est := funcContextualEstimator{estimate: func(SizeContext, AstNode) *SizeEstimate {
			return hint
		}}
		c, err := newCoster(checked, est)
		if err != nil {
			t.Fatalf("newCoster() failed: %v", err)
		}
		c.setSize(a, nil)
		if _, ok := c.computedSizes[1]; ok {
			t.Fatalf("setSize(a, nil) inserted an entry into computedSizes")
		}
		five := FixedSizeEstimate(5)
		hint = &five
		if got := c.computeSize(a); got == nil || *got != five {
			t.Errorf("computeSize(a) after setSize(nil) = %+v, want 5", got)
		}

		// Transition an unknown entry to known via setSize, and verify finishComputedSize(nil)
		// drops any previously held Key/Elem pointers.
		b := fac.NewIdent(2, "b")
		elem := FixedSizeEstimate(3)
		c.recordSize(b.ID(), &SizeEstimate{Min: 1, Max: 2, Elem: &elem})
		c.finishComputedSize(b.ID(), nil)
		assertSettledSizeEntries(t, c)
		c.setSize(b, &five)
		if got := c.computeSize(b); got == nil || *got != five {
			t.Errorf("computeSize(b) after setSize upgrade = %+v, want 5", got)
		}
		assertSettledSizeEntries(t, c)
	})

	t.Run("addPath_clears_only_unknown", func(t *testing.T) {
		a := fac.NewIdent(1, "a")
		checked := newTestCheckedAST(a, map[int64]*types.Type{1: types.StringType})
		est := funcContextualEstimator{estimate: func(_ SizeContext, node AstNode) *SizeEstimate {
			if p := node.Path(); len(p) == 2 && p[1] == "@values" {
				sz := FixedSizeEstimate(12)
				return &sz
			}
			return nil
		}}
		c, err := newCoster(checked, est)
		if err != nil {
			t.Fatalf("newCoster() failed: %v", err)
		}
		c.addPath(a, []string{"d", "@items"})
		if got := c.computeSize(a); got != nil {
			t.Fatalf("computeSize(a) for @items = %+v, want nil", got)
		}
		if c.computedSizes[1].state != sizeUnknown {
			t.Fatalf("state after @items miss = %d, want sizeUnknown", c.computedSizes[1].state)
		}
		c.addPath(a, []string{"d", "@values"})
		if got := c.computeSize(a); got == nil || *got != FixedSizeEstimate(12) {
			t.Fatalf("computeSize(a) for @values = %+v, want 12", got)
		}
		// Known state is preserved when addPath runs.
		c.addPath(a, []string{"d", "@other"})
		if c.computedSizes[1].state != sizeKnown {
			t.Errorf("addPath altered sizeKnown entry to %d", c.computedSizes[1].state)
		}
		// In-progress state is preserved when addPath runs.
		c.startComputedSize(a.ID())
		c.addPath(a, []string{"d", "@again"})
		if c.computedSizes[1].state != sizeInProgress {
			t.Errorf("addPath cleared sizeInProgress entry (state=%d)", c.computedSizes[1].state)
		}
		c.cancelComputedSize(a.ID())
		assertSettledSizeEntries(t, c)
	})

	t.Run("size_returns_copy_protecting_sentinels_cache_and_local_var", func(t *testing.T) {
		zero := fac.NewLiteral(1, types.String(""))
		unit := fac.NewLiteral(2, types.String("a"))
		cached := fac.NewIdent(3, "c")
		local := fac.NewIdent(4, "v")
		checked := newTestCheckedAST(zero, map[int64]*types.Type{
			1: types.StringType,
			2: types.StringType,
			3: types.StringType,
			4: types.StringType,
		})
		c, err := newCoster(checked, nil)
		if err != nil {
			t.Fatalf("newCoster() failed: %v", err)
		}
		six := FixedSizeEstimate(6)
		c.setSize(cached, &six)
		eight := FixedSizeEstimate(8)
		c.localVars.push("v", local, nil, &eight)

		for _, e := range []ast.Expr{zero, unit, cached, local} {
			got := c.Size(e)
			if got == nil {
				t.Fatalf("Size(%d) = nil, want non-nil", e.ID())
			}
			got.Min = 999
			got.Max = 999
		}
		if zeroSizeEstimate != FixedSizeEstimate(0) {
			t.Errorf("zeroSizeEstimate mutated to %+v", zeroSizeEstimate)
		}
		if unitSizeEstimate != FixedSizeEstimate(1) {
			t.Errorf("unitSizeEstimate mutated to %+v", unitSizeEstimate)
		}
		if got := c.Size(cached); *got != FixedSizeEstimate(6) {
			t.Errorf("cached size mutated to %+v", *got)
		}
		if got := c.Size(local); *got != FixedSizeEstimate(8) {
			t.Errorf("localVar size mutated to %+v", *got)
		}
	})

	t.Run("estimator_ctx_pool_clears_references", func(t *testing.T) {
		a := fac.NewIdent(1, "a")
		checked := newTestCheckedAST(a, map[int64]*types.Type{1: types.StringType})
		c, err := newCoster(checked, funcContextualEstimator{estimate: func(SizeContext, AstNode) *SizeEstimate {
			return nil
		}})
		if err != nil {
			t.Fatalf("newCoster() failed: %v", err)
		}
		fn := Overload("test_fn", EvalCost(Const(1)), ResultSize(Const(2))).FunctionEstimator()
		arg := c.newAstNode(a)
		_ = fn(c.getEstimator(), nil, []AstNode{arg})
		pooled := estimatorCtxPool.Get().(*estimatorEvalContext)
		defer estimatorCtxPool.Put(pooled)
		if pooled.coster != nil || pooled.estimator != nil || pooled.target != nil || pooled.args != nil || pooled.result != nil {
			t.Errorf("pooled estimatorEvalContext retained references: %+v", pooled)
		}
	})

	t.Run("concurrent_cost_calls_share_contextual_estimator", func(t *testing.T) {
		a := fac.NewIdent(1, "a")
		sel := fac.NewSelect(2, a, "f")
		checked := newTestCheckedAST(sel, map[int64]*types.Type{
			1: types.DynType,
			2: types.StringType,
		})
		var calls atomic.Int64
		est := funcContextualEstimator{estimate: func(ctx SizeContext, node AstNode) *SizeEstimate {
			calls.Add(1)
			if node.Expr() != nil && node.Expr().Kind() == ast.SelectKind {
				return ctx.Size(node.Expr().AsSelect().Operand())
			}
			return nil
		}}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 20 {
					c, err := newCoster(checked, est)
					if err != nil {
						t.Errorf("newCoster() failed: %v", err)
						return
					}
					_ = c.cost(checked.Expr())
					_ = c.computeSize(sel)
					assertSettledSizeEntries(t, c)
				}
			})
		}
		wg.Wait()
		if calls.Load() == 0 {
			t.Errorf("expected EstimateSizeInContext to be invoked during concurrent calls")
		}
	})
}
