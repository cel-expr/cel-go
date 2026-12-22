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
	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

// Sets returns a cel.EnvOption to configure namespaced set relationship
// functions.
//
// There is no set type within CEL, and while one may be introduced in the
// future, there are cases where a `list` type is known to behave like a set.
// For such cases, this library provides some basic functionality for
// determining set containment, equivalence, and intersection.
//
// # Sets.Contains
//
// Returns whether the first list argument contains all elements in the second
// list argument. The list may contain elements of any type and standard CEL
// equality is used to determine whether a value exists in both lists. If the
// second list is empty, the result will always return true.
//
//	sets.contains(list(T), list(T)) -> bool
//
// Examples:
//
//	sets.contains([], []) // true
//	sets.contains([], [1]) // false
//	sets.contains([1, 2, 3, 4], [2, 3]) // true
//	sets.contains([1, 2.0, 3u], [1.0, 2u, 3]) // true
//
// # Sets.Equivalent
//
// Returns whether the first and second list are set equivalent. Lists are set
// equivalent if for every item in the first list, there is an element in the
// second which is equal. The lists may not be of the same size as they do not
// guarantee the elements within them are unique, so size does not factor into
// the computation.
//
// Examples:
//
//	sets.equivalent([], []) // true
//	sets.equivalent([1], [1, 1]) // true
//	sets.equivalent([1], [1u, 1.0]) // true
//	sets.equivalent([1, 2, 3], [3u, 2.0, 1]) // true
//
// # Sets.Intersects
//
// Returns whether the first list has at least one element whose value is equal
// to an element in the second list. If either list is empty, the result will
// be false.
//
// Examples:
//
//	sets.intersects([1], []) // false
//	sets.intersects([1], [1, 2]) // true
//	sets.intersects([[1], [2, 3]], [[1, 2], [2, 3.0]]) // true
func Sets(options ...SetsOption) cel.EnvOption {
	l := &setsLib{}
	for _, o := range options {
		l = o(l)
	}
	return cel.Lib(l)
}

// SetsOption declares a functional operator for configuring set extensions.
type SetsOption func(*setsLib) *setsLib

// SetsVersion sets the library version for set extensions.
func SetsVersion(version uint32) SetsOption {
	return func(lib *setsLib) *setsLib {
		lib.version = version
		return lib
	}
}

type setsLib struct {
	version uint32
}

// LibraryName implements the SingletonLibrary interface method.
func (setsLib) LibraryName() string {
	return "cel.lib.ext.sets"
}

// CompileOptions implements the Library interface method.
func (setsLib) CompileOptions() []cel.EnvOption {
	listType := cel.ListType(cel.TypeParamType("T"))
	return []cel.EnvOption{
		cel.Function("sets.contains",
			cel.Overload("list_sets_contains_list", []*cel.Type{listType, listType}, cel.BoolType,
				cel.BinaryBinding(setsContains))),
		cel.Function("sets.equivalent",
			cel.Overload("list_sets_equivalent_list", []*cel.Type{listType, listType}, cel.BoolType,
				cel.BinaryBinding(setsEquivalent))),
		cel.Function("sets.intersects",
			cel.Overload("list_sets_intersects_list", []*cel.Type{listType, listType}, cel.BoolType,
				cel.BinaryBinding(setsIntersects))),
		cel.CostModel(
			setsCostModel("list_sets_contains_list", 1),
			setsCostModel("list_sets_equivalent_list", 2),
			setsCostModel("list_sets_intersects_list", 1),
		),
	}
}

// ProgramOptions implements the Library interface method.
func (setsLib) ProgramOptions() []cel.ProgramOption {
	return []cel.ProgramOption{}
}

// NewSetMembershipOptimizer rewrites set membership tests using the `in` operator against a list
// of constant values of enum, int, uint, string, or boolean type into a set membership test against
// a map where the map keys are the elements of the list.
func NewSetMembershipOptimizer() (cel.ASTOptimizer, error) {
	return setsLib{}, nil
}

func (setsLib) Optimize(ctx *cel.OptimizerContext, a *ast.AST) *ast.AST {
	root := ast.NavigateAST(a)
	matches := ast.MatchDescendants(root, matchInConstantList(a))
	for _, match := range matches {
		call := match.AsCall()
		lhsType := a.GetType(call.Args()[0].ID())
		listArg := call.Args()[1]
		elems := listArg.AsList().Elements()
		keys := make([]ref.Val, 0, len(elems))
		seen := make(map[ref.Val]int, len(elems))
		for _, elem := range elems {
			key := setMembershipConstant(a, elem)
			norm := setMembershipKey(key)
			// Map literals reject duplicate keys, so skip constants equal to an earlier element.
			// When int and uint forms collide (e.g. 1 and 1u), prefer the element matching the
			// left-hand side's type so the rewritten map keeps a compatible key type.
			if idx, dup := seen[norm]; dup {
				if lhsType != nil && key.Type() == lhsType {
					keys[idx] = key
				}
				continue
			}
			seen[norm] = len(keys)
			keys = append(keys, key)
		}
		if len(keys) > 0 && len(keys) < len(elems) && lhsType != nil {
			// If deduplication collapsed a heterogeneous list (e.g. [1, 1u]) into a single key
			// type incompatible with the left-hand side (e.g. string in [1, 1u]), skip rewriting
			// so re-checking the optimized AST does not fail.
			firstType := keys[0].Type().(*types.Type)
			homogeneous := true
			for _, k := range keys[1:] {
				if k.Type() != firstType {
					homogeneous = false
					break
				}
			}
			if homogeneous && !lhsType.IsAssignableType(firstType) {
				continue
			}
		}
		entries := make([]ast.EntryExpr, len(keys))
		for i, key := range keys {
			entries[i] = ctx.NewMapEntry(ctx.NewLiteral(key), ctx.NewLiteral(types.True), false)
		}
		mapArg := ctx.NewMap(entries)
		ctx.UpdateExpr(listArg, mapArg)
	}
	return a
}

// setMembershipConstant returns the constant value of a list element, either a literal or an
// identifier resolved to a constant during type-checking, or nil if the element is not constant.
func setMembershipConstant(a *ast.AST, elem ast.Expr) ref.Val {
	if r, found := a.ReferenceMap()[elem.ID()]; found && r.Value != nil {
		return r.Value
	}
	if elem.Kind() == ast.LiteralKind {
		return elem.AsLiteral()
	}
	return nil
}

// setMembershipKey normalizes numeric constants so that keys which CEL considers equal, such as 1
// and 1u, are detected as duplicates.
func setMembershipKey(v ref.Val) ref.Val {
	if i, ok := v.(types.Int); ok && i >= 0 {
		return types.Uint(i)
	}
	return v
}

func matchInConstantList(a *ast.AST) ast.ExprMatcher {
	return func(e ast.NavigableExpr) bool {
		if e.Kind() != ast.CallKind {
			return false
		}
		call := e.AsCall()
		if call.FunctionName() != operators.In {
			return false
		}
		aggregateVal := call.Args()[1]
		if aggregateVal.Kind() != ast.ListKind {
			return false
		}
		listVal := aggregateVal.AsList()
		for _, elem := range listVal.Elements() {
			switch setMembershipConstant(a, elem).(type) {
			case types.String, types.Int, types.Uint, types.Bool:
			default:
				// Only constants which are valid map keys may be rewritten into a map literal.
				return false
			}
		}
		return true
	}
}

func setsIntersects(listA, listB ref.Val) ref.Val {
	lA := listA.(traits.Lister)
	lB := listB.(traits.Lister)
	it := lA.Iterator()
	for it.HasNext() == types.True {
		exists := lB.Contains(it.Next())
		if exists == types.True {
			return types.True
		}
	}
	return types.False
}

func setsContains(list, sublist ref.Val) ref.Val {
	l := list.(traits.Lister)
	sub := sublist.(traits.Lister)
	it := sub.Iterator()
	for it.HasNext() == types.True {
		exists := l.Contains(it.Next())
		if exists != types.True {
			return exists
		}
	}
	return types.True
}

func setsEquivalent(listA, listB ref.Val) ref.Val {
	aContainsB := setsContains(listA, listB)
	if aContainsB != types.True {
		return aContainsB
	}
	return setsContains(listB, listA)
}

func setsCostModel(id string, costFactor float64) cost.OverloadModel {
	return cost.Overload(id,
		cost.EvalCost(cost.Sum(cost.Const(cost.CallCost),
			cost.Scale(cost.Mul(cost.Length(cost.Arg(0)), cost.Length(cost.Arg(1))), costFactor))),
		cost.BeforeVersion(1, cost.ManualCost(estimateSetsCost(costFactor), trackSetsCost(costFactor))))
}

func estimateSetsCost(costFactor float64) cost.FunctionEstimator {
	return func(estimator cost.Estimator, target *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
		if len(args) != 2 {
			return nil
		}
		arg0Size := cost.EstimateSize(estimator, args[0])
		arg1Size := cost.EstimateSize(estimator, args[1])
		costEstimate := arg0Size.Multiply(arg1Size).MultiplyByCostFactor(costFactor).Add(cost.CallCostEstimate)
		return cost.NewCallEstimate(costEstimate, nil)
	}
}

func trackSetsCost(costFactor float64) cost.FunctionTracker {
	return func(args []ref.Val, _ ref.Val) *uint64 {
		lhsSize := cost.ActualSize(args[0])
		rhsSize := cost.ActualSize(args[1])
		// The pairwise comparison count saturates rather than wrapping, and the scaled result
		// avoids a platform-defined out-of-range float conversion.
		comparisons := cost.SafeMultiply(lhsSize, rhsSize)
		total := cost.SafeAdd(cost.CallCost, cost.SafeMultiplyByFactorTrunc(comparisons, costFactor))
		return &total
	}
}
