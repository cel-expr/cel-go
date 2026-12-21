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

package ext

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/cost"
)

// TestCostSoundnessBySizingStrategy checks that, at cost model version 1, the tracked cost of an
// expression lies within its estimate under each built-in sizing strategy. The expressions build
// containers whose sizes extension estimators synthesize from integers or string lengths, and so
// must report in the units of the sizing strategy, or depend on laziness and optional elements.
func TestCostSoundnessBySizingStrategy(t *testing.T) {
	exprs := []string{
		// Slices, ranges, flattens, splits and matches whose results are then scanned. Apart from
		// flatten(depth), whose estimator follows the sizing strategy itself, these are priced by
		// their models from model version 1.
		`'x' in ['abcdefgh', 'ijklmnop', 'q', 'r'].slice(0, 2)`,
		`'x' in ['abcdefgh', 'ijklmnop', 'q', 'r'].slice(1, 4)`,
		`size(['abcdefgh', 'ijklmnop'].slice(0, 1)) == 1`,
		`7 in lists.range(5)`,
		`'x' in [['abcdefgh', 'ijklmnop'], ['qrstuvwx']].flatten()`,
		`'x' in [['abcdefgh', 'ijklmnop'], ['qrstuvwx']].flatten(1)`,
		`'x' in [[['abcdefgh'], ['ijklmnop']], [['qrstuvwx']]].flatten(2)`,
		`size([['abcdefgh', 'ijklmnop'], ['qrstuvwx']].flatten(1)) == 3`,
		`'x' in 'banana bandana'.split('a')`,
		`'x' in 'banana bandana'.split('')`,
		`'x' in regex.extractAll('a1b22c333d4444', '[0-9]+')`,
		// String transforms over multi-byte text, whose sizes differ by strategy.
		`'héllo wörld ñandú'.reverse().contains('x')`,
		`'héllo wörld ñandú'.upperAscii().contains('x')`,
		`'héllo wörld ñandú'.lowerAscii().contains('x')`,
		// Other list functions.
		`'x' in ['ccccccc', 'bbbbbbb', 'a'].sort()`,
		`'x' in ['ccccccc', 'bbbbbbb', 'a'].sortBy(e, size(e))`,
		`'x' in ['ccccccc', 'ccccccc', 'a'].distinct()`,
		`'x' in [3, 1, 2].distinct().map(i, string(i))`,
		`'x' in ['ccccccc', 'bbbbbbb', 'a'].reverse()`,
		`[1, 2, 3].hasAll([1, 2])`,
		`['abc', 'déf'].hasExactly(['déf', 'abc'])`,
		`sets.contains(['abc', 'déf'], ['déf'])`,
		`math.greatest([1, 5, 3]) == 5`,
		// Other string functions over multi-byte text.
		`'héllo wörld ñandú'.substring(2, 10).contains('x')`,
		`'héllo wörld ñandú'.substring(5).contains('x')`,
		`'héllo wörld ñandú'.charAt(1).contains('x')`,
		`'héllo wörld ñandú'.replace('o', 'öööö').contains('x')`,
		`'  héllo  '.trim().contains('x')`,
		`'héllo wörld'.indexOf('w') > 0`,
		`'héllo wörld'.lastIndexOf('ö') > 0`,
		`['héllo', 'wörld'].join(', ').contains('x')`,
		`['héllo', 'wörld'].join().contains('x')`,
		// Regex and encoders.
		`regex.extract('héllo wörld', 'w.+').orValue('').contains('x')`,
		`regex.replace('héllo wörld', 'o', 'ööö').contains('x')`,
		`base64.encode(b'h\xc3\xa9llo w\xc3\xb6rld').contains('x')`,
		`base64.decode('aGVsbG8gd29ybGQ=').size() > 0`,
		// A lazily bound value which the result does not read.
		`cel.bind(x, ['abc', 'defg'].map(y, y + y), true)`,
		// A lazily bound value which the result reads.
		`cel.bind(x, ['abc', 'defg'].map(y, y + y), 'x' in x)`,
		// Optional elements which are absent.
		`'x' in [?optional.none(), ?optional.none()]`,
		`'x' in [?optional.none(), 'abc']`,
		`'x' in [?optional.of('abcdefgh'), ?optional.none()]`,
		`'x' in {?'a': optional.none(), 'b': 'c'}`,
		// Results which may be empty strings, which the aggregate strategy sizes as 1.
		`'abc'.substring(3) == 'abc'`,
		`'abc'.substring(1, 1) == 'abc'`,
		`[].join() == 'abcdefghij'`,
		// flatten(depth) over list(dyn): values below a non-list level, deeper levels, and
		// optional entries.
		`['aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', ['a']].flatten(1).exists(e, e.contains('bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'))`,
		`[[[1, 2, 3], [4, 5, 6]]].flatten(2).size() == 6`,
		`'x' in ['', ''].flatten(1)`,
		`[[?optional.none(), 1]].flatten(1).size() == 1`,
		`'x' in [[], [], []].flatten(lists.range(1).size() - 1)`,
		// A presence test on a conditional whose selected branch is computed.
		`has((true ? {} : {}).a)`,
		`has((true ? {'a': {'b': 1}} : {}).a.b)`,
		// Comparisons of optionals, which are sized as 1 when empty and 1 plus the held value when present.
		// Absent lookups use != against a large optional.of(...) rather than == optional.none() because
		// comparison cost scales with min(lhs, rhs): a size-1 rhs would mask an inflated lhs.Min.
		`optional.of('') == optional.of('')`,
		`optional.of('aaaaaaaaaa') == optional.of('aaaaaaaaaa')`,
		`{'a': ''}[?'a'] == optional.of('')`,
		`['aaaaaaaaaaa'][?5] != optional.of('aaaaaaaaaaa')`,
		`{'a': 'aaaaaaaaaaa'}[?'b'] != optional.of('aaaaaaaaaaa')`,
		`['aaaaaaaaaaa'].slice(0, 1)[?5] != optional.of('aaaaaaaaaaa')`,
		// Two-variable comprehensions producing maps via cel.@mapInsert. Compare against maps of at
		// least equal aggregate size (InMap has a flat cost of 1 and does not observe map size), and
		// exercise propagated key/value sizes via all() and indexing.
		`{'alpha': '0123456789', 'beta': 'abcdefghij'}.transformMap(k, v, v + '!') == {'alpha': '0123456789!', 'beta': 'abcdefghij!'}`,
		`{'alpha': '0123456789', 'beta': 'abcdefghij'}.transformMap(k, v, k != 'beta', v + '!') != {'alpha': '0123456789!', 'beta': 'abcdefghij!'}`,
		`{'alpha': '0123456789', 'beta': 'abcdefghij'}.transformMapEntry(k, v, {k + '_new': v + '!'}) == {'alpha_new': '0123456789!', 'beta_new': 'abcdefghij!'}`,
		`{'alpha': '0123456789', 'beta': 'abcdefghij'}.transformMapEntry(k, v, {k + '_new': v + '!'}).all(k, k.contains('_new'))`,
		`{'alpha': '0123456789', 'beta': 'abcdefghij'}.transformMap(k, v, v + '!')['alpha'].contains('0123456789')`,
	}
	strategies := map[string]cost.SizingStrategy{
		"default":   cost.DefaultSizingStrategy(),
		"aggregate": cost.AggregateSizingStrategy(),
	}
	for name, strategy := range strategies {
		env, err := cel.NewEnv(
			cel.OptionalTypes(), Lists(), Strings(), Regex(), Bindings(), Sets(), Math(), Encoders(), TwoVarComprehensions(),
			cel.CostSizingStrategy(strategy),
			cel.CostModelVersion(1),
		)
		if err != nil {
			t.Fatalf("cel.NewEnv() failed: %v", err)
		}
		for _, expr := range exprs {
			t.Run(name+"/"+expr, func(t *testing.T) {
				ast, iss := env.Compile(expr)
				if iss.Err() != nil {
					t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
				}
				est, err := env.EstimateCost(ast, &noopCostEstimator{})
				if err != nil {
					t.Fatalf("env.EstimateCost() failed: %v", err)
				}
				prg, err := env.Program(ast, cel.CostTracking(nil))
				if err != nil {
					t.Fatalf("env.Program() failed: %v", err)
				}
				_, det, err := prg.Eval(cel.NoVars())
				if err != nil {
					t.Fatalf("prg.Eval() failed: %v", err)
				}
				actual := *det.ActualCost()
				t.Logf("estimate [%d, %d], actual %d", est.Min, est.Max, actual)
				if actual < est.Min || actual > est.Max {
					t.Errorf("actual cost %d outside estimate [%d, %d]", actual, est.Min, est.Max)
				}
			})
		}
	}
}

// newDynOverloadEnv returns an environment and large inputs for comparing calls whose operands are
// statically typed with the same calls through dyn.
func newDynOverloadEnv(t *testing.T) (*cel.Env, map[string]any) {
	t.Helper()
	const n = 10000
	s := strings.Repeat("a", n)
	b := bytes.Repeat([]byte("a"), n)
	l := make([]int64, n)
	for i := range l {
		l[i] = int64(i)
	}
	m := map[int64]int64{1: 1, 2: 2, 3: 3}
	js := `{"k":"` + strings.Repeat("a", 100) + `"}`
	ys := "k: " + strings.Repeat("a", 100)

	env, err := cel.NewEnv(
		cel.OptionalTypes(),
		Math(),
		Encoders(),
		cel.Variable("s", cel.StringType),
		cel.Variable("b", cel.BytesType),
		cel.Variable("l", cel.ListType(cel.IntType)),
		cel.Variable("m", cel.MapType(cel.IntType, cel.IntType)),
		cel.Variable("js", cel.StringType),
		cel.Variable("jb", cel.BytesType),
		cel.Variable("ys", cel.StringType),
		cel.Variable("ds", cel.DynType),
		cel.Variable("dl", cel.DynType),
	)
	if err != nil {
		t.Fatalf("cel.NewEnv() failed: %v", err)
	}
	vars := map[string]any{
		"s":  s,
		"b":  b,
		"l":  l,
		"m":  m,
		"js": js,
		"jb": []byte(js),
		"ys": ys,
		"ds": s,
		"dl": l,
	}
	return env, vars
}

func TestDynOverloadCostTracking(t *testing.T) {
	env, vars := newDynOverloadEnv(t)
	evalCost := func(t *testing.T, expr string) (uint64, cost.Estimate) {
		t.Helper()
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
		}
		est, err := env.EstimateCost(ast, &noopCostEstimator{})
		if err != nil {
			t.Fatalf("env.EstimateCost(%q) failed: %v", expr, err)
		}
		prg, err := env.Program(ast, cel.CostTracking(nil))
		if err != nil {
			t.Fatalf("env.Program(%q) failed: %v", expr, err)
		}
		_, det, err := prg.Eval(vars)
		if err != nil {
			t.Fatalf("prg.Eval(%q) failed: %v", expr, err)
		}
		return *det.ActualCost(), est
	}

	tests := []struct {
		name        string
		staticExpr  string
		dynExpr     string
		dynWrappers uint64
	}{
		{name: "add_string", staticExpr: "s + s", dynExpr: "dyn(s) + dyn(s)", dynWrappers: 2},
		{name: "add_string_dyn_var", staticExpr: "s + s", dynExpr: "ds + ds", dynWrappers: 0},
		{name: "add_bytes", staticExpr: "b + b", dynExpr: "dyn(b) + dyn(b)", dynWrappers: 2},
		{name: "in_list", staticExpr: "99999 in l", dynExpr: "99999 in dyn(l)", dynWrappers: 1},
		{name: "in_list_dyn_var", staticExpr: "99999 in l", dynExpr: "99999 in dl", dynWrappers: 0},
		{name: "in_map", staticExpr: "99999 in m", dynExpr: "99999 in dyn(m)", dynWrappers: 1},
		{name: "less_string", staticExpr: "s < s", dynExpr: "dyn(s) < dyn(s)", dynWrappers: 2},
		{name: "string_to_bytes", staticExpr: "bytes(s)", dynExpr: "bytes(dyn(s))", dynWrappers: 1},
		{name: "bytes_to_string", staticExpr: "string(b)", dynExpr: "string(dyn(b))", dynWrappers: 1},
		{name: "json_parse_string", staticExpr: "json.parse(js)", dynExpr: "json.parse(dyn(js))", dynWrappers: 1},
		{name: "json_parse_bytes", staticExpr: "json.parse(jb)", dynExpr: "json.parse(dyn(jb))", dynWrappers: 1},
		{name: "yaml_parse_string", staticExpr: "yaml.parse(ys)", dynExpr: "yaml.parse(dyn(ys))", dynWrappers: 1},
		{name: "math_greatest_list", staticExpr: "math.greatest(l)", dynExpr: "math.greatest(dyn(l))", dynWrappers: 1},
		{name: "matches_string", staticExpr: "s.matches('a+b')", dynExpr: "dyn(s).matches('a+b')", dynWrappers: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			staticCost, _ := evalCost(t, tc.staticExpr)
			dynCost, dynEst := evalCost(t, tc.dynExpr)
			want := staticCost
			if math.MaxUint64-want < tc.dynWrappers {
				want = math.MaxUint64
			} else {
				want += tc.dynWrappers
			}
			t.Logf("static=%d dyn=%d estimate=[%d, %d]", staticCost, dynCost, dynEst.Min, dynEst.Max)
			if dynCost != want {
				t.Errorf("%s actual cost = %d, want %d (static %s = %d)", tc.dynExpr, dynCost, want, tc.staticExpr, staticCost)
			}
			if dynCost < dynEst.Min || dynCost > dynEst.Max {
				t.Errorf("%s actual cost %d outside estimate [%d, %d]", tc.dynExpr, dynCost, dynEst.Min, dynEst.Max)
			}
		})
	}
}

// TestDynOverloadCostLimit checks that cel.CostLimit cannot be bypassed by wrapping operands in
// dyn().
func TestDynOverloadCostLimit(t *testing.T) {
	env, vars := newDynOverloadEnv(t)
	for _, expr := range []string{
		"dyn(s) + dyn(s)",
		"99999 in dyn(l)",
		"json.parse(dyn(js))",
		"yaml.parse(dyn(ys))",
		"math.greatest(dyn(l))",
	} {
		t.Run(expr, func(t *testing.T) {
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			prg, err := env.Program(ast, cel.CostLimit(100))
			if err != nil {
				t.Fatalf("env.Program(%q) failed: %v", expr, err)
			}
			_, _, err = prg.Eval(vars)
			if err == nil || !strings.Contains(err.Error(), "operation cancelled: actual cost limit exceeded") {
				t.Errorf("prg.Eval(%q) error = %v, want actual cost limit exceeded", expr, err)
			}
		})
	}
}
