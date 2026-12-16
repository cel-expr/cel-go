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

package cel

import (
	"math"
	"strings"
	"sync"
	"testing"

	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/env"
	"cel.dev/cel-go/common/overloads"
)

// TestStdLibVersionCost checks that startsWith and endsWith are priced by the shorter of the
// receiver and the argument from standard library version 1, and by the argument alone at version
// 0, whether the version is pinned in an environment created by NewEnv or NewCustomEnv, or loaded
// from a config.
func TestStdLibVersionCost(t *testing.T) {
	vars := []EnvOption{Variable("input", StringType), Variable("arg1", StringType)}
	hints := map[string]uint64{"input": 10, "arg1": 1_000_000}
	in := map[string]any{"input": "idc", "arg1": strings.Repeat("a", 500)}
	tests := []struct {
		name     string
		newEnv   func() (*Env, error)
		estimate cost.CostEstimate
		actual   uint64
	}{
		{
			name:     "latest",
			newEnv:   func() (*Env, error) { return NewEnv(vars...) },
			estimate: cost.FixedCostEstimate(3),
			actual:   3,
		},
		{
			name: "version 1",
			newEnv: func() (*Env, error) {
				return NewEnv(append(vars, StdLib(StdLibVersion(1)))...)
			},
			estimate: cost.FixedCostEstimate(3),
			actual:   3,
		},
		{
			name: "version 0",
			newEnv: func() (*Env, error) {
				return NewEnv(append(vars, StdLib(StdLibVersion(0)))...)
			},
			estimate: cost.RangedCostEstimate(3, 100002),
			actual:   52,
		},
		{
			name: "version 0 custom env",
			newEnv: func() (*Env, error) {
				return NewCustomEnv(append(vars, StdLib(StdLibVersion(0)))...)
			},
			estimate: cost.RangedCostEstimate(3, 100002),
			actual:   52,
		},
		{
			name: "version 0 extended",
			newEnv: func() (*Env, error) {
				e, err := NewEnv(vars...)
				if err != nil {
					return nil, err
				}
				return e.Extend(StdLib(StdLibVersion(0)))
			},
			estimate: cost.RangedCostEstimate(3, 100002),
			actual:   52,
		},
		{
			name: "version 0 from config",
			newEnv: func() (*Env, error) {
				conf := env.NewConfig("pinned").SetStdLib(env.NewLibrarySubset().SetVersion(0))
				return NewEnv(append(vars, FromConfig(conf))...)
			},
			estimate: cost.RangedCostEstimate(3, 100002),
			actual:   52,
		},
		{
			name: "empty version from config",
			newEnv: func() (*Env, error) {
				// As for extensions, a stdlib entry without a version is version 0.
				conf := env.NewConfig("empty").SetStdLib(env.NewLibrarySubset())
				return NewEnv(append(vars, FromConfig(conf))...)
			},
			estimate: cost.RangedCostEstimate(3, 100002),
			actual:   52,
		},
		{
			name: "version 0 at cost model version 0",
			newEnv: func() (*Env, error) {
				return NewEnv(append(vars, StdLib(StdLibVersion(0)), CostModelVersion(0))...)
			},
			estimate: cost.RangedCostEstimate(2, 100002),
			actual:   52,
		},
	}
	for _, expr := range []string{`input.startsWith(arg1)`, `input.endsWith(arg1)`} {
		for _, tst := range tests {
			tc := tst
			t.Run(expr+"/"+tc.name, func(t *testing.T) {
				e, err := tc.newEnv()
				if err != nil {
					t.Fatalf("newEnv() failed: %v", err)
				}
				ast, iss := e.Compile(expr)
				if iss.Err() != nil {
					t.Fatalf("Compile(%q) failed: %v", expr, iss.Err())
				}
				est, err := e.EstimateCost(ast, testCostEstimator{hints: hints})
				if err != nil {
					t.Fatalf("EstimateCost() failed: %v", err)
				}
				if est != tc.estimate {
					t.Errorf("EstimateCost() got %v, wanted %v", est, tc.estimate)
				}
				prg, err := e.Program(ast, CostTracking(nil))
				if err != nil {
					t.Fatalf("Program() failed: %v", err)
				}
				_, det, err := prg.Eval(in)
				if err != nil {
					t.Fatalf("Eval() failed: %v", err)
				}
				if det.ActualCost() == nil || *det.ActualCost() != tc.actual {
					t.Errorf("ActualCost() got %v, wanted %d", det.ActualCost(), tc.actual)
				}
			})
		}
	}

	// Symmetric case: when the receiver is longer than the argument, both version 0 and version 1
	// bound the cost by the shorter argument.
	longRecHints := map[string]uint64{"input": 1_000_000, "arg1": 10}
	longRecIn := map[string]any{"input": strings.Repeat("a", 500), "arg1": "idc"}
	for _, expr := range []string{`input.startsWith(arg1)`, `input.endsWith(arg1)`} {
		for _, ver := range []uint32{0, 1} {
			t.Run(expr+"/long_receiver_v"+string(rune('0'+ver)), func(t *testing.T) {
				e, err := NewEnv(append(vars, StdLib(StdLibVersion(ver)))...)
				if err != nil {
					t.Fatalf("NewEnv() failed: %v", err)
				}
				ast, iss := e.Compile(expr)
				if iss.Err() != nil {
					t.Fatalf("Compile(%q) failed: %v", expr, iss.Err())
				}
				est, err := e.EstimateCost(ast, testCostEstimator{hints: longRecHints})
				if err != nil {
					t.Fatalf("EstimateCost() failed: %v", err)
				}
				wantEst := cost.FixedCostEstimate(3)
				if est != wantEst {
					t.Errorf("EstimateCost() got %v, wanted %v", est, wantEst)
				}
				prg, err := e.Program(ast, CostTracking(nil))
				if err != nil {
					t.Fatalf("Program() failed: %v", err)
				}
				_, det, err := prg.Eval(longRecIn)
				if err != nil {
					t.Fatalf("Eval() failed: %v", err)
				}
				if det.ActualCost() == nil || *det.ActualCost() != 3 {
					t.Errorf("ActualCost() got %v, wanted 3", det.ActualCost())
				}
			})
		}
	}
}

func TestStdLibVersionCannotBeRaised(t *testing.T) {
	e, err := NewEnv(StdLib(StdLibVersion(0)))
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	if _, err := e.Extend(StdLib(StdLibVersion(1))); err == nil || !strings.Contains(err.Error(), "standard library version 0 cannot be raised to 1") {
		t.Errorf("Extend(StdLib(StdLibVersion(1))) got %v, wanted raising error to 1", err)
	}
	// Raising to latest via StdLibVersion(math.MaxUint32) or FromConfig formats the target as "latest".
	if _, err := e.Extend(StdLib(StdLibVersion(math.MaxUint32))); err == nil || !strings.Contains(err.Error(), "standard library version 0 cannot be raised to latest") {
		t.Errorf("Extend(StdLib(StdLibVersion(math.MaxUint32))) got %v, wanted raising error to latest", err)
	}
	latestConf := env.NewConfig("latest").SetStdLib(env.NewLibrarySubset().SetVersion(math.MaxUint32))
	if _, err := e.Extend(FromConfig(latestConf)); err == nil || !strings.Contains(err.Error(), "standard library version 0 cannot be raised to latest") {
		t.Errorf("Extend(FromConfig(latest)) got %v, wanted raising error to latest", err)
	}
	// An unversioned StdLib() leaves the pinned version in place.
	if _, err := e.Extend(StdLib()); err != nil {
		t.Errorf("Extend(StdLib()) failed: %v", err)
	}
	// Subsetting an already-configured standard library fails even when combined with StdLibVersion.
	subset := env.NewLibrarySubset().SetDisableMacros(true)
	if _, err := NewEnv(StdLib(StdLibSubset(subset), StdLibVersion(0))); err == nil || !strings.Contains(err.Error(), "invalid subset of stdlib") {
		t.Errorf("NewEnv(StdLib(StdLibSubset, StdLibVersion(0))) got %v, wanted invalid subset error", err)
	}
	if _, err := e.Extend(StdLib(StdLibSubset(subset), StdLibVersion(0))); err == nil || !strings.Contains(err.Error(), "invalid subset of stdlib") {
		t.Errorf("Extend(StdLib(StdLibSubset, StdLibVersion(0))) got %v, wanted invalid subset error", err)
	}
}

func TestStdLibVersionConfig(t *testing.T) {
	tests := []struct {
		name   string
		newEnv func() (*Env, error)
		want   *env.LibrarySubset
	}{
		{
			name:   "latest",
			newEnv: func() (*Env, error) { return NewEnv() },
			want:   &env.LibrarySubset{Version: "latest"},
		},
		{
			name:   "pinned",
			newEnv: func() (*Env, error) { return NewEnv(StdLib(StdLibVersion(0))) },
			want:   &env.LibrarySubset{Version: "0"},
		},
		{
			name: "pinned subset",
			newEnv: func() (*Env, error) {
				return NewCustomEnv(StdLib(
					StdLibSubset(env.NewLibrarySubset().SetDisableMacros(true)),
					StdLibVersion(0)))
			},
			want: &env.LibrarySubset{DisableMacros: true, Version: "0"},
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			e, err := tc.newEnv()
			if err != nil {
				t.Fatalf("newEnv() failed: %v", err)
			}
			conf, err := e.ToConfig(tc.name)
			if err != nil {
				t.Fatalf("ToConfig() failed: %v", err)
			}
			if conf.StdLib == nil || conf.StdLib.Version != tc.want.Version ||
				conf.StdLib.DisableMacros != tc.want.DisableMacros {
				t.Fatalf("ToConfig() got stdlib %+v, wanted %+v", conf.StdLib, tc.want)
			}
			// The exported config restores the version.
			newEnv := NewEnv
			if conf.StdLib.HasSubset() {
				newEnv = NewCustomEnv
			}
			restored, err := newEnv(FromConfig(conf))
			if err != nil {
				t.Fatalf("FromConfig() failed: %v", err)
			}
			wantVersion, err := tc.want.VersionNumber()
			if err != nil {
				t.Fatalf("VersionNumber() failed: %v", err)
			}
			lib := restored.libraries[stdLibName].(*stdLibrary)
			if lib.LibraryVersion() != wantVersion {
				t.Errorf("restored stdlib version got %d, wanted %d", lib.LibraryVersion(), wantVersion)
			}
		})
	}
}

func TestStdLibVersionConfigValidation(t *testing.T) {
	if err := env.NewLibrarySubset().SetVersion(math.MaxUint32).Validate(); err != nil {
		t.Errorf("Validate() of version 'latest' failed: %v", err)
	}
	if err := (&env.LibrarySubset{Version: "one"}).Validate(); err == nil {
		t.Error("Validate() of version 'one' succeeded, wanted error")
	}
	ext := env.NewExtension("strings", 1).SetSubset(&env.LibrarySubset{Version: "1"})
	if err := ext.Validate(); err == nil {
		t.Error("Validate() of an extension subset version succeeded, wanted error")
	}
}

func TestStdLibSubsetVersionAndCostModelPrecedence(t *testing.T) {
	t.Run("StdLibSubset honors LibrarySubset.Version on NewEnv and NewCustomEnv", func(t *testing.T) {
		e, err := NewEnv(StdLib(StdLibSubset(env.NewLibrarySubset().SetVersion(0))))
		if err != nil {
			t.Fatalf("NewEnv(StdLib(StdLibSubset(version=0))) failed: %v", err)
		}
		if got := e.libraries[stdLibName].(*stdLibrary).LibraryVersion(); got != 0 {
			t.Errorf("NewEnv stdlib version = %d, want 0", got)
		}

		ce, err := NewCustomEnv(StdLib(StdLibSubset(env.NewLibrarySubset().SetVersion(0))))
		if err != nil {
			t.Fatalf("NewCustomEnv(StdLib(StdLibSubset(version=0))) failed: %v", err)
		}
		if got := ce.libraries[stdLibName].(*stdLibrary).LibraryVersion(); got != 0 {
			t.Errorf("NewCustomEnv stdlib version = %d, want 0", got)
		}

		if _, err := NewEnv(StdLib(StdLibSubset(&env.LibrarySubset{Version: "invalid"}))); err == nil {
			t.Error("NewEnv(StdLib(StdLibSubset(invalid version))) succeeded, want error")
		}
	})

	t.Run("StdLibSubset EnvOption is safe for concurrent reuse", func(t *testing.T) {
		opt := StdLib(StdLibSubset(env.NewLibrarySubset().SetVersion(0)))
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				var (
					e   *Env
					err error
				)
				if i%2 == 0 {
					e, err = NewEnv(opt)
				} else {
					e, err = NewCustomEnv(opt)
				}
				if err != nil {
					t.Errorf("env creation with shared StdLib option failed: %v", err)
					return
				}
				if got := e.libraries[stdLibName].(*stdLibrary).LibraryVersion(); got != 0 {
					t.Errorf("stdlib version = %d, want 0", got)
				}
			}(i)
		}
		wg.Wait()
	})

	t.Run("StdLibVersion(0) does not overwrite earlier caller CostModel", func(t *testing.T) {
		customModel := cost.MemberOverload(overloads.StartsWithString,
			cost.EvalCost(cost.Const(42)),
		)
		e, err := NewEnv(
			Variable("s", StringType),
			CostModel(customModel),
			StdLib(StdLibVersion(0)),
		)
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := e.Compile(`s.startsWith('abcdef')`)
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		prg, err := e.Program(ast, CostTracking(nil))
		if err != nil {
			t.Fatalf("Program() failed: %v", err)
		}
		_, det, err := prg.Eval(map[string]any{"s": "ab"})
		if err != nil {
			t.Fatalf("Eval() failed: %v", err)
		}
		// Ident(1) + custom startsWith(42) = 43; v0 stdlib model would have charged 1 + 1 = 2.
		if got := *det.ActualCost(); got != 43 {
			t.Errorf("ActualCost() = %d, want 43 (custom CostModel preserved)", got)
		}
	})

	t.Run("singleton library keeps first-wins semantics on lower version", func(t *testing.T) {
		e, err := NewEnv(OptionalTypes(OptionalTypesVersion(1)))
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		for _, opt := range []EnvOption{OptionalTypes(OptionalTypesVersion(0)), OptionalTypes(OptionalTypesVersion(1)), OptionalTypes()} {
			ext, err := e.Extend(opt)
			if err != nil {
				t.Fatalf("Extend() failed: %v", err)
			}
			lib := ext.libraries["cel.lib.optional"].(LibraryVersioner)
			if lib.LibraryVersion() != 1 {
				t.Errorf("Extend() changed the optional library version to %d, wanted 1", lib.LibraryVersion())
			}
		}
	})
}
