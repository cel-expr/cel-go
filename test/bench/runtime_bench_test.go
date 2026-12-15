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

package bench

import (
	"fmt"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/ext"

	proto3pb "cel.dev/expr/conformance/proto3"
)

type runtimeBenchCase struct {
	name     string
	expr     string
	cseSlots []string
	cseBody  string
	inputs   func() map[string]any
	want     ref.Val
}

func defaultRuntimeInputs() map[string]any {
	nestedMsgs := make([]*proto3pb.TestAllTypes_NestedMessage, 8)
	for i := range nestedMsgs {
		nestedMsgs[i] = &proto3pb.TestAllTypes_NestedMessage{Bb: int32(i + 1)}
	}
	mapSS := make(map[string]string, 8)
	for i := 1; i <= 8; i++ {
		mapSS[fmt.Sprintf("k%d", i)] = fmt.Sprintf("v%d", i)
	}
	repInt64 := make([]int64, 16)
	for i := range repInt64 {
		repInt64[i] = int64(i + 1)
	}
	msg := &proto3pb.TestAllTypes{
		SingleInt64:           42,
		SingleString:          "h",
		RepeatedString:        []string{"a", "b", "c", "d", "e", "f", "g", "item_42"},
		RepeatedInt64:         repInt64,
		RepeatedNestedMessage: nestedMsgs,
		MapStringString:       mapSS,
	}
	nestedMsg := &proto3pb.NestedTestAllTypes{
		Payload: &proto3pb.TestAllTypes{
			MapStringString: map[string]string{"env": "prod"},
			RepeatedString:  []string{"alpha", "beta"},
		},
		Child: &proto3pb.NestedTestAllTypes{
			Payload: &proto3pb.TestAllTypes{
				StandaloneMessage: &proto3pb.TestAllTypes_NestedMessage{Bb: 42},
			},
		},
	}
	return map[string]any{
		"msg":        msg,
		"nested_msg": nestedMsg,
	}
}

func nestedDepthInputs(depth int) func() map[string]any {
	return func() map[string]any {
		cur := &proto3pb.NestedTestAllTypes{
			Payload: &proto3pb.TestAllTypes{SingleInt64: 42},
		}
		for range depth {
			cur = &proto3pb.NestedTestAllTypes{Child: cur}
		}
		return map[string]any{
			"msg":        &proto3pb.TestAllTypes{},
			"nested_msg": cur,
		}
	}
}

func policyInputs() map[string]any {
	return map[string]any{
		"msg": &proto3pb.TestAllTypes{
			SingleString: "admin",
		},
		"nested_msg": &proto3pb.NestedTestAllTypes{
			Payload: &proto3pb.TestAllTypes{
				SingleString: "/admin/edit",
			},
			Child: &proto3pb.NestedTestAllTypes{
				Payload: &proto3pb.TestAllTypes{
					SingleString: "10.0.1.2",
				},
			},
		},
	}
}

func selectDepthExpr(depth int) string {
	return "nested_msg" + strings.Repeat(".child", depth) + ".payload.single_int64 == 42"
}

func repeatedNestedSelectExpr() string {
	term := "nested_msg.child.child.child.payload.single_int64 == 42"
	terms := make([]string, 8)
	for i := range terms {
		terms[i] = term
	}
	return strings.Join(terms, " && ")
}

// canonicalRuntimeCases mirrors the cross-language CEL runtime benchmark catalog.
var canonicalRuntimeCases = []runtimeBenchCase{
	{
		name: "POLICY",
		expr: `!(nested_msg.child.payload.single_string in ['10.0.1.4', '10.0.1.5', '10.0.1.6']) &&
((nested_msg.payload.single_string.startsWith('v1') &&
  msg.single_string in ['v1', 'v2', 'admin']) ||
 (nested_msg.payload.single_string.startsWith('v2') &&
  msg.single_string in ['v2', 'admin']) ||
 (nested_msg.payload.single_string.startsWith('/admin') &&
  msg.single_string == 'admin' &&
  nested_msg.child.payload.single_string in ['10.0.1.1', '10.0.1.2', '10.0.1.3']))`,
		cseSlots: []string{
			`nested_msg.child.payload.single_string`,
			`nested_msg.payload.single_string`,
			`msg.single_string`,
		},
		cseBody: `!(_index0 in ['10.0.1.4', '10.0.1.5', '10.0.1.6']) &&
((_index1.startsWith('v1') && _index2 in ['v1', 'v2', 'admin']) ||
 (_index1.startsWith('v2') && _index2 in ['v2', 'admin']) ||
 (_index1.startsWith('/admin') && _index2 == 'admin' && _index0 in ['10.0.1.1', '10.0.1.2', '10.0.1.3']))`,
		inputs: policyInputs,
		want:   types.True,
	},
	{
		name:   "SCALAR_SELECT",
		expr:   `msg.single_int64 == 42`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:   "HAS_PRESENT",
		expr:   `has(nested_msg.child.payload.standalone_message.bb)`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:   "HAS_ABSENT",
		expr:   `has(nested_msg.child.child.payload.standalone_message.bb)`,
		inputs: defaultRuntimeInputs,
		want:   types.False,
	},
	{
		name:   "MAP_INDEX",
		expr:   `nested_msg.payload.map_string_string['env'] == 'prod'`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:   "REPEATED_INDEX",
		expr:   `nested_msg.payload.repeated_string[1] == 'beta'`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:   "SET_MEMBERSHIP",
		expr:   `msg.single_string in ['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h']`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:   "COMPREHENSION_REGEX",
		expr:   `msg.repeated_string.exists(e, e.matches('^item_[0-9]+$'))`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:   "COMPREHENSION_MAP",
		expr:   `msg.repeated_int64.map(x, x * 2).size() == 16`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:   "COMPREHENSION_STRING_FILTER",
		expr:   `msg.repeated_string.filter(s, s.startsWith('item_')).size() == 1`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:   "COMPREHENSION_MESSAGE_FILTER_MAP",
		expr:   `msg.repeated_nested_message.filter(m, m.bb > 4).map(m, m.bb).size() == 4`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:     "COMPREHENSION_MAP_LOOKUP",
		expr:     `msg.map_string_string.all(k, msg.map_string_string[k].startsWith('v'))`,
		cseSlots: []string{`msg.map_string_string`},
		cseBody:  `_index0.all(k, _index0[k].startsWith('v'))`,
		inputs:   defaultRuntimeInputs,
		want:     types.True,
	},
	{
		name:   "COMPREHENSION_TWO_VAR_TRANSFORM_MAP",
		expr:   `msg.map_string_string.transformMap(k, v, k != 'k1', v + '_ok').size() == 7`,
		inputs: defaultRuntimeInputs,
		want:   types.True,
	},
	{
		name:     "OPTIONAL_SELECT",
		expr:     `nested_msg.?child.?payload.?standalone_message.?bb.orValue(0) == 42 && nested_msg.?child.?child.?payload.?standalone_message.?bb.orValue(0) == 0`,
		cseSlots: []string{`nested_msg.?child`},
		cseBody:  `_index0.?payload.?standalone_message.?bb.orValue(0) == 42 && _index0.?child.?payload.?standalone_message.?bb.orValue(0) == 0`,
		inputs:   defaultRuntimeInputs,
		want:     types.True,
	},
	{
		name:     "OPTIONAL_INDEX",
		expr:     `msg.map_string_string[?'k1'].orValue('') == 'v1' && !msg.map_string_string[?'k9'].hasValue() && msg.repeated_string[?7].orValue('') == 'item_42' && !msg.repeated_string[?8].hasValue()`,
		cseSlots: []string{`msg.map_string_string`, `msg.repeated_string`},
		cseBody:  `_index0[?'k1'].orValue('') == 'v1' && !_index0[?'k9'].hasValue() && _index1[?7].orValue('') == 'item_42' && !_index1[?8].hasValue()`,
		inputs:   defaultRuntimeInputs,
		want:     types.True,
	},
	{
		name:   "SELECT_DEPTH_2",
		expr:   selectDepthExpr(2),
		inputs: nestedDepthInputs(2),
		want:   types.True,
	},
	{
		name:     "REPEATED_NESTED_SELECT",
		expr:     repeatedNestedSelectExpr(),
		cseSlots: []string{`nested_msg.child.child.child.payload.single_int64 == 42`},
		cseBody:  `_index0 && _index0 && _index0 && _index0 && _index0 && _index0 && _index0 && _index0`,
		inputs:   nestedDepthInputs(3),
		want:     types.True,
	},
	{
		name:   "SELECT_DEPTH_4",
		expr:   selectDepthExpr(4),
		inputs: nestedDepthInputs(4),
		want:   types.True,
	},
	{
		name:   "SELECT_DEPTH_8",
		expr:   selectDepthExpr(8),
		inputs: nestedDepthInputs(8),
		want:   types.True,
	},
	{
		name:   "SELECT_DEPTH_16",
		expr:   selectDepthExpr(16),
		inputs: nestedDepthInputs(16),
		want:   types.True,
	},
}

func newCanonicalRuntimeEnv(tb testing.TB) *cel.Env {
	tb.Helper()
	env, err := cel.NewEnv(
		cel.Types(&proto3pb.TestAllTypes{}, &proto3pb.NestedTestAllTypes{}),
		cel.Variable("msg", cel.ObjectType("cel.expr.conformance.proto3.TestAllTypes")),
		cel.Variable("nested_msg", cel.ObjectType("cel.expr.conformance.proto3.NestedTestAllTypes")),
		ext.Bindings(),
		ext.TwoVarComprehensions(),
		cel.OptionalTypes(),
	)
	if err != nil {
		tb.Fatalf("cel.NewEnv() failed: %v", err)
	}
	return env
}

// compileCheckedBlock builds a checked cel.@block AST from compiled slot initializers and a body
// referencing placeholder identifiers _index0, _index1, ... rewritten to @index0, @index1, ....
func compileCheckedBlock(tb testing.TB, env *cel.Env, slots []string, body string) *cel.Ast {
	tb.Helper()
	var nextID int64 = 1
	allocID := func() int64 {
		id := nextID
		nextID++
		return id
	}

	fac := celast.NewExprFactory()
	refMap := make(map[int64]*celast.ReferenceInfo)
	typeMap := make(map[int64]*types.Type)

	renameSlotVars := make(map[string]string, len(slots))
	var cloneExpr func(e celast.Expr, src *celast.AST) celast.Expr
	cloneExpr = func(e celast.Expr, src *celast.AST) celast.Expr {
		if e == nil {
			return nil
		}
		newID := allocID()
		if refInfo, ok := src.ReferenceMap()[e.ID()]; ok {
			cpy := *refInfo
			if newName, renamed := renameSlotVars[cpy.Name]; renamed {
				cpy.Name = newName
			}
			refMap[newID] = &cpy
		}
		if t, ok := src.TypeMap()[e.ID()]; ok {
			typeMap[newID] = t
		}
		switch e.Kind() {
		case celast.LiteralKind:
			return fac.NewLiteral(newID, e.AsLiteral())
		case celast.IdentKind:
			name := e.AsIdent()
			if newName, renamed := renameSlotVars[name]; renamed {
				name = newName
			}
			return fac.NewIdent(newID, name)
		case celast.SelectKind:
			sel := e.AsSelect()
			if sel.IsTestOnly() {
				return fac.NewPresenceTest(newID, cloneExpr(sel.Operand(), src), sel.FieldName())
			}
			return fac.NewSelect(newID, cloneExpr(sel.Operand(), src), sel.FieldName())
		case celast.CallKind:
			call := e.AsCall()
			args := make([]celast.Expr, len(call.Args()))
			for i, a := range call.Args() {
				args[i] = cloneExpr(a, src)
			}
			if call.IsMemberFunction() {
				return fac.NewMemberCall(newID, call.FunctionName(), cloneExpr(call.Target(), src), args...)
			}
			return fac.NewCall(newID, call.FunctionName(), args...)
		case celast.ListKind:
			l := e.AsList()
			elems := make([]celast.Expr, len(l.Elements()))
			for i, el := range l.Elements() {
				elems[i] = cloneExpr(el, src)
			}
			return fac.NewList(newID, elems, l.OptionalIndices())
		case celast.MapKind:
			m := e.AsMap()
			entries := make([]celast.EntryExpr, len(m.Entries()))
			for i, ent := range m.Entries() {
				me := ent.AsMapEntry()
				entries[i] = fac.NewMapEntry(allocID(), cloneExpr(me.Key(), src), cloneExpr(me.Value(), src), me.IsOptional())
			}
			return fac.NewMap(newID, entries)
		case celast.StructKind:
			s := e.AsStruct()
			fields := make([]celast.EntryExpr, len(s.Fields()))
			for i, f := range s.Fields() {
				sf := f.AsStructField()
				fields[i] = fac.NewStructField(allocID(), sf.Name(), cloneExpr(sf.Value(), src), sf.IsOptional())
			}
			return fac.NewStruct(newID, s.TypeName(), fields)
		case celast.ComprehensionKind:
			c := e.AsComprehension()
			return fac.NewComprehensionTwoVar(
				newID,
				cloneExpr(c.IterRange(), src),
				c.IterVar(),
				c.IterVar2(),
				c.AccuVar(),
				cloneExpr(c.AccuInit(), src),
				cloneExpr(c.LoopCondition(), src),
				cloneExpr(c.LoopStep(), src),
				cloneExpr(c.Result(), src),
			)
		default:
			tb.Fatalf("unsupported AST node kind: %v", e.Kind())
			return nil
		}
	}

	curEnv := env
	slotExprs := make([]celast.Expr, len(slots))
	for i, slotSrc := range slots {
		compiled, iss := curEnv.Compile(slotSrc)
		if iss.Err() != nil {
			tb.Fatalf("compile CSE slot %q failed: %v", slotSrc, iss.Err())
		}
		slotExprs[i] = cloneExpr(compiled.NativeRep().Expr(), compiled.NativeRep())
		placeholder := fmt.Sprintf("_index%d", i)
		renameSlotVars[placeholder] = fmt.Sprintf("@index%d", i)
		var err error
		curEnv, err = curEnv.Extend(cel.Variable(placeholder, compiled.OutputType()))
		if err != nil {
			tb.Fatalf("extend env with slot %s failed: %v", placeholder, err)
		}
	}

	compiledBody, iss := curEnv.Compile(body)
	if iss.Err() != nil {
		tb.Fatalf("compile CSE body %q failed: %v", body, iss.Err())
	}
	bodyExpr := cloneExpr(compiledBody.NativeRep().Expr(), compiledBody.NativeRep())

	listID := allocID()
	blockID := allocID()
	blockExpr := fac.NewCall(blockID, "cel.@block", fac.NewList(listID, slotExprs, nil), bodyExpr)
	typeMap[listID] = types.NewListType(types.DynType)
	typeMap[blockID] = compiledBody.OutputType()
	refMap[blockID] = celast.NewFunctionReference("cel_block_list")

	checkedNative := celast.NewCheckedAST(
		celast.NewAST(blockExpr, celast.NewSourceInfo(nil)),
		typeMap,
		refMap,
	)
	checkedProto, err := celast.ToProto(checkedNative)
	if err != nil {
		tb.Fatalf("ast.ToProto() failed: %v", err)
	}
	return cel.CheckedExprToAst(checkedProto)
}

func compileCaseASTs(tb testing.TB, env *cel.Env, tc runtimeBenchCase) (unopt, cse *cel.Ast) {
	tb.Helper()
	ast, iss := env.Compile(tc.expr)
	if iss.Err() != nil {
		tb.Fatalf("Compile(%s) failed: %v", tc.name, iss.Err())
	}
	if len(tc.cseSlots) == 0 {
		return ast, ast
	}
	return ast, compileCheckedBlock(tb, env, tc.cseSlots, tc.cseBody)
}

func TestCanonicalRuntimeBenchmarks(t *testing.T) {
	env := newCanonicalRuntimeEnv(t)
	for _, tc := range canonicalRuntimeCases {
		t.Run(tc.name, func(t *testing.T) {
			unoptAST, cseAST := compileCaseASTs(t, env, tc)
			act, err := cel.NewActivation(tc.inputs())
			if err != nil {
				t.Fatalf("cel.NewActivation() failed: %v", err)
			}
			variants := []struct {
				name string
				ast  *cel.Ast
				opts []cel.ProgramOption
			}{
				{"M0", unoptAST, nil},
				{"M1", unoptAST, []cel.ProgramOption{cel.EvalOptions(cel.OptOptimize)}},
				{"M4", cseAST, []cel.ProgramOption{cel.EvalOptions(cel.OptOptimize)}},
			}
			for _, v := range variants {
				prg, err := env.Program(v.ast, v.opts...)
				if err != nil {
					t.Fatalf("%s env.Program() failed: %v", v.name, err)
				}
				out, _, err := prg.Eval(act)
				if err != nil {
					t.Fatalf("%s prg.Eval() failed: %v", v.name, err)
				}
				if out.Equal(tc.want) != types.True {
					t.Fatalf("%s prg.Eval() = %v, want %v", v.name, out, tc.want)
				}
			}
		})
	}
}

func BenchmarkCachedEval(b *testing.B) {
	env := newCanonicalRuntimeEnv(b)
	for _, tc := range canonicalRuntimeCases {
		unoptAST, cseAST := compileCaseASTs(b, env, tc)
		act, err := cel.NewActivation(tc.inputs())
		if err != nil {
			b.Fatalf("cel.NewActivation(%s) failed: %v", tc.name, err)
		}
		levels := []struct {
			name string
			ast  *cel.Ast
			opts []cel.ProgramOption
		}{
			{"M0", unoptAST, nil},
			{"M4", cseAST, []cel.ProgramOption{cel.EvalOptions(cel.OptOptimize)}},
		}
		for _, lvl := range levels {
			prg, err := env.Program(lvl.ast, lvl.opts...)
			if err != nil {
				b.Fatalf("env.Program(%s/%s) failed: %v", tc.name, lvl.name, err)
			}
			out, _, err := prg.Eval(act)
			if err != nil || out.Equal(tc.want) != types.True {
				b.Fatalf("sanity check %s/%s: out=%v err=%v want=%v", tc.name, lvl.name, out, err, tc.want)
			}
			b.Run(tc.name+"/"+lvl.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					res, _, err := prg.Eval(act)
					if err != nil {
						b.Fatal(err)
					}
					if res != tc.want {
						b.Fatalf("got %v, want %v", res, tc.want)
					}
				}
			})
		}
	}
}

func BenchmarkPlan(b *testing.B) {
	env := newCanonicalRuntimeEnv(b)
	for _, tc := range canonicalRuntimeCases {
		unoptAST, _ := compileCaseASTs(b, env, tc)
		b.Run(tc.name+"/M0", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				prg, err := env.Program(unoptAST)
				if err != nil {
					b.Fatal(err)
				}
				if prg == nil {
					b.Fatal("nil program")
				}
			}
		})
	}
}

func BenchmarkPlanAndEval(b *testing.B) {
	env := newCanonicalRuntimeEnv(b)
	for _, tc := range canonicalRuntimeCases {
		unoptAST, _ := compileCaseASTs(b, env, tc)
		act, err := cel.NewActivation(tc.inputs())
		if err != nil {
			b.Fatalf("cel.NewActivation(%s) failed: %v", tc.name, err)
		}
		b.Run(tc.name+"/M0", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				prg, err := env.Program(unoptAST)
				if err != nil {
					b.Fatal(err)
				}
				res, _, err := prg.Eval(act)
				if err != nil {
					b.Fatal(err)
				}
				if res != tc.want {
					b.Fatalf("got %v, want %v", res, tc.want)
				}
			}
		})
	}
}
