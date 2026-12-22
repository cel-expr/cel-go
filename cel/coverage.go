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

package cel

import (
	"fmt"
	"strings"

	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/interpreter"
	"cel.dev/cel-go/parser"
)

// CoverageTracker tracks AST node and boolean branch coverage across one or more evaluations of a
// CEL AST.
//
// Programs must be created with OptTrackState (or an option that implies it, such as
// OptExhaustiveEval or OptTraceIterations) so that EvalDetails.State() records intermediate
// evaluation values. A CoverageTracker is not safe for concurrent use.
type CoverageTracker struct {
	ast   *celast.AST
	nodes map[int64]*nodeCoverage
	order []int64
}

// NewCoverageTracker creates a CoverageTracker for the given AST.
//
// If a is nil, NewCoverageTracker returns an empty tracker whose Record is a no-op and whose
// GenerateReport returns an empty report.
func NewCoverageTracker(a *Ast) *CoverageTracker {
	if a == nil || a.NativeRep() == nil || a.NativeRep().Expr() == nil {
		return &CoverageTracker{}
	}
	native := a.NativeRep()
	nodes := make(map[int64]*nodeCoverage)
	var order []int64
	celast.PreOrderVisit(native.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		id := e.ID()
		if _, exists := nodes[id]; exists {
			return
		}
		nodes[id] = &nodeCoverage{
			exprType: native.GetType(id),
			expr:     e,
		}
		order = append(order, id)
	}))
	return &CoverageTracker{
		ast:   native,
		nodes: nodes,
		order: order,
	}
}

// Record incorporates the intermediate evaluation state from details into the tracked coverage.
//
// If details is nil or state tracking was not enabled during evaluation, Record is a no-op.
func (c *CoverageTracker) Record(details *EvalDetails) {
	if c == nil || c.ast == nil || details == nil || details.State() == nil {
		return
	}
	state := details.State()
	evalVisited := make(map[int64]bool)
	evalVals := make(map[int64]ref.Val)

	if records, ok := interpreter.TraceRecords(state); ok {
		for _, r := range records {
			if r.IsIteration() || r.Value == nil {
				continue
			}
			if node, exists := c.nodes[r.ID]; exists {
				node.record(r.Value)
				evalVisited[r.ID] = true
				evalVals[r.ID] = r.Value
			}
		}
	}
	for _, id := range state.IDs() {
		val, ok := state.Value(id)
		if !ok {
			continue
		}
		if node, exists := c.nodes[id]; exists {
			node.record(val)
			evalVisited[id] = true
			evalVals[id] = val
		}
	}
	if len(evalVisited) == 0 {
		return
	}
	c.propagateVisitedness(evalVisited, evalVals)
}

// propagateVisitedness extends direct EvalState observations with structural rules:
//   - If a child expression was evaluated, its enclosing parent expression was reached.
//   - For cel.@block and conditional (?:) expressions whose own ID may not be recorded directly in
//     EvalState, propagate the taken branch's value upward.
//   - If a single-child expression (select, unary negate/not) or member call was evaluated, its
//     operand/target was evaluated.
func (c *CoverageTracker) propagateVisitedness(evalVisited map[int64]bool, evalVals map[int64]ref.Val) {
	markVisited := func(id int64) {
		evalVisited[id] = true
		if node, ok := c.nodes[id]; ok {
			node.visited = true
		}
	}
	recordVal := func(id int64, val ref.Val) {
		evalVisited[id] = true
		evalVals[id] = val
		if node, ok := c.nodes[id]; ok {
			node.record(val)
		}
	}

	// Pass 1: propagate visitedness and block/conditional values upward (bottom-up).
	celast.PostOrderVisit(c.ast.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		id := e.ID()
		switch e.Kind() {
		case celast.SelectKind:
			if !evalVisited[id] && evalVisited[e.AsSelect().Operand().ID()] {
				markVisited(id)
			}
		case celast.CallKind:
			call := e.AsCall()
			fn := call.FunctionName()
			args := call.Args()
			if fn == "cel.@block" && len(args) == 2 {
				bodyID := args[1].ID()
				if val, ok := evalVals[bodyID]; ok {
					recordVal(id, val)
				} else if evalVisited[bodyID] {
					markVisited(id)
				}
				return
			}
			if fn == operators.Conditional && len(args) == 3 {
				if _, recorded := evalVals[id]; !recorded {
					condVal := evalVals[args[0].ID()]
					if condVal == nil && args[0].Kind() == celast.LiteralKind {
						condVal = args[0].AsLiteral()
					}
					switch condVal {
					case types.True:
						if v, ok := evalVals[args[1].ID()]; ok {
							recordVal(id, v)
						}
					case types.False:
						if v, ok := evalVals[args[2].ID()]; ok {
							recordVal(id, v)
						}
					case nil:
						if v, ok := evalVals[args[1].ID()]; ok {
							recordVal(id, v)
						}
						if v, ok := evalVals[args[2].ID()]; ok {
							recordVal(id, v)
						}
					}
				}
				if !evalVisited[id] && (evalVisited[args[0].ID()] || evalVisited[args[1].ID()] || evalVisited[args[2].ID()]) {
					markVisited(id)
				}
				return
			}
			if !evalVisited[id] {
				if call.IsMemberFunction() && evalVisited[call.Target().ID()] {
					markVisited(id)
				} else {
					for _, arg := range args {
						if evalVisited[arg.ID()] {
							markVisited(id)
							break
						}
					}
				}
			}
		case celast.ListKind:
			if evalVisited[id] {
				return
			}
			for _, elem := range e.AsList().Elements() {
				if evalVisited[elem.ID()] {
					markVisited(id)
					break
				}
			}
		case celast.MapKind:
			if evalVisited[id] {
				return
			}
			for _, entry := range e.AsMap().Entries() {
				me := entry.AsMapEntry()
				if evalVisited[me.Key().ID()] || evalVisited[me.Value().ID()] {
					markVisited(id)
					break
				}
			}
		case celast.StructKind:
			if evalVisited[id] {
				return
			}
			for _, field := range e.AsStruct().Fields() {
				if evalVisited[field.AsStructField().Value().ID()] {
					markVisited(id)
					break
				}
			}
		case celast.ComprehensionKind:
			if evalVisited[id] {
				return
			}
			comp := e.AsComprehension()
			if evalVisited[comp.IterRange().ID()] ||
				evalVisited[comp.AccuInit().ID()] ||
				evalVisited[comp.LoopCondition().ID()] ||
				evalVisited[comp.LoopStep().ID()] ||
				evalVisited[comp.Result().ID()] {
				markVisited(id)
			}
		}
	}))

	// Pass 2: propagate visitedness downward to guaranteed-evaluated operands (top-down).
	celast.PreOrderVisit(c.ast.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		if !evalVisited[e.ID()] {
			return
		}
		switch e.Kind() {
		case celast.SelectKind:
			markVisited(e.AsSelect().Operand().ID())
		case celast.CallKind:
			call := e.AsCall()
			if call.IsMemberFunction() {
				markVisited(call.Target().ID())
			}
			if (call.FunctionName() == operators.Negate || call.FunctionName() == operators.LogicalNot) && len(call.Args()) == 1 {
				markVisited(call.Args()[0].ID())
			}
		}
	}))
}

// GenerateReport summarizes AST node and boolean branch coverage recorded so far.
//
// Expression slices in the returned report are ordered deterministically in pre-order AST
// traversal order.
func (c *CoverageTracker) GenerateReport() *CoverageReport {
	if c == nil || c.ast == nil {
		return &CoverageReport{}
	}
	snapshot := make(map[int64]nodeCoverage, len(c.nodes))
	report := &CoverageReport{
		TotalNodes: len(c.order),
		ast:        c.ast,
		nodes:      snapshot,
	}
	for _, id := range c.order {
		node := c.nodes[id]
		snapshot[id] = *node
		if node.visited {
			report.CoveredNodes++
		} else {
			report.UncoveredNodes = append(report.UncoveredNodes, node.expr)
		}
		if node.isBranch() {
			report.TotalBranches += 2
			if node.trueCovered {
				report.CoveredBranches++
			} else if node.visited {
				report.UncoveredTrueBranches = append(report.UncoveredTrueBranches, node.expr)
			}
			if node.falseCovered {
				report.CoveredBranches++
			} else if node.visited {
				report.UncoveredFalseBranches = append(report.UncoveredFalseBranches, node.expr)
			}
		}
	}
	return report
}

// CoverageReport summarizes AST node and boolean branch coverage for a CEL expression.
type CoverageReport struct {
	// TotalNodes is the total number of expression nodes in the AST.
	TotalNodes int
	// CoveredNodes is the number of AST nodes visited across recorded evaluations.
	CoveredNodes int
	// TotalBranches is the total number of boolean branch outcomes (2 per non-literal boolean
	// expression node, excluding cel.@block containers).
	TotalBranches int
	// CoveredBranches is the number of boolean branch outcomes (true/false) observed.
	CoveredBranches int
	// UncoveredNodes lists AST expression nodes that were never visited, in pre-order.
	UncoveredNodes []celast.Expr
	// UncoveredFalseBranches lists visited boolean branch nodes that never evaluated to false,
	// in pre-order.
	UncoveredFalseBranches []celast.Expr
	// UncoveredTrueBranches lists visited boolean branch nodes that never evaluated to true,
	// in pre-order.
	UncoveredTrueBranches []celast.Expr

	ast   *celast.AST
	nodes map[int64]nodeCoverage
}

// NodeCoverage returns the percentage of AST nodes covered (0.0 to 100.0).
// Returns 100.0 when TotalNodes is 0.
func (r *CoverageReport) NodeCoverage() float64 {
	if r == nil || r.TotalNodes == 0 {
		return 100.0
	}
	return float64(r.CoveredNodes) / float64(r.TotalNodes) * 100.0
}

// BranchCoverage returns the percentage of boolean branch outcomes covered (0.0 to 100.0).
// Returns 100.0 when TotalBranches is 0.
func (r *CoverageReport) BranchCoverage() float64 {
	if r == nil || r.TotalBranches == 0 {
		return 100.0
	}
	return float64(r.CoveredBranches) / float64(r.TotalBranches) * 100.0
}

// String renders a human-readable summary of node coverage, branch coverage, and uncovered
// boolean expressions and branch paths.
func (r *CoverageReport) String() string {
	if r == nil {
		return "No coverage stats found"
	}
	var sb strings.Builder
	if r.ast != nil {
		if exprString, err := parser.Unparse(r.ast.Expr(), r.ast.SourceInfo(), parser.WrapOnColumn(70)); err == nil {
			fmt.Fprintf(&sb, "Expression: %s\n", exprString)
		}
	}
	if r.TotalNodes == 0 {
		sb.WriteString("No coverage stats found")
		return sb.String()
	}

	var unencounteredNodes, unencounteredBranches []string
	if r.ast != nil && len(r.nodes) > 0 {
		r.collectReportDetails(celast.NavigateAST(r.ast), true, "", &unencounteredNodes, &unencounteredBranches)
	}

	fmt.Fprintf(&sb, "AST Node Coverage: %.2f%% (%d out of %d nodes covered)", r.NodeCoverage(), r.CoveredNodes, r.TotalNodes)
	if len(unencounteredNodes) > 0 {
		fmt.Fprintf(&sb, "\nInteresting Unencountered Nodes:\n%s", strings.Join(unencounteredNodes, "\n"))
	}
	fmt.Fprintf(&sb, "\nAST Branch Coverage: %.2f%% (%d out of %d branch outcomes covered)", r.BranchCoverage(), r.CoveredBranches, r.TotalBranches)
	if len(unencounteredBranches) > 0 {
		fmt.Fprintf(&sb, "\nInteresting Unencountered Branch Paths:\n%s", strings.Join(unencounteredBranches, "\n"))
	}
	return sb.String()
}

func (r *CoverageReport) collectReportDetails(
	expr celast.NavigableExpr,
	logUnencountered bool,
	indent string,
	unencounteredNodes *[]string,
	unencounteredBranches *[]string,
) {
	if expr == nil {
		return
	}
	nodeID := expr.ID()
	node, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	branch := node.isBranch()
	exprText := ""
	if branch {
		if text, err := parser.Unparse(expr, r.ast.SourceInfo(), parser.WrapOnColumn(70)); err == nil {
			exprText = text
		}
	}
	if !node.visited {
		if logUnencountered && branch && exprText != "" {
			*unencounteredNodes = append(*unencounteredNodes, fmt.Sprintf("Expression ID %d ('%s')", nodeID, exprText))
			logUnencountered = false
		}
	} else if branch && logUnencountered && !(node.trueCovered && node.falseCovered) && exprText != "" {
		switch {
		case node.falseCovered:
			*unencounteredBranches = append(*unencounteredBranches, fmt.Sprintf("%sExpression ID %d ('%s'): lacks 'true' coverage", indent, nodeID, exprText))
		case node.trueCovered:
			*unencounteredBranches = append(*unencounteredBranches, fmt.Sprintf("%sExpression ID %d ('%s'): lacks 'false' coverage", indent, nodeID, exprText))
		default:
			*unencounteredBranches = append(*unencounteredBranches, fmt.Sprintf("%sExpression ID %d ('%s'): No coverage", indent, nodeID, exprText))
		}
		indent += "\t\t"
	}
	for _, child := range expr.Children() {
		r.collectReportDetails(child, logUnencountered, indent, unencounteredNodes, unencounteredBranches)
	}
}

type nodeCoverage struct {
	exprType     *Type
	expr         celast.Expr
	visited      bool
	trueCovered  bool
	falseCovered bool
}

func (n *nodeCoverage) record(val ref.Val) {
	n.visited = true
	if val == types.True {
		n.trueCovered = true
	} else if val == types.False {
		n.falseCovered = true
	}
}

func (n *nodeCoverage) isBranch() bool {
	if n.expr == nil || n.exprType == nil {
		return false
	}
	if n.exprType.Kind() != types.BoolKind || n.expr.Kind() == celast.LiteralKind {
		return false
	}
	if n.expr.Kind() == celast.CallKind && n.expr.AsCall().FunctionName() == "cel.@block" {
		return false
	}
	return true
}
