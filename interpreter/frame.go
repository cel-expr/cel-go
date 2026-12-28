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

package interpreter

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"cel.dev/cel-go/common/functions"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

// evalContext contains the stateful information needed for a single evaluation.
type evalContext struct {
	// interrupt exposes a callback channel for cancellation.
	interrupt <-chan struct{}

	// interruptCheckCount is the number of times the interrupt channel has been checked.
	interruptCheckCount atomic.Uint64

	// interruptCheckFrequency is the frequency at which the interrupt channel is checked.
	interruptCheckFrequency uint

	// interrupted indicates whether the evaluation has been interrupted.
	interrupted atomic.Bool

	// state provides the context for tracking the evaluation state.
	state EvalState

	// tracer records every observation and comprehension iteration when the state was created by
	// NewTracedEvalState, and is nil otherwise.
	tracer *evalState

	// trace is the number of the record which began the comprehension iteration being evaluated,
	// or zero outside of any iteration.
	trace int

	// costs provides the context for tracking the evaluation costs.
	costs *CostTracker

	// memory provides the context for tracking peak memory during evaluation.
	memory *types.MemoryTracker

	// ctx is the context for async call implementations to use.
	ctx context.Context

	// cancel cancels the context when the evaluation is finished.
	cancel context.CancelFunc

	// asyncCalls tracks the state of async call invocations across re-evaluations.
	asyncCalls *asyncCallStateTracker

	// gate coordinates async call admission control and completion signaling.
	gate *asyncGate

	// observer for monitoring async calls.
	observer AsyncObserver
}

// ExecutionFrame provides the context for a single evaluation of an expression.
//
// The execution frame must not be stored in any fashion as its lifecycle is completely
// controlled by the CEL evaluation process.
type ExecutionFrame struct {
	// scope provides the input Activation for this frame when not backed by a map.
	scope Activation

	// functions supplies the late-bound function implementations for the evaluation, resolved
	// once from the input activation.
	functions FunctionActivation

	// vars holds map-based input variables directly on the frame to eliminate pool allocations.
	vars map[string]any

	// lazyVars caches evaluations of lazy variables (func() any / func() ref.Val) in vars.
	lazyVars map[string]any

	// ctx provides the evaluation state for this frame.
	ctx *evalContext

	// costTracker provides direct access to the active CostTracker for this evaluation pass.
	costTracker *CostTracker

	// localSlots holds fixed local variable slots (such as comprehension iterators, accumulators, and block bindings).
	localSlots []any
}

// maxPooledSlots bounds the slot capacity retained when returning an ExecutionFrame to frameStack.
const maxPooledSlots = 64

// EnsureSlots ensures that the execution frame has at least n local slots available.
func (f *ExecutionFrame) EnsureSlots(n int) []any {
	if n <= 0 || len(f.localSlots) >= n {
		return f.localSlots
	}
	if cap(f.localSlots) >= n {
		f.localSlots = f.localSlots[:n]
	} else {
		newSlots := make([]any, n)
		copy(newSlots, f.localSlots)
		f.localSlots = newSlots
	}
	return f.localSlots
}

// SetDefaultVars sets the default variables activation for the frame, composing it
// with any existing scope activation.
func (f *ExecutionFrame) SetDefaultVars(defaultVars Activation) error {
	if defaultVars == nil {
		return nil
	}
	fns, err := FindFunctionActivation(defaultVars)
	if err != nil {
		return err
	}
	if fns != nil {
		if f.functions != nil {
			return errNestedFunctionActivation
		}
		f.functions = fns
	}
	if f.scope != nil {
		f.scope = NewHierarchicalActivation(defaultVars, f.scope)
	} else {
		f.scope = defaultVars
	}
	return nil
}

// NewExecutionFrame creates a new execution frame from the pool.
func NewExecutionFrame(input any) (*ExecutionFrame, error) {
	f := frameStack.Get().(*ExecutionFrame)
	switch v := input.(type) {
	case emptyActivation:
		// empty frame, no backing scope needed
	case Activation:
		fns, err := FindFunctionActivation(v)
		if err != nil {
			frameStack.Put(f)
			return nil, err
		}
		f.scope = v
		f.functions = fns
	case map[string]any:
		f.vars = v
	default:
		frameStack.Put(f)
		return nil, fmt.Errorf("invalid input, wanted Activation or map[string]any, got: (%T)%v", input, input)
	}
	return f, nil
}

// SetContext configures cancellation checks and asynchronous calls for the execution frame.
func (f *ExecutionFrame) SetContext(ctx context.Context, interruptCheckFrequency uint) error {
	if err := f.SetInterruptContext(ctx, interruptCheckFrequency); err != nil {
		return err
	}
	f.ctx.ctx, f.ctx.cancel = context.WithCancel(ctx)
	f.ctx.asyncCalls = asyncCallStateTrackerPool.create()
	f.ctx.gate = &asyncGate{}
	return nil
}

// SetInterruptContext configures cancellation checks for synchronous evaluation.
// Use SetContext instead when the frame must support asynchronous calls.
func (f *ExecutionFrame) SetInterruptContext(ctx context.Context, interruptCheckFrequency uint) error {
	if ctx == nil {
		return errors.New("context can not be nil")
	}
	if f.ctx != nil {
		return errors.New("execution frame context already configured")
	}
	f.ctx = evalContextPool.Get().(*evalContext)
	f.ctx.interrupt = ctx.Done()
	f.ctx.interruptCheckFrequency = interruptCheckFrequency
	f.ctx.interruptCheckCount.Store(0)
	f.ctx.interrupted.Store(false)
	return nil
}

// Close releases the resources held by the execution frame and returns it to the pool.
func (f *ExecutionFrame) Close() {
	if f.ctx != nil {
		if f.ctx.cancel != nil {
			f.ctx.cancel()
			f.ctx.cancel = nil
		}
		f.ctx.ctx = nil
		f.ctx.gate = nil
		asyncCallStateTrackerPool.release(f.ctx.asyncCalls)
		f.ctx.asyncCalls = nil
		f.ctx.observer = nil
		f.ctx.interrupt = nil
		f.ctx.state = nil
		f.ctx.tracer = nil
		f.ctx.trace = 0
		f.ctx.costs = nil
		f.ctx.memory = nil
		f.ctx.interrupted.Store(false)
		f.ctx.interruptCheckCount.Store(0)
		f.ctx.interruptCheckFrequency = 0
		evalContextPool.Put(f.ctx)
	}
	f.ctx = nil
	f.costTracker = nil
	f.functions = nil
	if f.vars != nil {
		f.vars = nil
		clear(f.lazyVars)
	}
	if cap(f.localSlots) > maxPooledSlots {
		f.localSlots = nil
	} else if len(f.localSlots) > 0 {
		clear(f.localSlots)
		f.localSlots = f.localSlots[:0]
	}
	f.scope = nil
	frameStack.Put(f)
}

// ResolveName implements the Activation interface by proxying to the internal activation.
func (f *ExecutionFrame) ResolveName(name string) (any, bool) {
	if f.vars != nil {
		v, found := f.vars[name]
		if found {
			if f.lazyVars != nil {
				if resolved, found := f.lazyVars[name]; found {
					return resolved, true
				}
			}
			var lazy any
			switch obj := v.(type) {
			case func() ref.Val:
				lazy = obj()
			case func() any:
				lazy = obj()
			default:
				return obj, true
			}
			if f.lazyVars == nil {
				f.lazyVars = make(map[string]any, 4)
			}
			f.lazyVars[name] = lazy
			return lazy, true
		}
	}
	if f.scope != nil {
		if val, found := f.scope.ResolveName(name); found {
			return val, true
		}
	}
	return nil, false
}

// Parent implements the Activation interface by proxying to the underlying scope.
func (f *ExecutionFrame) Parent() Activation {
	if f.scope != nil {
		return f.scope.Parent()
	}
	return nil
}

// ResolveFunction implements the FunctionActivation interface using the bindings resolved when
// the evaluation began, so the cost of a lookup does not depend on the number of enclosing scopes.
func (f *ExecutionFrame) ResolveFunction(name string) (functions.LateBoundOp, bool) {
	if f.functions == nil {
		return nil, false
	}
	return f.functions.ResolveFunction(name)
}

func (f *ExecutionFrame) findPartialActivation() (PartialActivation, bool) {
	if f.scope != nil {
		if pa, ok := AsPartialActivation(f.scope); ok {
			return pa, true
		}
	}
	return nil, false
}

// AsPartialActivation implements the PartialActivation interface, returning the ExecutionFrame
// itself when an underlying scope is partial so frame slots remain accessible.
func (f *ExecutionFrame) AsPartialActivation() (PartialActivation, bool) {
	if _, ok := f.findPartialActivation(); ok {
		return f, true
	}
	return nil, false
}

// UnknownAttributePatterns implements the PartialActivation interface returning the unknown patterns
// if they were provided to the input activation, or an empty set if the frame is not partial.
func (f *ExecutionFrame) UnknownAttributePatterns() []*AttributePattern {
	if pa, ok := f.findPartialActivation(); ok {
		return pa.UnknownAttributePatterns()
	}
	return []*AttributePattern{}
}

// Unwrap returns the local activation scope if present.
func (f *ExecutionFrame) Unwrap() Activation {
	return f.scope
}

// CheckInterrupt returns whether the evaluation has been interrupted.
func (f *ExecutionFrame) CheckInterrupt() bool {
	if f.ctx == nil {
		return false
	}
	if f.ctx.interrupted.Load() {
		return true
	}
	count := f.ctx.interruptCheckCount.Add(1)
	if f.ctx.interruptCheckFrequency > 0 && count%uint64(f.ctx.interruptCheckFrequency) == 0 {
		select {
		case <-f.ctx.interrupt:
			f.ctx.interrupted.Store(true)
			return true
		default:
			return false
		}
	}
	return false
}

// CostTracker returns the active CostTracker for this evaluation pass, or nil.
func (f *ExecutionFrame) CostTracker() *CostTracker {
	if f == nil {
		return nil
	}
	return f.costTracker
}

// SetCostTracker sets the active CostTracker for this evaluation pass.
func (f *ExecutionFrame) SetCostTracker(tracker *CostTracker) {
	if f.ctx == nil {
		f.ctx = evalContextPool.Get().(*evalContext)
	}
	f.ctx.costs = tracker
	f.costTracker = tracker
}

// ComputeResult tracks and computes the result of the given asynchronous function.
//
// The first invocation for a given (node id, args) tuple registers the call state and returns an
// Unknown which references the call's unique callID. Subsequent invocations return the cached
// result once the call has completed. Launching background execution is deferred to post-execution
// dispatch via DispatchPendingAsyncCalls.
func (f *ExecutionFrame) ComputeResult(id int64, function, overload string, impl functions.AsyncOp, argVals []ref.Val) ref.Val {
	res, _ := f.computeAsyncResult(id, function, overload, impl, argVals)
	return res
}

// computeAsyncResult implements ComputeResult, also returning the state of the tracked call, or
// nil when the frame does not support asynchronous calls.
func (f *ExecutionFrame) computeAsyncResult(id int64, function, overload string, impl functions.AsyncOp, argVals []ref.Val) (ref.Val, *asyncCallState) {
	if f.ctx == nil || f.ctx.asyncCalls == nil {
		return types.NewErrWithNodeID(id, "asynchronous function calls require concurrent evaluation and cannot be resolved by a synchronous Eval"), nil
	}
	t := f.ctx.asyncCalls
	acs := t.getOrCreate(id, function, overload, argVals, impl, f.ctx.gate)
	if res := acs.ResultOrUnknown(); res != nil {
		return res, acs
	}
	return types.NewUnknown(acs.callID, nil), acs
}

// DispatchPendingAsyncCalls launches pending asynchronous calls for the specified required call IDs.
func (f *ExecutionFrame) DispatchPendingAsyncCalls(callIDs []int64) {
	if f.ctx == nil || f.ctx.asyncCalls == nil {
		return
	}
	t := f.ctx.asyncCalls
	for _, callID := range callIDs {
		if acs := t.getByID(callID); acs != nil {
			t.launch(f.ctx.ctx, acs, f.ctx.observer)
		}
	}
}

// ActiveAsyncCalls returns the number of async function calls that have been launched
// but whose completions have not yet been drained.
func (f *ExecutionFrame) ActiveAsyncCalls() int {
	if f.ctx == nil || f.ctx.gate == nil {
		return 0
	}
	return f.ctx.gate.ActiveCalls()
}

// AsyncCall returns the state of an async call by its callID, or nil if not found.
func (f *ExecutionFrame) AsyncCall(callID int64) AsyncCall {
	if f.ctx == nil || f.ctx.asyncCalls == nil {
		return nil
	}
	acs := f.ctx.asyncCalls.getByID(callID)
	if acs == nil {
		return nil
	}
	return acs
}

var errAsyncContextRequired = errors.New("asynchronous evaluation options require SetContext")

// SetCompletions configures a channel to receive callIDs when asynchronous evaluations finish.
func (f *ExecutionFrame) SetCompletions(ch chan<- int64) error {
	if f.ctx == nil || f.ctx.gate == nil {
		return errAsyncContextRequired
	}
	f.ctx.gate.completions = ch
	return nil
}

// SetAsyncObserver sets the observer for monitoring asynchronous function calls.
func (f *ExecutionFrame) SetAsyncObserver(observer AsyncObserver) error {
	if f.ctx == nil || f.ctx.gate == nil {
		return errAsyncContextRequired
	}
	f.ctx.observer = observer
	return nil
}

// SetAsyncMaxConcurrency sets the maximum concurrency for asynchronous function calls.
//
// A non-positive value indicates that concurrency is unbounded.
func (f *ExecutionFrame) SetAsyncMaxConcurrency(n int) error {
	if f.ctx == nil || f.ctx.gate == nil {
		return errAsyncContextRequired
	}
	if n > 0 {
		f.ctx.gate.semaphore = make(chan struct{}, n)
	} else {
		f.ctx.gate.semaphore = nil
	}
	return nil
}

// frameStack provides a synchronized pool of ExecutionFrames.
var frameStack = &sync.Pool{
	New: func() any {
		return &ExecutionFrame{}
	},
}

// evalContextPool provides a synchronized pool of evalContexts.
var evalContextPool = &sync.Pool{
	New: func() any {
		return &evalContext{}
	},
}
