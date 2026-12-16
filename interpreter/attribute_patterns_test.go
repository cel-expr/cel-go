// Copyright 2020 Google LLC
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
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"cel.dev/cel-go/common"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/containers"
	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/parser"
)

// attr describes a simplified format for specifying common Attribute and Qualifier values for
// use in pattern matching tests.
type attr struct {
	// unchecked indicates whether the attribute has not been type-checked and thus not gone
	// the variable and function resolution step.
	unchecked bool
	// container simulates the expression container and is only relevant on 'unchecked' test inputs
	// as the container is used to resolve the potential fully qualified variable names represented
	// by an identifier or select expression.
	container string
	// variable name, fully qualified unless the attr is marked as unchecked=true
	name string
	// quals contains a list of static qualifiers.
	quals []any
}

// patternTest describes a pattern, and a set of matches and misses for the pattern to highlight
// what the pattern will and will not match.
type patternTest struct {
	pattern *AttributePattern
	matches []attr
	misses  []attr
}

var patternTests = map[string]patternTest{
	"var": {
		pattern: NewAttributePattern("var"),
		matches: []attr{
			{name: "var"},
			{name: "var", quals: []any{"field"}},
		},
		misses: []attr{
			{name: "ns.var"},
		},
	},
	"var_namespace": {
		pattern: NewAttributePattern("ns.app.var"),
		matches: []attr{
			{name: "ns.app.var"},
			{name: "ns.app.var", quals: []any{int64(0)}},
			{
				name:      "ns",
				quals:     []any{"app", "var", "foo"},
				container: "ns.app",
				unchecked: true,
			},
		},
		misses: []attr{
			{name: "ns.var"},
			{
				name:      "ns",
				quals:     []any{"var"},
				container: "ns.app",
				unchecked: true,
			},
		},
	},
	"var_field": {
		pattern: NewAttributePattern("var").QualString("field"),
		matches: []attr{
			{name: "var"},
			{name: "var", quals: []any{"field"}},
			{name: "var", quals: []any{"field"}, unchecked: true},
			{name: "var", quals: []any{"field", uint64(1)}},
		},
		misses: []attr{
			{name: "var", quals: []any{"other"}},
		},
	},
	"var_index": {
		pattern: NewAttributePattern("var").QualInt(0),
		matches: []attr{
			{name: "var"},
			{name: "var", quals: []any{int64(0)}},
			{name: "var", quals: []any{float64(0)}},
			{name: "var", quals: []any{int64(0), false}},
			{name: "var", quals: []any{uint64(0)}},
		},
		misses: []attr{
			{name: "var", quals: []any{int64(1), false}},
		},
	},
	"var_index_uint": {
		pattern: NewAttributePattern("var").QualUint(1),
		matches: []attr{
			{name: "var"},
			{name: "var", quals: []any{uint64(1)}},
			{name: "var", quals: []any{uint64(1), true}},
			{name: "var", quals: []any{int64(1), false}},
		},
		misses: []attr{
			{name: "var", quals: []any{uint64(0)}},
		},
	},
	"var_index_bool": {
		pattern: NewAttributePattern("var").QualBool(true),
		matches: []attr{
			{name: "var"},
			{name: "var", quals: []any{true}},
			{name: "var", quals: []any{true, "name"}},
		},
		misses: []attr{
			{name: "var", quals: []any{false}},
			{name: "none"},
		},
	},
	"var_wildcard": {
		pattern: NewAttributePattern("ns.var").Wildcard(),
		matches: []attr{
			{name: "ns.var"},
			// The unchecked attributes consider potential namespacing and field selection
			// when testing variable names.
			{
				name:      "var",
				quals:     []any{true},
				container: "ns",
				unchecked: true,
			},
			{
				name:      "var",
				quals:     []any{"name"},
				container: "ns",
				unchecked: true,
			},
			{
				name:      "var",
				quals:     []any{"name"},
				container: "ns",
				unchecked: true,
			},
		},
		misses: []attr{
			{name: "var", quals: []any{false}},
			{name: "none"},
		},
	},
	"var_wildcard_field": {
		pattern: NewAttributePattern("var").Wildcard().QualString("field"),
		matches: []attr{
			{name: "var"},
			{name: "var", quals: []any{true}},
			{name: "var", quals: []any{int64(10), "field"}},
		},
		misses: []attr{
			{name: "var", quals: []any{int64(10), "other"}},
		},
	},
	"var_wildcard_wildcard": {
		pattern: NewAttributePattern("var").Wildcard().Wildcard(),
		matches: []attr{
			{name: "var"},
			{name: "var", quals: []any{true}},
			{name: "var", quals: []any{int64(10), "field"}},
		},
		misses: []attr{
			{name: "none"},
		},
	},
}

func TestAttributePattern_UnknownResolution(t *testing.T) {
	reg := newTestRegistry(t)
	for nm, tc := range patternTests {
		tst := tc
		t.Run(nm, func(t *testing.T) {
			for i, match := range tst.matches {
				m := match
				t.Run(fmt.Sprintf("match[%d]", i), func(t *testing.T) {
					var err error
					cont := containers.DefaultContainer
					if m.unchecked {
						cont, err = containers.NewContainer(containers.Name(m.container))
						if err != nil {
							t.Fatal(err)
						}
					}
					fac := NewPartialAttributeFactory(cont, reg, reg)
					attr := genAttr(fac, m)
					partVars, _ := NewPartialActivation(EmptyActivation(), tst.pattern)
					val, err := attr.Resolve(partVars)
					if err != nil {
						t.Fatalf("Got error: %s, wanted unknown", err)
					}
					_, isUnk := val.(*types.Unknown)
					if !isUnk {
						t.Fatalf("Got value %v, wanted unknown", val)
					}
				})
			}
			for i, miss := range tst.misses {
				m := miss
				t.Run(fmt.Sprintf("miss[%d]", i), func(t *testing.T) {
					cont := containers.DefaultContainer
					if m.unchecked {
						var err error
						cont, err = containers.NewContainer(containers.Name(m.container))
						if err != nil {
							t.Fatal(err)
						}
					}
					fac := NewPartialAttributeFactory(cont, reg, reg)
					attr := genAttr(fac, m)
					partVars, _ := NewPartialActivation(EmptyActivation(), tst.pattern)
					val, err := attr.Resolve(partVars)
					if err == nil {
						t.Fatalf("Got value: %s, wanted error", val)
					}
				})
			}
		})
	}
}

func TestAttributePattern_CrossReference(t *testing.T) {
	reg := newTestRegistry(t)
	fac := NewPartialAttributeFactory(containers.DefaultContainer, reg, reg)
	a := fac.AbsoluteAttribute(1, "a")
	b := fac.AbsoluteAttribute(2, "b")
	a.AddQualifier(b)

	// Ensure that var a[b], the dynamic index into var 'a' is the unknown value
	// returned from attribute resolution.
	partVars, _ := NewPartialActivation(
		map[string]any{"a": []int64{1, 2}},
		NewAttributePattern("b"))
	val, err := a.Resolve(partVars)
	if err != nil {
		t.Fatal(err)
	}
	if !types.NewUnknown(2, types.NewAttributeTrail("b")).Contains(val.(*types.Unknown)) {
		t.Errorf("Got %v, wanted unknown attribute id for 'b' (2)", val)
	}

	// Ensure that a[b], the dynamic index into var 'a' is the unknown value
	// returned from attribute resolution. Note, both 'a' and 'b' have unknown attribute
	// patterns specified. This changes the evaluation behavior slightly, but the end
	// result is the same.
	partVars, _ = NewPartialActivation(
		map[string]any{"a": []int64{1, 2}},
		NewAttributePattern("a").QualInt(0),
		NewAttributePattern("b"))
	val, err = a.Resolve(partVars)
	if err != nil {
		t.Fatal(err)
	}
	// The unknown index 'b' may be any value, including 0, so the pattern a[0]
	// overlaps a[b]. The trail ends at the known prefix 'a', and 'b' is reported too.
	wantUnkAB := types.MergeUnknowns(
		types.NewUnknown(2, types.NewAttributeTrail("a")),
		types.NewUnknown(2, types.NewAttributeTrail("b")))
	got := val.(*types.Unknown)
	if !wantUnkAB.Contains(got) || !got.Contains(wantUnkAB) {
		t.Errorf("Got %v, wanted unknown attributes 'a' and 'b' (2)", val)
	}

	// Note, that only 'a[0].c' will result in an unknown result since both 'a' and 'b'
	// have values. However, since the attribute being pattern matched is just 'a.b',
	// the outcome will indicate that 'a[b]' is unknown.
	partVars, _ = NewPartialActivation(
		map[string]any{"a": []int64{1, 2}, "b": 0},
		NewAttributePattern("a").QualInt(0).QualString("c"))
	val, err = a.Resolve(partVars)
	if err != nil {
		t.Fatal(err)
	}
	unkAttr := types.NewAttributeTrail("a")
	types.QualifyAttribute[int64](unkAttr, 0)
	wantUnk := types.NewUnknown(2, unkAttr)
	if !wantUnk.Contains(val.(*types.Unknown)) {
		t.Errorf("Got %v, wanted unknown attribute id for %v", val, wantUnk)
	}

	// Test a positive case that returns a valid value even though the attribugte factory
	// is the partial attribute factory.
	partVars, _ = NewPartialActivation(
		map[string]any{"a": []int64{1, 2}, "b": 0})
	val, err = a.Resolve(partVars)
	if err != nil {
		t.Fatal(err)
	}
	if val != int64(1) {
		t.Errorf("Got %v, wanted 1 for a[b]", val)
	}

	// Ensure the unknown attribute id moves when the attribute becomes more specific.
	partVars, _ = NewPartialActivation(
		map[string]any{"a": []int64{1, 2}, "b": 0},
		NewAttributePattern("a").QualInt(0).QualString("c"))
	// Qualify a[b] with 'c', a[b].c
	c, _ := fac.NewQualifier(nil, 3, "c", false)
	a.AddQualifier(c)
	// The resolve step should return unknown
	val, err = a.Resolve(partVars)
	if err != nil {
		t.Fatal(err)
	}
	unkAttr = types.NewAttributeTrail("a")
	types.QualifyAttribute[int64](unkAttr, 0)
	types.QualifyAttribute[string](unkAttr, "c")
	wantUnk = types.NewUnknown(3, unkAttr)
	if !wantUnk.Contains(val.(*types.Unknown)) {
		t.Errorf("Got %v, wanted unknown attribute id for %v", val, wantUnk)
	}

	testUnknownIndexTrails(t)
}

func genAttr(fac AttributeFactory, a attr) Attribute {
	id := int64(1)
	var attr Attribute
	if a.unchecked {
		attr = fac.MaybeAttribute(1, a.name)
	} else {
		attr = fac.AbsoluteAttribute(1, a.name)
	}
	for _, q := range a.quals {
		qual, _ := fac.NewQualifier(nil, id, q, false)
		attr.AddQualifier(qual)
		id++
	}
	return attr
}

func TestAttributePattern_LocallyBound(t *testing.T) {
	reg := newTestRegistry(t)
	fac := NewPartialAttributeFactory(containers.DefaultContainer, reg, reg)

	// Create a partial activation that designates "x" and "y" as unknown.
	partAct, err := NewPartialActivation(EmptyActivation(), NewAttributePattern("x"), NewAttributePattern("y"))
	if err != nil {
		t.Fatal(err)
	}

	// Comprehension local slot "x" does not match UnknownAttributePattern("x"), whereas external "y" does.
	disp := NewDispatcher()
	addFunctionBindings(t, disp)
	interp := NewInterpreter(disp, containers.DefaultContainer, reg, reg, fac)
	prgLocal, err := interp.NewInterpretable(parseMutabilityExpr(t, `[1, 2].map(x, x + 1)`))
	if err != nil {
		t.Fatalf("NewInterpretable() failed: %v", err)
	}
	if got := prgLocal.Eval(partAct); got.Equal(reg.NativeToValue([]int64{2, 3})) != types.True {
		t.Errorf("comprehension with local x got %v, wanted [2, 3]", got)
	}
	prgExt, err := interp.NewInterpretable(parseMutabilityExpr(t, `[1, 2].map(x, x + y)`))
	if err != nil {
		t.Fatalf("NewInterpretable() failed: %v", err)
	}
	if got := prgExt.Eval(partAct); !types.IsUnknown(got) {
		t.Errorf("comprehension referencing unknown y got %v, wanted *types.Unknown", got)
	}
}

func TestQualifierValueEquals(t *testing.T) {
	tests := []struct {
		name      string
		qualifier interface {
			QualifierValueEquals(any) bool
		}
		cases []struct {
			input any
			want  bool
		}
	}{
		{
			name:      "fieldQualifier",
			qualifier: &fieldQualifier{Name: "foo"},
			cases: []struct {
				input any
				want  bool
			}{
				{input: "foo", want: true},
				{input: "bar", want: false},
				{input: 123, want: false},
				{input: true, want: false},
				{input: nil, want: false},
			},
		},
		{
			name:      "stringQualifier",
			qualifier: &stringQualifier{value: "hello"},
			cases: []struct {
				input any
				want  bool
			}{
				{input: "hello", want: true},
				{input: "world", want: false},
				{input: 123, want: false},
				{input: nil, want: false},
			},
		},
		{
			name:      "boolQualifier",
			qualifier: &boolQualifier{value: true},
			cases: []struct {
				input any
				want  bool
			}{
				{input: true, want: true},
				{input: false, want: false},
				{input: "true", want: false},
				{input: 1, want: false},
				{input: nil, want: false},
			},
		},
		{
			name:      "intQualifier",
			qualifier: &intQualifier{celValue: types.Int(42)},
			cases: []struct {
				input any
				want  bool
			}{
				{input: int64(42), want: true},
				{input: int32(42), want: true},
				{input: uint64(42), want: true},
				{input: float64(42.0), want: true},
				{input: types.Int(42), want: true},
				{input: types.Double(42.0), want: true},
				{input: int64(100), want: false},
				{input: "42", want: false},
				{input: nil, want: false},
			},
		},
		{
			name:      "uintQualifier",
			qualifier: &uintQualifier{celValue: types.Uint(100)},
			cases: []struct {
				input any
				want  bool
			}{
				{input: uint64(100), want: true},
				{input: int64(100), want: true},
				{input: float64(100.0), want: true},
				{input: types.Uint(100), want: true},
				{input: uint64(50), want: false},
				{input: "100", want: false},
				{input: nil, want: false},
			},
		},
		{
			name:      "unknownQualifier",
			qualifier: &unknownQualifier{value: types.NewUnknown(1, types.NewAttributeTrail("b"))},
			cases: []struct {
				input any
				want  bool
			}{
				{input: int64(0), want: true},
				{input: uint64(0), want: true},
				{input: "foo", want: true},
				{input: true, want: true},
				{input: nil, want: true},
			},
		},
		{
			name:      "doubleQualifier",
			qualifier: &doubleQualifier{celValue: types.Double(3.14)},
			cases: []struct {
				input any
				want  bool
			}{
				{input: float64(3.14), want: true},
				{input: types.Double(3.14), want: true},
				{input: float64(2.71), want: false},
				{input: int64(3), want: false},
				{input: "3.14", want: false},
				{input: nil, want: false},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, c := range tc.cases {
				if got := tc.qualifier.QualifierValueEquals(c.input); got != c.want {
					t.Errorf("%s.QualifierValueEquals(%v (%T)) = %t, wanted %t", tc.name, c.input, c.input, got, c.want)
				}
			}
		})
	}

	unkQual := &unknownQualifier{id: 1, value: types.NewUnknown(1, types.NewAttributeTrail("b"))}
	if !NewAttributePattern("a").QualInt(0).QualifierPatterns()[0].Matches(unkQual) {
		t.Error("constant pattern a[0] should match an unknown qualifier")
	}
}

func TestPartialAttributeFactory_MaybeAttributeGloballyNamespaced(t *testing.T) {
	reg := newTestRegistry(t)
	fac := NewPartialAttributeFactory(containers.DefaultContainer, reg, reg)
	dotAttr := fac.MaybeAttribute(10, ".global_var")
	if dotAttr == nil {
		t.Error("MaybeAttribute(.global_var) got nil")
	}
}

func TestPartialAttributeFactory_ResolveUnknownQualifier(t *testing.T) {
	reg := newTestRegistry(t)
	fac := NewPartialAttributeFactory(containers.DefaultContainer, reg, reg)
	partVars, _ := NewPartialActivation(
		map[string]any{"a": map[string]any{"b": 1}},
		NewAttributePattern("a").QualString("b"))
	a := fac.AbsoluteAttribute(1, "a")
	b, _ := fac.NewQualifier(nil, 2, "b", false)
	a.AddQualifier(b)
	val, err := a.Resolve(partVars)
	if err != nil {
		t.Fatal(err)
	}
	unkVal, ok := val.(*types.Unknown)
	if !ok {
		t.Fatalf("Resolve(a.b) got %v (%T), wanted *types.Unknown", val, val)
	}
	unkAttr := types.NewAttributeTrail("a")
	types.QualifyAttribute[string](unkAttr, "b")
	wantUnk := types.NewUnknown(2, unkAttr)
	if !wantUnk.Contains(unkVal) {
		t.Errorf("Resolve(a.b) got unknown %v, wanted %v", unkVal, wantUnk)
	}
}

// testUnknownIndexTrails covers unknown index keys. When a qualifier is itself
// unknown, the attribute trail ends at the known prefix before it, and every
// unknown qualifier is reported unless that prefix already covers it.
func testUnknownIndexTrails(t *testing.T) {
	t.Helper()
	identFn, err := decls.NewFunction("ident",
		decls.MemberOverload("dyn_ident", []*types.Type{types.DynType}, types.DynType,
			decls.UnaryBinding(func(v ref.Val) ref.Val { return v })))
	if err != nil {
		t.Fatalf("NewFunction(ident) failed: %v", err)
	}
	// call stays pending: ComputeResult returns an unknown until the call is
	// dispatched, and these tests never dispatch it.
	callFn, err := decls.NewFunction("call",
		decls.MemberOverload("dyn_call", []*types.Type{types.DynType}, types.DynType,
			decls.AsyncBinding(func(context.Context, ...ref.Val) ref.Val {
				return types.IntOne
			})))
	if err != nil {
		t.Fatalf("NewFunction(call) failed: %v", err)
	}
	vars := []*decls.VariableDecl{
		decls.NewVariable("a", types.DynType),
		decls.NewVariable("b", types.DynType),
		decls.NewVariable("c", types.DynType),
		decls.NewVariable("mx", types.DynType),
		decls.NewVariable("x2", types.DynType),
	}
	reg := newTestRegistry(t)
	fac := NewPartialAttributeFactory(containers.DefaultContainer, reg, reg)

	tests := []struct {
		name        string
		expr        string
		in          map[string]any
		patterns    []string
		wantUnknown []string
		wantVal     any
		unchecked   bool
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
			in:          map[string]any{"a": []int64{1, 2}, "b": int64(0)},
			patterns:    []string{"a[0].c"},
			wantUnknown: []string{"a[0]"},
		},
		{
			name:        "known index, matching pattern",
			expr:        `a[b].c`,
			in:          map[string]any{"a": []int64{1, 2}, "b": int64(0)},
			patterns:    []string{"a[0].c"},
			wantUnknown: []string{"a[0].c"},
		},
		{
			name:    "known index, no patterns",
			expr:    `a[b]`,
			in:      map[string]any{"a": []int64{1, 2}, "b": int64(0)},
			wantVal: int64(1),
		},
		{
			name:        "unknown call result, no pattern on indexed var",
			expr:        `a[b.call()]`,
			in:          map[string]any{"a": []int64{1, 2}, "b": int64(1)},
			wantUnknown: []string{"call()"},
		},
		{
			name:        "unknown call result overlaps constant pattern",
			expr:        `a[b.call()]`,
			in:          map[string]any{"b": int64(1)},
			patterns:    []string{"a[0]"},
			wantUnknown: []string{"a", "call()"},
		},
		{
			name:        "unknown call result overlaps wildcard pattern",
			expr:        `a[b.call()]`,
			in:          map[string]any{"b": int64(1)},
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
			in:          map[string]any{"b": int64(1)},
			patterns:    []string{"a[1]"},
			wantUnknown: []string{"a[1]"},
		},
		{
			name:     "known call result, no overlap",
			expr:     `a[b.ident()]`,
			in:       map[string]any{"a": []int64{1, 2}, "b": int64(1)},
			patterns: []string{"a[0]"},
			wantVal:  int64(2),
		},
		{
			name:        "multiple unknown keys",
			expr:        `a[b][c]`,
			in:          map[string]any{},
			patterns:    []string{"a[*][*]", "b", "c"},
			wantUnknown: []string{"a", "b", "c"},
		},
		{
			name:        "unknown key past a shorter pattern",
			expr:        `a.k[b]`,
			in:          map[string]any{},
			patterns:    []string{"a.k", "b"},
			wantUnknown: []string{"a.k", "b"},
		},
		{
			name:        "uint prefix covers int index",
			expr:        `a[0u][a[0][1]]`,
			in:          map[string]any{},
			patterns:    []string{"a[0u][*]"},
			wantUnknown: []string{"a[0u]"},
		},
		{
			name:        "optional index stops before the unknown key",
			expr:        `mx[?(x2 + 1)]`,
			in:          map[string]any{},
			patterns:    []string{"x2", "mx[*]"},
			wantUnknown: []string{"mx", "x2"},
			// Optional index is parsed, but the standard checker env does not
			// declare the optional-index operator.
			unchecked: true,
		},
		{
			name:        "unbound partial variable is unknown, not missing",
			expr:        `mx[mx[-10]]`,
			in:          map[string]any{},
			patterns:    []string{"mx[-10][*]"},
			wantUnknown: []string{"mx"},
		},
		{
			name:        "chained index on a partial variable",
			expr:        `mx[mx[-10]][5]`,
			in:          map[string]any{},
			patterns:    []string{"mx[-10][*]"},
			wantUnknown: []string{"mx"},
		},
		{
			name: "later qualifier does not overlap",
			expr: `mx[x2][1]`,
			in: map[string]any{
				"mx": []any{[]int64{10, 20, 30}},
			},
			patterns:    []string{"x2", "mx[0][2]"},
			wantUnknown: []string{"x2"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pats := make([]*AttributePattern, len(tc.patterns))
			for i, p := range tc.patterns {
				pat, err := parseAttributePattern(p)
				if err != nil {
					t.Fatalf("pattern %q: %v", p, err)
				}
				pats[i] = pat
			}
			in := tc.in
			if in == nil {
				in = map[string]any{}
			}
			prg, frame, err := program(t, &testCase{
				expr:      tc.expr,
				vars:      vars,
				funcs:     []*decls.FunctionDecl{identFn, callFn},
				attrs:     fac,
				unchecked: tc.unchecked,
				in:        newTestPartialActivation(t, in, pats...),
			})
			if err != nil {
				t.Fatalf("program() failed: %v", err)
			}
			defer frame.Close()
			if err := frame.SetContext(context.Background(), 0); err != nil {
				t.Fatalf("SetContext() failed: %v", err)
			}
			out := prg.Eval(frame)
			if types.IsError(out) {
				t.Fatalf("Eval() failed: %v", out)
			}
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
			got := unknownTrailStrings(t, frame, unk)
			want := append([]string(nil), tc.wantUnknown...)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("unknown trails %q, want %q", got, want)
			}
		})
	}
}

func unknownTrailStrings(t *testing.T, frame *ExecutionFrame, unk *types.Unknown) []string {
	t.Helper()
	var trails []string
	for _, id := range unk.IDs() {
		attrs, found := unk.GetAttributeTrails(id)
		if !found || len(attrs) == 0 {
			if frame.AsyncCall(id) == nil {
				t.Errorf("unknown id %d has no attribute trail and is not a pending async call", id)
			}
			trails = append(trails, "call()")
			continue
		}
		for _, attr := range attrs {
			if attr.String() == "<unspecified>" {
				if frame.AsyncCall(id) == nil {
					t.Errorf("unknown id %d has an unspecified trail and is not a pending async call", id)
				}
				trails = append(trails, "call()")
				continue
			}
			trails = append(trails, attr.String())
		}
	}
	sort.Strings(trails)
	return slices.Compact(trails)
}

// wildcardSentinel stands in for a [*] qualifier so the pattern can be parsed
// as CEL. It is not a valid map key in these tests.
const wildcardSentinel = "__cel_wildcard__"

// parseAttributePattern parses patterns such as a[0].c, a[*], a[0u], and b["c d"].
func parseAttributePattern(s string) (*AttributePattern, error) {
	src := strings.ReplaceAll(s, "[*]", "["+wildcardSentinel+"]")
	parsed, errs := parser.Parse(common.NewTextSource(src))
	if errs != nil && len(errs.GetErrors()) != 0 {
		return nil, fmt.Errorf("%s", errs.ToDisplayString())
	}
	var quals []func(*AttributePattern) *AttributePattern
	expr := parsed.Expr()
	for {
		switch expr.Kind() {
		case ast.CallKind:
			call := expr.AsCall()
			if call.FunctionName() != operators.Index {
				return nil, fmt.Errorf("pattern %q: unsupported call %s", s, call.FunctionName())
			}
			operand, index, err := indexCallOperands(s, call)
			if err != nil {
				return nil, err
			}
			qual, err := patternIndexQualifier(s, index)
			if err != nil {
				return nil, err
			}
			quals = append(quals, qual)
			expr = operand
		case ast.SelectKind:
			field := expr.AsSelect().FieldName()
			quals = append(quals, func(p *AttributePattern) *AttributePattern {
				return p.QualString(field)
			})
			expr = expr.AsSelect().Operand()
		case ast.IdentKind:
			pat := NewAttributePattern(expr.AsIdent())
			for i := len(quals) - 1; i >= 0; i-- {
				pat = quals[i](pat)
			}
			return pat, nil
		default:
			return nil, fmt.Errorf("pattern %q: unsupported expression kind %v", s, expr.Kind())
		}
	}
}

func indexCallOperands(src string, call ast.CallExpr) (operand, index ast.Expr, err error) {
	args := call.Args()
	if call.IsMemberFunction() && len(args) == 1 {
		return call.Target(), args[0], nil
	}
	if len(args) == 2 {
		return args[0], args[1], nil
	}
	return nil, nil, fmt.Errorf("pattern %q: index call has %d arguments", src, len(args))
}

func patternIndexQualifier(src string, arg ast.Expr) (func(*AttributePattern) *AttributePattern, error) {
	if arg.Kind() == ast.IdentKind && arg.AsIdent() == wildcardSentinel {
		return func(p *AttributePattern) *AttributePattern { return p.Wildcard() }, nil
	}
	if arg.Kind() == ast.CallKind {
		call := arg.AsCall()
		if call.FunctionName() == operators.Negate && len(call.Args()) == 1 && call.Args()[0].Kind() == ast.LiteralKind {
			if n, ok := call.Args()[0].AsLiteral().(types.Int); ok {
				v := -int64(n)
				return func(p *AttributePattern) *AttributePattern { return p.QualInt(v) }, nil
			}
		}
	}
	if arg.Kind() == ast.LiteralKind {
		switch v := arg.AsLiteral().(type) {
		case types.Int:
			n := int64(v)
			return func(p *AttributePattern) *AttributePattern { return p.QualInt(n) }, nil
		case types.Uint:
			n := uint64(v)
			return func(p *AttributePattern) *AttributePattern { return p.QualUint(n) }, nil
		case types.String:
			s := string(v)
			return func(p *AttributePattern) *AttributePattern { return p.QualString(s) }, nil
		case types.Bool:
			b := bool(v)
			return func(p *AttributePattern) *AttributePattern { return p.QualBool(b) }, nil
		}
	}
	return nil, fmt.Errorf("pattern %q: unsupported index", src)
}
