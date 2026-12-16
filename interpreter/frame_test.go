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
	"strings"
	"testing"

	"cel.dev/cel-go/common/functions"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

func TestFrameCheckInterrupt(t *testing.T) {
	tests := []struct {
		name     string
		setupCtx func(ctx context.Context, f *ExecutionFrame) (context.CancelFunc, func(int))
		checks   []bool
	}{
		{
			name:   "nil context",
			checks: []bool{false, false},
		},
		{
			name: "zero frequency not canceled",
			setupCtx: func(ctx context.Context, f *ExecutionFrame) (context.CancelFunc, func(int)) {
				f.SetContext(ctx, 0)
				return nil, nil
			},
			checks: []bool{false, false},
		},
		{
			name: "frequency one not canceled",
			setupCtx: func(ctx context.Context, f *ExecutionFrame) (context.CancelFunc, func(int)) {
				f.SetContext(ctx, 1)
				return nil, nil
			},
			checks: []bool{false, false},
		},
		{
			name: "frequency one canceled dynamically",
			setupCtx: func(ctx context.Context, f *ExecutionFrame) (context.CancelFunc, func(int)) {
				c, cancel := context.WithCancel(ctx)
				f.SetContext(c, 1)
				return nil, func(step int) {
					if step == 1 {
						cancel()
					}
				}
			},
			checks: []bool{false, true, true},
		},
		{
			name: "frequency two not canceled",
			setupCtx: func(ctx context.Context, f *ExecutionFrame) (context.CancelFunc, func(int)) {
				f.SetContext(ctx, 2)
				return nil, nil
			},
			checks: []bool{false, false, false},
		},
		{
			name: "frequency two canceled dynamically",
			setupCtx: func(ctx context.Context, f *ExecutionFrame) (context.CancelFunc, func(int)) {
				c, cancel := context.WithCancel(ctx)
				f.SetContext(c, 2)
				return nil, func(step int) {
					if step == 1 {
						cancel()
					}
				}
			},
			checks: []bool{false, true, true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			frame := mustNewExecutionFrame(t, EmptyActivation())
			defer frame.Close()

			var cleanup context.CancelFunc
			var stepHook func(int)
			if tc.setupCtx != nil {
				cleanup, stepHook = tc.setupCtx(context.Background(), frame)
			}
			if cleanup != nil {
				defer cleanup()
			}

			for i, want := range tc.checks {
				if stepHook != nil {
					stepHook(i)
				}
				got := frame.CheckInterrupt()
				if got != want {
					t.Errorf("CheckInterrupt() call %d got %t, want %t", i+1, got, want)
				}
			}
		})
	}
}

func TestFrameResolveName(t *testing.T) {
	baseAct, err := NewActivation(map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("NewActivation(x) failed: %v", err)
	}
	childAct, err := NewActivation(map[string]any{"y": 2})
	if err != nil {
		t.Fatalf("NewActivation(y) failed: %v", err)
	}
	hierAct := NewHierarchicalActivation(baseAct, childAct)

	tests := []struct {
		name      string
		setup     func() *ExecutionFrame
		varName   string
		wantVal   any
		wantFound bool
	}{
		{
			name: "resolve in base activation",
			setup: func() *ExecutionFrame {
				return mustNewExecutionFrame(t, baseAct)
			},
			varName:   "x",
			wantVal:   1,
			wantFound: true,
		},
		{
			name: "missing in base activation",
			setup: func() *ExecutionFrame {
				return mustNewExecutionFrame(t, baseAct)
			},
			varName:   "y",
			wantVal:   nil,
			wantFound: false,
		},
		{
			name: "resolve in child activation",
			setup: func() *ExecutionFrame {
				return mustNewExecutionFrame(t, hierAct)
			},
			varName:   "y",
			wantVal:   2,
			wantFound: true,
		},
		{
			name: "resolve in parent activation from child",
			setup: func() *ExecutionFrame {
				return mustNewExecutionFrame(t, hierAct)
			},
			varName:   "x",
			wantVal:   1,
			wantFound: true,
		},
		{
			name: "missing in hierarchical activation",
			setup: func() *ExecutionFrame {
				return mustNewExecutionFrame(t, hierAct)
			},
			varName:   "z",
			wantVal:   nil,
			wantFound: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			frame := tc.setup()
			defer frame.Close()

			gotVal, gotFound := frame.ResolveName(tc.varName)
			if gotFound != tc.wantFound || gotVal != tc.wantVal {
				t.Errorf("ResolveName(%q) got (%v, %t), want (%v, %t)", tc.varName, gotVal, gotFound, tc.wantVal, tc.wantFound)
			}
		})
	}
}

func TestFrameParent(t *testing.T) {
	baseAct, err := NewActivation(map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("NewActivation(x) failed: %v", err)
	}
	childAct, err := NewActivation(map[string]any{"y": 2})
	if err != nil {
		t.Fatalf("NewActivation(y) failed: %v", err)
	}

	tests := []struct {
		name  string
		setup func() (*ExecutionFrame, func())
		want  Activation
	}{
		{
			name: "base frame has no parent activation",
			setup: func() (*ExecutionFrame, func()) {
				f := mustNewExecutionFrame(t, baseAct)
				return f, func() { f.Close() }
			},
			want: nil,
		},
		{
			name: "hierarchical scope frame returns parent activation",
			setup: func() (*ExecutionFrame, func()) {
				f := mustNewExecutionFrame(t, NewHierarchicalActivation(baseAct, childAct))
				return f, func() { f.Close() }
			},
			want: baseAct,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			frame, cleanup := tc.setup()
			defer cleanup()

			if got := frame.Parent(); got != tc.want {
				t.Errorf("Parent() got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFrameUnwrap(t *testing.T) {
	baseAct, err := NewActivation(map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("NewActivation(x) failed: %v", err)
	}
	frame := mustNewExecutionFrame(t, baseAct)
	defer frame.Close()

	if got := frame.Unwrap(); got != baseAct {
		t.Errorf("Unwrap() got %v, want %v", got, baseAct)
	}
}

func TestFrameAsPartialActivation(t *testing.T) {
	baseAct, err := NewActivation(map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("NewActivation(x) failed: %v", err)
	}
	partAct, err := NewPartialActivation(map[string]any{"y": 2})
	if err != nil {
		t.Fatalf("NewPartialActivation(y) failed: %v", err)
	}

	tests := []struct {
		name      string
		setup     func() *ExecutionFrame
		wantFound bool
	}{
		{
			name: "non-partial activation returns false",
			setup: func() *ExecutionFrame {
				return mustNewExecutionFrame(t, baseAct)
			},
			wantFound: false,
		},
		{
			name: "partial activation returns true",
			setup: func() *ExecutionFrame {
				return mustNewExecutionFrame(t, partAct)
			},
			wantFound: true,
		},
		{
			name: "hierarchical activation wrapping partial activation returns true",
			setup: func() *ExecutionFrame {
				return mustNewExecutionFrame(t, NewHierarchicalActivation(partAct, baseAct))
			},
			wantFound: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			frame := tc.setup()
			defer frame.Close()

			gotAct, gotFound := frame.AsPartialActivation()
			if gotFound != tc.wantFound {
				t.Errorf("AsPartialActivation() got found=%t, want found=%t", gotFound, tc.wantFound)
			}
			if tc.wantFound && gotAct == nil {
				t.Errorf("AsPartialActivation() returned nil for found partial activation")
			}
		})
	}
}

func TestFrameClose(t *testing.T) {
	frame := mustNewExecutionFrame(t, EmptyActivation())
	ctx := context.Background()
	frame.SetContext(ctx, 1)

	frameCtx := frame.ctx.ctx

	select {
	case <-frameCtx.Done():
		t.Fatal("context canceled before Close()")
	default:
	}

	frame.Close()

	select {
	case <-frameCtx.Done():
	default:
		t.Error("context not canceled after Close()")
	}
}

func TestFrameDoubleClose(t *testing.T) {
	frame := mustNewExecutionFrame(t, EmptyActivation())
	ctx := context.Background()
	frame.SetContext(ctx, 1)

	// Close the frame the first time.
	frame.Close()

	// Closing it again should be a no-op and not panic.
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("double Close() panicked: %v", r)
		}
	}()
	frame.Close()
}

func TestFrameLifecycleAndPooling(t *testing.T) {
	vars := map[string]any{"a": 1, "b": 2}
	frame := mustNewExecutionFrame(t, vars)
	val, found := frame.ResolveName("a")
	if !found || val != 1 {
		t.Errorf("ResolveName('a') got %v, %t; want 1, true", val, found)
	}

	// Wrap in a hierarchical activation (e.g. simulating defaultVars setup in program.go)
	parentAct, err := NewActivation(map[string]any{"c": 3})
	if err != nil {
		t.Fatalf("NewActivation failed: %v", err)
	}
	if err := frame.SetDefaultVars(parentAct); err != nil {
		t.Fatalf("SetDefaultVars failed: %v", err)
	}

	val, found = frame.ResolveName("c")
	if !found || val != 3 {
		t.Errorf("ResolveName('c') got %v, %t; want 3, true", val, found)
	}

	val, found = frame.ResolveName("a")
	if !found || val != 1 {
		t.Errorf("ResolveName('a') got %v, %t; want 1, true", val, found)
	}

	// Close the frame. This should release the pooled evalActivation under the hierarchical activation.
	frame.Close()

	// Verify that we can obtain a clean frame from the pool.
	newFrame := mustNewExecutionFrame(t, map[string]any{"x": 10})
	defer newFrame.Close()
	val, found = newFrame.ResolveName("x")
	if !found || val != 10 {
		t.Errorf("ResolveName('x') got %v, %t; want 10, true", val, found)
	}
	val, found = newFrame.ResolveName("a")
	if found {
		t.Errorf("ResolveName('a') found on fresh frame: %v", val)
	}
}

func TestFrameRejectsNilContext(t *testing.T) {
	tests := []struct {
		name string
		set  func(*ExecutionFrame, context.Context, uint) error
	}{
		{"SetInterruptContext", (*ExecutionFrame).SetInterruptContext},
		{"SetContext", (*ExecutionFrame).SetContext},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := mustNewExecutionFrame(t, EmptyActivation())
			defer f.Close()
			if err := test.set(f, nil, 1); err == nil {
				t.Fatal("expected an error for a nil context")
			}
			if err := test.set(f, t.Context(), 1); err != nil {
				t.Fatalf("retry with a valid context failed: %v", err)
			}
		})
	}
}

func TestFrameSetInterruptContext(t *testing.T) {
	f := mustNewExecutionFrame(t, EmptyActivation())
	defer f.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := f.SetInterruptContext(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if f.ctx.cancel != nil || f.ctx.asyncCalls != nil || f.ctx.gate != nil {
		t.Fatal("SetInterruptContext initialized asynchronous call state")
	}
	if f.SetInterruptContext(ctx, 1) == nil {
		t.Error("SetInterruptContext succeeded twice")
	}
	if f.SetContext(ctx, 1) == nil {
		t.Error("SetContext succeeded after SetInterruptContext")
	}
	if f.SetCompletions(nil) == nil {
		t.Error("SetCompletions succeeded without SetContext")
	}
	if f.SetAsyncObserver(nil) == nil {
		t.Error("SetAsyncObserver succeeded without SetContext")
	}
	if f.SetAsyncMaxConcurrency(1) == nil {
		t.Error("SetAsyncMaxConcurrency succeeded without SetContext")
	}
	const wantErr = "asynchronous function calls require concurrent evaluation"
	got := f.ComputeResult(1, "fn", "fn_overload", asyncReturning(types.Int(1), nil), nil)
	if err, ok := got.(types.Error); !ok || !strings.Contains(err.Error(), wantErr) {
		t.Errorf("ComputeResult() got %v, want error containing %q", got, wantErr)
	}
	cancel()
	for i, want := range []bool{false, true, true} {
		if got := f.CheckInterrupt(); got != want {
			t.Errorf("CheckInterrupt() call %d got %t, want %t", i+1, got, want)
		}
	}
}

func TestFrameSetContext(t *testing.T) {
	ctx := context.Background()
	f := mustNewExecutionFrame(t, EmptyActivation())
	defer f.Close()

	if err := f.SetContext(ctx, 1); err != nil {
		t.Errorf("SetContext failed: %v", err)
	}
}

func TestFrameSetContextTwiceError(t *testing.T) {
	ctx := context.Background()
	f := mustNewExecutionFrame(t, EmptyActivation())
	defer f.Close()

	if err := f.SetContext(ctx, 1); err != nil {
		t.Fatalf("SetContext failed first time: %v", err)
	}

	if err := f.SetContext(ctx, 1); err == nil {
		t.Error("expected SetContext to return an error when called twice, got nil")
	}
}

func TestNewExecutionFrameInvalidInput(t *testing.T) {
	f, err := NewExecutionFrame(123)
	if err == nil {
		f.Close()
		t.Error("NewExecutionFrame with int input did not return error")
	}
}

func TestNewExecutionFrameGlobals(t *testing.T) {
	tests := []struct {
		name     string
		input    any
		globals  Activation
		wantVar  ref.Val
		wantFunc string
	}{
		{
			name:    "globals only",
			input:   map[string]any{},
			globals: mustActivation(t, map[string]any{"x": types.Int(1)}),
			wantVar: types.Int(1),
		},
		{
			name:    "input shadows globals",
			input:   map[string]any{"x": types.Int(2)},
			globals: mustActivation(t, map[string]any{"x": types.Int(1)}),
			wantVar: types.Int(2),
		},
		{
			name:    "globals visible to an activation input",
			input:   mustActivation(t, map[string]any{"y": types.Int(3)}),
			globals: mustActivation(t, map[string]any{"x": types.Int(1)}),
			wantVar: types.Int(1),
		},
		{
			name:     "functions supplied by globals",
			input:    map[string]any{"x": types.Int(1)},
			globals:  mustFunctionVars(t, map[string]any{}, map[string]functions.LateBoundOp{"f": funcOf("global")}),
			wantVar:  types.Int(1),
			wantFunc: "global",
		},
		{
			name:     "functions supplied by the input",
			input:    mustFunctionVars(t, map[string]any{"x": types.Int(1)}, map[string]functions.LateBoundOp{"f": funcOf("input")}),
			globals:  mustActivation(t, map[string]any{}),
			wantVar:  types.Int(1),
			wantFunc: "input",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := NewExecutionFrame(tc.input)
			if err != nil {
				t.Fatalf("NewExecutionFrame() failed: %v", err)
			}
			defer f.Close()
			if err := f.SetDefaultVars(tc.globals); err != nil {
				t.Fatalf("SetDefaultVars() failed: %v", err)
			}

			got, found := f.ResolveName("x")
			if !found {
				t.Fatal("ResolveName('x') returned not found")
			}
			if got != tc.wantVar {
				t.Errorf("ResolveName('x') got %v, want %v", got, tc.wantVar)
			}
			fn, found := f.ResolveFunction("f")
			if found != (tc.wantFunc != "") {
				t.Fatalf("ResolveFunction('f') found = %t, want %t", found, tc.wantFunc != "")
			}
			if found {
				if out := fn("f"); out != types.String(tc.wantFunc) {
					t.Errorf("ResolveFunction('f') resolved to %v, want %v", out, tc.wantFunc)
				}
			}
		})
	}
}

// TestNewExecutionFrameGlobalsFunctionConflict ensures the single-source rule for late-bound
// functions is enforced when the globals and the input are composed by the frame itself, rather
// than only when the caller nests the activations.
func TestNewExecutionFrameGlobalsFunctionConflict(t *testing.T) {
	globals := mustFunctionVars(t, map[string]any{}, map[string]functions.LateBoundOp{"f": funcOf("global")})
	input := mustFunctionVars(t, map[string]any{}, map[string]functions.LateBoundOp{"f": funcOf("input")})

	f, err := NewExecutionFrame(input)
	if err != nil {
		t.Fatalf("NewExecutionFrame() failed: %v", err)
	}
	defer f.Close()
	if err := f.SetDefaultVars(globals); err == nil {
		t.Fatal("SetDefaultVars() with function bindings on both layers succeeded, wanted an error")
	}
}

// TestNewExecutionFrameGlobalsPreservesMapInput guards the reason globals are composed inside the
// constructor: a map input keeps using the frame's activation, which caches lazily resolved values
// separately rather than writing them back into the caller's map.
func TestNewExecutionFrameGlobalsPreservesMapInput(t *testing.T) {
	calls := 0
	input := map[string]any{
		"x": func() ref.Val {
			calls++
			return types.Int(42)
		},
	}
	f, err := NewExecutionFrame(input)
	if err != nil {
		t.Fatalf("NewExecutionFrame() failed: %v", err)
	}
	defer f.Close()
	if err := f.SetDefaultVars(mustActivation(t, map[string]any{"y": types.Int(1)})); err != nil {
		t.Fatalf("SetDefaultVars() failed: %v", err)
	}

	for range 2 {
		got, found := f.ResolveName("x")
		if !found || got != types.Int(42) {
			t.Fatalf("ResolveName('x') got (%v, %t), want (42, true)", got, found)
		}
	}
	if calls != 1 {
		t.Errorf("lazy binding evaluated %d times, want 1", calls)
	}
	if _, isFunc := input["x"].(func() ref.Val); !isFunc {
		t.Errorf("lazy binding was overwritten in the caller's map with %v", input["x"])
	}
}

func TestLazyVariableResolution(t *testing.T) {
	lazyRefValCalled := 0
	lazyAnyCalled := 0

	vars := map[string]any{
		"lazy_ref": func() ref.Val {
			lazyRefValCalled++
			return types.IntOne
		},
		"lazy_any": func() any {
			lazyAnyCalled++
			return 2
		},
		"normal": 3,
	}

	frame := mustNewExecutionFrame(t, vars)
	defer frame.Close()

	tests := []struct {
		name        string
		lookupName  string
		wantFound   bool
		wantVal     any
		wantRefCall int
		wantAnyCall int
	}{
		{
			name:       "missing variable",
			lookupName: "missing",
			wantFound:  false,
		},
		{
			name:       "normal variable",
			lookupName: "normal",
			wantFound:  true,
			wantVal:    3,
		},
		{
			name:        "lazy ref.Val first call",
			lookupName:  "lazy_ref",
			wantFound:   true,
			wantVal:     types.IntOne,
			wantRefCall: 1,
		},
		{
			name:        "lazy ref.Val second call cached",
			lookupName:  "lazy_ref",
			wantFound:   true,
			wantVal:     types.IntOne,
			wantRefCall: 1,
		},
		{
			name:        "lazy any first call",
			lookupName:  "lazy_any",
			wantFound:   true,
			wantVal:     2,
			wantRefCall: 1,
			wantAnyCall: 1,
		},
		{
			name:        "lazy any second call cached",
			lookupName:  "lazy_any",
			wantFound:   true,
			wantVal:     2,
			wantRefCall: 1,
			wantAnyCall: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			val, found := frame.ResolveName(tc.lookupName)
			if found != tc.wantFound {
				t.Fatalf("ResolveName(%q) found = %t, want = %t", tc.lookupName, found, tc.wantFound)
			}
			if found {
				if val != tc.wantVal {
					t.Errorf("ResolveName(%q) value = %v, want = %v", tc.lookupName, val, tc.wantVal)
				}
			}
			if lazyRefValCalled != tc.wantRefCall {
				t.Errorf("lazyRefValCalled = %d, want = %d", lazyRefValCalled, tc.wantRefCall)
			}
			if lazyAnyCalled != tc.wantAnyCall {
				t.Errorf("lazyAnyCalled = %d, want = %d", lazyAnyCalled, tc.wantAnyCall)
			}
		})
	}
}

func TestNewExecutionFrameDoesNotLeakScopeOnError(t *testing.T) {
	fnMap := map[string]functions.LateBoundOp{
		"f": func(overloadID string, args ...ref.Val) ref.Val { return types.True },
	}
	fa1, err := NewFunctionActivation(map[string]any{"secret": "leaked"}, fnMap)
	if err != nil {
		t.Fatalf("NewFunctionActivation(1) failed: %v", err)
	}
	fa2, err := NewFunctionActivation(map[string]any{"other": "val"}, fnMap)
	if err != nil {
		t.Fatalf("NewFunctionActivation(2) failed: %v", err)
	}
	nested := NewHierarchicalActivation(fa1, fa2)

	for range 10 {
		if _, err := NewExecutionFrame(nested); err == nil {
			t.Fatalf("NewExecutionFrame(nested) succeeded, want error")
		}
		emptyFrame := mustNewExecutionFrame(t, EmptyActivation())
		if val, found := emptyFrame.ResolveName("secret"); found {
			emptyFrame.Close()
			t.Fatalf("EmptyActivation frame leaked variable 'secret' = %v", val)
		}
		emptyFrame.Close()

		if _, err := NewExecutionFrame(nested); err == nil {
			t.Fatalf("NewExecutionFrame(nested) succeeded, want error")
		}
		mapFrame := mustNewExecutionFrame(t, map[string]any{"ok": 1})
		if val, found := mapFrame.ResolveName("secret"); found {
			mapFrame.Close()
			t.Fatalf("mapActivation frame leaked variable 'secret' = %v", val)
		}
		mapFrame.Close()
	}
}

func mustNewExecutionFrame(t testing.TB, input any) *ExecutionFrame {
	t.Helper()
	f, err := NewExecutionFrame(input)
	if err != nil {
		t.Fatalf("NewExecutionFrame() failed: %v", err)
	}
	return f
}
