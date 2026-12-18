// Copyright 2018 Google LLC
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
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/containers"
	"cel.dev/cel-go/common/functions"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

// mapInsertFunction is the name of the internal function used by comprehension macros to insert
// key-value pairs into a map accumulator.
const mapInsertFunction = "cel.@mapInsert"

// newPlanner creates an interpretablePlanner which references a Dispatcher, TypeProvider,
// TypeAdapter, Container, and CheckedExpr value. These pieces of data are used to resolve
// functions, types, and namespaced identifiers at plan time rather than at runtime since
// it only needs to be done once and may be semi-expensive to compute.
func newPlanner(disp Dispatcher,
	provider types.Provider,
	adapter types.Adapter,
	attrFactory AttributeFactory,
	cont *containers.Container,
	exprAST *ast.AST) *planner {
	return &planner{
		disp:        disp,
		provider:    provider,
		adapter:     adapter,
		attrFactory: attrFactory,
		container:   cont,
		refMap:      exprAST.ReferenceMap(),
		typeMap:     exprAST.TypeMap(),
		decorators:  make([]InterpretableDecoratorV2, 0),
		observers:   make([]StatefulObserver, 0),
	}
}

// planner is an implementation of the interpretablePlanner interface.
type planner struct {
	disp               Dispatcher
	provider           types.Provider
	adapter            types.Adapter
	attrFactory        AttributeFactory
	container          *containers.Container
	refMap             map[int64]*ast.ReferenceInfo
	typeMap            map[int64]*types.Type
	decorators         []InterpretableDecoratorV2
	observers          []StatefulObserver
	costTrackerFactory func() (*CostTracker, error)
}

type localVar struct {
	name string
	slot int
}

type planBuilder struct {
	*planner

	nextSlot  int
	maxSlots  int
	localVars []localVar

	// scopeDepth tracks the number of comprehension loops which enclose the
	// expression currently being planned.
	scopeDepth int
}

// Plan implements the interpretablePlanner interface. This implementation of the Plan method also
// applies decorators to each Interpretable generated as part of the overall plan. Decorators are
// useful for layering functionality into the evaluation that is not natively understood by CEL,
// such as state-tracking, expression re-write, and possibly efficient thread-safe memoization of
// repeated expressions.
func (p *planner) Plan(expr ast.Expr) (InterpretableV2, error) {
	pb := &planBuilder{planner: p}
	if len(p.observers) != 0 {
		// A single decorator reports to every observer. One decorator per observer would not
		// work, since the second decorator would find the node already wrapped by the first and
		// leave it alone, silently dropping the second observer's observations.
		//
		// Nodes planned within a comprehension loop report scoped observations with their
		// 1-based scope nesting depth to observers which distinguish them, see scopedObserver.
		var decorators []InterpretableDecoratorV2
		getDecorator := func(depth int) InterpretableDecoratorV2 {
			for len(decorators) <= depth {
				decorators = append(decorators, nil)
			}
			dec := decorators[depth]
			if dec == nil {
				dec = decObserveEval(observeAll(p.observers, depth))
				decorators[depth] = dec
			}
			return dec
		}
		p.decorators = append(p.decorators, func(i InterpretableV2) (InterpretableV2, error) {
			return getDecorator(pb.scopeDepth)(i)
		})
	}
	i, err := pb.plan(expr)
	if err != nil {
		return nil, err
	}
	if pb.maxSlots > 0 || p.costTrackerFactory != nil {
		i = &plannedInterpretable{
			InterpretableV2:    i,
			maxSlots:           pb.maxSlots,
			costTrackerFactory: p.costTrackerFactory,
		}
	}
	if len(p.observers) == 0 {
		return i, nil
	}
	return &ObservableInterpretable{InterpretableV2: i, observers: p.observers}, nil
}

// scopedObserver is implemented by observers which distinguish observations of expressions
// within a comprehension loop from all other observations.
//
// Scoped expressions may be evaluated many times within a single evaluation, and so observers
// may choose to handle them differently, e.g. by sampling rather than recording every value.
// Whether an expression is scoped, and its nesting depth, is determined when the program is planned.
type scopedObserver interface {
	// ObserveScoped is called in place of Observe for expressions within a scope, passing the
	// 1-based scope nesting depth.
	ObserveScoped(Activation, int64, any, ref.Val, int)
}

// observeAll returns an EvalObserver which reports each observation to all of the observers.
//
// When depth > 0, observers which implement scopedObserver receive the observation via
// ObserveScoped rather than Observe, passing the scope depth.
func observeAll(observers []StatefulObserver, depth int) EvalObserver {
	fns := make([]EvalObserver, len(observers))
	for i, o := range observers {
		fns[i] = o.Observe
		if so, ok := o.(scopedObserver); ok && depth > 0 {
			fns[i] = func(vars Activation, id int64, programStep any, value ref.Val) {
				so.ObserveScoped(vars, id, programStep, value, depth)
			}
		}
	}
	if len(fns) == 1 {
		return fns[0]
	}
	return func(vars Activation, id int64, programStep any, value ref.Val) {
		for _, fn := range fns {
			fn(vars, id, programStep, value)
		}
	}
}

func (p *planBuilder) plan(expr ast.Expr) (InterpretableV2, error) {
	switch expr.Kind() {
	case ast.CallKind:
		return p.decorate(p.planCall(expr))
	case ast.IdentKind:
		return p.decorate(p.planIdent(expr))
	case ast.LiteralKind:
		return p.decorate(p.planConst(expr))
	case ast.SelectKind:
		return p.decorate(p.planSelect(expr))
	case ast.ListKind:
		return p.decorate(p.planCreateList(expr))
	case ast.MapKind:
		return p.decorate(p.planCreateMap(expr))
	case ast.StructKind:
		return p.decorate(p.planCreateStruct(expr))
	case ast.ComprehensionKind:
		return p.decorate(p.planComprehension(expr))
	}
	return nil, fmt.Errorf("unsupported expr: %v", expr)
}

// decorate applies the InterpretableDecorator functions to the given Interpretable.
// Both the Interpretable and error generated by a Plan step are accepted as arguments
// for convenience.
func (p *planBuilder) decorate(i InterpretableV2, err error) (InterpretableV2, error) {
	if err != nil {
		return nil, err
	}
	for _, dec := range p.decorators {
		i, err = dec(i)
		if err != nil {
			return nil, err
		}
	}
	return i, nil
}

// planIdent creates an Interpretable that resolves an identifier from an Activation or local slot.
func (p *planBuilder) planIdent(expr ast.Expr) (InterpretableV2, error) {
	// Establish whether the identifier is in the reference map.
	if identRef, found := p.refMap[expr.ID()]; found {
		return p.planCheckedIdent(expr.ID(), identRef)
	}
	ident := expr.AsIdent()
	if localEval, ok := p.planLocalVar(expr.ID(), ident); ok {
		return localEval, nil
	}
	// Create the possible attribute list for the unresolved reference.
	return &evalAttr{
		adapter: p.adapter,
		attr:    p.attrFactory.MaybeAttribute(expr.ID(), ident),
	}, nil
}

func (p *planBuilder) planCheckedIdent(id int64, identRef *ast.ReferenceInfo) (InterpretableV2, error) {
	// Plan a constant reference if this is the case for this simple identifier.
	if identRef.Value != nil {
		return NewConstValue(id, identRef.Value), nil
	}

	// A local variable, such as a comprehension or cel.bind variable, may hold a type value.
	// Resolve it before the type name lookup so that it is never planned as a type name.
	if localEval, ok := p.planLocalVar(id, identRef.Name); ok {
		return localEval, nil
	}

	// Check to see whether the type map indicates this is a type name. All types should be
	// registered with the provider.
	cType := p.typeMap[id]
	if cType.Kind() == types.TypeKind {
		cVal, found := p.provider.FindIdent(identRef.Name)
		if !found {
			return nil, fmt.Errorf("reference to undefined type: %s", identRef.Name)
		}
		return NewConstValue(id, cVal), nil
	}

	// Otherwise, return the attribute for the resolved identifier name.
	return &evalAttr{
		adapter: p.adapter,
		attr:    p.attrFactory.AbsoluteAttribute(id, identRef.Name),
	}, nil
}

func (p *planBuilder) planLocalVar(id int64, name string) (InterpretableV2, bool) {
	for i := len(p.localVars) - 1; i >= 0; i-- {
		lv := p.localVars[i]
		if lv.name == name {
			return &evalSlot{
				id:      id,
				slot:    lv.slot,
				adapter: p.adapter,
				fac:     p.attrFactory,
			}, true
		}
	}
	return nil, false
}

// planSelect creates an Interpretable with either:
//
//	a) selects a field from a map or proto.
//	b) creates a field presence test for a select within a has() macro.
//	c) resolves the select expression to a namespaced identifier.
func (p *planBuilder) planSelect(expr ast.Expr) (InterpretableV2, error) {
	// If the Select id appears in the reference map from the CheckedExpr proto then it is either
	// a namespaced identifier or enum value.
	if identRef, found := p.refMap[expr.ID()]; found {
		return p.planCheckedIdent(expr.ID(), identRef)
	}

	sel := expr.AsSelect()
	// Plan the operand evaluation.
	op, err := p.plan(sel.Operand())
	if err != nil {
		return nil, err
	}
	opType := p.typeMap[sel.Operand().ID()]

	// If the Select was marked TestOnly, this is a presence test.
	//
	// Note: presence tests are defined for structured (e.g. proto) and dynamic values (map, json)
	// as follows:
	//  - True if the object field has a non-default value, e.g. obj.str != ""
	//  - True if the dynamic value has the field defined, e.g. key in map
	//
	// However, presence tests are not defined for qualified identifier names with primitive types.
	// If a string named 'a.b.c' is declared in the environment and referenced within `has(a.b.c)`,
	// it is not clear whether has should error or follow the convention defined for structured
	// values.

	// Establish the attribute reference.
	attr, isAttr := op.(InterpretableAttribute)
	if !isAttr {
		attr, err = p.relativeAttr(op.ID(), op, false)
		if err != nil {
			return nil, err
		}
	}

	// Build a qualifier for the attribute.
	qual, err := p.attrFactory.NewQualifier(opType, expr.ID(), sel.FieldName(), false)
	if err != nil {
		return nil, err
	}
	// Modify the attribute to be test-only.
	if sel.IsTestOnly() {
		attr = &evalTestOnly{
			id:                     expr.ID(),
			InterpretableAttribute: attr,
		}
	}
	// Append the qualifier on the attribute.
	_, err = attr.AddQualifier(qual)
	return attr, err
}

// planCall creates a callable Interpretable while specializing for common functions and invocation
// patterns. Specifically, conditional operators &&, ||, ?:, and (in)equality functions result in
// optimized Interpretable values.
func (p *planBuilder) planCall(expr ast.Expr) (InterpretableV2, error) {
	call := expr.AsCall()
	target, fnName, oName := p.resolveFunction(expr)
	if target == nil && fnName == "cel.@block" {
		return p.planBlock(expr)
	}
	argCount := len(call.Args())
	var offset int
	if target != nil {
		argCount++
		offset++
	}

	args := make([]InterpretableV2, argCount)
	if target != nil {
		arg, err := p.plan(target)
		if err != nil {
			return nil, err
		}
		args[0] = arg
	}
	for i, argExpr := range call.Args() {
		arg, err := p.plan(argExpr)
		if err != nil {
			return nil, err
		}
		args[i+offset] = arg
	}

	// Generate specialized Interpretable operators by function name if possible.
	switch fnName {
	case operators.LogicalAnd:
		return p.planCallLogicalAnd(expr, args)
	case operators.LogicalOr:
		return p.planCallLogicalOr(expr, args)
	case operators.Conditional:
		return p.planCallConditional(expr, args)
	case operators.Equals:
		return p.planCallEqual(expr, args)
	case operators.NotEquals:
		return p.planCallNotEqual(expr, args)
	case operators.Index:
		return p.planCallIndex(expr, args, false)
	case operators.OptSelect, operators.OptIndex:
		return p.planCallIndex(expr, args, true)
	}

	// Otherwise, generate Interpretable calls specialized by argument count.
	// Try to find the specific function by overload id.
	var fnDef *functions.Overload
	if oName != "" {
		fnDef, _ = p.disp.FindOverload(oName)
	}
	// If the overload id couldn't resolve the function, try the simple function name.
	if fnDef == nil {
		fnDef, _ = p.disp.FindOverload(fnName)
	}
	// Async overloads are planned into an evalAsyncFunc regardless of arity.
	if fnDef != nil && fnDef.Async != nil {
		return p.planCallAsync(expr, fnName, oName, fnDef, args)
	}
	// Late-bound overloads are planned into an evalLateBoundFunc regardless of arity.
	if fnDef != nil && fnDef.LateBound {
		return p.planCallLateBound(expr, fnName, oName, fnDef, target != nil, args)
	}
	switch argCount {
	case 0:
		return p.planCallZero(expr, fnName, oName, fnDef)
	case 1:
		// If the FunctionOp has been used, then use it as it may exist for the purposes
		// of dynamic dispatch within a singleton function implementation.
		if fnDef != nil && fnDef.Unary == nil && fnDef.Function != nil {
			return p.planCallVarArgs(expr, fnName, oName, fnDef, args)
		}
		return p.planCallUnary(expr, fnName, oName, fnDef, args)
	case 2:
		// If the FunctionOp has been used, then use it as it may exist for the purposes
		// of dynamic dispatch within a singleton function implementation.
		if fnDef != nil && fnDef.Binary == nil && fnDef.Function != nil {
			return p.planCallVarArgs(expr, fnName, oName, fnDef, args)
		}
		return p.planCallBinary(expr, fnName, oName, fnDef, args)
	default:
		return p.planCallVarArgs(expr, fnName, oName, fnDef, args)
	}
}

func (p *planBuilder) planBlock(expr ast.Expr) (InterpretableV2, error) {
	call := expr.AsCall()
	args := call.Args()
	if len(args) != 2 {
		return nil, fmt.Errorf("cel.@block expects two arguments, but got %d", len(args))
	}
	if args[0].Kind() != ast.ListKind {
		return nil, errors.New("cel.@block expects a list constructor as the first argument")
	}
	slotExprs := args[0].AsList().Elements()
	if len(slotExprs) == 0 {
		body, err := p.plan(args[1])
		if err != nil {
			return nil, err
		}
		return &evalBlock{
			id:   expr.ID(),
			expr: body,
		}, nil
	}

	// The slot initializers and result expression of a non-empty block are evaluated within the
	// block scope.
	p.scopeDepth++
	defer func() { p.scopeDepth-- }()
	savedNextSlot := p.nextSlot
	firstSlot := p.nextSlot
	p.nextSlot += len(slotExprs)
	if p.nextSlot > p.maxSlots {
		p.maxSlots = p.nextSlot
	}

	inits := make([]blockSlotInit, len(slotExprs))
	for i, slotExpr := range slotExprs {
		slotPlan, err := p.planRetained(slotExpr)
		if err != nil {
			p.localVars = p.localVars[:len(p.localVars)-i]
			p.nextSlot = savedNextSlot
			return nil, err
		}
		slotIdx := firstSlot + i
		if c, ok := slotPlan.(*evalConst); ok && !isError(c.Value()) {
			inits[i] = blockSlotInit{constVal: c.Value()}
		} else {
			inits[i] = blockSlotInit{
				lazy: lazySlot{
					slot: slotIdx,
					expr: slotPlan,
				},
			}
		}
		p.localVars = append(p.localVars, localVar{
			name: "@index" + strconv.Itoa(i),
			slot: slotIdx,
		})
	}

	body, err := p.plan(args[1])
	p.localVars = p.localVars[:len(p.localVars)-len(slotExprs)]
	p.nextSlot = savedNextSlot
	if err != nil {
		return nil, err
	}
	return &evalBlock{
		id:        expr.ID(),
		firstSlot: firstSlot,
		inits:     inits,
		expr:      body,
	}, nil
}

// planCallLateBound generates a late-bound callable Interpretable.
func (p *planBuilder) planCallLateBound(expr ast.Expr,
	function string,
	overload string,
	impl *functions.Overload,
	memberStyle bool,
	args []InterpretableV2) (InterpretableV2, error) {
	if impl == nil || !impl.LateBound {
		return nil, fmt.Errorf("no such overload: %s()", function)
	}
	var resolved *sync.Map
	if overload == "" && impl.LateBoundDispatch != nil {
		// The type-checker could not determine the overload, so the dispatcher reports it.
		resolved = &sync.Map{}
	}
	return &evalLateBoundFunc{
		id:        expr.ID(),
		function:  function,
		overload:  overload,
		args:      args,
		trait:     impl.OperandTrait,
		nonStrict: impl.NonStrict,
		member:    memberStyle,
		dispatch:  impl.LateBoundDispatch,
		resolved:  resolved,
	}, nil
}

// planCallAsync generates an asynchronous callable Interpretable.
func (p *planBuilder) planCallAsync(expr ast.Expr,
	function string,
	overload string,
	impl *functions.Overload,
	args []InterpretableV2) (InterpretableV2, error) {
	if impl == nil || impl.Async == nil {
		return nil, fmt.Errorf("no such overload: %s()", function)
	}
	return &evalAsyncFunc{
		id:       expr.ID(),
		function: function,
		overload: overload,
		args:     args,
		impl:     impl.Async,
	}, nil
}

// planCallZero generates a zero-arity callable Interpretable.
func (p *planBuilder) planCallZero(expr ast.Expr,
	function string,
	overload string,
	impl *functions.Overload) (InterpretableV2, error) {
	if impl == nil || impl.Function == nil {
		return nil, fmt.Errorf("no such overload: %s()", function)
	}
	return &evalZeroArity{
		id:       expr.ID(),
		function: function,
		overload: overload,
		impl:     impl.Function,
	}, nil
}

// planCallUnary generates a unary callable Interpretable.
func (p *planBuilder) planCallUnary(expr ast.Expr,
	function string,
	overload string,
	impl *functions.Overload,
	args []InterpretableV2) (InterpretableV2, error) {
	var fn functions.UnaryOp
	var trait int
	var nonStrict bool
	var binding *functions.Overload
	if impl != nil {
		if impl.Unary == nil {
			return nil, fmt.Errorf("no such overload: %s(arg)", function)
		}
		fn = impl.Unary
		trait = impl.OperandTrait
		nonStrict = impl.NonStrict
		if overload == "" && impl.Attribution != nil {
			// The type-checker could not determine the overload.
			binding = impl
		}
	}
	return &evalUnary{
		id:        expr.ID(),
		function:  function,
		overload:  overload,
		arg:       args[0],
		trait:     trait,
		impl:      fn,
		nonStrict: nonStrict,
		binding:   binding,
	}, nil
}

// planCallBinary generates a binary callable Interpretable.
func (p *planBuilder) planCallBinary(expr ast.Expr,
	function string,
	overload string,
	impl *functions.Overload,
	args []InterpretableV2) (InterpretableV2, error) {
	var fn functions.BinaryOp
	var trait int
	var nonStrict bool
	var binding *functions.Overload
	if impl != nil {
		if impl.Binary == nil {
			return nil, fmt.Errorf("no such overload: %s(lhs, rhs)", function)
		}
		fn = impl.Binary
		trait = impl.OperandTrait
		nonStrict = impl.NonStrict
		if overload == "" && impl.Attribution != nil {
			// The type-checker could not determine the overload.
			binding = impl
		}
	}
	return &evalBinary{
		id:        expr.ID(),
		function:  function,
		overload:  overload,
		lhs:       args[0],
		rhs:       args[1],
		trait:     trait,
		impl:      fn,
		nonStrict: nonStrict,
		binding:   binding,
	}, nil
}

// planCallVarArgs generates a variable argument callable Interpretable.
func (p *planBuilder) planCallVarArgs(expr ast.Expr,
	function string,
	overload string,
	impl *functions.Overload,
	args []InterpretableV2) (InterpretableV2, error) {
	var fn functions.FunctionOp
	var trait int
	var nonStrict bool
	var binding *functions.Overload
	if impl != nil {
		if impl.Function == nil {
			return nil, fmt.Errorf("no such overload: %s(...)", function)
		}
		fn = impl.Function
		trait = impl.OperandTrait
		nonStrict = impl.NonStrict
		if overload == "" && impl.Attribution != nil {
			// The type-checker could not determine the overload.
			binding = impl
		}
	}
	return &evalVarArgs{
		id:        expr.ID(),
		function:  function,
		overload:  overload,
		args:      args,
		trait:     trait,
		impl:      fn,
		nonStrict: nonStrict,
		binding:   binding,
	}, nil
}

// listAddOverload attributes an elided accumulator append whose overload the type-checker could
// not determine to list concatenation.
var listAddOverload = functions.NewResolvedOverload(operators.Add, overloads.AddList)

// planCallEqual generates an equals (==) Interpretable.
func (p *planBuilder) planCallEqual(expr ast.Expr, args []InterpretableV2) (InterpretableV2, error) {
	if len(args) != 2 {
		return nil, fmt.Errorf("invalid argument count for %s: %d, wanted 2", operators.Equals, len(args))
	}
	return &evalEq{
		id:  expr.ID(),
		lhs: args[0],
		rhs: args[1],
	}, nil
}

// planCallNotEqual generates a not equals (!=) Interpretable.
func (p *planBuilder) planCallNotEqual(expr ast.Expr, args []InterpretableV2) (InterpretableV2, error) {
	if len(args) != 2 {
		return nil, fmt.Errorf("invalid argument count for %s: %d, wanted 2", operators.NotEquals, len(args))
	}
	return &evalNe{
		id:  expr.ID(),
		lhs: args[0],
		rhs: args[1],
	}, nil
}

// planCallLogicalAnd generates a logical and (&&) Interpretable.
func (p *planBuilder) planCallLogicalAnd(expr ast.Expr, args []InterpretableV2) (InterpretableV2, error) {
	return &evalAnd{
		id:    expr.ID(),
		terms: args,
	}, nil
}

// planCallLogicalOr generates a logical or (||) Interpretable.
func (p *planBuilder) planCallLogicalOr(expr ast.Expr, args []InterpretableV2) (InterpretableV2, error) {
	return &evalOr{
		id:    expr.ID(),
		terms: args,
	}, nil
}

// planCallConditional generates a conditional / ternary (c ? t : f) Interpretable.
func (p *planBuilder) planCallConditional(expr ast.Expr, args []InterpretableV2) (InterpretableV2, error) {
	if len(args) != 3 {
		return nil, fmt.Errorf("invalid argument count for %s: %d, wanted 3", operators.Conditional, len(args))
	}
	cond := args[0]
	t := args[1]
	var tAttr Attribute
	truthyAttr, isTruthyAttr := t.(InterpretableAttribute)
	if isTruthyAttr {
		tAttr = truthyAttr.Attr()
	} else {
		tAttr = p.attrFactory.RelativeAttribute(t.ID(), t)
	}

	f := args[2]
	var fAttr Attribute
	falsyAttr, isFalsyAttr := f.(InterpretableAttribute)
	if isFalsyAttr {
		fAttr = falsyAttr.Attr()
	} else {
		fAttr = p.attrFactory.RelativeAttribute(f.ID(), f)
	}

	return &evalAttr{
		adapter: p.adapter,
		attr:    p.attrFactory.ConditionalAttribute(expr.ID(), cond, tAttr, fAttr),
	}, nil
}

// planCallIndex either extends an attribute with the argument to the index operation, or creates
// a relative attribute based on the return of a function call or operation.
func (p *planBuilder) planCallIndex(expr ast.Expr, args []InterpretableV2, optional bool) (InterpretableV2, error) {
	if len(args) != 2 {
		return nil, fmt.Errorf("invalid argument count for index: %d, wanted 2", len(args))
	}
	op := args[0]
	ind := args[1]
	opType := p.typeMap[op.ID()]

	// Establish the attribute reference.
	var err error
	attr, isAttr := op.(InterpretableAttribute)
	if !isAttr {
		attr, err = p.relativeAttr(op.ID(), op, false)
		if err != nil {
			return nil, err
		}
	}

	// Construct the qualifier type.
	var qual Qualifier
	switch ind := ind.(type) {
	case InterpretableConst:
		qual, err = p.attrFactory.NewQualifier(opType, expr.ID(), ind.Value(), optional)
	case InterpretableAttribute:
		qual, err = p.attrFactory.NewQualifier(opType, expr.ID(), ind, optional)
	default:
		qual, err = p.relativeAttr(expr.ID(), ind, optional)
	}
	if err != nil {
		return nil, err
	}

	// Add the qualifier to the attribute
	_, err = attr.AddQualifier(qual)
	return attr, err
}

// planCreateList generates a list construction Interpretable.
func (p *planBuilder) planCreateList(expr ast.Expr) (InterpretableV2, error) {
	list := expr.AsList()
	optionalIndices := list.OptionalIndices()
	elements := list.Elements()
	optionals := make([]bool, len(elements))
	for _, index := range optionalIndices {
		if index < 0 || index >= int32(len(elements)) {
			return nil, fmt.Errorf("optional index %d out of element bounds [0, %d]", index, len(elements))
		}
		optionals[index] = true
	}
	elems := make([]InterpretableV2, len(elements))
	for i, elem := range elements {
		elemVal, err := p.plan(elem)
		if err != nil {
			return nil, err
		}
		elems[i] = elemVal
	}
	return &evalList{
		id:           expr.ID(),
		elems:        elems,
		optionals:    optionals,
		hasOptionals: len(optionalIndices) != 0,
		adapter:      p.adapter,
	}, nil
}

// planCreateStruct generates a map or object construction Interpretable.
func (p *planBuilder) planCreateMap(expr ast.Expr) (InterpretableV2, error) {
	m := expr.AsMap()
	entries := m.Entries()
	optionals := make([]bool, len(entries))
	keys := make([]InterpretableV2, len(entries))
	vals := make([]InterpretableV2, len(entries))
	hasOptionals := false
	for i, e := range entries {
		entry := e.AsMapEntry()
		keyVal, err := p.plan(entry.Key())
		if err != nil {
			return nil, err
		}
		keys[i] = keyVal

		valVal, err := p.plan(entry.Value())
		if err != nil {
			return nil, err
		}
		vals[i] = valVal
		optionals[i] = entry.IsOptional()
		hasOptionals = hasOptionals || entry.IsOptional()
	}
	return &evalMap{
		id:           expr.ID(),
		keys:         keys,
		vals:         vals,
		optionals:    optionals,
		hasOptionals: hasOptionals,
		adapter:      p.adapter,
	}, nil
}

// planCreateObj generates an object construction Interpretable.
func (p *planBuilder) planCreateStruct(expr ast.Expr) (InterpretableV2, error) {
	obj := expr.AsStruct()
	typeName, defined := p.resolveTypeName(obj.TypeName())
	if !defined {
		return nil, fmt.Errorf("unknown type: %s", obj.TypeName())
	}
	objFields := obj.Fields()
	optionals := make([]bool, len(objFields))
	fields := make([]string, len(objFields))
	vals := make([]InterpretableV2, len(objFields))
	hasOptionals := false
	for i, f := range objFields {
		field := f.AsStructField()
		fields[i] = field.Name()
		val, err := p.plan(field.Value())
		if err != nil {
			return nil, err
		}
		vals[i] = val
		optionals[i] = field.IsOptional()
		hasOptionals = hasOptionals || field.IsOptional()
	}
	return &evalObj{
		id:           expr.ID(),
		typeName:     typeName,
		fields:       fields,
		vals:         vals,
		optionals:    optionals,
		hasOptionals: hasOptionals,
		provider:     p.provider,
	}, nil
}

// planComprehension generates an Interpretable fold operation.
func (p *planBuilder) planComprehension(expr ast.Expr) (InterpretableV2, error) {
	fold := expr.AsComprehension()
	savedNextSlot := p.nextSlot
	accu, err := p.planRetained(fold.AccuInit())
	if err != nil {
		return nil, err
	}
	var iterRange InterpretableV2
	if !ast.IsBind(expr) {
		iterRange, err = p.plan(fold.IterRange())
		if err != nil {
			return nil, err
		}
	}
	evalF := &evalFold{
		id:          expr.ID(),
		iterRange:   iterRange,
		accu:        accu,
		adapter:     p.adapter,
		mutableAccu: isMutableAccuSafe(fold),
		depth:       p.scopeDepth,
	}
	accuSlot := p.pushLocalVar(fold.AccuVar())
	iterSlot := p.pushLocalVar(fold.IterVar())
	iter2Slot := p.pushLocalVar(fold.IterVar2())

	// The loop condition, loop step, and result are evaluated within the comprehension scope,
	// whereas the accumulator initializer and iteration range are not.
	p.scopeDepth++
	defer func() { p.scopeDepth-- }()
	cond, err := p.plan(fold.LoopCondition())
	if err != nil {
		return nil, err
	}
	step, err := p.planComprehensionStep(fold, evalF.mutableAccu)
	if err != nil {
		return nil, err
	}
	p.popLocalVar(iter2Slot)
	p.popLocalVar(iterSlot)

	result, err := p.plan(fold.Result())
	if err != nil {
		return nil, err
	}
	p.popLocalVar(accuSlot)
	p.nextSlot = savedNextSlot

	evalF.cond = cond
	evalF.step = step
	evalF.result = result
	evalF.accuSlot = accuSlot
	evalF.iterSlot = iterSlot
	evalF.iter2Slot = iter2Slot
	evalF.lazyAccu = lazySlot{slot: accuSlot, fold: evalF}
	return evalF, nil
}

// planRetained plans an expression whose evaluation may be deferred until a later expression in
// the same scope is mid-evaluation (such as a comprehension accumulator initializer or a
// cel.@block slot expression). Any slots used while planning expr are retained by advancing
// nextSlot to the peak slot index reached within expr, while still allowing sequential
// comprehensions within expr itself to reuse slots with each other.
func (p *planBuilder) planRetained(expr ast.Expr) (InterpretableV2, error) {
	savedMaxSlots := p.maxSlots
	p.maxSlots = p.nextSlot
	i, err := p.plan(expr)
	p.nextSlot = p.maxSlots
	if savedMaxSlots > p.maxSlots {
		p.maxSlots = savedMaxSlots
	}
	return i, err
}

func (p *planBuilder) planComprehensionStep(fold ast.ComprehensionExpr, mutableAccu bool) (InterpretableV2, error) {
	stepExpr := fold.LoopStep()
	if !mutableAccu {
		return p.plan(stepExpr)
	}
	condExpr, callExpr, ok := unwrapStepCall(fold, true)
	if !ok {
		return p.plan(stepExpr)
	}
	stepOp, elided, err := p.tryPlanElidedStepCall(fold, callExpr)
	if err != nil || !elided {
		if err != nil {
			return nil, err
		}
		return p.plan(stepExpr)
	}
	if condExpr == nil {
		return stepOp, nil
	}
	cond, err := p.plan(condExpr)
	if err != nil {
		return nil, err
	}
	falsy, err := p.plan(stepExpr.AsCall().Args()[2])
	if err != nil {
		return nil, err
	}
	return p.decorate(p.planCallConditional(stepExpr, []InterpretableV2{cond, stepOp, falsy}))
}

func (p *planBuilder) tryPlanElidedStepCall(fold ast.ComprehensionExpr, callExpr ast.Expr) (InterpretableV2, bool, error) {
	call := callExpr.AsCall()
	args := call.Args()
	switch call.FunctionName() {
	case operators.Add:
		if fold.AccuInit().Kind() != ast.ListKind || len(args) != 2 || !isIdentNamed(args[0], fold.AccuVar()) || args[1].Kind() != ast.ListKind {
			return nil, false, nil
		}
		listExpr := args[1].AsList()
		if listExpr.Size() != 1 || len(listExpr.OptionalIndices()) != 0 {
			return nil, false, nil
		}
		_, oName, ok := p.resolveStandardStepCall(callExpr)
		if !ok {
			return nil, false, nil
		}
		accuPlan, err := p.plan(args[0])
		if err != nil {
			return nil, false, err
		}
		elemPlan, err := p.plan(listExpr.Elements()[0])
		if err != nil {
			return nil, false, err
		}
		var listAdd *functions.ResolvedOverload
		if oName == "" {
			listAdd = listAddOverload
		}
		inst, err := p.decorate(&evalListAppend{
			id:       callExpr.ID(),
			listID:   args[1].ID(),
			overload: oName,
			accu:     accuPlan,
			elem:     elemPlan,
			adapter:  p.adapter,
			listAdd:  listAdd,
		}, nil)
		return inst, true, err

	case mapInsertFunction:
		if fold.AccuInit().Kind() != ast.MapKind || len(args) < 2 || !isIdentNamed(args[0], fold.AccuVar()) {
			return nil, false, nil
		}
		fnDef, oName, ok := p.resolveStandardStepCall(callExpr)
		if !ok {
			return nil, false, nil
		}
		var keyExpr, valExpr ast.Expr
		var mapID int64
		var isBinary bool
		switch len(args) {
		case 3:
			if fnDef.Function == nil {
				return nil, false, nil
			}
			keyExpr, valExpr = args[1], args[2]
		case 2:
			if fnDef.Binary == nil {
				return nil, false, nil
			}
			if args[1].Kind() != ast.MapKind || args[1].AsMap().Size() != 1 {
				return nil, false, nil
			}
			entry := args[1].AsMap().Entries()[0]
			if entry.Kind() != ast.MapEntryKind || entry.AsMapEntry().IsOptional() {
				return nil, false, nil
			}
			mapEntry := entry.AsMapEntry()
			keyExpr, valExpr = mapEntry.Key(), mapEntry.Value()
			mapID = args[1].ID()
			isBinary = true
		default:
			return nil, false, nil
		}
		accuPlan, err := p.plan(args[0])
		if err != nil {
			return nil, false, err
		}
		keyPlan, err := p.plan(keyExpr)
		if err != nil {
			return nil, false, err
		}
		valPlan, err := p.plan(valExpr)
		if err != nil {
			return nil, false, err
		}
		inst, err := p.decorate(&evalMapInsert{
			id:       callExpr.ID(),
			mapID:    mapID,
			overload: oName,
			accu:     accuPlan,
			key:      keyPlan,
			val:      valPlan,
			adapter:  p.adapter,
			binary:   isBinary,
		}, nil)
		return inst, true, err
	}
	return nil, false, nil
}

func (p *planBuilder) resolveStandardStepCall(expr ast.Expr) (*functions.Overload, string, bool) {
	target, fnName, oName := p.resolveFunction(expr)
	if target != nil {
		return nil, "", false
	}
	var fnDef *functions.Overload
	if oName != "" {
		fnDef, _ = p.disp.FindOverload(oName)
	}
	if fnDef == nil {
		fnDef, _ = p.disp.FindOverload(fnName)
	}
	if fnDef == nil || fnDef.Async != nil || fnDef.LateBound || fnDef.NonStrict {
		return nil, "", false
	}
	if fnName == operators.Add && (fnDef.Binary == nil || fnDef.OperandTrait != traits.AdderType) {
		return nil, "", false
	}
	return fnDef, oName, true
}

// unwrapStepCall matches comprehension loop steps of the form `call(...)` or
// `cond ? call(...) : falsy` when the comprehension result is `accuVar`.
// When requireFalsyAccu is true, the falsy branch of a conditional must be `accuVar`.
func unwrapStepCall(fold ast.ComprehensionExpr, requireFalsyAccu bool) (condExpr, callExpr ast.Expr, ok bool) {
	accuVar := fold.AccuVar()
	if accuVar == "" || !isIdentNamed(fold.Result(), accuVar) {
		return nil, nil, false
	}
	step := fold.LoopStep()
	if step.Kind() != ast.CallKind {
		return nil, nil, false
	}
	call := step.AsCall()
	if call.FunctionName() == operators.Conditional && len(call.Args()) == 3 {
		args := call.Args()
		if args[1].Kind() != ast.CallKind || (requireFalsyAccu && !isIdentNamed(args[2], accuVar)) {
			return nil, nil, false
		}
		return args[0], args[1], true
	}
	return nil, step, true
}

// isMutableAccuSafe reports whether the comprehension accumulator may be backed by a mutable
// list or map during evaluation.
//
// The checks mirror cel-cpp's IsOptimizableListAppend and IsOptimizableMapInsert in
// eval/compiler/flat_expr_builder.cc: the comprehension must have the shape of a standard
// list-building (map/filter/transformList) or map-building (transformMap/transformMapEntry)
// macro expansion.
//
// In addition to the cel-cpp checks, the accumulator variable must be non-empty, must not be
// shadowed by either of the iteration variables, and must begin with '@'. Since '@' cannot
// appear in an identifier written in CEL source, for ASTs produced by the parser and macros this
// ensures that the accumulator is only referenced where the macro expansion placed it and cannot
// be observed or modified by user expressions within the comprehension, e.g. via a legacy
// accumulator name like `__result__` or a custom macro which uses a user-visible accumulator
// name. Hand-crafted ASTs are assumed to be trusted input.
func isMutableAccuSafe(fold ast.ComprehensionExpr) bool {
	accuVar := fold.AccuVar()
	if !strings.HasPrefix(accuVar, "@") || accuVar == fold.IterVar() || accuVar == fold.IterVar2() {
		return false
	}
	return isOptimizableListAppend(fold) || isOptimizableMapInsert(fold)
}

// isOptimizableListAppend mirrors cel-cpp's IsOptimizableListAppend.
//
// Returns whether this comprehension appears to be a standard map/filter macro implementation.
func isOptimizableListAppend(fold ast.ComprehensionExpr) bool {
	accuInit := fold.AccuInit()
	if accuInit.Kind() != ast.ListKind || accuInit.AsList().Size() != 0 {
		return false
	}
	_, callExpr, ok := unwrapStepCall(fold, false)
	if !ok {
		return false
	}
	call := callExpr.AsCall()
	args := call.Args()
	return call.FunctionName() == operators.Add &&
		len(args) == 2 &&
		isIdentNamed(args[0], fold.AccuVar()) &&
		args[1].Kind() == ast.ListKind &&
		args[1].AsList().Size() == 1
}

// isOptimizableMapInsert mirrors cel-cpp's IsOptimizableMapInsert.
//
// Returns whether this comprehension appears to be a macro implementation for map
// transformations.
func isOptimizableMapInsert(fold ast.ComprehensionExpr) bool {
	if fold.IterVar() == "" || fold.IterVar2() == "" {
		return false
	}
	if fold.AccuInit().Kind() != ast.MapKind || fold.AccuInit().AsMap().Size() != 0 {
		return false
	}
	_, callExpr, ok := unwrapStepCall(fold, false)
	if !ok {
		return false
	}
	call := callExpr.AsCall()
	args := call.Args()
	return call.FunctionName() == mapInsertFunction &&
		(len(args) == 2 || len(args) == 3) &&
		isIdentNamed(args[0], fold.AccuVar())
}

// isIdentNamed reports whether the expression is an identifier with the given name.
func isIdentNamed(e ast.Expr, name string) bool {
	return e != nil && e.Kind() == ast.IdentKind && e.AsIdent() == name
}

// planConst generates a constant valued Interpretable.
func (p *planBuilder) planConst(expr ast.Expr) (InterpretableV2, error) {
	val := expr.AsLiteral()
	if val == nil {
		return nil, fmt.Errorf("unsupported constant: %v", expr)
	}
	return NewConstValue(expr.ID(), val), nil
}

// resolveTypeName takes a qualified string constructed at parse time, applies the proto
// namespace resolution rules to it in a scan over possible matching types in the TypeProvider.
func (p *planBuilder) resolveTypeName(typeName string) (string, bool) {
	for _, qualifiedTypeName := range p.container.ResolveCandidateNames(typeName) {
		if _, found := p.provider.FindStructType(qualifiedTypeName); found {
			return qualifiedTypeName, true
		}
	}
	return "", false
}

// resolveFunction determines the call target, function name, and overload name from a given Expr
// value.
//
// The resolveFunction resolves ambiguities where a function may either be a receiver-style
// invocation or a qualified global function name.
// - The target expression may only consist of ident and select expressions.
// - The function is declared in the environment using its fully-qualified name.
// - The fully-qualified function name matches the string serialized target value.
func (p *planBuilder) resolveFunction(expr ast.Expr) (ast.Expr, string, string) {
	// Note: similar logic exists within the `checker/checker.go`. If making changes here
	// please consider the impact on checker.go and consolidate implementations or mirror code
	// as appropriate.
	call := expr.AsCall()
	var target ast.Expr = nil
	if call.IsMemberFunction() {
		target = call.Target()
	}
	fnName := call.FunctionName()

	// Checked expressions always have a reference map entry, and _should_ have the fully qualified
	// function name as the fnName value.
	oRef, hasOverload := p.refMap[expr.ID()]
	if hasOverload {
		if len(oRef.OverloadIDs) == 1 {
			return target, fnName, oRef.OverloadIDs[0]
		}
		// Note, this namespaced function name will not appear as a fully qualified name in ASTs
		// built and stored before cel-go v0.5.0; however, this functionality did not work at all
		// before the v0.5.0 release.
		return target, fnName, ""
	}

	// Parse-only expressions need to handle the same logic as is normally performed at check time,
	// but with potentially much less information. The only reliable source of information about
	// which functions are configured is the dispatcher.
	if target == nil {
		// If the user has a parse-only expression, then it should have been configured as such in
		// the interpreter dispatcher as it may have been omitted from the checker environment.
		for _, qualifiedName := range p.container.ResolveCandidateNames(fnName) {
			_, found := p.disp.FindOverload(qualifiedName)
			if found {
				return nil, qualifiedName, ""
			}
		}
		// It's possible that the overload was not found, but this situation is accounted for in
		// the planCall phase; however, the leading dot used for denoting fully-qualified
		// namespaced identifiers must be stripped, as all declarations already use fully-qualified
		// names. This stripping behavior is handled automatically by the ResolveCandidateNames
		// call.
		return target, strings.TrimPrefix(fnName, "."), ""
	}

	// Handle the situation where the function target actually indicates a qualified function name.
	qualifiedPrefix, maybeQualified := p.toQualifiedName(target)
	if maybeQualified {
		maybeQualifiedName := qualifiedPrefix + "." + fnName
		for _, qualifiedName := range p.container.ResolveCandidateNames(maybeQualifiedName) {
			_, found := p.disp.FindOverload(qualifiedName)
			if found {
				// Clear the target to ensure the proper arity is used for finding the
				// implementation.
				return nil, qualifiedName, ""
			}
		}
	}
	// In the default case, the function is exactly as it was advertised: a receiver call on with
	// an expression-based target with the given simple function name.
	return target, fnName, ""
}

// relativeAttr indicates that the attribute in this case acts as a qualifier and as such needs to
// be observed to ensure that it's evaluation value is properly recorded for state tracking.
func (p *planBuilder) relativeAttr(id int64, eval InterpretableV2, opt bool) (InterpretableAttribute, error) {
	eAttr, ok := eval.(InterpretableAttribute)
	if !ok {
		eAttr = &evalAttr{
			adapter:  p.adapter,
			attr:     p.attrFactory.RelativeAttribute(id, eval),
			optional: opt,
		}
	}
	// This looks like it should either decorate the new evalAttr node, or early return the InterpretableAttribute
	decAttr, err := p.decorate(eAttr, nil)
	if err != nil {
		return nil, err
	}
	eAttr, ok = decAttr.(InterpretableAttribute)
	if !ok {
		return nil, fmt.Errorf("invalid attribute decoration: %v(%T)", decAttr, decAttr)
	}
	return eAttr, nil
}

// toQualifiedName converts an expression AST into a qualified name if possible, with a boolean
// 'found' value that indicates if the conversion is successful.
func (p *planBuilder) toQualifiedName(operand ast.Expr) (string, bool) {
	// If the checker identified the expression as an attribute by the type-checker, then it can't
	// possibly be part of qualified name in a namespace.
	_, isAttr := p.refMap[operand.ID()]
	if isAttr {
		return "", false
	}
	// Since functions cannot be both namespaced and receiver functions, if the operand is not an
	// qualified variable name, return the (possibly) qualified name given the expressions.
	switch operand.Kind() {
	case ast.IdentKind:
		id := operand.AsIdent()
		return id, true
	case ast.SelectKind:
		sel := operand.AsSelect()
		// Test only expressions are not valid as qualified names.
		if sel.IsTestOnly() {
			return "", false
		}
		if qual, found := p.toQualifiedName(sel.Operand()); found {
			return qual + "." + sel.FieldName(), true
		}
	}
	return "", false
}

func (p *planBuilder) pushLocalVar(name string) int {
	if name == "" {
		return -1
	}
	slot := p.nextSlot
	p.nextSlot++
	if p.nextSlot > p.maxSlots {
		p.maxSlots = p.nextSlot
	}
	p.localVars = append(p.localVars, localVar{name: name, slot: slot})
	return slot
}

// popLocalVar removes the local variable declared in the slot returned by pushLocalVar, and frees
// the slot when it is the most recently allocated one.
//
// The variable is identified by slot rather than by name, since a comprehension may declare more than
// one variable with the same name, and an enclosing scope may declare a variable which it shadows.
// Local variables are pushed and popped in nested order, so the variable is always the last one.
func (p *planBuilder) popLocalVar(slot int) {
	if slot < 0 {
		return
	}
	for i, v := range slices.Backward(p.localVars) {
		if v.slot == slot {
			p.localVars = append(p.localVars[:i], p.localVars[i+1:]...)
			break
		}
	}
	if slot == p.nextSlot-1 {
		p.nextSlot--
	}
}
