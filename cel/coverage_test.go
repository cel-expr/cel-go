// Copyright 2026 Google LLC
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

package cel_test

import (
	"slices"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/ext"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
)

func exprIDs(exprs []celast.Expr) []int64 {
	ids := make([]int64, len(exprs))
	for i, e := range exprs {
		ids[i] = e.ID()
	}
	return ids
}

func TestCoverageReportMetrics(t *testing.T) {
	var nilReport *cel.CoverageReport
	if got := nilReport.NodeCoverage(); got != 100.0 {
		t.Errorf("nil.NodeCoverage() = %v, want 100.0", got)
	}
	if got := nilReport.BranchCoverage(); got != 100.0 {
		t.Errorf("nil.BranchCoverage() = %v, want 100.0", got)
	}
	if got := nilReport.String(); !strings.Contains(got, "No coverage stats found") {
		t.Errorf("nil.String() = %q, want 'No coverage stats found'", got)
	}

	empty := &cel.CoverageReport{}
	if got := empty.NodeCoverage(); got != 100.0 {
		t.Errorf("empty.NodeCoverage() = %v, want 100.0", got)
	}
	if got := empty.BranchCoverage(); got != 100.0 {
		t.Errorf("empty.BranchCoverage() = %v, want 100.0", got)
	}

	partial := &cel.CoverageReport{
		TotalNodes:      10,
		CoveredNodes:    5,
		TotalBranches:   4,
		CoveredBranches: 2,
	}
	if got := partial.NodeCoverage(); got != 50.0 {
		t.Errorf("partial.NodeCoverage() = %v, want 50.0", got)
	}
	if got := partial.BranchCoverage(); got != 50.0 {
		t.Errorf("partial.BranchCoverage() = %v, want 50.0", got)
	}
	s := partial.String()
	if !strings.Contains(s, "50.00% (5 out of 10 nodes covered)") ||
		!strings.Contains(s, "50.00% (2 out of 4 branch outcomes covered)") {
		t.Errorf("partial.String() unexpected:\n%s", s)
	}
}

func TestCoverageTrackerNilAndNoState(t *testing.T) {
	var nilTracker *cel.CoverageTracker
	nilTracker.Record(nil)
	if r := nilTracker.GenerateReport(); r.TotalNodes != 0 || r.NodeCoverage() != 100.0 {
		t.Errorf("nilTracker.GenerateReport() = %+v, want empty", r)
	}

	emptyTracker := cel.NewCoverageTracker(nil)
	emptyTracker.Record(nil)
	if r := emptyTracker.GenerateReport(); r.TotalNodes != 0 {
		t.Errorf("NewCoverageTracker(nil).GenerateReport().TotalNodes = %d, want 0", r.TotalNodes)
	}

	env, err := cel.NewEnv(cel.Variable("a", cel.IntType))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("a > 0")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	// Program without OptTrackState does not populate EvalDetails.State().
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	_, details, err := prg.Eval(map[string]any{"a": 1})
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	tracker := cel.NewCoverageTracker(ast)
	tracker.Record(nil)
	tracker.Record(details)
	r := tracker.GenerateReport()
	if r.TotalNodes != 3 || r.CoveredNodes != 0 || r.CoveredBranches != 0 {
		t.Errorf("without OptTrackState got nodes=%d/%d branches=%d/%d, want 0/3 and 0/2",
			r.CoveredNodes, r.TotalNodes, r.CoveredBranches, r.TotalBranches)
	}
}

func TestCoverageTrackerShortCircuitAndFullCoverage(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("a", cel.IntType),
		cel.Variable("b", cel.IntType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("a > 0 && b > 0")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, cel.EvalOptions(cel.OptTrackState))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}

	tracker := cel.NewCoverageTracker(ast)

	// Eval 1: a > 0 is false, short-circuiting b > 0.
	_, details, err := prg.Eval(map[string]any{"a": -1, "b": 10})
	if err != nil {
		t.Fatalf("Eval(1) failed: %v", err)
	}
	tracker.Record(details)
	r1 := tracker.GenerateReport()
	if r1.TotalNodes != 7 {
		t.Fatalf("TotalNodes = %d, want 7", r1.TotalNodes)
	}
	if r1.CoveredNodes != 4 {
		t.Errorf("after eval 1: CoveredNodes = %d, want 4", r1.CoveredNodes)
	}
	if len(r1.UncoveredNodes) != 3 {
		t.Errorf("after eval 1: len(UncoveredNodes) = %d, want 3", len(r1.UncoveredNodes))
	}
	if r1.TotalBranches != 6 || r1.CoveredBranches != 2 {
		t.Errorf("after eval 1: branches = %d/%d, want 2/6", r1.CoveredBranches, r1.TotalBranches)
	}
	if len(r1.UncoveredTrueBranches) != 2 || len(r1.UncoveredFalseBranches) != 0 {
		t.Errorf("after eval 1: uncovered true=%d false=%d, want 2 and 0",
			len(r1.UncoveredTrueBranches), len(r1.UncoveredFalseBranches))
	}
	// Verify deterministic ordering across repeated calls.
	r1Again := tracker.GenerateReport()
	if !slices.Equal(exprIDs(r1.UncoveredNodes), exprIDs(r1Again.UncoveredNodes)) ||
		!slices.Equal(exprIDs(r1.UncoveredTrueBranches), exprIDs(r1Again.UncoveredTrueBranches)) {
		t.Errorf("GenerateReport() ordering not deterministic")
	}
	s1 := r1.String()
	if !strings.Contains(s1, "Interesting Unencountered Nodes:") || !strings.Contains(s1, "lacks 'true' coverage") {
		t.Errorf("r1.String() missing expected sections:\n%s", s1)
	}

	// Eval 2: a > 0 is true, b > 0 is false -> all nodes visited; b > 0 and root still lack true.
	_, details, err = prg.Eval(map[string]any{"a": 1, "b": -1})
	if err != nil {
		t.Fatalf("Eval(2) failed: %v", err)
	}
	tracker.Record(details)
	r2 := tracker.GenerateReport()
	if r2.CoveredNodes != 7 || len(r2.UncoveredNodes) != 0 {
		t.Errorf("after eval 2: CoveredNodes = %d/7, UncoveredNodes = %d", r2.CoveredNodes, len(r2.UncoveredNodes))
	}
	if r2.CoveredBranches != 4 {
		t.Errorf("after eval 2: CoveredBranches = %d, want 4", r2.CoveredBranches)
	}
	// Verify snapshot isolation: r1 must not reflect eval 2.
	if r1.String() != s1 {
		t.Errorf("r1.String() mutated after subsequent Record()")
	}

	// Eval 3: a > 0 is true, b > 0 is true -> 100% node and branch coverage.
	_, details, err = prg.Eval(map[string]any{"a": 1, "b": 2})
	if err != nil {
		t.Fatalf("Eval(3) failed: %v", err)
	}
	tracker.Record(details)
	r3 := tracker.GenerateReport()
	if r3.NodeCoverage() != 100.0 || r3.BranchCoverage() != 100.0 {
		t.Errorf("after eval 3: node=%.2f%% branch=%.2f%%, want 100%%/100%%",
			r3.NodeCoverage(), r3.BranchCoverage())
	}
	if len(r3.UncoveredNodes) != 0 || len(r3.UncoveredTrueBranches) != 0 || len(r3.UncoveredFalseBranches) != 0 {
		t.Errorf("after eval 3: expected zero uncovered items, got nodes=%d true=%d false=%d",
			len(r3.UncoveredNodes), len(r3.UncoveredTrueBranches), len(r3.UncoveredFalseBranches))
	}
}

func TestCoverageTrackerConditionalWithExhaustiveEval(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("cond", cel.BoolType))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("cond ? true : false")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	// Even under OptExhaustiveEval (where both branches evaluate), the conditional node itself
	// should only record the taken branch outcome (true), not the untaken branch (false).
	prg, err := env.Program(ast, cel.EvalOptions(cel.OptExhaustiveEval))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	tracker := cel.NewCoverageTracker(ast)
	_, details, err := prg.Eval(map[string]any{"cond": true})
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	tracker.Record(details)
	r := tracker.GenerateReport()
	// Non-literal bool nodes: `cond` and `cond ? true : false` (2 branches -> 4 outcomes).
	// Only `true` was observed for both -> 2 of 4 outcomes covered.
	if r.TotalBranches != 4 || r.CoveredBranches != 2 {
		t.Errorf("branches = %d/%d, want 2/4 (report:\n%s)", r.CoveredBranches, r.TotalBranches, r)
	}
	if len(r.UncoveredFalseBranches) != 2 || len(r.UncoveredTrueBranches) != 0 {
		t.Errorf("uncovered true=%d false=%d, want 0 and 2",
			len(r.UncoveredTrueBranches), len(r.UncoveredFalseBranches))
	}

	// An erroring condition under OptExhaustiveEval must not record either branch as an outcome.
	errEnv, err := cel.NewEnv(cel.Variable("d", cel.IntType))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	errAst, iss := errEnv.Compile("1 / d == 0 ? true : false")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	errPrg, err := errEnv.Program(errAst, cel.EvalOptions(cel.OptExhaustiveEval))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	_, errDetails, _ := errPrg.Eval(map[string]any{"d": 0})
	errTracker := cel.NewCoverageTracker(errAst)
	errTracker.Record(errDetails)
	errReport := errTracker.GenerateReport()
	if errReport.CoveredBranches != 0 {
		t.Errorf("erroring conditional CoveredBranches = %d, want 0 (report:\n%s)",
			errReport.CoveredBranches, errReport)
	}

	// An unvisited boolean inside a non-boolean unvisited branch should still be reported in String().
	nestedEnv, err := cel.NewEnv(
		cel.Variable("cond", cel.BoolType),
		cel.Variable("x", cel.IntType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	nestedAst, iss := nestedEnv.Compile("cond ? 'a' : (x > 0 ? 'b' : 'c')")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	nestedPrg, err := nestedEnv.Program(nestedAst, cel.EvalOptions(cel.OptTrackState))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	_, nestedDet, err := nestedPrg.Eval(map[string]any{"cond": true, "x": 1})
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	nestedTracker := cel.NewCoverageTracker(nestedAst)
	nestedTracker.Record(nestedDet)
	nestedStr := nestedTracker.GenerateReport().String()
	if !strings.Contains(nestedStr, "x > 0") {
		t.Errorf("expected unvisited boolean 'x > 0' inside non-boolean branch in report:\n%s", nestedStr)
	}
}

func TestCoverageTrackerTraceIterationsInComprehension(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("xs", cel.ListType(cel.IntType)))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("xs.all(x, x > 0)")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, cel.EvalOptions(cel.OptTraceIterations))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	tracker := cel.NewCoverageTracker(ast)
	// Single eval where x > 0 evaluates true for 1 and false for -1.
	_, details, err := prg.Eval(map[string]any{"xs": []int64{1, -1}})
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	tracker.Record(details)
	r := tracker.GenerateReport()
	// With OptTraceIterations, `x > 0` should have BOTH true and false covered from one eval.
	for _, e := range r.UncoveredTrueBranches {
		if e.Kind() == celast.CallKind && e.AsCall().FunctionName() == "_>_" {
			t.Errorf("expected `x > 0` true branch to be covered via OptTraceIterations")
		}
	}
	for _, e := range r.UncoveredFalseBranches {
		if e.Kind() == celast.CallKind && e.AsCall().FunctionName() == "_>_" {
			t.Errorf("expected `x > 0` false branch to be covered via OptTraceIterations")
		}
	}
}

func TestCoverageTrackerPropagationAndBlock(t *testing.T) {
	t.Run("select_unary_member_and_containers", func(t *testing.T) {
		env, err := cel.NewEnv(
			cel.Variable("m", cel.MapType(cel.StringType, cel.MapType(cel.StringType, cel.IntType))),
			cel.Variable("flag", cel.BoolType),
			cel.Variable("k", cel.StringType),
			cel.Variable("s", cel.StringType),
		)
		if err != nil {
			t.Fatalf("cel.NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("!flag && -m.a.b in [-1, 2] && k in {k: m.a.b} && s.startsWith('a')")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		prg, err := env.Program(ast, cel.EvalOptions(cel.OptTrackState))
		if err != nil {
			t.Fatalf("Program() failed: %v", err)
		}
		tracker := cel.NewCoverageTracker(ast)
		_, details, err := prg.Eval(map[string]any{
			"m":    map[string]any{"a": map[string]any{"b": int64(1)}},
			"flag": false,
			"k":    "key",
			"s":    "abc",
		})
		if err != nil {
			t.Fatalf("Eval() failed: %v", err)
		}
		tracker.Record(details)
		r := tracker.GenerateReport()
		if r.NodeCoverage() != 100.0 {
			t.Errorf("NodeCoverage() = %.2f%%, want 100%% (uncovered=%v)\n%s",
				r.NodeCoverage(), exprIDs(r.UncoveredNodes), r)
		}
	})

	t.Run("cel_block_excluded_from_branches", func(t *testing.T) {
		// cel.@block([a > 0], @index0)
		fac := celast.NewExprFactory()
		expr := fac.NewCall(1, "cel.@block",
			fac.NewList(2, []celast.Expr{
				fac.NewCall(3, operators.Greater, fac.NewIdent(4, "a"), fac.NewLiteral(5, types.Int(0))),
			}, nil),
			fac.NewIdent(6, "@index0"),
		)
		pe, err := celast.ToProto(celast.NewAST(expr, nil))
		if err != nil {
			t.Fatalf("ToProto() failed: %v", err)
		}
		env, err := cel.NewEnv(
			cel.Variable("a", cel.IntType),
			cel.Variable("@index0", cel.BoolType),
			ext.Bindings(),
		)
		if err != nil {
			t.Fatalf("cel.NewEnv() failed: %v", err)
		}
		checked, iss := env.Check(cel.ParsedExprToAst(&exprpb.ParsedExpr{Expr: pe.GetExpr()}))
		if iss.Err() != nil {
			t.Fatalf("Check() failed: %v", iss.Err())
		}
		prg, err := env.Program(checked, cel.EvalOptions(cel.OptTrackState))
		if err != nil {
			t.Fatalf("Program() failed: %v", err)
		}
		tracker := cel.NewCoverageTracker(checked)
		for _, aVal := range []int64{1, -1} {
			_, details, err := prg.Eval(map[string]any{"a": aVal})
			if err != nil {
				t.Fatalf("Eval(%d) failed: %v", aVal, err)
			}
			tracker.Record(details)
		}
		r := tracker.GenerateReport()
		// 6 AST nodes total (cel.@block, list, a > 0, a, 0, @index0); all 6 covered.
		if r.TotalNodes != 6 || r.CoveredNodes != 6 {
			t.Errorf("nodes = %d/%d, want 6/6 (uncovered=%v)", r.CoveredNodes, r.TotalNodes, exprIDs(r.UncoveredNodes))
		}
		// Only `a > 0` and `@index0` are branches (4 outcomes); `cel.@block` is excluded.
		if r.TotalBranches != 4 || r.CoveredBranches != 4 {
			t.Errorf("branches = %d/%d, want 4/4", r.CoveredBranches, r.TotalBranches)
		}
	})
}

func TestCoverageTrackerUnknownBranch(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("a", cel.BoolType))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("a && true")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, cel.EvalOptions(cel.OptPartialEval, cel.OptTrackState))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	vars, err := cel.PartialVars(map[string]any{}, cel.AttributePattern("a"))
	if err != nil {
		t.Fatalf("PartialVars() failed: %v", err)
	}
	_, details, err := prg.Eval(vars)
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	tracker := cel.NewCoverageTracker(ast)
	tracker.Record(details)
	r := tracker.GenerateReport()
	if r.CoveredNodes == 0 {
		t.Fatalf("expected nodes to be marked visited on unknown eval")
	}
	if r.CoveredBranches != 0 {
		t.Errorf("CoveredBranches = %d, want 0 for unknown-only eval", r.CoveredBranches)
	}
	if !strings.Contains(r.String(), "No coverage") {
		t.Errorf("expected 'No coverage' for visited unknown boolean node, got:\n%s", r)
	}
}

func TestCoverageTrackerUncheckedAST(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("a", cel.IntType))
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	parsed, iss := env.Parse("a > 0")
	if iss.Err() != nil {
		t.Fatalf("Parse() failed: %v", iss.Err())
	}
	prg, err := env.Program(parsed, cel.EvalOptions(cel.OptTrackState))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	tracker := cel.NewCoverageTracker(parsed)
	_, details, err := prg.Eval(map[string]any{"a": 1})
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	tracker.Record(details)
	r := tracker.GenerateReport()
	if r.TotalNodes != 3 || r.CoveredNodes != 3 {
		t.Errorf("unchecked AST nodes = %d/%d, want 3/3", r.CoveredNodes, r.TotalNodes)
	}
	if r.TotalBranches != 0 || r.BranchCoverage() != 100.0 {
		t.Errorf("unchecked AST branches = %d (%.2f%%), want 0 (100%%)", r.TotalBranches, r.BranchCoverage())
	}
}
