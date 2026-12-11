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

package interpreter_test

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/interpreter"
)

// TestPartialEvalUnknownIndexTrail covers unknown index keys. When a qualifier
// is itself unknown, the attribute trail ends at the known prefix before it,
// and the qualifier's own unknowns are reported alongside it.
func TestPartialEvalUnknownIndexTrail(t *testing.T) {
	tests := []struct {
		name string
		expr string
		in   map[string]any
		// patterns are unknown attribute patterns; [*] denotes a wildcard qualifier.
		patterns []string
		// wantUnknown is the sorted string form of the expected attribute trails.
		wantUnknown []string
		wantVal     any
	}{
		{
			name:        "unknown index, no pattern on indexed var",
			expr:        `a[b]`,
			in:          map[string]any{"a": []int64{1, 2}},
			patterns:    []string{"b"},
			wantUnknown: []string{"b"},
		},
		{
			name:        "unknown index overlaps constant pattern",
			expr:        `a[b]`,
			in:          map[string]any{"a": []int64{1, 2}},
			patterns:    []string{"a[0]", "b"},
			wantUnknown: []string{"a", "b"},
		},
		{
			name:        "unknown index overlaps constant pattern, indexed var absent",
			expr:        `a[b]`,
			in:          map[string]any{},
			patterns:    []string{"a[0]", "b"},
			wantUnknown: []string{"a", "b"},
		},
		{
			name:        "unknown index overlaps deeper pattern",
			expr:        `a[b].c`,
			in:          map[string]any{},
			patterns:    []string{"a[0].c", "b"},
			wantUnknown: []string{"a", "b"},
		},
		{
			name:        "index var partially unknown",
			expr:        `a[b]`,
			in:          map[string]any{},
			patterns:    []string{"a[0]", "b.c"},
			wantUnknown: []string{"a", "b"},
		},
		{
			name:        "known index, deeper pattern",
			expr:        `a[b]`,
			in:          map[string]any{"a": []int64{1, 2}, "b": 0},
			patterns:    []string{"a[0].c"},
			wantUnknown: []string{"a[0]"},
		},
		{
			name:        "known index, matching pattern",
			expr:        `a[b].c`,
			in:          map[string]any{"a": []int64{1, 2}, "b": 0},
			patterns:    []string{"a[0].c"},
			wantUnknown: []string{"a[0].c"},
		},
		{
			name:    "known index, no patterns",
			expr:    `a[b]`,
			in:      map[string]any{"a": []int64{1, 2}, "b": 0},
			wantVal: int64(1),
		},
		{
			name:        "unknown call result, no pattern on indexed var",
			expr:        `a[b.call()]`,
			in:          map[string]any{"a": []int64{1, 2}, "b": 1},
			wantUnknown: []string{"call()"},
		},
		{
			name:        "unknown call result overlaps constant pattern",
			expr:        `a[b.call()]`,
			in:          map[string]any{"b": 1},
			patterns:    []string{"a[0]"},
			wantUnknown: []string{"a", "call()"},
		},
		{
			name:        "unknown call result overlaps wildcard pattern",
			expr:        `a[b.call()]`,
			in:          map[string]any{"b": 1},
			patterns:    []string{"a[*]"},
			wantUnknown: []string{"a", "call()"},
		},
		{
			name:        "unknown call receiver overlaps constant pattern",
			expr:        `a[b.call()]`,
			in:          map[string]any{},
			patterns:    []string{"a[0]", "b"},
			wantUnknown: []string{"a", "b"},
		},
		{
			name:        "unknown call receiver covered by indexed var",
			expr:        `a[a[0].ident()]`,
			in:          map[string]any{},
			patterns:    []string{"a[0][*]"},
			wantUnknown: []string{"a"},
		},
		{
			name:        "unknown index with multiple trails",
			expr:        `a[a[0].c + b["c d"]]`,
			in:          map[string]any{},
			patterns:    []string{"a[0]", `b["c d"]`},
			wantUnknown: []string{"a", `b["c d"]`},
		},
		{
			name:        "known call result, constant pattern",
			expr:        `a[b.ident()]`,
			in:          map[string]any{"b": 1},
			patterns:    []string{"a[1]"},
			wantUnknown: []string{"a[1]"},
		},
		{
			name:     "known call result, no overlap",
			expr:     `a[b.ident()]`,
			in:       map[string]any{"a": []int64{1, 2}, "b": 1},
			patterns: []string{"a[0]"},
			wantVal:  int64(2),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := []cel.EnvOption{
				cel.Variable("a", cel.DynType),
				cel.Variable("b", cel.DynType),
				cel.Function("ident",
					cel.MemberOverload("dyn_ident", []*cel.Type{cel.DynType}, cel.DynType,
						cel.UnaryBinding(func(v ref.Val) ref.Val { return v }))),
			}
			asyncExpr := strings.Contains(tc.expr, "call()")
			if asyncExpr {
				// `call` is a synchronous stand-in for a pending async call: it returns
				// an unknown with no attribute trail, the same value a pending async
				// call produces, and lets the test use the plain Eval path.
				opts = append(opts, cel.Function("call",
					cel.MemberOverload("dyn_call", []*cel.Type{cel.DynType}, cel.DynType,
						cel.UnaryBinding(func(v ref.Val) ref.Val {
							return types.NewUnknown(callExprID, nil)
						}))))
			}
			env, err := cel.NewEnv(opts...)
			if err != nil {
				t.Fatalf("NewEnv() failed: %v", err)
			}
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile() failed: %v", iss.Err())
			}
			prg, err := env.Program(ast,
				cel.EvalOptions(cel.OptPartialEval),
			)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			var pats []*interpreter.AttributePattern
			for _, p := range tc.patterns {
				pat, err := parseAttributePattern(p)
				if err != nil {
					t.Fatalf("pattern %q: %v", p, err)
				}
				pats = append(pats, pat)
			}
			vars, err := cel.PartialVars(tc.in, pats...)
			if err != nil {
				t.Fatalf("PartialVars() failed: %v", err)
			}
			v, _, err := prg.Eval(vars)
			res := cel.EvalResult{Val: v, Err: err}
			if res.Err != nil {
				t.Fatalf("Eval() failed: %v", res.Err)
			}
			out := res.Val
			if tc.wantVal != nil {
				if !reflect.DeepEqual(out.Value(), tc.wantVal) {
					t.Errorf("got %v (%T), want %v", out.Value(), out.Value(), tc.wantVal)
				}
				return
			}
			unk, ok := out.(*types.Unknown)
			if !ok {
				t.Fatalf("got %v (%T), want unknown %v", out, out, tc.wantUnknown)
			}
			got := unknownTrailStrings(unk)
			want := append([]string(nil), tc.wantUnknown...)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("unknown trails %q, want %q", got, want)
			}
		})
	}
}

const callExprID = 1 << 40

func unknownTrailStrings(unk *types.Unknown) []string {
	var trails []string
	for _, id := range unk.IDs() {
		attrs, found := unk.GetAttributeTrails(id)
		if !found || len(attrs) == 0 {
			trails = append(trails, "call()")
			continue
		}
		for _, attr := range attrs {
			if attr.String() == "<unspecified>" {
				trails = append(trails, "call()")
				continue
			}
			trails = append(trails, attr.String())
		}
	}
	sort.Strings(trails)
	return trails
}

// parseAttributePattern parses patterns such as `a[0].c`, `a[*]`, `b["c d"]`.
func parseAttributePattern(s string) (*interpreter.AttributePattern, error) {
	i := 0
	for i < len(s) && s[i] != '.' && s[i] != '[' {
		i++
	}
	pat := interpreter.NewAttributePattern(s[:i])
	for i < len(s) {
		switch s[i] {
		case '.':
			j := i + 1
			for j < len(s) && s[j] != '.' && s[j] != '[' {
				j++
			}
			pat = pat.QualString(s[i+1 : j])
			i = j
		case '[':
			j := strings.IndexByte(s[i:], ']')
			if j < 0 {
				return nil, fmt.Errorf("unclosed [")
			}
			inner := s[i+1 : i+j]
			switch {
			case inner == "*":
				pat = pat.Wildcard()
			case strings.HasPrefix(inner, `"`):
				pat = pat.QualString(strings.Trim(inner, `"`))
			default:
				n, err := strconv.ParseInt(inner, 10, 64)
				if err != nil {
					return nil, err
				}
				pat = pat.QualInt(n)
			}
			i += j + 1
		default:
			return nil, fmt.Errorf("unexpected %q", s[i])
		}
	}
	return pat, nil
}
