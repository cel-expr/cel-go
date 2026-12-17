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
	"testing"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

type argBufTestCall struct{}

func (argBufTestCall) Function() string   { return "f" }
func (argBufTestCall) OverloadID() string { return "f_overload" }

// argBufTestEstimator records the arguments it is asked to price.
type argBufTestEstimator struct {
	args []ref.Val
}

func (e *argBufTestEstimator) CallCost(_, _ string, args []ref.Val, _ ref.Val) *uint64 {
	e.args = append(e.args[:0], args...)
	return nil
}

// TestTrackerArgBufReset checks that EvalUnary, EvalBinary, and EvalTernary pass exactly their
// arguments to the estimator and reset the argument buffer afterwards (including when a cost
// limit is exceeded), so that the tracker does not retain argument values.
func TestTrackerArgBufReset(t *testing.T) {
	call := argBufTestCall{}
	a0, a1, a2, res := types.Int(1), types.Int(2), types.Int(3), types.True
	evalCases := []struct {
		name string
		eval func(*Tracker)
		want []ref.Val
	}{
		{"EvalUnary", func(tr *Tracker) { tr.EvalUnary(nil, 1, call, a0, res) }, []ref.Val{a0}},
		{"EvalBinary", func(tr *Tracker) { tr.EvalBinary(nil, 1, call, a0, a1, res) }, []ref.Val{a0, a1}},
		{"EvalTernary", func(tr *Tracker) { tr.EvalTernary(nil, 1, call, a0, a1, a2, res) }, []ref.Val{a0, a1, a2}},
	}

	est := &argBufTestEstimator{}
	tr, err := NewTracker(est)
	if err != nil {
		t.Fatalf("NewTracker() failed: %v", err)
	}
	for _, tc := range evalCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.eval(tr)
			if len(est.args) != len(tc.want) {
				t.Fatalf("estimator got %d args, want %d", len(est.args), len(tc.want))
			}
			for i, want := range tc.want {
				if est.args[i] != want {
					t.Errorf("estimator arg %d got %v, want %v", i, est.args[i], want)
				}
			}
			if tr.argBuf != [3]ref.Val{} {
				t.Errorf("argBuf after %s got %v, want it reset", tc.name, tr.argBuf)
			}
		})
	}

	for _, tc := range evalCases {
		t.Run(tc.name+"/limit_exceeded", func(t *testing.T) {
			limEst := &argBufTestEstimator{}
			limTr, err := NewTracker(limEst, TrackerLimit(0))
			if err != nil {
				t.Fatalf("NewTracker(TrackerLimit(0)) failed: %v", err)
			}
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				tc.eval(limTr)
			}()
			if _, ok := recovered.(LimitExceededError); !ok {
				t.Fatalf("panic after %s got %T (%v), want LimitExceededError", tc.name, recovered, recovered)
			}
			if limTr.argBuf != [3]ref.Val{} {
				t.Errorf("argBuf after limit-exceeded %s got %v, want it reset", tc.name, limTr.argBuf)
			}
		})
		t.Run(tc.name+"/limit_exceeded_handler", func(t *testing.T) {
			const customPanic = "custom limit handler panic"
			limEst := &argBufTestEstimator{}
			limTr, err := NewTracker(limEst, TrackerLimit(0), TrackerLimitExceededHandler(func() {
				panic(customPanic)
			}))
			if err != nil {
				t.Fatalf("NewTracker(TrackerLimit(0), TrackerLimitExceededHandler) failed: %v", err)
			}
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				tc.eval(limTr)
			}()
			if recovered != customPanic {
				t.Fatalf("panic after %s got %v, want %q", tc.name, recovered, customPanic)
			}
			if limTr.argBuf != [3]ref.Val{} {
				t.Errorf("argBuf after handler-panic %s got %v, want it reset", tc.name, limTr.argBuf)
			}
		})
	}
}
