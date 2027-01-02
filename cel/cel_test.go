// Copyright 2019 Google LLC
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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"

	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/common/env"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/interpreter"
	"cel.dev/cel-go/parser"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
	descpb "google.golang.org/protobuf/types/descriptorpb"
	dynamicpb "google.golang.org/protobuf/types/dynamicpb"
	anypb "google.golang.org/protobuf/types/known/anypb"
	durationpb "google.golang.org/protobuf/types/known/durationpb"
	structpb "google.golang.org/protobuf/types/known/structpb"
	timestamppb "google.golang.org/protobuf/types/known/timestamppb"
	wrapperspb "google.golang.org/protobuf/types/known/wrapperspb"

	proto2pb "cel.dev/cel-go/test/proto2pb"
	proto3pb "cel.dev/cel-go/test/proto3pb"
)

func Test_ExampleWithBuiltins(t *testing.T) {
	// Variables used within this expression environment.
	env, err := NewEnv(
		Variable("i", StringType),
		Variable("you", StringType),
	)
	if err != nil {
		t.Fatalf("environment creation error: %s\n", err)
	}

	// Compile the expression.
	ast, iss := env.Compile(`"Hello " + you + "! I'm " + i + "."`)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}

	// Create the program, and evaluate it against some input.
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("program creation error: %s\n", err)
	}

	// If the Eval() call were provided with cel.EvalOptions(OptTrackState) the details response
	// (2nd return) would be non-nil.
	out, _, err := prg.Eval(
		map[string]any{
			"i":   "CEL",
			"you": "world",
		},
	)
	if err != nil {
		t.Fatalf("runtime error: %s\n", err)
	}

	// Hello world! I'm CEL.
	if out.Equal(types.String("Hello world! I'm CEL.")) != types.True {
		t.Errorf(`got '%v', wanted "Hello world! I'm CEL."`, out.Value())
	}
}

func TestExtendCheckerParity(t *testing.T) {
	// Base environment carrying standard library functions
	baseEnv, err := NewEnv(
		Variable("baseVar", StringType),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	// Extended environment adding child variables (K8s CRD pattern)
	extEnv, err := baseEnv.Extend(
		Variable("value", StringType),
		Variable("oldValue", StringType),
	)
	if err != nil {
		t.Fatalf("baseEnv.Extend() failed: %v", err)
	}

	// Equivalent flat environment created from scratch
	flatEnv, err := NewEnv(
		Variable("baseVar", StringType),
		Variable("value", StringType),
		Variable("oldValue", StringType),
	)
	if err != nil {
		t.Fatalf("flat NewEnv() failed: %v", err)
	}

	testCases := []struct {
		expr string
		vars map[string]any
		want ref.Val
	}{
		{
			expr: `value + " " + oldValue + " " + baseVar`,
			vars: map[string]any{"value": "new", "oldValue": "old", "baseVar": "base"},
			want: types.String("new old base"),
		},
		{
			expr: `size(value) > 0 && [1, 2, 3].exists(x, x > 2)`,
			vars: map[string]any{"value": "test"},
			want: types.True,
		},
	}

	for _, tc := range testCases {
		extAst, extIss := extEnv.Compile(tc.expr)
		if extIss.Err() != nil {
			t.Fatalf("extEnv.Compile(%q) failed: %v", tc.expr, extIss.Err())
		}
		flatAst, flatIss := flatEnv.Compile(tc.expr)
		if flatIss.Err() != nil {
			t.Fatalf("flatEnv.Compile(%q) failed: %v", tc.expr, flatIss.Err())
		}

		if extAst.OutputType().TypeName() != flatAst.OutputType().TypeName() {
			t.Errorf("OutputType mismatch for %q: ext %v, flat %v", tc.expr, extAst.OutputType(), flatAst.OutputType())
		}

		extPrg, err := extEnv.Program(extAst)
		if err != nil {
			t.Fatalf("extEnv.Program() failed: %v", err)
		}
		flatPrg, err := flatEnv.Program(flatAst)
		if err != nil {
			t.Fatalf("flatEnv.Program() failed: %v", err)
		}

		extOut, _, err := extPrg.Eval(tc.vars)
		if err != nil {
			t.Fatalf("extPrg.Eval() failed: %v", err)
		}
		flatOut, _, err := flatPrg.Eval(tc.vars)
		if err != nil {
			t.Fatalf("flatPrg.Eval() failed: %v", err)
		}

		if extOut.Equal(tc.want) != types.True || flatOut.Equal(tc.want) != types.True {
			t.Errorf("Eval result mismatch for %q: ext %v, flat %v, want %v", tc.expr, extOut, flatOut, tc.want)
		}
	}
}

func TestCompile(t *testing.T) {
	prg, err := Compile(`"hello " + name`, Variable("name", StringType))
	if err != nil {
		t.Fatalf("Compile() unexpected error: %v", err)
	}
	out, _, err := prg.Eval(map[string]any{"name": "world"})
	if err != nil {
		t.Fatalf("prg.Eval() unexpected error: %v", err)
	}
	if out.Equal(types.String("hello world")) != types.True {
		t.Errorf(`got '%v', wanted "hello world"`, out.Value())
	}

	// Test compilation error
	_, err = Compile(`1 + "invalid"`)
	if err == nil {
		t.Errorf("Compile() expected error for type mismatch, got nil")
	}
}

func TestEval(t *testing.T) {
	env, err := NewEnv(
		Variable("input", ListType(IntType)),
		CostEstimatorOptions(
			cost.OverloadCostEstimate(overloads.TimestampToYear, estimateTimestampToYear),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	tests := []struct {
		expr string
		in   any
	}{
		{
			expr: `input.size() != 0`,
			in:   map[string]any{"input": []int{1, 2, 3}},
		},
	}
	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("[%d]", i), func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%s) failed: %v", tc.expr, iss.Err())
			}
			ctx := context.Background()
			prgOpts := []ProgramOption{
				CostTracking(testRuntimeCostEstimator{}),
				CostTrackerOptions(
					cost.OverloadTracker(overloads.TimestampToYear, trackTimestampToYear),
				),
				EvalOptions(OptOptimize, OptTrackCost),
				InterruptCheckFrequency(100),
			}
			prg, err := env.Program(ast, prgOpts...)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			for k := range 100 {
				t.Run(fmt.Sprintf("[%d]", k), func(t *testing.T) {
					t.Parallel()
					prg.Eval(tc.in)
					evalCtx, cancel := context.WithTimeout(ctx, time.Minute)
					defer cancel()
					_, _, err := prg.ContextEval(evalCtx, tc.in)
					if err != nil {
						t.Fatalf("prg.ContextEval() failed: %v", err)
					}
				})
			}
		})
	}
}

func TestAbbrevsCompiled(t *testing.T) {
	// Test whether abbreviations successfully resolve at type-check time (compile time).
	env := testEnv(t,
		Abbrevs("qualified.identifier.name"),
		Variable("qualified.identifier.name.first", StringType),
	)
	prg := compile(t, env, `"hello "+ name.first`) // abbreviation resolved here.
	out, _, err := prg.Eval(
		map[string]any{
			"qualified.identifier.name.first": "Jim",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if out.Value() != "hello Jim" {
		t.Errorf("got %v, wanted 'hello Jim'", out)
	}
}

func TestAbbrevsParsed(t *testing.T) {
	// Test whether abbreviations are resolved properly at evaluation time.
	env := testEnv(t,
		Abbrevs("qualified.identifier.name"),
	)
	ast, iss := env.Parse(`"hello " + name.first`)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast) // abbreviation resolved here.
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := prg.Eval(
		map[string]any{
			"qualified.identifier.name": map[string]string{
				"first": "Jim",
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if out.Value() != "hello Jim" {
		t.Errorf("got %v, wanted 'hello Jim'", out)
	}
}

func TestAbbrevsDisambiguation(t *testing.T) {
	env := testEnv(t,
		Abbrevs("external.Expr"),
		Container("google.api.expr.v1alpha1"),
		Types(&exprpb.Expr{}),

		Variable("test", BoolType),
		Variable("external.Expr", StringType),
	)
	// This expression will return either a string or a protobuf Expr value depending on the value
	// of the 'test' argument. The fully qualified type name is used indicate that the protobuf
	// typed 'Expr' should be used rather than the abbreviatation for 'external.Expr'.
	out, err := interpret(t, env, `test ? dyn(Expr) : google.api.expr.v1alpha1.Expr{id: 1}`,
		map[string]any{
			"test":          true,
			"external.Expr": "string expr",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if out.Value() != "string expr" {
		t.Errorf("got %v, wanted 'string expr'", out)
	}
	out, err = interpret(t, env, `test ? dyn(Expr) : google.api.expr.v1alpha1.Expr{id: 1}`,
		map[string]any{
			"test":          false,
			"external.Expr": "wrong expr",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	want := &exprpb.Expr{Id: 1}
	got, err := out.ConvertToNative(reflect.TypeFor[*exprpb.Expr]())
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got.(*exprpb.Expr), want) {
		t.Errorf("got %v, wanted '%v'", out, want)
	}
}

func TestConvertToNativeJSONStructure(t *testing.T) {
	env, err := NewEnv()
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, issues := env.Compile(`{
		"parts": [{"kind": "text"}]
	}`)
	if issues != nil && issues.Err() != nil {
		t.Fatal(issues.Err())
	}

	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}

	result, _, err := prg.Eval(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}

	native, err := result.ConvertToNative(types.JSONValueType)
	if err != nil {
		t.Fatal(err)
	}

	jsonBytes, err := json.Marshal(native)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	want := `{"parts":[{"kind":"text"}]}`
	if string(jsonBytes) != want {
		t.Errorf("json.Marshal() failed, got : %s, wanted ", jsonBytes)
	}
}

func TestCustomEnvError(t *testing.T) {
	env, err := NewCustomEnv(StdLib(), StdLib())
	if err != nil {
		t.Fatalf("NewCustomEnv() failed: %v", err)
	}
	_, iss := compileOrError(t, env, "a.b.c == true")
	if iss == nil {
		t.Error("got successful compile, expected error for duplicate function declarations.")
	}
}

func TestCustomEnv(t *testing.T) {
	env, err := NewCustomEnv(Variable("a.b.c", BoolType))
	if err != nil {
		t.Fatalf("NewCustomEnv(a.b.c:bool) failed: %v", err)
	}
	t.Run("err", func(t *testing.T) {
		_, iss := compileOrError(t, env, "a.b.c == true")
		if iss == nil {
			t.Error("got successful compile, expected error for missing operator '_==_'")
		}
	})

	t.Run("ok", func(t *testing.T) {
		out, err := interpret(t, env, "a.b.c", map[string]any{"a.b.c": true})
		if err != nil {
			t.Fatal(err)
		}
		if out != types.True {
			t.Errorf("got '%v', wanted 'true'", out.Value())
		}
	})
}

func TestExtendStdlibFunction(t *testing.T) {
	env := testEnv(t,
		Function(overloads.Contains,
			MemberOverload("bytes_contains_bytes", []*Type{BytesType, BytesType}, BoolType,
				BinaryBinding(func(bstr, bsub ref.Val) ref.Val {
					return types.Bool(bytes.Contains([]byte(bstr.(types.Bytes)), []byte(bsub.(types.Bytes))))
				}))),
	)
	prg := compile(t, env, `b'string'.contains(b'tri') && 'string'.contains('tri')`)
	out, _, err := prg.Eval(NoVars())
	if err != nil {
		t.Fatalf("contains check errored: %v", err)
	}
	if out != types.True {
		t.Errorf("contains check got %v, wanted true", out)
	}
}

func TestSubsetStdLib(t *testing.T) {
	env, err := NewCustomEnv(
		StdLib(StdLibSubset(
			&env.LibrarySubset{
				IncludeMacros: []string{"has"},
				IncludeFunctions: []*env.Function{
					{Name: operators.Equals},
					{Name: operators.NotEquals},
					{Name: operators.LogicalAnd},
					{Name: operators.LogicalOr},
					{Name: operators.LogicalNot},
					{Name: overloads.Size, Overloads: []*env.Overload{{ID: "list_size"}}},
				},
			},
		)))
	if err != nil {
		t.Fatalf("StdLib() subsetting failed: %v", err)
	}
	tests := []struct {
		name     string
		expr     string
		compiles bool
		want     ref.Val
	}{
		{
			name:     "has macro",
			expr:     "!has({}.a)",
			compiles: true,
			want:     types.True,
		},
		{
			name:     "not equals",
			expr:     "has({}.a) != true",
			compiles: true,
			want:     types.True,
		},
		{
			name:     "logical operators",
			expr:     "has({}.a) != true && has({'b': 1}.b) == true",
			compiles: true,
			want:     types.True,
		},
		{
			name:     "list size - allowed",
			expr:     "[1, 2, 3].size()",
			compiles: true,
			want:     types.Int(3),
		},
		{
			name:     "excluded macro",
			expr:     "[1, 2, 3].exists(i, i != 0)",
			compiles: false,
		},
		{
			name:     "string size - not allowed",
			expr:     "'hello'.size()",
			compiles: false,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if tc.compiles && iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			if !tc.compiles && iss.Err() != nil {
				return
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %s", err)
			}
			if out.Equal(tc.want) != types.True {
				t.Errorf("prg.Eval() got %v, wanted %v", out, tc.want)
			}
		})
	}
}

func TestSubsetStdLibError(t *testing.T) {
	_, err := NewCustomEnv(
		StdLib(StdLibSubset(
			env.NewLibrarySubset().AddIncludedMacros("has").AddExcludedMacros("exists")),
		))
	if err == nil || !strings.Contains(err.Error(), "invalid subset") {
		t.Errorf("StdLib() subsetting got %v, wanted error 'invalid subset'", err)
	}
}

func TestSubsetStdLibMerge(t *testing.T) {
	_, err := NewCustomEnv(
		Function("size", MemberOverload("string_size", []*Type{StringType}, IntType)),
		StdLib(StdLibSubset(
			env.NewLibrarySubset().AddIncludedFunctions([]*env.Function{
				{Name: overloads.Size, Overloads: []*env.Overload{{ID: "string_size"}}},
			}...),
		)))
	if err != nil {
		t.Errorf("StdLib() subsetting failed to merge: %v", err)
	}
}

func TestSubsetStdLibMergeError(t *testing.T) {
	_, err := NewCustomEnv(
		Function("size", MemberOverload("string_size", []*Type{StringType}, UintType)),
		StdLib(StdLibSubset(
			env.NewLibrarySubset().AddIncludedFunctions([]*env.Function{
				{Name: overloads.Size, Overloads: []*env.Overload{{ID: "string_size"}}},
			}...),
		)))
	if err == nil || !strings.Contains(err.Error(), "merge failed") {
		t.Errorf("StdLib() subsetting got %v, wanted error 'merge failed'", err)
	}
}

func TestCustomTypes(t *testing.T) {
	reg := types.NewEmptyRegistry()
	env := testEnv(t,
		CustomTypeAdapter(reg),
		CustomTypeProvider(reg),
		Container("google.api.expr.v1alpha1"),
		Types(
			&exprpb.Expr{},
			types.BoolType,
			types.IntType,
			types.StringType),
		Variable("expr", ObjectType("google.api.expr.v1alpha1.Expr")),
	)
	ast, iss := env.Compile(`
		expr == Expr{id: 2,
			call_expr: Expr.Call{
				function: "_==_",
				args: [
					Expr{id: 1, ident_expr: Expr.Ident{ name: "a" }},
					Expr{id: 3, ident_expr: Expr.Ident{ name: "b" }}]
			}}`)
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	if ast.OutputType() != BoolType {
		t.Fatalf("got %v, wanted type bool", ast.OutputType())
	}
	prg, _ := env.Program(ast)
	vars := map[string]any{"expr": &exprpb.Expr{
		Id: 2,
		ExprKind: &exprpb.Expr_CallExpr{
			CallExpr: &exprpb.Expr_Call{
				Function: "_==_",
				Args: []*exprpb.Expr{
					{
						Id: 1,
						ExprKind: &exprpb.Expr_IdentExpr{
							IdentExpr: &exprpb.Expr_Ident{Name: "a"},
						},
					},
					{
						Id: 3,
						ExprKind: &exprpb.Expr_IdentExpr{
							IdentExpr: &exprpb.Expr_Ident{Name: "b"},
						},
					},
				},
			},
		},
	}}
	out, _, _ := prg.Eval(vars)
	if out != types.True {
		t.Errorf("got '%v', wanted 'true'", out.Value())
	}
}

func TestTypeIsolation(t *testing.T) {
	b, err := os.ReadFile("testdata/team.fds")
	if err != nil {
		t.Fatal("can't read fds file: ", err)
	}
	var fds descpb.FileDescriptorSet
	if err = proto.Unmarshal(b, &fds); err != nil {
		t.Fatal("can't unmarshal descriptor data: ", err)
	}

	env := testEnv(t,
		TypeDescs(&fds),
		Variable("myteam", ObjectType("cel.testdata.Team")),
	)
	src := "myteam.members[0].name == 'Cyclops'"
	compile(t, env, src)

	// Ensure that isolated types don't leak through.
	e2 := testEnv(t, Variable("myteam", ObjectType("cel.testdata.Team")))
	_, iss := compileOrError(t, e2, src)
	if iss == nil {
		t.Errorf("wanted compile failure for unknown message.")
	}
}

func TestDynamicProto(t *testing.T) {
	b, err := os.ReadFile("testdata/team.fds")
	if err != nil {
		t.Fatalf("os.ReadFile() failed: %v", err)
	}
	var fds descpb.FileDescriptorSet
	if err = proto.Unmarshal(b, &fds); err != nil {
		t.Fatalf("proto.Unmarshal() failed: %v", err)
	}
	files := (&fds).GetFile()
	fileCopy := make([]any, len(files))
	for i := range files {
		fileCopy[i] = files[i]
	}
	pbFiles, err := protodesc.NewFiles(&fds)
	if err != nil {
		t.Fatalf("protodesc.NewFiles() failed: %v", err)
	}
	e := testEnv(t,
		Container("cel"),
		// The following is identical to registering the FileDescriptorSet;
		// however, it tests a different code path which aggregates individual
		// FileDescriptorProto values together.
		TypeDescs(fileCopy...),
		// Additionally, demonstrate that double registration of files doesn't
		// cause any problems.
		TypeDescs(pbFiles),
	)
	src := `testdata.Team{name: 'X-Men', members: [
		testdata.Mutant{name: 'Jean Grey', level: 20},
		testdata.Mutant{name: 'Cyclops', level: 7},
		testdata.Mutant{name: 'Storm', level: 7},
		testdata.Mutant{name: 'Wolverine', level: 11}
	]}`
	ast, iss := e.Compile(src)
	if iss.Err() != nil {
		t.Fatalf("env.Compile(%s) failed: %v", src, iss.Err())
	}
	prg, err := e.Program(ast, EvalOptions(OptOptimize))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	out, _, err := prg.Eval(NoVars())
	if err != nil {
		t.Fatalf("program.Eval() failed: %v", err)
	}
	obj, ok := out.(traits.Indexer)
	if !ok {
		t.Fatalf("unable to convert output to object: %v", out)
	}
	if obj.Get(types.String("name")).Equal(types.String("X-Men")) == types.False {
		t.Fatalf("got field 'name' %v, wanted X-Men", obj.Get(types.String("name")))
	}
}

func TestDynamicProtoFileDescriptors(t *testing.T) {
	b, err := os.ReadFile("testdata/team.fds")
	if err != nil {
		t.Fatalf("os.ReadFile() failed: %v", err)
	}
	var fds descpb.FileDescriptorSet
	if err = proto.Unmarshal(b, &fds); err != nil {
		t.Fatalf("proto.Unmarshal() failed: %v", err)
	}
	files := (&fds).GetFile()
	fileCopy := make([]any, len(files))
	for i := range files {
		fileCopy[i] = files[i]
	}
	pbFiles, err := protodesc.NewFiles(&fds)
	if err != nil {
		t.Fatalf("protodesc.NewFiles() failed: %v", err)
	}
	desc, err := pbFiles.FindDescriptorByName("cel.testdata.Mutant")
	if err != nil {
		t.Fatalf("pbFiles.FindDescriptorByName() could not find Mutant: %v", err)
	}
	msgDesc, ok := desc.(protoreflect.MessageDescriptor)
	if !ok {
		t.Fatalf("desc not convertible to MessageDescriptor: %T", desc)
	}
	wolverine := dynamicpb.NewMessage(msgDesc)
	wolverine.ProtoReflect().Set(msgDesc.Fields().ByName("name"), protoreflect.ValueOfString("Wolverine"))
	env := testEnv(t,
		// The following is identical to registering the FileDescriptorSet;
		// however, it tests a different code path which aggregates individual
		// FileDescriptorProto values together.
		TypeDescs(fileCopy...),
		Variable("mutant", ObjectType("cel.testdata.Mutant")),
	)
	src := `has(mutant.name) && mutant.name == 'Wolverine'`
	ast, iss := env.Compile(src)
	if iss.Err() != nil {
		t.Fatalf("env.Compile(%s) failed: %v", src, iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptOptimize))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	out, _, err := prg.Eval(map[string]any{
		"mutant": wolverine,
	})
	if err != nil {
		t.Fatalf("program.Eval() failed: %v", err)
	}
	obj, ok := out.(types.Bool)
	if !ok {
		t.Fatalf("unable to convert output to object: %v", out)
	}
	if obj != types.True {
		t.Errorf("got %v, wanted true", out)
	}
}

func TestGlobalVars(t *testing.T) {
	env := testEnv(t,
		Variable("attrs", MapType(StringType, DynType)),
		Variable("default", DynType),
		Function("get",
			MemberOverload("get_map", []*Type{MapType(StringType, DynType), StringType, DynType}, DynType,
				FunctionBinding(func(args ...ref.Val) ref.Val {
					attrs, ok := args[0].(traits.Mapper)
					if !ok {
						return types.NewErr(
							"invalid operand of type '%v' to obj.get(key, def)",
							args[0].Type())
					}
					key := args[1]
					defVal := args[2]
					if attrs.Contains(key) == types.True {
						return attrs.Get(key)
					}
					return defVal
				}),
			),
		),
	)
	ast, iss := env.Compile(`attrs.get("first", attrs.get("second", default))`)
	if iss.Err() != nil {
		t.Fatalf("e.Parse() failed: %v", iss.Err())
	}

	// Global variables can be configured as a ProgramOption and optionally overridden on Eval.
	// Add a previous globals map to confirm the order of shadowing and a final empty global
	// map to show that globals are not clobbered.
	prg, err := env.Program(ast,
		Globals(map[string]any{
			"default": "shadow me",
		}),
		Globals(map[string]any{
			"default": "third",
		}),
		Globals(map[string]any{}),
	)
	if err != nil {
		t.Fatalf("e.Program() failed: %v", err)
	}

	t.Run("bad_attrs", func(t *testing.T) {
		out, _, err := prg.Eval(map[string]any{
			"attrs": []string{"one", "two"},
		})
		if err == nil {
			t.Errorf("prg.Eval() of incorrect arg type invoked function, wanted error, got %v", out)
		}
	})

	t.Run("global_default", func(t *testing.T) {
		vars := map[string]any{
			"attrs": map[string]any{},
		}
		out, _, err := prg.Eval(vars)
		if err != nil {
			t.Fatalf("prg.Eval() failed: %v", err)
		}
		if out.Equal(types.String("third")) != types.True {
			t.Errorf("got '%v', expected 'third'.", out.Value())
		}
	})

	t.Run("attrs_alt", func(t *testing.T) {
		vars := map[string]any{
			"attrs": map[string]any{"second": "yep"}}
		out, _, err := prg.Eval(vars)
		if err != nil {
			t.Fatalf("prg.Eval(vars) failed: %v", err)
		}
		if out.Equal(types.String("yep")) != types.True {
			t.Errorf("got '%v', expected 'yep'.", out.Value())
		}
	})

	t.Run("local_default", func(t *testing.T) {
		vars := map[string]any{
			"attrs":   map[string]any{},
			"default": "fourth"}
		out, _, _ := prg.Eval(vars)
		if out.Equal(types.String("fourth")) != types.True {
			t.Errorf("got '%v', expected 'fourth'.", out.Value())
		}
	})
}

func TestMacroSubset(t *testing.T) {
	// Only enable the 'has' macro rather than all parser macros.
	env := testEnv(t,
		ClearMacros(), Macros(HasMacro),
		Variable("name", MapType(StringType, StringType)),
	)
	out, err := interpret(t, env, `has(name.first)`,
		map[string]any{
			"name": map[string]string{
				"first": "Jim",
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	if out != types.True {
		t.Errorf("got %v, wanted true", out)
	}
	out, err = interpret(t, env, `[1, 2].all(i, i > 0)`, NoVars())
	if err == nil {
		t.Errorf("got %v, wanted err", out)
	}
}

func TestCustomMacro(t *testing.T) {
	joinMacro := NewReceiverMacro("join", 1,
		func(meh MacroExprHelper, iterRange *exprpb.Expr, args []*exprpb.Expr) (*exprpb.Expr, *Error) {
			delim := args[0]
			iterIdent := meh.Ident("__iter__")
			accuIdent := meh.AccuIdent()
			accuInit := meh.LiteralString("")
			condition := meh.LiteralBool(true)
			step := meh.GlobalCall(
				// __result__.size() > 0 ? __result__  + delim + __iter__ : __iter__
				operators.Conditional,
				meh.GlobalCall(operators.Greater, meh.ReceiverCall("size", accuIdent), meh.LiteralInt(0)),
				meh.GlobalCall(operators.Add, meh.GlobalCall(operators.Add, accuIdent, delim), iterIdent),
				iterIdent)
			return meh.Fold(
				"__iter__",
				iterRange,
				accuIdent.GetIdentExpr().GetName(),
				accuInit,
				condition,
				step,
				accuIdent), nil
		})
	env := testEnv(t, Macros(joinMacro))
	ast, iss := env.Compile(`['hello', 'cel', 'friend'].join(',')`)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptExhaustiveEval))
	if err != nil {
		t.Fatalf("program creation error: %s\n", err)
	}
	out, _, err := prg.Eval(NoVars())
	if err != nil {
		t.Fatal(err)
	}
	if out.Equal(types.String("hello,cel,friend")) != types.True {
		t.Errorf("got %v, wanted 'hello,cel,friend'", out)
	}
}

func TestMacroInterop(t *testing.T) {
	existsOneMacro := NewReceiverMacro("exists_one", 2,
		func(meh MacroExprHelper, iterRange *exprpb.Expr, args []*exprpb.Expr) (*exprpb.Expr, *Error) {
			return ExistsOneMacroExpander(meh, iterRange, args)
		})
	transformMacro := NewReceiverMacro("transform", 2,
		func(meh MacroExprHelper, iterRange *exprpb.Expr, args []*exprpb.Expr) (*exprpb.Expr, *Error) {
			return MapMacroExpander(meh, iterRange, args)
		})
	filterMacro := NewReceiverMacro("filter", 2,
		func(meh MacroExprHelper, iterRange *exprpb.Expr, args []*exprpb.Expr) (*exprpb.Expr, *Error) {
			return FilterMacroExpander(meh, iterRange, args)
		})
	pairMacro := NewGlobalMacro("pair", 2,
		func(meh MacroExprHelper, iterRange *exprpb.Expr, args []*exprpb.Expr) (*exprpb.Expr, *Error) {
			return meh.NewMap(meh.NewMapEntry(args[0], args[1], false)), nil
		})
	getMacro := NewReceiverMacro("get", 2,
		func(meh MacroExprHelper, target *exprpb.Expr, args []*exprpb.Expr) (*exprpb.Expr, *Error) {
			return meh.GlobalCall(
				operators.Conditional,
				meh.PresenceTest(meh.Copy(target), args[0].GetIdentExpr().GetName()),
				meh.Select(meh.Copy(target), args[0].GetIdentExpr().GetName()),
				meh.Copy(args[1]),
			), nil
		})
	env := testEnv(t, Macros(existsOneMacro, transformMacro, filterMacro, pairMacro, getMacro))
	tests := []struct {
		expr string
		out  ref.Val
	}{
		{
			expr: `['tr', 's', 'fri'].filter(i, i.size() > 1).transform(i, i + 'end').exists_one(i, i == 'friend')`,
			out:  types.True,
		},
		{
			expr: `pair('a', 'b')`,
			out:  types.DefaultTypeAdapter.NativeToValue(map[string]string{"a": "b"}),
		},
		{
			expr: `{}.get(a, 'default')`,
			out:  types.String("default"),
		},
		{
			expr: `{'a': 'b'}.get(a, 'default')`,
			out:  types.String("b"),
		},
	}

	for _, tst := range tests {
		ast, iss := env.Compile(tst.expr)
		if iss.Err() != nil {
			t.Fatal(iss.Err())
		}
		prg, err := env.Program(ast, EvalOptions(OptExhaustiveEval))
		if err != nil {
			t.Fatalf("program creation error: %s\n", err)
		}
		out, _, err := prg.Eval(NoVars())
		if err != nil {
			t.Fatal(err)
		}
		if out.Equal(tst.out) != types.True {
			t.Errorf("got %v, wanted %v", out, tst.out)
		}
	}
}

func TestMacroModern(t *testing.T) {
	existsOneMacro := ReceiverMacro("exists_one", 2, parser.MakeExistsOne)
	transformMacro := ReceiverMacro("transform", 2, parser.MakeMap)
	filterMacro := ReceiverMacro("filter", 2, parser.MakeFilter)
	pairMacro := GlobalMacro("pair", 2,
		func(mef MacroExprFactory, iterRange celast.Expr, args []celast.Expr) (celast.Expr, *Error) {
			return mef.NewMap(mef.NewMapEntry(args[0], args[1], false)), nil
		})
	getMacro := ReceiverMacro("get", 2,
		func(mef MacroExprFactory, target celast.Expr, args []celast.Expr) (celast.Expr, *Error) {
			return mef.NewCall(
				operators.Conditional,
				mef.NewPresenceTest(mef.Copy(target), args[0].AsIdent()),
				mef.NewSelect(mef.Copy(target), args[0].AsIdent()),
				mef.Copy(args[1]),
			), nil
		})
	env := testEnv(t, Macros(existsOneMacro, transformMacro, filterMacro, pairMacro, getMacro))
	tests := []struct {
		expr string
		out  ref.Val
	}{
		{
			expr: `['tr', 's', 'fri'].filter(i, i.size() > 1).transform(i, i + 'end').exists_one(i, i == 'friend')`,
			out:  types.True,
		},
		{
			expr: `pair('a', 'b')`,
			out:  types.DefaultTypeAdapter.NativeToValue(map[string]string{"a": "b"}),
		},
		{
			expr: `{}.get(a, 'default')`,
			out:  types.String("default"),
		},
		{
			expr: `{'a': 'b'}.get(a, 'default')`,
			out:  types.String("b"),
		},
	}

	for _, tst := range tests {
		ast, iss := env.Compile(tst.expr)
		if iss.Err() != nil {
			t.Fatal(iss.Err())
		}
		prg, err := env.Program(ast, EvalOptions(OptExhaustiveEval))
		if err != nil {
			t.Fatalf("program creation error: %s\n", err)
		}
		out, _, err := prg.Eval(NoVars())
		if err != nil {
			t.Fatal(err)
		}
		if out.Equal(tst.out) != types.True {
			t.Errorf("got %v, wanted %v", out, tst.out)
		}
	}
}

func TestCustomExistsMacro(t *testing.T) {
	env := testEnv(t,
		Variable("attr", MapType(StringType, BoolType)),
		Macros(
			NewGlobalVarArgMacro("kleeneOr",
				func(meh MacroExprHelper, unused *exprpb.Expr, args []*exprpb.Expr) (*exprpb.Expr, *Error) {
					inputs := meh.NewList(args...)
					eqOne, err := ExistsMacroExpander(meh, inputs, []*exprpb.Expr{
						meh.Ident("__iter__"),
						meh.GlobalCall(operators.Equals, meh.Ident("__iter__"), meh.LiteralInt(1)),
					})
					if err != nil {
						return nil, err
					}
					eqZero, err := ExistsMacroExpander(meh, meh.Copy(inputs), []*exprpb.Expr{
						meh.Ident("__iter__"),
						meh.GlobalCall(operators.Equals, meh.Ident("__iter__"), meh.LiteralInt(0)),
					})
					if err != nil {
						return nil, err
					}
					return meh.GlobalCall(
						operators.Conditional,
						eqOne,
						meh.LiteralInt(1),
						meh.GlobalCall(
							operators.Conditional,
							eqZero,
							meh.LiteralInt(0),
							meh.LiteralInt(-1),
						),
					), nil
				},
			),
			NewGlobalMacro("kleeneEq", 2,
				func(meh MacroExprHelper, unused *exprpb.Expr, args []*exprpb.Expr) (*exprpb.Expr, *Error) {
					attr := args[0]
					value := args[1]
					hasAttr, err := HasMacroExpander(meh, nil, []*exprpb.Expr{meh.Copy(attr)})
					if err != nil {
						return nil, err
					}
					return meh.GlobalCall(
						operators.Conditional,
						meh.GlobalCall(operators.LogicalNot, hasAttr),
						meh.LiteralInt(0),
						meh.GlobalCall(
							operators.Conditional,
							meh.GlobalCall(operators.Equals, attr, value),
							meh.LiteralInt(1),
							meh.LiteralInt(-1),
						),
					), nil
				},
			),
		),
	)
	prg := compile(t, env, "kleeneOr(kleeneEq(attr.value, true), kleeneOr(0, 1, 1)) == 1")
	out, _, err := prg.Eval(map[string]any{"attr": map[string]bool{"value": false}})
	if err != nil {
		t.Errorf("prg.Eval() got %v, wanted non-error", err)
	}
	if out != types.True {
		t.Errorf("prg.Eval() got %v, wanted true", out)
	}
}

func TestAstIsChecked(t *testing.T) {
	env := testEnv(t)
	ast, iss := env.Compile("true")
	if iss.Err() != nil {
		t.Fatalf("e.Compile('true') failed: %v", iss.Err())
	}
	if !ast.IsChecked() {
		t.Error("got ast.IsChecked() 'false', wanted 'true'.")
	}
	ce, err := AstToCheckedExpr(ast)
	if err != nil {
		t.Fatalf("AstToCheckedExpr(%v) failed: %v", ast, err)
	}
	ast2 := CheckedExprToAst(ce)
	if !ast2.IsChecked() {
		t.Error("got ast2.IsChecked() 'false', wanted 'true'")
	}
	if !proto.Equal(ast.Expr(), ast2.Expr()) {
		t.Errorf("AST exprs did not roundtrip properly: ast1: %v, ast2: %v", ast, ast2)
	}
}

func TestExhaustiveEval(t *testing.T) {
	env := testEnv(t,
		Variable("k", StringType),
		Variable("v", BoolType),
	)
	ast, iss := env.Compile(`{k: true}[k] || v != false`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptExhaustiveEval))
	if err != nil {
		t.Fatalf("env.Program() failed: %s\n", err)
	}
	out, details, err := prg.Eval(
		map[string]any{
			"k": "key",
			"v": true})
	if err != nil {
		t.Fatalf("runtime error: %s\n", err)
	}
	if out != types.True {
		t.Errorf("got '%v', expected 'true'", out.Value())
	}

	// Test to see whether 'v != false' was resolved to a value.
	// With short-circuiting it normally wouldn't be.
	s := details.State()
	lhsVal, found := s.Value(ast.Expr().GetCallExpr().GetArgs()[0].Id)
	if !found {
		t.Error("got not found, wanted evaluation of left hand side expression.")
		return
	}
	if lhsVal != types.True {
		t.Errorf("got '%v', expected 'true'", lhsVal)
	}
	rhsVal, found := s.Value(ast.Expr().GetCallExpr().GetArgs()[1].Id)
	if !found {
		t.Error("got not found, wanted evaluation of right hand side expression.")
		return
	}
	if rhsVal != types.True {
		t.Errorf("got '%v', expected 'true'", rhsVal)
	}
}

func TestContextEval(t *testing.T) {
	env := testEnv(t, Variable("items", ListType(IntType)))
	ast, iss := env.Compile("items.map(i, i * 2).filter(i, i >= 50).size()")
	if iss.Err() != nil {
		t.Fatalf("env.Compile(expr) failed: %v", iss.Err())
	}
	const interruptCheckFrequency = 100
	prg, err := env.Program(ast, EvalOptions(OptOptimize|OptTrackState), InterruptCheckFrequency(interruptCheckFrequency))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}

	ctx := context.TODO()
	items := make([]int64, 2000)
	for i := range int64(2000) {
		items[i] = i
	}
	out, _, err := prg.ContextEval(ctx, map[string]any{"items": items})
	if err != nil {
		t.Fatalf("prg.ContextEval() failed: %v", err)
	}
	if out != types.Int(1975) {
		t.Errorf("prg.ContextEval() got %v, wanted 1975", out)
	}

	// Interrupt the evaluation using a deadline which has already elapsed. Relying on a short
	// timeout is inherently racy since the evaluation may complete before the deadline timer
	// fires, whereas an elapsed deadline closes the context's done channel immediately. The
	// input list is sized well beyond the interrupt check frequency to ensure the interrupt is
	// observed mid-comprehension rather than after the evaluation completes.
	interruptItems := make([]int64, interruptCheckFrequency*100)
	for i := range interruptItems {
		interruptItems[i] = int64(i)
	}
	evalCtx, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Minute))
	defer cancel()

	out, _, err = prg.ContextEval(evalCtx, map[string]any{"items": interruptItems})
	if err == nil {
		t.Errorf("Got result %v, wanted timeout error", out)
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Got %v, wanted context deadline exceeded", err)
	}
	if err != nil && !strings.Contains(err.Error(), "operation interrupted") {
		t.Errorf("Got %v, wanted error containing 'operation interrupted'", err)
	}
}

func TestContextEvalUnknowns(t *testing.T) {
	env, err := NewEnv(
		Variable("groups", ListType(IntType)),
		Variable("id", IntType),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	pvars, err := PartialVars(
		map[string]any{
			"groups": []int{1, 2, 3},
		},
		AttributePattern("id"),
	)
	if err != nil {
		t.Fatalf("PartialVars() failed: %v", err)
	}

	ast, iss := env.Compile(`groups.exists(t, t == id)`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}

	prg, err := env.Program(ast, EvalOptions(OptTrackState, OptPartialEval), InterruptCheckFrequency(100))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}

	out, _, err := prg.Eval(pvars)
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	ctxOut, _, err := prg.ContextEval(context.Background(), pvars)
	if err != nil {
		t.Fatalf("prg.ContextEval() failed: %v", err)
	}
	if !reflect.DeepEqual(out, ctxOut) {
		t.Errorf("got %v, wanted %v", out, ctxOut)
	}
}

func BenchmarkContextEvalScalar(b *testing.B) {
	env := testEnv(b, Variable("x", IntType))
	ast, iss := env.Compile("x > 5")
	if iss.Err() != nil {
		b.Fatal(iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptOptimize), InterruptCheckFrequency(1))
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(b.Context())
	defer cancel()
	input := map[string]any{"x": types.Int(9)}
	b.ReportAllocs()
	for b.Loop() {
		if out, _, err := prg.ContextEval(ctx, input); err != nil || out != types.True {
			b.Fatalf("ContextEval() = %v, %v, want true, nil", out, err)
		}
	}
}

func BenchmarkContextEval(b *testing.B) {
	env := testEnv(b,
		Variable("items", ListType(IntType)),
	)
	ast, iss := env.Compile("items.map(i, i * 2).filter(i, i >= 50).size()")
	if iss.Err() != nil {
		b.Fatalf("env.Compile(expr) failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptOptimize), InterruptCheckFrequency(200))
	if err != nil {
		b.Fatalf("env.Program() failed: %v", err)
	}

	ctx := context.TODO()
	items := make([]int64, 100)
	for i := range int64(100) {
		items[i] = i
	}
	for b.Loop() {
		out, _, err := prg.ContextEval(ctx, map[string]any{"items": items})
		if err != nil {
			b.Fatalf("prg.ContextEval() failed: %v", err)
		}
		if out != types.Int(75) {
			b.Errorf("prg.ContextEval() got %v, wanted 75", out)
		}
	}
}

func TestEvalRecover(t *testing.T) {
	e := testEnv(t,
		Function("panic",
			Overload("global_panic", []*Type{}, BoolType,
				FunctionBinding(func(args ...ref.Val) ref.Val {
					panic("watch me recover")
				}),
			),
		),
	)
	// Test standard evaluation.
	pAst, iss := e.Parse("panic()")
	if iss.Err() != nil {
		t.Fatalf("e.Parse('panic()') failed: %v", iss.Err())
	}
	prgm, err := e.Program(pAst)
	if err != nil {
		t.Fatalf("e.Program(Ast) failed: %v", err)
	}
	_, _, err = prgm.Eval(map[string]any{})
	if err.Error() != "internal error: watch me recover" {
		t.Errorf("got '%v', wanted 'internal error: watch me recover'", err)
	}
	// Test the factory-based evaluation.
	prgm, _ = e.Program(pAst, EvalOptions(OptTrackState))
	_, _, err = prgm.Eval(map[string]any{})
	if err.Error() != "internal error: watch me recover" {
		t.Errorf("got '%v', wanted 'internal error: watch me recover'", err)
	}
}

func TestNilProgram(t *testing.T) {
	var prg Program = (*prog)(nil)

	if _, _, err := prg.Eval(NoVars()); err == nil || !strings.Contains(err.Error(), "program is nil") {
		t.Errorf("prg.Eval() got error %v, wanted error containing 'program is nil'", err)
	}

	if _, _, err := prg.ContextEval(context.Background(), NoVars()); err == nil || !strings.Contains(err.Error(), "program is nil") {
		t.Errorf("prg.ContextEval() got error %v, wanted error containing 'program is nil'", err)
	}

	res := <-prg.ConcurrentEval(context.Background(), NoVars())
	if res.Err == nil || !strings.Contains(res.Err.Error(), "program is nil") {
		t.Errorf("prg.ConcurrentEval() got error %v, wanted error containing 'program is nil'", res.Err)
	}
}

func TestResidualAst(t *testing.T) {
	env := testEnv(t,
		Variable("x", IntType),
		Variable("y", IntType),
	)
	unkVars := env.UnknownVars()
	ast, iss := env.Parse(`x < 10 && (y == 0 || 'hello' != 'goodbye')`)
	if iss.Err() != nil {
		t.Fatalf("env.Parse() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast,
		EvalOptions(OptTrackState, OptPartialEval),
	)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	out, det, err := prg.Eval(unkVars)
	if !types.IsUnknown(out) {
		t.Fatalf("got %v, expected unknown", out)
	}
	if err != nil {
		t.Fatal(err)
	}
	residual, err := env.ResidualAst(ast, det)
	if err != nil {
		t.Fatal(err)
	}
	expr, err := AstToString(residual)
	if err != nil {
		t.Fatal(err)
	}
	if expr != "x < 10" {
		t.Errorf("got expr: %s, wanted x < 10", expr)
	}
}

func TestResidualAstComplex(t *testing.T) {
	env := testEnv(t,
		Variable("resource.name", StringType),
		Variable("request.time", TimestampType),
		Variable("request.auth.claims", MapType(StringType, StringType)),
	)
	unkVars, _ := PartialVars(
		map[string]any{
			"resource.name": "bucket/my-bucket/objects/private",
			"request.auth.claims": map[string]string{
				"email_verified": "true",
			},
		},
		AttributePattern("request.auth.claims").QualString("email"),
	)
	ast, iss := env.Compile(
		`resource.name.startsWith("bucket/my-bucket") &&
		 bool(request.auth.claims.email_verified) == true &&
		 request.auth.claims.email == "wiley@acme.co"`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast,
		EvalOptions(OptTrackState, OptPartialEval),
	)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	out, det, err := prg.Eval(unkVars)
	if !types.IsUnknown(out) {
		t.Fatalf("got %v, expected unknown", out)
	}
	if err != nil {
		t.Fatal(err)
	}
	residual, err := env.ResidualAst(ast, det)
	if err != nil {
		t.Fatal(err)
	}
	expr, err := AstToString(residual)
	if err != nil {
		t.Fatal(err)
	}
	if expr != `request.auth.claims.email == "wiley@acme.co"` {
		t.Errorf("got expr: %s, wanted request.auth.claims.email == \"wiley@acme.co\"", expr)
	}
}

func TestResidualAstMacros(t *testing.T) {
	tests := []struct {
		env      *Env
		in       map[string]any
		unks     []*interpreter.AttributePattern
		expr     string
		residual string
	}{
		{
			env: testEnv(t,
				Variable("x", ListType(IntType)),
				Variable("y", IntType),
				EnableMacroCallTracking()),
			in:       map[string]any{"y": 11},
			unks:     []*interpreter.AttributePattern{AttributePattern("x")},
			expr:     `x.exists(i, i < 10) && [11, 12, 13].all(i, i in [y, 12, 13])`,
			residual: `x.exists(i, i < 10)`,
		},
		{
			env: testEnv(t,
				Variable("bar", MapType(StringType, DynType)),
				Variable("foo", MapType(StringType, DynType)),
				EnableMacroCallTracking()),
			in: map[string]any{"foo": map[string]any{"a": "b"}},
			unks: []*interpreter.AttributePattern{
				AttributePattern("bar").QualString("baz").Wildcard(),
			},
			expr:     `foo.exists(t, t == bar.baz.x)`,
			residual: `{"a": "b"}.exists(t, t == bar.baz.x)`,
		},
	}

	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("[%d]", i), func(t *testing.T) {
			env := tc.env
			unkVars, err := PartialVars(tc.in, tc.unks...)
			if err != nil {
				t.Fatalf("PartialVars() failed: %v", err)
			}
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile() failed: %v", iss.Err())
			}
			prg, err := env.Program(ast, EvalOptions(OptTrackState, OptPartialEval))
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, det, err := prg.Eval(unkVars)
			if !types.IsUnknown(out) {
				t.Fatalf("got %v, expected unknown", out)
			}
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			residual, err := env.ResidualAst(ast, det)
			if err != nil {
				t.Fatalf("env.ResidualAst() failed: %v", err)
			}
			expr, err := AstToString(residual)
			if err != nil {
				t.Fatalf("AstToString() failed: %v", err)
			}
			if expr != tc.residual {
				t.Errorf("got expr: %s, wanted %s", expr, tc.residual)
			}
		})
	}
}

func TestResidualAstNil(t *testing.T) {
	env := testEnv(t)
	ast, err := env.ResidualAst(nil, nil)
	if err == nil || !strings.Contains(err.Error(), "unsupported expr") {
		t.Errorf("env.ResidualAst() got (%v, %v) wanted unsupported expr error", ast, err)
	}
}

func BenchmarkEvalOptions(b *testing.B) {
	env := testEnv(b,
		Variable("ai", IntType),
		Variable("ar", MapType(StringType, StringType)),
	)
	ast, _ := env.Compile("ai == 20 || ar['foo'] == 'bar'")
	vars := map[string]any{
		"ai": 2,
		"ar": map[string]string{
			"foo": "bar",
		},
	}

	opts := map[string]EvalOption{
		"track-state":     OptTrackState,
		"exhaustive-eval": OptExhaustiveEval,
		"optimize":        OptOptimize,
	}
	for k, opt := range opts {
		b.Run(k, func(bb *testing.B) {
			prg, err := env.Program(ast, EvalOptions(opt))
			if err != nil {
				b.Fatalf("env.Program() failed: %v", err)
			}
			b.ResetTimer()
			b.ReportAllocs()
			for bb.Loop() {
				_, _, err := prg.Eval(vars)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestEnvExtension(t *testing.T) {
	env := testEnv(t,
		Container("google.api.expr.v1alpha1"),
		Types(&exprpb.Expr{}),
		Variable("expr", ObjectType("google.api.expr.v1alpha1.Expr")),
		Variable("m", MapType(TypeParamType("K"), TypeParamType("V"))),
		OptionalTypes(),
	)
	e2, err := env.Extend(
		CustomTypeAdapter(types.DefaultTypeAdapter),
		Types(&proto3pb.TestAllTypes{}),
		OptionalTypes(),
		OptionalTypes(),
		OptionalTypes(),
	)
	if err != nil {
		t.Fatalf("env.Extend() failed: %v", err)
	}
	if env == e2 {
		t.Error("got object equality, wanted separate objects")
	}
	if env.TypeAdapter() == e2.TypeAdapter() {
		t.Error("got the same type adapter, wanted isolated instances.")
	}
	if env.TypeProvider() == e2.TypeProvider() {
		t.Error("got the same type provider, wanted isolated instances.")
	}
	e3, err := e2.Extend(OptionalTypes())
	if err != nil {
		t.Fatalf("env.Extend() failed: %v", err)
	}
	if e2.TypeAdapter() != e3.TypeAdapter() {
		t.Error("got different type adapters, wanted immutable adapter reference")
	}
	if e2.TypeProvider() == e3.TypeProvider() {
		t.Error("got the same type provider, wanted isolated instances.")
	}
}

func TestEnvExtensionIsolation(t *testing.T) {
	baseEnv := testEnv(t,
		Container("google.expr"),
		Variable("age", IntType),
		Variable("gender", StringType),
		Variable("country", StringType),
	)
	env1, err := baseEnv.Extend(
		Types(&proto2pb.TestAllTypes{}),
		Variable("name", StringType),
	)
	if err != nil {
		t.Fatal(err)
	}
	env2, err := baseEnv.Extend(
		Types(&proto3pb.TestAllTypes{}),
		Variable("group", StringType),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, issues := env2.Compile(`size(group) > 10
		&& !has(proto3.test.TestAllTypes{}.single_int32)`)
	if issues.Err() != nil {
		t.Fatal(issues.Err())
	}
	_, issues = env2.Compile(`size(name) > 10`)
	if issues.Err() == nil {
		t.Fatal("env2 contains 'name', but should not")
	}
	_, issues = env2.Compile(`!has(proto2.test.TestAllTypes{}.single_int32)`)
	if issues.Err() == nil {
		t.Fatal("env2 contains 'proto2.test.TestAllTypes', but should not")
	}

	_, issues = env1.Compile(`size(name) > 10
		&& !has(proto2.test.TestAllTypes{}.single_int32)`)
	if issues.Err() != nil {
		t.Fatal(issues.Err())
	}
	_, issues = env1.Compile("size(group) > 10")
	if issues.Err() == nil {
		t.Fatal("env1 contains 'group', but should not")
	}
	_, issues = env1.Compile(`!has(proto3.test.TestAllTypes{}.single_int32)`)
	if issues.Err() == nil {
		t.Fatal("env1 contains 'proto3.test.TestAllTypes', but should not")
	}
}

func TestVariadicLogicalOperators(t *testing.T) {
	env := testEnv(t, variadicLogicalOperatorASTs())
	ast, iss := env.Compile(
		`(false || false || false || false || true) &&
		 (true && true && true && true && false)`)
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program(ast) failed: %v", err)
	}
	out, _, err := prg.Eval(NoVars())
	if err != nil {
		t.Errorf("Eval() got error %v, wanted false", err)
	}
	if out != types.False {
		t.Errorf("Eval() got %v, wanted false", out)
	}
}

func TestCostTrackingWithStateTracking(t *testing.T) {
	// Cost tracking and state tracking install separate observers. Every observer has to see
	// every evaluation step, whichever combination of them is configured.
	env := testEnv(t, Variable("a", StringType))
	ast, iss := env.Compile(`a.startsWith("x") && a.contains("yz")`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	baseline, _ := evalCostAndState(t, env, ast, CostTracking(nil))
	if baseline == 0 {
		t.Fatalf("cost tracking alone reported a cost of 0")
	}
	tests := []struct {
		name       string
		opts       []ProgramOption
		wantState  bool
		wantEqCost bool
	}{
		{name: "cost", opts: []ProgramOption{CostTracking(nil)}, wantEqCost: true},
		{name: "cost and state", opts: []ProgramOption{CostTracking(nil), EvalOptions(OptTrackState)},
			wantState: true, wantEqCost: true},
		{name: "cost and exhaustive", opts: []ProgramOption{CostTracking(nil), EvalOptions(OptExhaustiveEval)},
			wantState: true, wantEqCost: true},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			cost, hasState := evalCostAndState(t, env, ast, tc.opts...)
			if tc.wantEqCost && cost != baseline {
				t.Errorf("actual cost got %d, wanted %d", cost, baseline)
			}
			if hasState != tc.wantState {
				t.Errorf("state tracked got %t, wanted %t", hasState, tc.wantState)
			}
		})
	}
}

// evalCostAndState evaluates the ast and reports the tracked cost along with whether evaluation
// state was recorded.
func evalCostAndState(t *testing.T, env *Env, ast *Ast, opts ...ProgramOption) (uint64, bool) {
	t.Helper()
	prg, err := env.Program(ast, opts...)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	_, det, err := prg.Eval(map[string]any{"a": "xyz-abcdefghij"})
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	cost := det.ActualCost()
	if cost == nil {
		t.Fatalf("det.ActualCost() returned nil")
	}
	state := det.State()
	return *cost, state != nil && len(state.IDs()) != 0
}

func TestParseError(t *testing.T) {
	env := testEnv(t)
	_, iss := env.Parse("invalid & logical_and")
	if iss.Err() == nil {
		t.Fatal("e.Parse('invalid & logical_and') did not error")
	}
}

func TestParseWithMacroTracking(t *testing.T) {
	env := testEnv(t, EnableMacroCallTracking())
	ast, iss := env.Parse("has(a.b) && a.b.exists(c, c < 10)")
	if iss.Err() != nil {
		t.Fatalf("e.Parse() failed: %v", iss.Err())
	}
	pe, err := AstToParsedExpr(ast)
	if err != nil {
		t.Fatalf("AstToParsedExpr(%v) failed: %v", ast, err)
	}
	macroCalls := pe.GetSourceInfo().GetMacroCalls()
	if len(macroCalls) != 2 {
		t.Errorf("got %d macro calls, wanted 2", len(macroCalls))
	}
	callsFound := map[string]bool{"has": false, "exists": false}
	for _, expr := range macroCalls {
		f := expr.GetCallExpr().GetFunction()
		_, found := callsFound[f]
		if !found {
			t.Errorf("Unexpected macro call: %v", expr)
		}
		callsFound[f] = true
	}
	callsWanted := map[string]bool{"has": true, "exists": true}
	if !reflect.DeepEqual(callsFound, callsWanted) {
		t.Errorf("Tracked calls %v, but wanted %v", callsFound, callsWanted)
	}
}

func TestParseAndCheckConcurrently(t *testing.T) {
	env := testEnv(t,
		Container("google.api.expr.v1alpha1"),
		Types(&exprpb.Expr{}),
		Variable("expr", ObjectType("google.api.expr.v1alpha1.Expr")),
	)
	parseAndCheck := func(expr string) {
		_, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("e.Compile('%s') failed: %v", expr, iss.Err())
		}
	}

	const concurrency = 10
	wgDone := sync.WaitGroup{}
	wgDone.Add(concurrency)

	for i := range concurrency {
		go func(i int) {
			defer wgDone.Done()
			parseAndCheck(fmt.Sprintf("expr.id + %d", i))
		}(i)
	}
	wgDone.Wait()
}

func TestCustomInterpreterDecorator(t *testing.T) {
	var lastInstruction interpreter.Interpretable
	optimizeArith := func(i interpreter.Interpretable) (interpreter.Interpretable, error) {
		lastInstruction = i
		// Only optimize the instruction if it is a call.
		call, ok := i.(interpreter.InterpretableCall)
		if !ok {
			return i, nil
		}
		// Only optimize the math functions when they have constant arguments.
		switch call.Function() {
		case operators.Add,
			operators.Subtract,
			operators.Multiply,
			operators.Divide:
			// These are all binary operators so they should have to arguments
			args := call.Args()
			_, lhsIsConst := args[0].(interpreter.InterpretableConst)
			_, rhsIsConst := args[1].(interpreter.InterpretableConst)
			// When the values are constant then the call can be evaluated with
			// an empty activation and the value returns as a constant.
			if !lhsIsConst || !rhsIsConst {
				return i, nil
			}
			val := call.Eval(interpreter.EmptyActivation())
			if types.IsError(val) {
				return nil, val.(*types.Err)
			}
			return interpreter.NewConstValue(call.ID(), val), nil
		default:
			return i, nil
		}
	}

	env := testEnv(t, Variable("foo", IntType))
	ast, iss := env.Compile(`foo == -1 + 2 * 3 / 3`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	_, err := env.Program(ast,
		EvalOptions(OptPartialEval),
		CustomDecorator(optimizeArith))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	call, ok := lastInstruction.(interpreter.InterpretableCall)
	if !ok {
		t.Errorf("got %v, expected call", lastInstruction)
	}
	args := call.Args()
	lhs := args[0]
	lastAttr, ok := lhs.(interpreter.InterpretableAttribute)
	if !ok {
		t.Errorf("got %v, wanted attribute", lhs)
	}
	absAttr := lastAttr.Attr().(interpreter.NamespacedAttribute)
	varNames := absAttr.CandidateVariableNames()
	if len(varNames) != 1 || varNames[0] != "foo" {
		t.Errorf("got variables %v, wanted foo", varNames)
	}
	rhs := args[1]
	lastConst, ok := rhs.(interpreter.InterpretableConst)
	if !ok {
		t.Errorf("got %v, wanted constant", rhs)
	}
	// This is the last number produced by the optimization.
	if lastConst.Value().Equal(types.IntOne) == types.False {
		t.Errorf("got %v as the last observed constant, wanted 1", lastConst)
	}
}

func TestCustomInterpreterDecoratorV2(t *testing.T) {
	var lastInstruction interpreter.InterpretableV2
	optimizeArith := func(i interpreter.InterpretableV2) (interpreter.InterpretableV2, error) {
		lastInstruction = i
		// Only optimize the instruction if it is a call.
		call, ok := i.(interpreter.InterpretableCall)
		if !ok {
			return i, nil
		}
		// Only optimize the math functions when they have constant arguments.
		switch call.Function() {
		case operators.Add,
			operators.Subtract,
			operators.Multiply,
			operators.Divide:
			// These are all binary operators so they should have two arguments
			args := call.Args()
			_, lhsIsConst := args[0].(interpreter.InterpretableConst)
			_, rhsIsConst := args[1].(interpreter.InterpretableConst)
			// When the values are constant then the call can be evaluated with
			// an empty activation and the value returns as a constant.
			if !lhsIsConst || !rhsIsConst {
				return i, nil
			}
			val := call.Eval(interpreter.EmptyActivation())
			if types.IsError(val) {
				return nil, val.(*types.Err)
			}
			return interpreter.NewConstValue(call.ID(), val), nil
		default:
			return i, nil
		}
	}

	env := testEnv(t, Variable("foo", IntType))
	ast, iss := env.Compile(`foo == -1 + 2 * 3 / 3`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	_, err := env.Program(ast,
		EvalOptions(OptPartialEval),
		CustomDecoratorV2(optimizeArith))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	call, ok := lastInstruction.(interpreter.InterpretableCall)
	if !ok {
		t.Errorf("got %v, expected call", lastInstruction)
	}
	args := call.Args()
	lhs := args[0]
	lastAttr, ok := lhs.(interpreter.InterpretableAttribute)
	if !ok {
		t.Errorf("got %v, wanted attribute", lhs)
	}
	absAttr := lastAttr.Attr().(interpreter.NamespacedAttribute)
	varNames := absAttr.CandidateVariableNames()
	if len(varNames) != 1 || varNames[0] != "foo" {
		t.Errorf("got variables %v, wanted foo", varNames)
	}
	rhs := args[1]
	lastConst, ok := rhs.(interpreter.InterpretableConst)
	if !ok {
		t.Errorf("got %v, wanted constant", rhs)
	}
	// This is the last number produced by the optimization.
	if lastConst.Value().Equal(types.IntOne) == types.False {
		t.Errorf("got %v as the last observed constant, wanted 1", lastConst)
	}
}

// TestEstimateCostAndRuntimeCost sanity checks that the cost systems are usable from the program API.
func TestEstimateCostAndRuntimeCost(t *testing.T) {
	intList := ListType(IntType)
	zeroCost := cost.FixedCostEstimate(0)
	cases := []struct {
		name  string
		expr  string
		decls []EnvOption
		hints map[string]uint64
		want  cost.CostEstimate
		in    any
	}{
		{
			name: "const",
			expr: `"Hello World!"`,
			want: zeroCost,
			in:   map[string]any{},
		},
		{
			name:  "identity",
			expr:  `input`,
			decls: []EnvOption{Variable("input", intList)},
			want:  cost.FixedCostEstimate(1),
			in:    map[string]any{"input": []int{1, 2}},
		},
		{
			name: "str concat",
			expr: `"abcdefg".contains(str1 + str2)`,
			decls: []EnvOption{
				Variable("str1", StringType),
				Variable("str2", StringType),
			},
			hints: map[string]uint64{"str1": 10, "str2": 10},
			want:  cost.RangedCostEstimate(4, 6),
			in:    map[string]any{"str1": "val1111111", "str2": "val2222222"},
		},
	}

	for _, tst := range cases {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.hints == nil {
				tc.hints = map[string]uint64{}
			}
			envOpts := []EnvOption{
				CostEstimatorOptions(
					cost.OverloadCostEstimate(overloads.TimestampToYear, estimateTimestampToYear),
				),
			}
			envOpts = append(envOpts, tc.decls...)
			env := testEnv(t, envOpts...)
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
			est, err := env.EstimateCost(ast, testCostEstimator{hints: tc.hints})
			if err != nil {
				t.Fatalf("Env.EstimateCost(ast *Ast, estimator cost.Estimator) failed to estimate cost: %s\n", err)
			}
			if est.Min != tc.want.Min || est.Max != tc.want.Max {
				t.Fatalf("Env.EstimateCost(ast *Ast, estimator cost.Estimator) failed to return the right cost interval. Got [%v, %v], wanted [%v, %v]",
					est.Min, est.Max, tc.want.Min, tc.want.Max)
			}

			checkedAst, iss := env.Check(ast)
			if iss.Err() != nil {
				t.Fatalf(`Env.Check(ast *Ast) failed to check expression: %v`, iss.Err())
			}
			// Evaluate expression.
			program, err := env.Program(checkedAst,
				CostTracking(testRuntimeCostEstimator{}),
				CostTrackerOptions(
					cost.OverloadTracker(overloads.TimestampToYear, trackTimestampToYear),
				),
			)
			if err != nil {
				t.Fatalf(`Env.Program(ast *Ast, opts ...ProgramOption) failed to construct program: %v`, err)
			}
			_, details, err := program.Eval(tc.in)
			if err != nil {
				t.Fatalf(`Program.Eval(vars any) failed to evaluate expression: %v`, err)
			}
			actualCost := details.ActualCost()
			if actualCost == nil {
				t.Fatalf(`EvalDetails.ActualCost() got nil for %q cost, wanted non-nil`, tc.expr)
			}

			if est.Min > *actualCost || est.Max < *actualCost {
				t.Errorf("EvalDetails.ActualCost() failed to return a runtime cost %d is the range of estimate cost [%d, %d]", *actualCost,
					est.Min, est.Max)
			}
		})
	}
}

func TestCostLimit(t *testing.T) {
	cases := []struct {
		name      string
		expr      string
		decls     []EnvOption
		costLimit uint64
		in        any
		err       error
	}{
		{
			name: "greater",
			expr: `val1 > val2`,
			decls: []EnvOption{
				Variable("val1", IntType),
				Variable("val2", IntType),
			},
			in:        map[string]any{"val1": 1, "val2": 2},
			costLimit: 10,
		},
		{
			name: "greater - error",
			expr: `val1 > val2`,
			decls: []EnvOption{
				Variable("val1", IntType),
				Variable("val2", IntType),
			},
			in:        map[string]any{"val1": 1, "val2": 2},
			costLimit: 0,
			err:       errors.New("operation cancelled: actual cost limit exceeded"),
		},
	}

	for _, tst := range cases {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			envOpts := []EnvOption{
				CostEstimatorOptions(
					cost.OverloadCostEstimate(overloads.TimestampToYear, estimateTimestampToYear),
				),
			}
			envOpts = append(envOpts, tc.decls...)
			env := testEnv(t, envOpts...)
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%v) failed: %v", tc.expr, iss.Err())
			}
			est, err := env.EstimateCost(ast, testCostEstimator{hints: map[string]uint64{}})
			if err != nil {
				t.Fatalf("Env.EstimateCost(ast *Ast, estimator cost.Estimator) failed to estimate cost: %s\n", err)
			}

			checkedAst, iss := env.Check(ast)
			if iss.Err() != nil {
				t.Fatalf(`Env.Check(ast *Ast) failed to check expression: %v`, iss.Err())
			}
			// Evaluate expression.
			program, err := env.Program(checkedAst,
				CostTracking(testRuntimeCostEstimator{}),
				CostTrackerOptions(
					cost.OverloadTracker(overloads.TimestampToYear, trackTimestampToYear),
				),
				CostLimit(tc.costLimit),
			)
			if err != nil {
				t.Fatalf(`Env.Program(ast *Ast, opts ...ProgramOption) failed to construct program: %v`, err)
			}
			_, details, err := program.Eval(tc.in)
			if err != nil && tc.err == nil {
				t.Fatalf(`Program.Eval(vars any) failed to evaluate expression: %v`, err)
			}
			actualCost := details.ActualCost()
			if actualCost == nil {
				t.Fatalf(`EvalDetails.ActualCost() got nil for %q cost, wanted non-nil`, tc.expr)
			}
			if err == nil {
				if est.Min > *actualCost || est.Max < *actualCost {
					t.Errorf("EvalDetails.ActualCost() failed to return a runtime cost %d is the range of estimate cost [%d, %d]", *actualCost,
						est.Min, est.Max)
				}
			} else {
				if err.Error() != tc.err.Error() {
					t.Fatalf("program.Eval() got error %q, wanted %q", err.Error(), tc.err.Error())
				}
				var cancelErr interpreter.EvalCancelledError
				if !errors.As(err, &cancelErr) {
					t.Fatalf("errors.As(%v, &interpreter.EvalCancelledError{}) = false, wanted true", err)
				}
				if cancelErr.Cause != interpreter.CostLimitExceeded {
					t.Errorf("cancelErr.Cause = %v, wanted %v", cancelErr.Cause, interpreter.CostLimitExceeded)
				}
			}
		})
	}
}

func TestCostLimitExceededCancellation(t *testing.T) {
	const wantMsg = "operation cancelled: actual cost limit exceeded"
	env := testEnv(t,
		Variable("val1", IntType),
		Variable("val2", IntType),
		Function("limit_panic",
			Overload("global_limit_panic", []*Type{}, BoolType,
				FunctionBinding(func(args ...ref.Val) ref.Val {
					panic(cost.LimitExceededError{Message: wantMsg})
				}),
			),
		),
	)

	t.Run("CostLimitOption", func(t *testing.T) {
		ast, iss := env.Compile(`val1 > val2`)
		if iss.Err() != nil {
			t.Fatalf("env.Compile() failed: %v", iss.Err())
		}
		prg, err := env.Program(ast, CostLimit(0))
		if err != nil {
			t.Fatalf("env.Program() failed: %v", err)
		}
		in := map[string]any{"val1": 1, "val2": 2}

		_, _, err = prg.Eval(in)
		if err == nil {
			t.Fatal("prg.Eval() got nil error, wanted error")
		}
		if err.Error() != wantMsg {
			t.Errorf("prg.Eval() error = %q, want %q", err.Error(), wantMsg)
		}
		var cancelErr interpreter.EvalCancelledError
		if !errors.As(err, &cancelErr) {
			t.Fatalf("errors.As(err, &interpreter.EvalCancelledError{}) = false for %T (%v)", err, err)
		}
		if cancelErr.Cause != interpreter.CostLimitExceeded {
			t.Errorf("cancelErr.Cause = %v, want %v", cancelErr.Cause, interpreter.CostLimitExceeded)
		}

		res := <-prg.ConcurrentEval(context.Background(), in)
		if res.Err == nil {
			t.Fatal("prg.ConcurrentEval() got nil error, wanted error")
		}
		if res.Err.Error() != wantMsg {
			t.Errorf("prg.ConcurrentEval() error = %q, want %q", res.Err.Error(), wantMsg)
		}
		var asyncCancelErr interpreter.EvalCancelledError
		if !errors.As(res.Err, &asyncCancelErr) {
			t.Fatalf("errors.As(res.Err, &interpreter.EvalCancelledError{}) = false for %T (%v)", res.Err, res.Err)
		}
		if asyncCancelErr.Cause != interpreter.CostLimitExceeded {
			t.Errorf("asyncCancelErr.Cause = %v, want %v", asyncCancelErr.Cause, interpreter.CostLimitExceeded)
		}
	})

	t.Run("LimitExceededErrorPanic", func(t *testing.T) {
		ast, iss := env.Compile(`limit_panic()`)
		if iss.Err() != nil {
			t.Fatalf("env.Compile() failed: %v", iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("env.Program() failed: %v", err)
		}

		_, _, err = prg.Eval(NoVars())
		if err == nil {
			t.Fatal("prg.Eval() got nil error, wanted error")
		}
		if err.Error() != wantMsg {
			t.Errorf("prg.Eval() error = %q, want %q", err.Error(), wantMsg)
		}
		var cancelErr interpreter.EvalCancelledError
		if !errors.As(err, &cancelErr) {
			t.Fatalf("errors.As(err, &interpreter.EvalCancelledError{}) = false for %T (%v)", err, err)
		}
		if cancelErr.Cause != interpreter.CostLimitExceeded {
			t.Errorf("cancelErr.Cause = %v, want %v", cancelErr.Cause, interpreter.CostLimitExceeded)
		}

		res := <-prg.ConcurrentEval(context.Background(), NoVars())
		if res.Err == nil {
			t.Fatal("prg.ConcurrentEval() got nil error, wanted error")
		}
		if res.Err.Error() != wantMsg {
			t.Errorf("prg.ConcurrentEval() error = %q, want %q", res.Err.Error(), wantMsg)
		}
		var asyncCancelErr interpreter.EvalCancelledError
		if !errors.As(res.Err, &asyncCancelErr) {
			t.Fatalf("errors.As(res.Err, &interpreter.EvalCancelledError{}) = false for %T (%v)", res.Err, res.Err)
		}
		if asyncCancelErr.Cause != interpreter.CostLimitExceeded {
			t.Errorf("asyncCancelErr.Cause = %v, want %v", asyncCancelErr.Cause, interpreter.CostLimitExceeded)
		}
	})
}

func TestCostTrackingConsistentAcrossEvals(t *testing.T) {
	env := testEnv(t,
		Variable("val1", IntType),
		Variable("val2", IntType),
	)
	ast, iss := env.Compile(`val1 + val2`)
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	checkedAst, iss := env.Check(ast)
	if iss.Err() != nil {
		t.Fatalf("env.Check() failed: %v", iss.Err())
	}
	program, err := env.Program(checkedAst, CostTracking(nil))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	input := map[string]any{"val1": 1, "val2": 2}

	_, det1, err := program.Eval(input)
	if err != nil {
		t.Fatalf("first Eval() failed: %v", err)
	}
	cost1 := det1.ActualCost()
	if cost1 == nil {
		t.Fatal("first Eval() returned nil ActualCost")
	}

	_, det2, err := program.Eval(input)
	if err != nil {
		t.Fatalf("second Eval() failed: %v", err)
	}
	cost2 := det2.ActualCost()
	if cost2 == nil {
		t.Fatal("second Eval() returned nil ActualCost")
	}

	if *cost1 != *cost2 {
		t.Errorf("ActualCost mismatch across evaluations: first=%d, second=%d", *cost1, *cost2)
	}
}

func TestPartialVars(t *testing.T) {
	env := testEnv(t,
		Variable("x", StringType),
		Variable("y", IntType),
	)
	ast, iss := env.Compile("x == string(y)")
	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptPartialEval))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}

	tests := []struct {
		in         map[string]any
		unk        []*interpreter.AttributePattern
		out        ref.Val
		partialOut ref.Val
	}{
		{
			in: map[string]any{},
			unk: []*interpreter.AttributePattern{
				interpreter.NewAttributePattern("x"),
				interpreter.NewAttributePattern("y"),
			},
			out: types.MergeUnknowns(types.NewUnknown(1, types.NewAttributeTrail("x")), types.NewUnknown(4, types.NewAttributeTrail("y"))),
		},
		{
			in: map[string]any{"x": "10"},
			unk: []*interpreter.AttributePattern{
				interpreter.NewAttributePattern("y"),
			},
			out: types.NewUnknown(4, types.NewAttributeTrail("y")),
		},
		{
			in: map[string]any{"y": 10},
			unk: []*interpreter.AttributePattern{
				interpreter.NewAttributePattern("x"),
			},
			out: types.NewUnknown(1, types.NewAttributeTrail("x")),
		},
		{
			in:  map[string]any{"x": "10", "y": 10},
			unk: []*interpreter.AttributePattern{},
			out: types.True,
		},
		{
			in:  map[string]any{"x": "10", "y": 9},
			unk: []*interpreter.AttributePattern{},
			out: types.False,
		},
		{
			in:         map[string]any{"y": 10},
			unk:        []*interpreter.AttributePattern{},
			out:        types.NewErr("no such attribute: x"),
			partialOut: types.NewUnknown(1, types.NewAttributeTrail("x")),
		},
		{
			in:         map[string]any{"x": "10"},
			unk:        []*interpreter.AttributePattern{},
			out:        types.NewErr("no such attribute: y"),
			partialOut: types.NewUnknown(4, types.NewAttributeTrail("y")),
		},
		{
			in:         map[string]any{},
			unk:        []*interpreter.AttributePattern{},
			out:        types.NewErr("no such attribute: x"),
			partialOut: types.MergeUnknowns(types.NewUnknown(1, types.NewAttributeTrail("x")), types.NewUnknown(4, types.NewAttributeTrail("y"))),
		},
	}
	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("[%d]", i), func(t *testing.T) {
			// Manually configured unknown patterns
			vars, err := PartialVars(tc.in, tc.unk...)
			if err != nil {
				t.Fatalf("PartialVars() failed: %v", err)
			}
			out, _, err := prg.Eval(vars)
			if err != nil {
				if types.IsError(out) {
					if !out.(*types.Err).Is(err) {
						t.Errorf("Eval() got %v, wanted error %v", err, out)
					}
				}
			} else if types.IsUnknown(out) {
				if !reflect.DeepEqual(out, tc.out) {
					t.Errorf("Eval() got unknown %v, wanted %v", out, tc.out)
				}
			} else if out.Equal(tc.out) != types.True {
				t.Errorf("Eval() got %v, wanted %v", out, tc.out)
			}
			// Inferred unknown patterns
			vars2, err := env.PartialVars(tc.in)
			if err != nil {
				t.Fatalf("env.PartialVars() failed: %v", err)
			}
			out2, _, err := prg.Eval(vars2)
			if err != nil {
				t.Fatalf("prg.Eval() with inferred unknowns failed: %v", err)
			}
			want := tc.out
			if tc.partialOut != nil {
				want = tc.partialOut
			}
			if types.IsUnknown(out2) {
				if !reflect.DeepEqual(out2, want) {
					t.Errorf("Eval() got unknown %v, wanted %v", out2, want)
				}
			} else if out2.Equal(want) != types.True {
				t.Errorf("Eval() got %v, wanted %v", out2, want)
			}
		})
	}
}

func TestResidualAstAttributeQualifiers(t *testing.T) {
	env := testEnv(t,
		Variable("x", MapType(StringType, DynType)),
		Variable("y", ListType(IntType)),
		Variable("u", IntType),
	)
	ast, iss := env.Parse(`x.abc == u && x["abc"] == u && x[x.string] == u && y[0] == u && y[x.zero] == u && (true ? x : y).abc == u && (false ? y : x).abc == u`)
	if iss.Err() != nil {
		t.Fatalf("env.Parse() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast,
		EvalOptions(OptTrackState, OptPartialEval),
	)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	vars, _ := PartialVars(map[string]any{
		"x": map[string]any{
			"zero":   0,
			"abc":    123,
			"string": "abc",
		},
		"y": []int{123},
	}, AttributePattern("u"))
	out, det, err := prg.ContextEval(context.TODO(), vars)
	if !types.IsUnknown(out) {
		t.Fatalf("got %v, expected unknown", out)
	}
	if err != nil {
		t.Fatal(err)
	}
	residual, err := env.ResidualAst(ast, det)
	if err != nil {
		t.Fatal(err)
	}
	expr, err := AstToString(residual)
	if err != nil {
		t.Fatal(err)
	}
	const want = "123 == u && 123 == u && 123 == u && 123 == u && 123 == u && 123 == u && 123 == u"
	if expr != want {
		t.Errorf("got expr: %s, wanted %s", expr, want)
	}
}

func TestPartialVarsEnv(t *testing.T) {
	env := testEnv(t,
		Variable("x", IntType),
		Variable("y", IntType),
	)

	// Use env to make sure internals are all initialized.
	ast, iss := env.Compile("x == y")

	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptPartialEval))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}

	act, err := env.PartialVars(map[string]any{"x": 1, "y": 1})

	if err != nil {
		t.Fatalf("env.PartialVars failed: %v", err)
	}
	val, _, err := prg.Eval(act)
	if err != nil {
		t.Fatalf("Eval failed: %v", err)
	}

	if val != types.True {
		t.Fatalf("want: %v, got: %v", types.True, val)
	}
}

func TestPartialVarsExtendedEnv(t *testing.T) {
	env := testEnv(t,
		Variable("x", IntType),
		Variable("y", IntType),
	)

	env.Compile("x == y")
	// Now test that a sub environment is correctly copied.
	env2, err := env.Extend(Variable("z", IntType))
	if err != nil {
		t.Fatalf("env.Extend failed: %v", err)
	}

	ast, iss := env2.Compile("x == y && y == z")

	if iss.Err() != nil {
		t.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	prg, err := env2.Program(ast, EvalOptions(OptPartialEval))
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}

	act, err := env2.PartialVars(map[string]any{"z": 1, "y": 1})

	if err != nil {
		t.Fatalf("env.PartialVars failed: %v", err)
	}
	val, _, err := prg.Eval(act)
	if err != nil {
		t.Fatalf("Eval failed: %v", err)
	}
	if !types.IsUnknown(val) {
		t.Fatalf("Wanted unknown, got %v", val)
	}

	if !reflect.DeepEqual(val, types.NewUnknown(1, types.NewAttributeTrail("x"))) {
		t.Fatalf("Wanted Unknown(x (1)), got: %v", val)
	}
}

func TestResidualAstModified(t *testing.T) {
	env := testEnv(t,
		Variable("x", MapType(StringType, IntType)),
		Variable("y", IntType),
	)
	ast, iss := env.Parse("x == y")
	if iss.Err() != nil {
		t.Fatalf("env.Parse() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast,
		EvalOptions(OptTrackState, OptPartialEval),
	)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	for _, x := range []int{123, 456} {
		vars, _ := PartialVars(map[string]any{
			"x": x,
		}, AttributePattern("y"))
		out, det, err := prg.Eval(vars)
		if !types.IsUnknown(out) {
			t.Fatalf("got %v, expected unknown", out)
		}
		if err != nil {
			t.Fatal(err)
		}
		residual, err := env.ResidualAst(ast, det)
		if err != nil {
			t.Fatal(err)
		}
		orig, err := AstToString(ast)
		if err != nil {
			t.Fatal(err)
		}
		if orig != "x == y" {
			t.Errorf("parsed ast: got expr: %s, wanted x == y", orig)
		}
		expr, err := AstToString(residual)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("%d == y", x)
		if expr != want {
			t.Errorf("residual ast: got expr: %s, wanted %s", expr, want)
		}
	}
}

func TestContextProto(t *testing.T) {
	descriptor := new(proto3pb.TestAllTypes).ProtoReflect().Descriptor()
	option := DeclareContextProto(descriptor)
	env := testEnv(t, option)
	expression := `
	single_int64 == 1
	&& single_double == 1.0
	&& single_bool == true
	&& single_string == ''
	&& single_nested_message == google.expr.proto3.test.TestAllTypes.NestedMessage{}
	&& standalone_enum == google.expr.proto3.test.TestAllTypes.NestedEnum.FOO
	&& single_duration == duration('5s')
	&& single_timestamp == timestamp(63154820)
	&& single_any == null
	&& single_uint32_wrapper == null
	&& single_uint64_wrapper == 0u
	&& repeated_int32 == [1,2]
	&& map_string_string == {'': ''}
	&& map_int64_nested_type == {0 : google.expr.proto3.test.NestedTestAllTypes{}}`
	ast, iss := env.Compile(expression)
	if iss.Err() != nil {
		t.Fatalf("env.Compile(%s) failed: %s", expression, iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	in := &proto3pb.TestAllTypes{
		SingleInt64:  1,
		SingleDouble: 1.0,
		SingleBool:   true,
		NestedType: &proto3pb.TestAllTypes_SingleNestedMessage{
			SingleNestedMessage: &proto3pb.TestAllTypes_NestedMessage{},
		},
		StandaloneEnum: proto3pb.TestAllTypes_FOO,
		SingleDuration: &durationpb.Duration{Seconds: 5},
		SingleTimestamp: &timestamppb.Timestamp{
			Seconds: 63154820,
		},
		SingleUint64Wrapper: wrapperspb.UInt64(0),
		RepeatedInt32:       []int32{1, 2},
		MapStringString:     map[string]string{"": ""},
		MapInt64NestedType:  map[int64]*proto3pb.NestedTestAllTypes{0: {}},
	}
	vars, err := ContextProtoVars(in)
	if err != nil {
		t.Fatalf("ContextProtoVars(%v) failed: %v", in, err)
	}
	out, _, err := prg.Eval(vars)
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if out.Equal(types.True) != types.True {
		t.Errorf("prg.Eval() got %v, wanted true", out)
	}
}

func TestContextProtoJSONFieldNames(t *testing.T) {
	descriptor := new(proto3pb.TestAllTypes).ProtoReflect().Descriptor()
	env := testEnv(t, JSONFieldNames(true), DeclareContextProto(descriptor))
	expression := `
	singleInt64 == 1
	&& singleDouble == 1.0
	&& singleBool == true
	&& singleString == ''
	&& singleNestedMessage == google.expr.proto3.test.TestAllTypes.NestedMessage{}
	&& standaloneEnum == google.expr.proto3.test.TestAllTypes.NestedEnum.FOO
	&& singleDuration == duration('5s')
	&& singleTimestamp == timestamp(63154820)
	&& singleAny == null
	&& singleUint32Wrapper == null
	&& singleUint64Wrapper == 0u
	&& repeatedInt32 == [1,2]
	&& mapStringString == {'': ''}
	&& mapInt64NestedType == {0 : google.expr.proto3.test.NestedTestAllTypes{}}`
	ast, iss := env.Compile(expression)
	if iss.Err() != nil {
		t.Fatalf("env.Compile(%s) failed: %s", expression, iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("env.Program() failed: %v", err)
	}
	in := &proto3pb.TestAllTypes{
		SingleInt64:  1,
		SingleDouble: 1.0,
		SingleBool:   true,
		NestedType: &proto3pb.TestAllTypes_SingleNestedMessage{
			SingleNestedMessage: &proto3pb.TestAllTypes_NestedMessage{},
		},
		StandaloneEnum: proto3pb.TestAllTypes_FOO,
		SingleDuration: &durationpb.Duration{Seconds: 5},
		SingleTimestamp: &timestamppb.Timestamp{
			Seconds: 63154820,
		},
		SingleUint64Wrapper: wrapperspb.UInt64(0),
		RepeatedInt32:       []int32{1, 2},
		MapStringString:     map[string]string{"": ""},
		MapInt64NestedType:  map[int64]*proto3pb.NestedTestAllTypes{0: {}},
	}
	vars, err := ContextProtoVars(in, types.JSONFieldNames(true))
	if err != nil {
		t.Fatalf("ContextProtoVars(%v) failed: %v", in, err)
	}
	out, _, err := prg.Eval(vars)
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if out.Equal(types.True) != types.True {
		t.Errorf("prg.Eval() got %v, wanted true", out)
	}
}

func TestRegexOptimizer(t *testing.T) {
	stringTests := []struct {
		expr          string
		optimizeRegex bool
		progErr       string
		err           string
		parseOnly     bool
	}{
		{expr: `"123 abc 456".matches('[0-9]*')`},
		{expr: `"123 abc 456".matches('[0-9]' + '*')`},
		{expr: `"123 abc 456".matches('[0-9]*')`, optimizeRegex: true},
		{expr: `"123 abc 456".matches('[0-9]' + '*')`, optimizeRegex: true},
		{
			// Verify that a regex compilation error for an optimized regex is
			// reported at program creation time.
			expr: `"123 abc 456".matches(')[0-9]*')`, optimizeRegex: true,
			progErr: "error parsing regexp: unexpected ): `)[0-9]*`",
		},
		{
			expr: `"123 abc 456".matches(')[0-9]*')`,
			err:  "error parsing regexp: unexpected ): `)[0-9]*`",
		},
	}

	env := testEnv(t)
	for i, tst := range stringTests {
		tc := tst
		t.Run(fmt.Sprintf("[%d]", i), func(tt *testing.T) {
			var asts []*Ast
			pAst, iss := env.Parse(tc.expr)
			if iss.Err() != nil {
				tt.Fatal(iss.Err())
			}
			asts = append(asts, pAst)
			if !tc.parseOnly {
				cAst, iss := env.Check(pAst)
				if iss.Err() != nil {
					tt.Fatal(iss.Err())
				}
				asts = append(asts, cAst)
			}
			for _, ast := range asts {
				var opts []ProgramOption
				if tc.optimizeRegex {
					opts = append(opts, EvalOptions(OptOptimize))
				}
				prg, progErr := env.Program(ast, opts...)
				if tc.progErr != "" {
					if progErr == nil {
						tt.Fatalf("wanted error %s for expr: %s", tc.progErr, tc.expr)
					}
					if tc.progErr != progErr.Error() {
						tt.Errorf("got error %v, wanted error %s for expr: %s", progErr, tc.progErr, tc.expr)
					}
					continue
				} else if progErr != nil {
					tt.Fatal(progErr)
				}
				out, _, err := prg.Eval(NoVars())
				if tc.err != "" {
					if err == nil {
						tt.Fatalf("got value %v, wanted error %s for expr: %s",
							out.Value(), tc.err, tc.expr)
					}
					if tc.err != err.Error() {
						tt.Errorf("got error %v, wanted error %s for expr: %s", err, tc.err, tc.expr)
					}
				} else if err != nil {
					tt.Fatal(err)
				} else if out.Value() != true {
					tt.Errorf("got %v, wanted true for expr: %s", out.Value(), tc.expr)
				}
			}
		})
	}
}

func TestRegexProgramSizeLimit(t *testing.T) {
	env, err := NewEnv(
		Variable("pattern", StringType),
		RegexProgramSizeLimit(5),
	)
	if err != nil {
		t.Fatalf("NewEnv failed: %v", err)
	}

	tests := []struct {
		name       string
		expr       string
		progOpts   []ProgramOption
		vars       any
		want       ref.Val
		compileErr string
		progErr    string
		evalErr    string
	}{
		{
			name:       "constant_regex_exceeds_limit_ast_validation",
			expr:       `"123 abc 456".matches('(a|b)*[0-9]+')`,
			compileErr: "regex program size 8 exceeds limit of 5",
		},
		{
			name:    "dynamic_regex_exceeds_limit_runtime",
			expr:    `"123 abc 456".matches(pattern)`,
			vars:    map[string]any{"pattern": "(a|b)*[0-9]+"},
			evalErr: "regex program size 8 exceeds limit of 5",
		},
		{
			name: "dynamic_regex_within_limit",
			expr: `"123 abc 456".matches(pattern)`,
			vars: map[string]any{"pattern": "[0-9]+"},
			want: types.True,
		},
		{
			name:       "constant_counted_repetition_exceeds_limit_ast_validation",
			expr:       `"123 abc 456".matches('[a-z]{8}')`,
			compileErr: "regex program size 10 exceeds limit of 5",
		},
		{
			name: "dynamic_counted_repetition_within_limit",
			expr: `"aa bb".matches(pattern)`,
			vars: map[string]any{"pattern": "a{2}"},
			want: types.True,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(tt *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if tc.compileErr != "" {
				if iss.Err() == nil {
					tt.Fatalf("env.Compile(%s) succeeded, wanted error %s", tc.expr, tc.compileErr)
				}
				if !strings.Contains(iss.Err().Error(), tc.compileErr) {
					tt.Errorf("got compile error %v, wanted error containing %s", iss.Err(), tc.compileErr)
				}
				return
			}
			if iss.Err() != nil {
				tt.Fatalf("env.Compile(%s) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast, tc.progOpts...)
			if tc.progErr != "" {
				if err == nil {
					tt.Fatalf("env.Program(%s) succeeded, wanted error %s", tc.expr, tc.progErr)
				}
				if !strings.Contains(err.Error(), tc.progErr) {
					tt.Errorf("got program error %v, wanted error containing %s", err, tc.progErr)
				}
				return
			}
			if err != nil {
				tt.Fatalf("env.Program(%s) failed: %v", tc.expr, err)
			}
			vars := tc.vars
			if vars == nil {
				vars = NoVars()
			}
			res, _, err := prg.Eval(vars)
			if tc.evalErr != "" {
				if err == nil {
					tt.Fatalf("prg.Eval(%s) succeeded, wanted error %s", tc.expr, tc.evalErr)
				}
				if !strings.Contains(err.Error(), tc.evalErr) {
					tt.Errorf("got eval error %v, wanted error containing %s", err, tc.evalErr)
				}
				return
			}
			if err != nil {
				tt.Fatalf("prg.Eval(%s) failed: %v", tc.expr, err)
			}
			if res != tc.want {
				tt.Errorf("got %v, wanted %v", res, tc.want)
			}
		})
	}
}

func TestDefaultUTCTimeZoneDisabled(t *testing.T) {
	testEnvs := []struct {
		name string
		env  *Env
	}{
		{"default", testEnv(t, Variable("x", TimestampType))},
		{"enabled", testEnv(t, Variable("x", TimestampType), DefaultUTCTimeZone(true))},
		{"disabled", testEnv(t, Variable("x", TimestampType), DefaultUTCTimeZone(false))},
	}
	exprs := []struct {
		name   string
		value  string
		envOut map[string]ref.Val
	}{
		{
			name: "default-timezone",
			value: `
			x.getFullYear() == 1970
			&& x.getMonth() == 0
			&& x.getDayOfYear() == 0
			&& x.getDayOfMonth() == 0
			&& x.getDate() == 1
			&& x.getDayOfWeek() == 4
			&& x.getHours() == 2
			&& x.getMinutes() == 5
			&& x.getSeconds() == 6
			&& x.getMilliseconds() == 1`,
			envOut: map[string]ref.Val{
				"default":  types.True,
				"enabled":  types.True,
				"disabled": types.False,
			},
		},
		{
			name:  "default-local-year",
			value: `x.getFullYear()`,
			envOut: map[string]ref.Val{
				"default":  types.Int(1970),
				"enabled":  types.Int(1970),
				"disabled": types.Int(1969),
			},
		},
		{
			name:  "default-local-day-of-year",
			value: `x.getDayOfYear()`,
			envOut: map[string]ref.Val{
				"default":  types.Int(0),
				"enabled":  types.Int(0),
				"disabled": types.Int(364),
			},
		},
		{
			name:  "default-local-month",
			value: `x.getMonth()`,
			envOut: map[string]ref.Val{
				"default":  types.Int(0),
				"enabled":  types.Int(0),
				"disabled": types.Int(11),
			},
		},
		{
			name: "default-local-day-of-month",
			value: `
			x.getDayOfMonth() == 30
			&& x.getDate() == 31`,
			envOut: map[string]ref.Val{
				"default":  types.False,
				"enabled":  types.False,
				"disabled": types.True,
			},
		},
		{
			name:  "default-local-dates",
			value: `x.getDayOfWeek()`,
			envOut: map[string]ref.Val{
				"default":  types.Int(4),
				"enabled":  types.Int(4),
				"disabled": types.Int(3),
			},
		},
		{
			name: "default-local-times",
			value: `
			x.getHours() == 18
			&& x.getMinutes() == 5
			&& x.getSeconds() == 6
			&& x.getMilliseconds() == 1`,
			envOut: map[string]ref.Val{
				"default":  types.False,
				"enabled":  types.False,
				"disabled": types.True,
			},
		},
		{
			name: "explicit",
			value: `
			x.getFullYear('-07:30') == 1969
			&& x.getDayOfYear('-07:30') == 364
			&& x.getMonth('-07:30') == 11
			&& x.getDayOfMonth('-07:30') == 30
			&& x.getDate('-07:30') == 31
			&& x.getDayOfWeek('-07:30') == 3
			&& x.getHours('-07:30') == 18
			&& x.getMinutes('-07:30') == 35
			&& x.getSeconds('-07:30') == 6
			&& x.getMilliseconds('-07:30') == 1
			&& x.getFullYear('23:15') == 1970
			&& x.getDayOfYear('23:15') == 1
			&& x.getMonth('23:15') == 0
			&& x.getDayOfMonth('23:15') == 1
			&& x.getDate('23:15') == 2
			&& x.getDayOfWeek('23:15') == 5
			&& x.getHours('23:15') == 1
			&& x.getMinutes('23:15') == 20
			&& x.getSeconds('23:15') == 6
			&& x.getMilliseconds('23:15') == 1`,
			envOut: map[string]ref.Val{
				"default":  types.True,
				"enabled":  types.True,
				"disabled": types.True,
			},
		},
	}

	offset, _ := time.ParseDuration("-8h")
	vars := map[string]any{
		"x": time.Unix(7506, 1000000).In(time.FixedZone("", int(offset.Seconds()))),
	}
	for _, e := range testEnvs {
		te := e
		for _, expr := range exprs {
			ex := expr
			t.Run(fmt.Sprintf("%s/%s", te.name, ex.name), func(t *testing.T) {
				env := te.env
				expr := ex.value
				out, err := interpret(t, env, expr, vars)
				if err != nil {
					t.Fatal(err)
				}
				if out.Equal(ex.envOut[te.name]) != types.True {
					t.Errorf("interpret got %v, wanted %v", out, ex.envOut[te.name])
				}
			})
		}
	}
}

func TestDefaultUTCTimeZoneExtension(t *testing.T) {
	env := testEnv(t,
		Variable("x", TimestampType),
		Variable("y", DurationType),
	)
	env, err := env.Extend()
	if err != nil {
		t.Fatalf("env.Extend() failed: %v", err)
	}
	out, err := interpret(t, env, `
	    x.getFullYear() == 1970
		&& y.getHours() == 2
		&& y.getMinutes() == 120
		&& y.getSeconds() == 7235
		&& y.getMilliseconds() == 7235000`,
		map[string]any{
			"x": time.Unix(7506, 1000000).Local(),
			"y": time.Duration(7235) * time.Second,
		},
	)
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if out != types.True {
		t.Errorf("Eval() got %v, wanted true", out.Value())
	}
}

func TestDefaultUTCTimeZoneError(t *testing.T) {
	env := testEnv(t, Variable("x", TimestampType))
	out, err := interpret(t, env, `
		x.getFullYear(':xx') == 1969
		|| x.getDayOfYear('xx:') == 364
		|| x.getMonth('Am/Ph') == 11
		|| x.getDayOfMonth('Am/Ph') == 30
		|| x.getDate('Am/Ph') == 31
		|| x.getDayOfWeek('Am/Ph') == 3
		|| x.getHours('Am/Ph') == 19
		|| x.getMinutes('Am/Ph') == 5
		|| x.getSeconds('Am/Ph') == 6
		|| x.getMilliseconds('Am/Ph') == 1
	`, map[string]any{
		"x": time.Unix(7506, 1000000).Local(),
	})
	if err == nil {
		t.Fatalf("prg.Eval() got %v wanted error", out)
	}
}

func TestTimeZoneOffsetOutOfRange(t *testing.T) {
	env := testEnv(t, Variable("x", TimestampType))
	vars := map[string]any{"x": time.Unix(7506, 0).UTC()}
	// Offsets whose hour or minute component falls outside a signed HH:MM field
	// shift the resolved instant, so they must be rejected at evaluation time.
	for _, tz := range []string{"+24:00", "-24:00", "+99:00", "-50:30", "+00:99", "+05:-30"} {
		out, err := interpret(t, env, `x.getHours('`+tz+`') >= 0`, vars)
		if err == nil {
			t.Errorf("getHours(%q) got %v, wanted error", tz, out)
		}
	}
	// A boundary offset within the field ranges keeps resolving.
	out, err := interpret(t, env, `x.getHours('23:15')`, vars)
	if err != nil {
		t.Fatalf("getHours('23:15') failed: %v", err)
	}
	if out.Equal(types.Int(1)) != types.True {
		t.Errorf("getHours('23:15') got %v, wanted 1", out)
	}
}

func TestParserRecursionLimit(t *testing.T) {
	testCases := []struct {
		expr             string
		errorSubstr      string
		antlrErrorSubstr string
		out              ref.Val
	}{
		{
			expr:             `0 + 1 + 2 + 3 + 4 + 5 + 6 + 7 + 8 + 9 + 10 + 11`,
			errorSubstr:      "expression recursion limit exceeded: 10",
			antlrErrorSubstr: "max recursion depth exceeded",
		},
		{
			expr: `0 + 1 + 2 + 3 + 4 + 5 + 6 + 7 + 8 + 9 + 10`,
			out:  types.Int(55),
		},
		{
			expr:             `0 + 1 + 2 + 3 + 4 + 5 + 6 + 7 + 8 + 9 + 10 == 45`,
			errorSubstr:      "expression recursion limit exceeded: 10",
			antlrErrorSubstr: "max recursion depth exceeded",
		},
		{
			// Operator precedence means that '==' is the root.
			expr: `0 + 1 + 2 + 3 + 4 + 5 + 6 + 7 + 8 + 9 == 0 + 1 + 2 + 3 + 4 + 5 + 6 + 7 + 8 + 9`,
			out:  types.True,
		},
	}
	for _, pratt := range []bool{true, false} {
		t.Run(fmt.Sprintf("enablePrattParser=%t", pratt), func(t *testing.T) {
			for _, tc := range testCases {
				t.Run(tc.expr, func(t *testing.T) {
					opts := []EnvOption{ParserRecursionLimit(10)}
					wantErr := tc.errorSubstr
					if !pratt {
						opts = append(opts, EnablePrattParser(false))
						wantErr = tc.antlrErrorSubstr
					}
					env := testEnv(t, opts...)
					out, err := interpret(t, env,
						tc.expr, map[string]any{})

					if wantErr != "" {
						if err == nil || !strings.Contains(err.Error(), wantErr) {
							t.Fatalf("prg.Eval() wanted error containing '%s' got %v", wantErr, err)
						}
					}

					if tc.out != nil {
						if tc.out != out {
							t.Errorf("prg.Eval() wanted %v got %v", tc.out, out)
						}
					}
				})
			}
		})
	}
}

func TestQuotedFields(t *testing.T) {
	testCases := []struct {
		expr        string
		errorSubstr string
		out         ref.Val
	}{
		{
			expr: "{'key-1': 64}.`key-1`",
			out:  types.Int(64),
		},
		{
			expr:        "{'key-1': 64}.`key-2`",
			errorSubstr: "no such key: key-2",
		},
		{
			expr: "has({'key-1': 64}.`key-1`)",
			out:  types.True,
		},
		{
			expr: "has({'key-1': 64}.`key-2`)",
			out:  types.False,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.expr, func(t *testing.T) {
			env := testEnv(t, ParserRecursionLimit(10),
				EnableIdentifierEscapeSyntax())
			out, err := interpret(t, env,
				tc.expr, map[string]any{})

			if tc.errorSubstr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errorSubstr) {
					t.Fatalf("prg.Eval() wanted error containing '%s' got %v", tc.errorSubstr, err)
				}
			}

			if tc.out != nil {
				if tc.out != out {
					t.Errorf("prg.Eval() wanted %v got %v", tc.out, out)
				}
			}
		})

	}
}

func TestDynamicDispatch(t *testing.T) {
	env := testEnv(t,
		HomogeneousAggregateLiterals(),
		Function("first",
			MemberOverload("first_list_int", []*Type{ListType(IntType)}, IntType,
				UnaryBinding(func(list ref.Val) ref.Val {
					l := list.(traits.Lister)
					if l.Size() == types.IntZero {
						return types.IntZero
					}
					return l.Get(types.IntZero)
				}),
			),
			MemberOverload("first_list_double", []*Type{ListType(DoubleType)}, DoubleType,
				UnaryBinding(func(list ref.Val) ref.Val {
					l := list.(traits.Lister)
					if l.Size() == types.IntZero {
						return types.Double(0.0)
					}
					return l.Get(types.IntZero)
				}),
			),
			MemberOverload("first_list_string", []*Type{ListType(StringType)}, StringType,
				UnaryBinding(func(list ref.Val) ref.Val {
					l := list.(traits.Lister)
					if l.Size() == types.IntZero {
						return types.String("")
					}
					return l.Get(types.IntZero)
				}),
			),
			MemberOverload("first_list_list_string", []*Type{ListType(ListType(StringType))}, ListType(StringType),
				UnaryBinding(func(list ref.Val) ref.Val {
					l := list.(traits.Lister)
					if l.Size() == types.IntZero {
						return types.DefaultTypeAdapter.NativeToValue([]string{})
					}
					return l.Get(types.IntZero)
				}),
			),
		),
	)
	out, err := interpret(t, env, `
		dyn([]).first() == 0
		&& [1, 2].first() == 1
		&& [1.0, 2.0].first() == 1.0
		&& ["hello", "world"].first() == "hello"
		&& [["hello"], ["world", "!"]].first().first() == "hello"
		&& [[], ["empty"]].first().first() == ""
		&& dyn([1, 2]).first() == 1
		&& dyn([1.0, 2.0]).first() == 1.0
		&& dyn(["hello", "world"]).first() == "hello"
		&& dyn([["hello"], ["world", "!"]]).first().first() == "hello"
	`, map[string]any{},
	)
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if out != types.True {
		t.Fatalf("prg.Eval() got %v wanted true", out)
	}
}

func TestOptionalValuesCompile(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(),
		// Test variables.
		Variable("m", MapType(StringType, MapType(StringType, StringType))),
		Variable("optm", OptionalType(MapType(StringType, MapType(StringType, StringType)))),
		Variable("l", ListType(StringType)),
		Variable("optl", OptionalType(ListType(StringType))),
		Variable("x", OptionalType(IntType)),
		Variable("y", IntType),
	)
	tests := []struct {
		expr       string
		references map[int64]*celast.ReferenceInfo
	}{
		{
			expr: `x.or(optional.of(y)).orValue(42)`,
			references: map[int64]*celast.ReferenceInfo{
				1: {Name: "x"},
				2: {OverloadIDs: []string{"optional_or_optional"}},
				4: {OverloadIDs: []string{"optional_of"}},
				5: {Name: "y"},
				6: {OverloadIDs: []string{"optional_orValue_value"}},
			},
		},
		{
			expr: `m.?x.hasValue()`,
			references: map[int64]*celast.ReferenceInfo{
				1: {Name: "m"},
				3: {OverloadIDs: []string{"select_optional_field"}},
				4: {OverloadIDs: []string{"optional_hasValue"}},
			},
		},
		{
			expr: `has(m.?x.y)`,
			references: map[int64]*celast.ReferenceInfo{
				2: {Name: "m"},
				4: {OverloadIDs: []string{"select_optional_field"}},
			},
		},
		{
			// Optional index selection in map.
			expr: `m.k[?'dashed-index'].orValue('default value')`,
			references: map[int64]*celast.ReferenceInfo{
				1: {Name: "m"},
				3: {OverloadIDs: []string{"map_optindex_optional_value"}},
				5: {OverloadIDs: []string{"optional_orValue_value"}},
			},
		},
		{
			// Optional index selection in list.
			expr: `l[?y]`,
			references: map[int64]*celast.ReferenceInfo{
				1: {Name: "l"},
				2: {OverloadIDs: []string{"list_optindex_optional_int"}},
				3: {Name: "y"},
			},
		},
		{
			// Index selection against a value in an optional map.
			expr: `optm.c['index'].orValue('default value')`,
			references: map[int64]*celast.ReferenceInfo{
				1: {Name: "optm"},
				3: {OverloadIDs: []string{"optional_map_index_value"}},
				5: {OverloadIDs: []string{"optional_orValue_value"}},
			},
		},
		{
			// Index selection against a value in an optional map.
			expr: `optm.c[?'index']`,
			references: map[int64]*celast.ReferenceInfo{
				1: {Name: "optm"},
				3: {OverloadIDs: []string{"optional_map_optindex_optional_value"}},
			},
		},
		{
			// Index selection against a value in an optional list.
			expr: `optl[0]`,
			references: map[int64]*celast.ReferenceInfo{
				1: {Name: "optl"},
				2: {OverloadIDs: []string{"optional_list_index_int"}},
			},
		},
		{
			// Index selection against a value in an optional list.
			expr: `optl[?0]`,
			references: map[int64]*celast.ReferenceInfo{
				1: {Name: "optl"},
				2: {OverloadIDs: []string{"optional_list_optindex_optional_int"}},
			},
		},
	}

	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("%v failed: %v", tc.expr, iss.Err())
			}
			for id, reference := range ast.NativeRep().ReferenceMap() {
				other, found := tc.references[id]
				if !found {
					t.Errorf("Compile(%v) expected reference %d: %v", tc.expr, id, reference)
				} else if !reference.Equals(other) {
					t.Errorf("Compile(%v) got reference %d: %v, wanted %v", tc.expr, id, reference, other)
				}
			}
		})
	}
}

func TestOptionalValuesEval(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(),
		// Container and test message types.
		Container("google.expr.proto2.test"),
		Types(&proto2pb.TestAllTypes{}),
		// Test variables.
		Variable("m", MapType(StringType, MapType(StringType, StringType))),
		Variable("l", ListType(StringType)),
		Variable("optm", OptionalType(MapType(StringType, MapType(StringType, StringType)))),
		Variable("optl", OptionalType(ListType(StringType))),
		Variable("x", OptionalType(IntType)),
		Variable("y", OptionalType(IntType)),
		Variable("z", IntType),
	)
	adapter := env.TypeAdapter()
	tests := []struct {
		expr string
		in   map[string]any
		out  any
	}{
		{
			expr: `has({'foo': optional.none()}.foo)`,
			out:  types.True,
		},
		{
			expr: `has({'foo': optional.none()}.foo.value)`,
			out:  types.False,
		},
		{
			expr: `has({?'foo': optional.none()}.foo)`,
			out:  types.False,
		},
		{
			expr: `has({?'foo': optional.none()}.foo.value)`,
			out:  "no such key: foo",
		},
		{
			expr: `{}.?invalid`,
			out:  types.OptionalNone,
		},
		{
			expr: `{'null_field': dyn(null)}.?null_field`,
			out:  types.OptionalOf(types.NullValue),
		},
		{
			expr: `{'null_field': dyn(null)}.?null_field.?nested`,
			out:  types.OptionalNone,
		},
		{
			expr: `{'zero_field': dyn(0)}.?zero_field.?invalid`,
			out:  types.OptionalNone,
		},
		{
			expr: `{0: dyn(0)}[?0].?invalid`,
			out:  types.OptionalNone,
		},
		{
			expr: `{true: dyn(0)}[?false].?invalid`,
			out:  types.OptionalNone,
		},
		{
			expr: `{true: dyn(0)}[?true].?invalid`,
			out:  types.OptionalNone,
		},
		{
			expr: `x.or(y).orValue(z)`,
			in: map[string]any{
				"x": types.OptionalNone,
				"y": types.OptionalNone,
				"z": 42,
			},
			out: 42,
		},
		{
			expr: `x.optMap(y, y + 1)`,
			in: map[string]any{
				"x": types.OptionalNone,
			},
			out: types.OptionalNone,
		},
		{
			expr: `m.?key.optFlatMap(k, k.?subkey)`,
			in: map[string]any{
				"m": map[string]any{},
			},
			out: types.OptionalNone,
		},
		{
			expr: `m.?key.optFlatMap(k, k.?subkey)`,
			in: map[string]any{
				"m": map[string]any{
					"key": map[string]string{},
				},
			},
			out: types.OptionalNone,
		},
		{
			expr: `m.?key.optFlatMap(k, k.?subkey)`,
			in: map[string]any{
				"m": map[string]any{
					"key": map[string]string{
						"subkey": "subvalue",
					},
				},
			},
			out: types.OptionalOf(types.String("subvalue")),
		},
		{
			expr: `m.?key.optFlatMap(k, k.?subkey)`,
			in: map[string]any{
				"m": map[string]any{
					"key": map[string]string{
						"subkey": "",
					},
				},
			},
			out: types.OptionalOf(types.String("")),
		},
		{
			expr: `m.?key.optFlatMap(k, optional.ofNonZeroValue(k.subkey))`,
			in: map[string]any{
				"m": map[string]any{
					"key": map[string]string{
						"subkey": "",
					},
				},
			},
			out: types.OptionalNone,
		},
		{
			expr: `x.optMap(y, y + 1)`,
			in: map[string]any{
				"x": types.OptionalOf(types.Int(42)),
			},
			out: types.OptionalOf(types.Int(43)),
		},
		{
			expr: `{0: 10}[?0].optMap(v, v + 1)`,
			out:  types.OptionalOf(types.Int(11)),
		},
		{
			expr: `{0: 10}[?0].optMap(a, a + 1).optMap(b, b * 2)`,
			out:  types.OptionalOf(types.Int(22)),
		},
		{
			expr: `{0: 10}[?1].optMap(a, a + 1).optMap(b, b * 2)`,
			out:  types.OptionalNone,
		},
		{
			expr: `optional.ofNonZeroValue(z).or(optional.of(10)).value() == 42`,
			in: map[string]any{
				"z": 42,
			},
			out: true,
		},
		{
			// Equivalent to m.?x.hasValue()
			expr: `(has(m.x) ? optional.of(m.x) : optional.none()).hasValue()`,
			in: map[string]any{
				"m": map[string]map[string]string{},
			},
			out: false,
		},
		{
			expr: `m.?x.hasValue()`,
			in: map[string]any{
				"m": map[string]any{},
			},
			out: false,
		},
		{
			expr: `has(m.?x.y)`,
			in: map[string]any{
				"m": map[string]any{},
			},
			out: false,
		},
		{
			expr: `has(m.?x.y)`,
			in: map[string]any{
				"m": map[string]any{
					"x": map[string]string{
						"y": "z",
					},
				},
			},
			out: true,
		},
		{
			expr: `type(optional.none()) == optional_type`,
			out:  true,
		},
		{
			// return the value of m.c['dashed-index'], no magic in the optional.of() call.
			expr: `optional.ofNonZeroValue('').or(optional.of(m.c['dashed-index'])).orValue('default value')`,
			in: map[string]any{
				"m": map[string]any{
					"c": map[string]string{
						"dashed-index": "goodbye",
					},
				},
			},
			out: "goodbye",
		},
		{
			// Optional index selection in map where the index is found.
			expr: `m.c[?'dashed-index'].orValue('default value')`,
			in: map[string]any{
				"m": map[string]any{
					"c": map[string]string{
						"dashed-index": "goodbye",
					},
				},
			},
			out: "goodbye",
		},
		{
			// Optional index selection in map where the index is absent.
			expr: `m.c[?'missing-index'].orValue('default value')`,
			in: map[string]any{
				"m": map[string]any{
					"c": map[string]string{},
				},
			},
			out: "default value",
		},
		{
			// Traditional index selection against an optional value in map where the index is found.
			expr: `optm.c.index.orValue('default value')`,
			in: map[string]any{
				"optm": types.OptionalOf(
					adapter.NativeToValue(
						map[string]any{
							"c": map[string]string{
								"index": "goodbye",
							},
						},
					),
				),
			},
			out: "goodbye",
		},
		{
			// Traditional index selection against an optional value in map where the index is absent.
			expr: `optm.c.missing.or(optl[0]).orValue('default value')`,
			in: map[string]any{
				"optm": types.OptionalOf(
					adapter.NativeToValue(
						map[string]any{
							"c": map[string]string{},
						},
					),
				),
				"optl": types.OptionalNone,
			},
			out: "default value",
		},
		{
			// Traditional index selection against an optional value in map where the index is absent.
			expr: `optm.c.missing.or(optl[0]).orValue('default value')`,
			in: map[string]any{
				"optm": types.OptionalOf(
					adapter.NativeToValue(
						map[string]any{
							"c": map[string]string{},
						},
					),
				),
				"optl": types.OptionalOf(
					adapter.NativeToValue([]string{"list-value"}),
				),
			},
			out: "list-value",
		},
		{
			// Traditional index selection against an optional value in map where the index is found.
			expr: `optm.c['index'].orValue('default value')`,
			in: map[string]any{
				"optm": types.OptionalOf(
					adapter.NativeToValue(
						map[string]any{
							"c": map[string]string{
								"index": "goodbye",
							},
						},
					),
				),
			},
			out: "goodbye",
		},
		{
			// Traditional index selection against an optional value in map where the index is absent.
			expr: `optm.c['missing'].orValue('default value')`,
			in: map[string]any{
				"optm": types.OptionalOf(
					adapter.NativeToValue(
						map[string]any{
							"c": map[string]string{},
						},
					),
				),
			},
			out: "default value",
		},
		{
			// Presence test using optional value where the field is absent.
			expr: `has(optm.c) && !has(optm.c.missing)`,
			in: map[string]any{
				"optm": types.OptionalOf(
					adapter.NativeToValue(
						map[string]any{
							"c": map[string]string{
								"entry": "hello world",
							},
						},
					),
				),
			},
			out: true,
		},
		{
			// ensure an error is propagated to the result.
			expr: `optional.ofNonZeroValue(m.a.z).orValue(m.c['dashed-index'])`,
			in: map[string]any{
				"m": map[string]any{
					"c": map[string]string{
						"dashed-index": "goodbye",
					},
				},
			},
			out: "no such key: a",
		},
		{
			expr: `m.?c.missing.or(m.?c['dashed-index']).orValue('').size()`,
			in: map[string]any{
				"m": map[string]any{
					"c": map[string]string{
						"dashed-index": "goodbye",
					},
				},
			},
			out: 7,
		},
		{
			expr: `{?'nested_map': optional.ofNonZeroValue({?'map': m.?c})}`,
			in: map[string]any{
				"m": map[string]any{
					"c": map[string]string{
						"dashed-index": "goodbye",
					},
				},
			},
			out: map[string]any{
				"nested_map": map[string]any{
					"map": map[string]string{
						"dashed-index": "goodbye",
					},
				},
			},
		},
		{
			expr: `{?'nested_map': optional.ofNonZeroValue({?'map': m.?c}), 'singleton': true}`,
			in: map[string]any{
				"m": map[string]any{},
			},
			out: map[string]any{
				"singleton": true,
			},
		},
		{
			expr: `[?m.?c, ?x, ?y]`,
			in: map[string]any{
				"m": map[string]any{},
				"x": types.OptionalOf(types.Int(42)),
				"y": types.OptionalNone,
			},
			out: []any{42},
		},
		{
			expr: `[?optional.ofNonZeroValue(m.?c.orValue({}))]`,
			in: map[string]any{
				"m": map[string]any{
					"c": []string{},
				},
			},
			out: []any{},
		},
		{
			expr: `optional.ofNonZeroValue({?'nested_map': optional.ofNonZeroValue({?'map': m.?c})})`,
			in: map[string]any{
				"m": map[string]any{},
			},
			out: types.OptionalNone,
		},
		{
			expr: `TestAllTypes{?single_double_wrapper: optional.ofNonZeroValue(0.0)}`,
			out:  &proto2pb.TestAllTypes{},
		},
		{
			expr: `optional.ofNonZeroValue(TestAllTypes{?single_double_wrapper: optional.ofNonZeroValue(0.0)})`,
			out:  types.OptionalNone,
		},
		{
			expr: `TestAllTypes{
				?map_string_string: m[?'nested']
			}`,
			in: map[string]any{
				"m": map[string]any{
					"nested": map[string]any{},
				},
			},
			out: &proto2pb.TestAllTypes{},
		},
		{
			expr: `TestAllTypes{
				?map_string_string: optional.ofNonZeroValue(m[?'nested'].orValue({}))
			}`,
			in: map[string]any{
				"m": map[string]any{
					"nested": map[string]any{},
				},
			},
			out: &proto2pb.TestAllTypes{},
		},
		{
			expr: `TestAllTypes{
				?map_string_string: m[?'nested']
			}`,
			in: map[string]any{
				"m": map[string]any{
					"nested": map[string]any{
						"hello": "world",
					},
				},
			},
			out: &proto2pb.TestAllTypes{
				MapStringString: map[string]string{"hello": "world"},
			},
		},
		{
			expr: `TestAllTypes{
				repeated_string: ['greetings', ?m.nested.?hello],
				?repeated_int32: optional.ofNonZeroValue([?x, ?y]),
			}`,
			in: map[string]any{
				"m": map[string]any{
					"nested": map[string]any{
						"hello": "world",
					},
				},
				"x": types.OptionalNone,
				"y": types.OptionalNone,
			},
			out: &proto2pb.TestAllTypes{
				RepeatedString: []string{"greetings", "world"},
			},
		},
		{expr: `[].first()`, out: types.OptionalNone},
		{expr: `['a','b','c'].first()`, out: types.OptionalOf(types.String("a"))},
		{expr: `[].last()`, out: types.OptionalNone},
		{expr: `[1, 2, 3].last()`, out: types.OptionalOf(types.Int(3))},
		{expr: `optional.unwrap([])`, out: []any{}},
		{expr: `optional.unwrap([optional.none(), optional.none()])`, out: []any{}},
		{expr: `optional.unwrap([optional.of(42), optional.none(), optional.of("a")])`, out: []any{types.Int(42), types.String("a")}},
		{expr: `optional.unwrap([optional.of(42), optional.of("a")])`, out: []any{types.Int(42), types.String("a")}},
		{expr: `[].unwrapOpt()`, out: []any{}},
		{expr: `[optional.none(), optional.none()].unwrapOpt()`, out: []any{}},
		{expr: `[optional.of(42), optional.none(), optional.of("a")].unwrapOpt()`, out: []any{types.Int(42), types.String("a")}},
		{expr: `[optional.of(42), optional.of("a")].unwrapOpt()`, out: []any{types.Int(42), types.String("a")}},
		{expr: `optional.of(optional.of(1)) != dyn(optional.of(1))`, out: types.True},
		{expr: `(true ? optional.of(optional.of(1)) : dyn(optional.of(2))) != dyn(optional.of(1))`, out: types.True},
		{expr: `optional.of(42).hasValue(42)`, out: types.True},
		{expr: `optional.of(42).hasValue(21)`, out: types.False},
		{expr: `optional.none().hasValue(42)`, out: types.False},
		{expr: `optional.ofNonZeroValue('').hasValue('')`, out: types.False},
		{expr: `optional.of([1, 2]).hasValue([1, 2])`, out: types.True},
		{expr: `m[?'nested'].hasValue({'index': 'value'})`, in: map[string]any{
			"m": map[string]any{"nested": map[string]string{"index": "value"}},
		}, out: types.True},
		{expr: `x.hasValue(z)`, in: map[string]any{
			"x": types.OptionalOf(types.Int(42)),
			"z": 42,
		}, out: types.True},
		{expr: `x.hasValue(z)`, in: map[string]any{
			"x": types.OptionalNone,
			"z": 42,
		}, out: types.False},
		{expr: `optional.of(dyn(42)).hasValue(dyn('42'))`, out: types.False},
		// An optional_type(T) argument is compared against the optional's value like any other
		// value, which requires the receiver to be an optional_type(optional_type(T)).
		{expr: `optional.of(optional.of(42)).hasValue(optional.of(42))`, out: types.True},
		{expr: `optional.of(optional.of(42)).hasValue(optional.of(21))`, out: types.False},
		{expr: `optional.of(optional.of(42)).hasValue(optional.none())`, out: types.False},
		{expr: `optional.of(optional.none()).hasValue(optional.none())`, out: types.True},
		{expr: `optional.of(optional.none()).hasValue(optional.of(42))`, out: types.False},
		// An empty receiver is false regardless of the argument, even when the argument is
		// itself optional.none().
		{expr: `optional.none().hasValue(optional.none())`, out: types.False},
		{expr: `optional.of([optional.of(42)]).hasValue([optional.of(42)])`, out: types.True},
		// A dyn-typed argument is compared against the optional's value without being
		// unwrapped, so an optional argument is unequal to a non-optional value, just as it
		// would be with '=='.
		{expr: `optional.of(2).hasValue(dyn(optional.of(2)))`, out: types.False},
		{expr: `optional.of(2).hasValue(dyn(2))`, out: types.True},
		{expr: `optional.of(2).hasValue(dyn('2'))`, out: types.False},
		{expr: `optional.of(optional.of(2)).hasValue(dyn(optional.of(2)))`, out: types.True},
		{expr: `optional.none().hasValue(dyn(optional.of(2)))`, out: types.False},
		{expr: `optional.of(dyn(42)).hasValue(dyn(optional.of(42)))`, out: types.False},
		{expr: `optional.of(dyn(optional.of(42))).hasValue(dyn(42))`, out: types.False},
		// A dyn-typed receiver which is not an optional is caught by the runtime type guard.
		{expr: `dyn(2).hasValue(dyn(2))`, out: "no such overload: hasValue(int, int)"},
		{expr: `dyn('str').hasValue(dyn(2))`, out: "no such overload: hasValue(string, int)"},
	}

	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("%s/%d", tc.expr, i), func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("%v failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(tc.in)
			if err != nil && err.Error() != tc.out {
				t.Errorf("prg.Eval() got %v, wanted %v", err, tc.out)
			}
			want := adapter.NativeToValue(tc.out)
			if err == nil && out.Equal(want) != types.True {
				t.Errorf("prg.Eval() got %v, wanted %v", out, want)
			}
		})
	}
}

func unknownsEquivalent(t *testing.T, a *types.Unknown, b *types.Unknown) bool {
	t.Helper()
	return a.Contains(b) && b.Contains(a)
}

func TestOptionalValuesEvalUnknowns(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(),
		// Container and test message types.
		Container("google.expr.proto2.test"),
		Types(&proto2pb.TestAllTypes{}),
		// Test variables.
		Variable("x", OptionalType(IntType)),
		Variable("y", OptionalType(IntType)),
		Variable("z", IntType),
	)

	tests := []struct {
		expr string
		in   map[string]any
		out  ref.Val
	}{
		{
			expr: `x.or(y).orValue(z)`,
			in: map[string]any{
				"y": types.OptionalNone,
				"z": 42,
			},
			out: types.NewUnknown(1, types.NewAttributeTrail("x")),
		},
		{
			expr: `x.or(y).orValue(z)`,
			in: map[string]any{
				"x": types.OptionalNone,
				"y": types.OptionalNone,
			},
			out: types.NewUnknown(5, types.NewAttributeTrail("z")),
		},
		{
			expr: `x.or(y).orValue(z)`,
			in: map[string]any{
				"x": types.OptionalOf(types.IntOne),
				"y": types.OptionalNone,
			},
			out: types.IntOne,
		},
		{
			expr: `x.or(y).orValue(z)`,
			in: map[string]any{
				"x": types.OptionalNone,
				"y": types.OptionalOf(types.IntOne),
			},
			out: types.IntOne,
		},
	}
	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("%s/%d", tc.expr, i), func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("%v failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast, EvalOptions(OptPartialEval))
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			act, err := env.PartialVars(tc.in)
			if err != nil {
				t.Fatalf("env.PartialVars() returned error %v", err)
			}
			out, _, err := prg.Eval(act)
			if err != nil {
				t.Fatalf("prg.Eval() got error %v, wanted nil", err)
			}
			// unknowns don't define equality so special case.
			if wantUnk, ok := tc.out.(*types.Unknown); ok {
				if unk, ok := out.(*types.Unknown); !ok || !unknownsEquivalent(t, unk, wantUnk) {
					t.Errorf("prg.Eval() got %v, wanted %v", unk, tc.out)
				}
				return
			}
			if eq, ok := out.Equal(tc.out).Value().(bool); !ok || !eq {
				t.Errorf("prg.Eval() got %v, wanted %v", out, tc.out)
			}

		})
	}
}

func TestOptionalValuesEvalErrorCases(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(),
		// Container and test message types.
		Container("google.expr.proto2.test"),
		Types(&proto2pb.TestAllTypes{}),
		// Test variables.
		Variable("x", OptionalType(IntType)),
		Variable("y", OptionalType(IntType)),
		Variable("z", IntType),
	)
	tests := []struct {
		expr    string
		in      map[string]any
		wantErr string
	}{
		{
			expr:    `dyn(1).or(optional.of(2))`,
			wantErr: "no such overload",
		},
		{
			expr:    `optional.none().or(dyn(2))`,
			wantErr: "no such overload",
		},
		{
			expr:    `optional.none().or(dyn('hello'))`,
			wantErr: "no such overload",
		},
		{
			expr:    `dyn(1).orValue(2)`,
			wantErr: "no such overload",
		},
		{
			expr:    `optional.of(1/0).or(optional.of(2))`,
			wantErr: "division by zero",
		},
		{
			expr:    `optional.none().or(optional.of(1/0))`,
			wantErr: "division by zero",
		},
		{
			expr:    `optional.of(1/0).orValue(2)`,
			wantErr: "division by zero",
		},
	}
	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("%s/%d", tc.expr, i), func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("%v failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Errorf("env.Program() failed: %v", err)
			}
			_, _, err = prg.Eval(tc.in)
			if err == nil {
				t.Fatalf("prg.Eval got nil error, wanted %v", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("prg.Eval() got %v, wanted %v", err, tc.wantErr)
			}
		})
	}
}

func TestEnableErrorOnBadPresenceTest(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(),
		EnableErrorOnBadPresenceTest(true),
	)
	adapter := env.TypeAdapter()
	tests := []struct {
		expr string
		in   map[string]any
		out  any
	}{
		{
			expr: `{}.?invalid`,
			out:  types.OptionalNone,
		},
		{
			expr: `{'null_field': dyn(null)}.?null_field`,
			out:  types.OptionalOf(types.NullValue),
		},
		{
			expr: `{'null_field': dyn(null)}.?null_field.?nested`,
			out:  "no such key: nested",
		},
		{
			expr: `{'zero_field': dyn(0)}.?zero_field.?invalid`,
			out:  "no such key: invalid",
		},
		{
			expr: `{0: dyn(0)}[?0].?invalid`,
			out:  "no such key: invalid",
		},
		{
			expr: `{true: dyn(0)}[?false].?invalid`,
			out:  types.OptionalNone,
		},
		{
			expr: `{true: dyn(0)}[?true].?invalid`,
			out:  "no such key: invalid",
		},
	}

	for i, tst := range tests {
		tc := tst
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("%v failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Errorf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(tc.in)
			if err != nil && err.Error() != tc.out {
				t.Errorf("prg.Eval() got %v, wanted %v", err, tc.out)
			}
			want := adapter.NativeToValue(tc.out)
			if err == nil && out.Equal(want) != types.True {
				t.Errorf("prg.Eval() got %v, wanted %v", out, want)
			}
		})
	}

}

func TestOptionalMacroError(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(),
		// Test variables.
		Variable("x", OptionalType(IntType)),
	)
	_, iss := env.Compile("x.optMap(y.z, y.z + 1)")
	if iss.Err() == nil || !strings.Contains(iss.Err().Error(), "variable name must be a simple identifier") {
		t.Errorf("optMap() got an unexpected result: %v", iss.Err())
	}
	_, iss = env.Compile("x.optFlatMap(y.z, y.z + 1)")
	if iss.Err() == nil || !strings.Contains(iss.Err().Error(), "variable name must be a simple identifier") {
		t.Errorf("optFlatMap() got an unexpected result: %v", iss.Err())
	}
	env = testEnv(t,
		OptionalTypes(OptionalTypesVersion(0)),
		// Test variables.
		Variable("x", OptionalType(IntType)),
	)
	_, iss = env.Compile("x.optFlatMap(y, y.z + 1)")
	if iss.Err() == nil || !strings.Contains(iss.Err().Error(), "undeclared reference to 'optFlatMap'") {
		t.Errorf("optFlatMap() got an unexpected result: %v", iss.Err())
	}
}

// TestOptionalHasValueCost verifies that the cost of comparing the optional's value against the
// input argument is tracked rather than being charged as a flat function call cost.
func TestOptionalHasValueCost(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(),
		Variable("optStr", OptionalType(StringType)),
		Variable("optOptStr", OptionalType(OptionalType(StringType))),
		Variable("str", StringType),
	)
	longStr := strings.Repeat("a", 10000)
	tests := []struct {
		name       string
		expr       string
		hints      map[string]uint64
		in         map[string]any
		wantEst    cost.CostEstimate
		wantActual uint64
	}{
		{
			name:  "small values",
			hints: map[string]uint64{"optStr": 10, "str": 10},
			in: map[string]any{
				"optStr": types.OptionalOf(types.String("val1111111")),
				"str":    "val2222222",
			},
			wantEst:    cost.FixedCostEstimate(3),
			wantActual: 3,
		},
		{
			name:  "large values",
			hints: map[string]uint64{"optStr": 10000, "str": 10000},
			in: map[string]any{
				"optStr": types.OptionalOf(types.String(longStr)),
				"str":    longStr,
			},
			wantEst:    cost.RangedCostEstimate(3, 1002),
			wantActual: 1002,
		},
		{
			// The comparison is bounded by the smaller of the two values.
			name:  "large optional, small value",
			hints: map[string]uint64{"optStr": 10000, "str": 10},
			in: map[string]any{
				"optStr": types.OptionalOf(types.String(longStr)),
				"str":    "val2222222",
			},
			wantEst:    cost.FixedCostEstimate(3),
			wantActual: 3,
		},
		{
			// Nested optionals are unwrapped down to the value actually being compared.
			name:  "nested optional values",
			expr:  `optOptStr.hasValue(optStr)`,
			hints: map[string]uint64{"optOptStr": 10000, "optStr": 10000},
			in: map[string]any{
				"optOptStr": types.OptionalOf(types.OptionalOf(types.String(longStr))),
				"optStr":    types.OptionalOf(types.String(longStr)),
			},
			wantEst:    cost.RangedCostEstimate(3, 1002),
			wantActual: 1002,
		},
		{
			// An empty optional performs no comparison at all.
			name:  "empty optional",
			hints: map[string]uint64{"optStr": 10000, "str": 10000},
			in: map[string]any{
				"optStr": types.OptionalNone,
				"str":    longStr,
			},
			wantEst:    cost.RangedCostEstimate(3, 1002),
			wantActual: 3,
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			expr := tc.expr
			if expr == "" {
				expr = `optStr.hasValue(str)`
			}
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile() failed: %v", iss.Err())
			}
			est, err := env.EstimateCost(ast, testCostEstimator{hints: tc.hints})
			if err != nil {
				t.Fatalf("env.EstimateCost() failed: %v", err)
			}
			if est.Min != tc.wantEst.Min || est.Max != tc.wantEst.Max {
				t.Errorf("env.EstimateCost() got [%d, %d], wanted [%d, %d]",
					est.Min, est.Max, tc.wantEst.Min, tc.wantEst.Max)
			}
			prg, err := env.Program(ast, CostTracking(nil))
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			_, det, err := prg.Eval(tc.in)
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if actual := *det.ActualCost(); actual != tc.wantActual {
				t.Errorf("EvalDetails.ActualCost() got %d, wanted %d", actual, tc.wantActual)
			}
			if est.Min > *det.ActualCost() || est.Max < *det.ActualCost() {
				t.Errorf("EvalDetails.ActualCost() got %d, outside of estimate range [%d, %d]",
					*det.ActualCost(), est.Min, est.Max)
			}
		})
	}
}

func TestOptionalHasValueVersion(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(OptionalTypesVersion(2)),
		// Test variables.
		Variable("x", OptionalType(IntType)),
	)
	if _, iss := env.Compile("x.hasValue()"); iss.Err() != nil {
		t.Errorf("hasValue() failed: %v", iss.Err())
	}
	_, iss := env.Compile("x.hasValue(1)")
	if iss.Err() == nil || !strings.Contains(iss.Err().Error(), "no matching overload for 'hasValue'") {
		t.Errorf("hasValue(1) got an unexpected result: %v", iss.Err())
	}
	env = testEnv(t,
		OptionalTypes(OptionalTypesVersion(3)),
		// Test variables.
		Variable("x", OptionalType(IntType)),
	)
	if _, iss := env.Compile("x.hasValue(1)"); iss.Err() != nil {
		t.Errorf("hasValue(1) failed: %v", iss.Err())
	}
}

func TestOptionalMapVersion(t *testing.T) {
	commonOpts := []EnvOption{
		Variable("x", OptionalType(IntType)),
		Variable("m", MapType(StringType, MapType(StringType, StringType))),
	}
	envs := []struct {
		name string
		env  *Env
	}{
		{name: "v3", env: testEnv(t, append(commonOpts, OptionalTypes(OptionalTypesVersion(3)))...)},
		{name: "v4", env: testEnv(t, append(commonOpts, OptionalTypes(OptionalTypesVersion(4)))...)},
		{name: "latest", env: testEnv(t, append(commonOpts, OptionalTypes())...)},
	}

	tests := []struct {
		name      string
		expr      string
		in        map[string]any
		wantOut   ref.Val
		wantKinds map[string]celast.ExprKind
	}{
		{
			name: "{0: 10}[?0].optMap(v, v + 1)",
			expr: "{0: 10}[?0].optMap(v, v + 1)",
			wantKinds: map[string]celast.ExprKind{
				"v3":     celast.CallKind,
				"v4":     celast.ComprehensionKind,
				"latest": celast.ComprehensionKind,
			},
			wantOut: types.OptionalOf(types.Int(11)),
		},
		{
			name: "x.optMap(v, v + 1)",
			expr: "x.optMap(v, v + 1)",
			in: map[string]any{
				"x": types.OptionalOf(types.Int(10)),
			},
			wantKinds: map[string]celast.ExprKind{
				"v3":     celast.CallKind,
				"v4":     celast.CallKind,
				"latest": celast.CallKind,
			},
			wantOut: types.OptionalOf(types.Int(11)),
		},
		{
			name: "m.?key.optFlatMap(k, k.?subkey)",
			expr: "m.?key.optFlatMap(k, k.?subkey)",
			in: map[string]any{
				"m": map[string]any{
					"key": map[string]any{
						"subkey": "hello",
					},
				},
			},
			wantKinds: map[string]celast.ExprKind{
				"v3":     celast.CallKind,
				"v4":     celast.ComprehensionKind,
				"latest": celast.ComprehensionKind,
			},
			wantOut: types.OptionalOf(types.String("hello")),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, e := range envs {
				t.Run(e.name, func(t *testing.T) {
					ast, iss := e.env.Compile(tc.expr)
					if iss.Err() != nil {
						t.Fatalf("Compile() failed: %v", iss.Err())
					}
					if expectedKind, ok := tc.wantKinds[e.name]; ok {
						if gotKind := ast.NativeRep().Expr().Kind(); gotKind != expectedKind {
							t.Errorf("Expr().Kind() got %v, wanted %v", gotKind, expectedKind)
						}
					}
					prg, err := e.env.Program(ast)
					if err != nil {
						t.Fatalf("Program() failed: %v", err)
					}
					in := tc.in
					if in == nil {
						in = map[string]any{}
					}
					out, _, err := prg.Eval(in)
					if err != nil {
						t.Fatalf("Eval() failed: %v", err)
					}
					if out.Equal(tc.wantOut) != types.True {
						t.Errorf("Eval() got %v, wanted %v", out, tc.wantOut)
					}
				})
			}
		})
	}
}

func TestOptionalMapCost(t *testing.T) {
	commonOpts := []EnvOption{
		Variable("self", MapType(StringType, ListType(StringType))),
	}
	envs := []struct {
		name string
		env  *Env
	}{
		{name: "v3", env: testEnv(t, append(commonOpts, OptionalTypes(OptionalTypesVersion(3)))...)},
		{name: "v4", env: testEnv(t, append(commonOpts, OptionalTypes(OptionalTypesVersion(4)))...)},
		{name: "latest", env: testEnv(t, append(commonOpts, OptionalTypes())...)},
	}

	tests := []struct {
		name       string
		expr       string
		in         map[string]any
		v3Est      cost.CostEstimate
		v3Actual   uint64
		v4Est      cost.CostEstimate
		v4Actual   uint64
		latestEst  cost.CostEstimate
		latestCost uint64
	}{
		{
			name:       "string equality optMap",
			expr:       `optional.of('a').optMap(v, v == 'value').hasValue()`,
			v3Est:      cost.RangedCostEstimate(4, 8),
			v3Actual:   8,
			v4Est:      cost.RangedCostEstimate(5, 9),
			v4Actual:   9,
			latestEst:  cost.RangedCostEstimate(5, 9),
			latestCost: 9,
		},
		{
			name:       "string size optMap",
			expr:       `optional.of('abcdefgabcdefg').optMap(v, v.size()).hasValue()`,
			v3Est:      cost.RangedCostEstimate(4, 8),
			v3Actual:   8,
			v4Est:      cost.RangedCostEstimate(5, 9),
			v4Actual:   9,
			latestEst:  cost.RangedCostEstimate(5, 9),
			latestCost: 9,
		},
		{
			name:       "list size optMap",
			expr:       `optional.of([1, 2, 3, 4, 5]).optMap(v, v.size()).hasValue()`,
			v3Est:      cost.RangedCostEstimate(14, 28),
			v3Actual:   28,
			v4Est:      cost.RangedCostEstimate(15, 19),
			v4Actual:   19,
			latestEst:  cost.RangedCostEstimate(15, 19),
			latestCost: 19,
		},
		{
			name: "map index optMap",
			expr: `self.l[?0].optMap(v, v == 'a').hasValue()`,
			in: map[string]any{
				"self": map[string]any{"l": []string{"a"}},
			},
			v3Est:      cost.RangedCostEstimate(6, 12),
			v3Actual:   12,
			v4Est:      cost.RangedCostEstimate(7, 11),
			v4Actual:   11,
			latestEst:  cost.RangedCostEstimate(7, 11),
			latestCost: 11,
		},
	}

	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			if in == nil {
				in = map[string]any{}
			}
			for _, ver := range envs {
				var wantEst cost.CostEstimate
				var wantActual uint64
				switch ver.name {
				case "v3":
					wantEst, wantActual = tc.v3Est, tc.v3Actual
				case "v4":
					wantEst, wantActual = tc.v4Est, tc.v4Actual
				case "latest":
					wantEst, wantActual = tc.latestEst, tc.latestCost
				}

				ast, iss := ver.env.Compile(tc.expr)
				if iss.Err() != nil {
					t.Fatalf("%s Compile(%q) failed: %v", ver.name, tc.expr, iss.Err())
				}
				est, err := ver.env.EstimateCost(ast, testCostEstimator{hints: map[string]uint64{}})
				if err != nil {
					t.Fatalf("%s EstimateCost(%q) failed: %v", ver.name, tc.expr, err)
				}
				if est.Min != wantEst.Min || est.Max != wantEst.Max {
					t.Errorf("%s EstimateCost(%q) got [%d, %d], wanted [%d, %d]",
						ver.name, tc.expr, est.Min, est.Max, wantEst.Min, wantEst.Max)
				}
				prg, err := ver.env.Program(ast, CostTracking(nil))
				if err != nil {
					t.Fatalf("%s Program(%q) failed: %v", ver.name, tc.expr, err)
				}
				_, det, err := prg.Eval(in)
				if err != nil {
					t.Fatalf("%s Eval(%q) failed: %v", ver.name, tc.expr, err)
				}
				actual := *det.ActualCost()
				if actual != wantActual {
					t.Errorf("%s ActualCost(%q) got %d, wanted %d", ver.name, tc.expr, actual, wantActual)
				}
				if est.Min > actual || actual > est.Max {
					t.Errorf("%s ActualCost(%q) = %d outside of estimate range [%d, %d]",
						ver.name, tc.expr, actual, est.Min, est.Max)
				}
			}
		})
	}
}

// TestOptionalHasValueArgType verifies that the argument type must agree with the type held by the
// optional, including when the argument is itself an optional_type(T).
func TestOptionalHasValueArgType(t *testing.T) {
	env := testEnv(t,
		OptionalTypes(),
		Variable("optInt", OptionalType(IntType)),
		Variable("optOptInt", OptionalType(OptionalType(IntType))),
	)
	tests := []struct {
		expr string
		err  string
	}{
		{expr: `optInt.hasValue(1)`},
		{expr: `optOptInt.hasValue(optional.of(1))`},
		{
			expr: `optInt.hasValue('1')`,
			err:  "found no matching overload for 'hasValue' applied to 'optional_type(int).(string)'",
		},
		{
			// The argument is compared against the optional's value, so an optional_type(int)
			// argument does not match an optional_type(int) receiver.
			expr: `optInt.hasValue(optional.of(1))`,
			err:  "found no matching overload for 'hasValue' applied to 'optional_type(int).(optional_type(int))'",
		},
		{
			expr: `optOptInt.hasValue(1)`,
			err:  "found no matching overload for 'hasValue' applied to 'optional_type(optional_type(int)).(int)'",
		},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.expr, func(t *testing.T) {
			_, iss := env.Compile(tc.expr)
			if tc.err == "" {
				if iss.Err() != nil {
					t.Fatalf("env.Compile(%v) failed: %v", tc.expr, iss.Err())
				}
				return
			}
			if iss.Err() == nil {
				t.Fatalf("env.Compile(%v) succeeded, wanted error %q", tc.expr, tc.err)
			}
			if !strings.Contains(iss.Err().Error(), tc.err) {
				t.Errorf("env.Compile(%v) got error %v, wanted %q", tc.expr, iss.Err(), tc.err)
			}
		})
	}
}

func TestParserExpressionSizeLimit(t *testing.T) {
	env := testEnv(t, ParserExpressionSizeLimit(10))
	_, iss := env.Parse("'greeting'")
	if iss.Err() != nil {
		t.Errorf("Parse('greeting') failed: %v", iss.Err())
	}
	_, iss = env.Parse("'greetings'")
	if !strings.Contains(iss.Err().Error(), "size exceeds limit") {
		t.Errorf("Parse('greetings') got unexpected error: %v", iss.Err())
	}
}

func TestExpressionNodeLimit(t *testing.T) {
	tests := []struct {
		name         string
		expr         string
		limit        int
		expectErr    bool
		errSubstring string
	}{
		{
			name:      "single optMap within limit",
			expr:      "x.optMap(a, a + 1)",
			limit:     500,
			expectErr: false,
		},
		{
			name:         "chained optMap exceeding configured limit",
			expr:         "x.optMap(a, a + 1).optMap(b, b + 1).optMap(c, c + 1).optMap(d, d + 1).optMap(e, e + 1).optMap(f, f + 1)",
			limit:        100,
			expectErr:    true,
			errSubstring: "expression count exceeds limit of 100 while expanding macro 'optMap'",
		},
		{
			name:         "chained optMap of various complexity exceeding default limit",
			expr:         "x.optMap(a, [a, a]).optMap(b, {b: b}).optMap(c, c + 1).optMap(d, d + 2).optMap(e, e + 3).optMap(f, f + 4).optMap(g, g + 5).optMap(h, h + 6).optMap(i, i + 7).optMap(j, j + 8).optMap(k, k + 9).optMap(l, l + 10).optMap(m, m + 11).optMap(n, n + 12)",
			limit:        200, // default limit 100,000
			expectErr:    true,
			errSubstring: "expression count exceeds limit of 200 while expanding macro 'optMap'",
		},
		{
			name:      "chained optMap with unbounded limit (-1)",
			expr:      "x.optMap(a, a + 1).optMap(b, b + 1).optMap(c, c + 1).optMap(d, d + 1).optMap(e, e + 1).optMap(f, f + 1)",
			limit:     -1,
			expectErr: false,
		},
	}

	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			opts := []EnvOption{
				OptionalTypes(),
				Variable("x", OptionalType(IntType)),
			}
			if tc.limit != 0 {
				opts = append(opts, ExpressionNodeLimit(tc.limit))
			}
			env := testEnv(t, opts...)
			_, iss := env.Parse(tc.expr)
			if tc.expectErr {
				if iss.Err() == nil {
					t.Fatalf("Parse(%q) succeeded, expected error containing %q", tc.expr, tc.errSubstring)
				}
				if !strings.Contains(iss.Err().Error(), tc.errSubstring) {
					t.Errorf("Parse(%q) got error %v, expected substring %q", tc.expr, iss.Err(), tc.errSubstring)
				}
			} else {
				if iss.Err() != nil {
					t.Errorf("Parse(%q) unexpectedly failed: %v", tc.expr, iss.Err())
				}
			}
		})
	}
}

func TestExpressionNodeLimitCheck(t *testing.T) {
	env, err := NewEnv(ExpressionNodeLimit(5), Variable("x", IntType))
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	parseEnv, err := NewEnv(ExpressionNodeLimit(-1), Variable("x", IntType))
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := parseEnv.Parse("x + 1 + 2 + 3 + 4 + 5")
	if iss.Err() != nil {
		t.Fatalf("Parse() failed: %v", iss.Err())
	}
	_, iss = env.Check(ast)
	if iss.Err() == nil {
		t.Fatal("Check() succeeded, expected node count limit error")
	}
	if !strings.Contains(iss.Err().Error(), "expression node count exceeds limit") {
		t.Errorf("Check() got error %v, expected node count limit error", iss.Err())
	}
}

// nestedMapType returns a map type nested depth levels deep in both its key and its value:
// 2^(depth+1)-1 type nodes.
func nestedMapType(depth int) *Type {
	t := IntType
	for i := 0; i < depth; i++ {
		t = MapType(t, t)
	}
	return t
}

func TestInferredTypeComplexityLimit(t *testing.T) {
	tests := []struct {
		name string
		// limit is the configured limit. Zero leaves the limit at its default.
		limit   int
		expr    string
		wantErr string
	}{
		{name: "default within limit", expr: "m255"},
		{name: "default at limit", expr: "[m255]"},
		{name: "default over limit", expr: "m511", wantErr: "inferred type exceeds complexity limit: 256"},
		{name: "configured at limit", limit: 4, expr: "[[[1]]]"},
		{name: "configured over limit", limit: 4, expr: "[[[[1]]]]", wantErr: "inferred type exceeds complexity limit: 4"},
		{name: "raised limit", limit: 512, expr: "m511"},
		{name: "unbounded", limit: -1, expr: "[[m511]]"},
		{name: "unbounded with any negative value", limit: -100, expr: "[[m511]]"},
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			opts := []EnvOption{
				Variable("m255", nestedMapType(7)),
				Variable("m511", nestedMapType(8)),
			}
			if tc.limit != 0 {
				opts = append(opts, InferredTypeComplexityLimit(tc.limit))
			}
			env := testEnv(t, opts...)
			_, iss := env.Compile(tc.expr)
			if tc.wantErr == "" {
				if iss.Err() != nil {
					t.Errorf("Compile(%q) failed: %v", tc.expr, iss.Err())
				}
				return
			}
			if iss.Err() == nil {
				t.Fatalf("Compile(%q) succeeded, wanted error containing %q", tc.expr, tc.wantErr)
			}
			if len(iss.Errors()) != 1 || !strings.Contains(iss.Err().Error(), tc.wantErr) {
				t.Errorf("Compile(%q) got error %v, wanted a single error containing %q", tc.expr, iss.Err(), tc.wantErr)
			}
		})
	}
}

func TestInferredTypeComplexityLimitExtend(t *testing.T) {
	const expr = "[[[[1]]]]"
	const wantErr = "inferred type exceeds complexity limit: 4"
	base := testEnv(t, InferredTypeComplexityLimit(4))

	// The limit is inherited by an extended environment.
	child, err := base.Extend(Variable("x", IntType))
	if err != nil {
		t.Fatalf("base.Extend() failed: %v", err)
	}
	if _, iss := child.Compile(expr); iss.Err() == nil || !strings.Contains(iss.Err().Error(), wantErr) {
		t.Errorf("child.Compile(%q) got %v, wanted error containing %q", expr, iss.Err(), wantErr)
	}

	// The extended environment may change the limit, which leaves the base environment as it was.
	relaxed, err := base.Extend(InferredTypeComplexityLimit(-1))
	if err != nil {
		t.Fatalf("base.Extend() failed: %v", err)
	}
	if _, iss := relaxed.Compile(expr); iss.Err() != nil {
		t.Errorf("relaxed.Compile(%q) failed: %v", expr, iss.Err())
	}
	if _, iss := base.Compile(expr); iss.Err() == nil || !strings.Contains(iss.Err().Error(), wantErr) {
		t.Errorf("base.Compile(%q) got %v, wanted error containing %q", expr, iss.Err(), wantErr)
	}
}

func TestOptionalMapAttributesVariablesLiteralsPartialAndTracking(t *testing.T) {
	// 1. Literal & Variable Map optional indexing across various native and CEL map types
	env := testEnv(t,
		OptionalTypes(),
		Variable("intMap", MapType(IntType, StringType)),
		Variable("strMap", MapType(StringType, IntType)),
		Variable("kInt", IntType),
		Variable("kStr", StringType),
		Variable("nested", MapType(StringType, MapType(IntType, StringType))),
	)

	adapter := env.TypeAdapter()

	tests := []struct {
		name string
		expr string
		in   map[string]any
		out  ref.Val
	}{
		{
			name: "literal map int key present",
			expr: `{0: "zero", 1: "one"}[?0]`,
			out:  types.OptionalOf(types.String("zero")),
		},
		{
			name: "literal map int key missing",
			expr: `{0: "zero", 1: "one"}[?2]`,
			out:  types.OptionalNone,
		},
		{
			name: "literal map string key present",
			expr: `{"a": 10, "b": 20}[?"a"]`,
			out:  types.OptionalOf(types.Int(10)),
		},
		{
			name: "literal map string key missing",
			expr: `{"a": 10, "b": 20}[?"c"]`,
			out:  types.OptionalNone,
		},
		{
			name: "var map int key present",
			expr: `intMap[?0]`,
			in: map[string]any{
				"intMap": map[int64]string{0: "zero", 1: "one"},
			},
			out: types.OptionalOf(types.String("zero")),
		},
		{
			name: "var map int key missing",
			expr: `intMap[?99]`,
			in: map[string]any{
				"intMap": map[int64]string{0: "zero"},
			},
			out: types.OptionalNone,
		},
		{
			name: "var map with var key",
			expr: `intMap[?kInt]`,
			in: map[string]any{
				"intMap": map[int]string{5: "five"},
				"kInt":   5,
			},
			out: types.OptionalOf(types.String("five")),
		},
		{
			name: "var map string with var key missing",
			expr: `strMap[?kStr]`,
			in: map[string]any{
				"strMap": map[string]int{"hello": 42},
				"kStr":   "missing",
			},
			out: types.OptionalNone,
		},
		{
			name: "refVal map through native adapter",
			expr: `intMap[?kInt]`,
			in: map[string]any{
				"intMap": types.NewRefValMap(adapter, map[ref.Val]ref.Val{
					types.Int(7): types.String("seven"),
				}),
				"kInt": 7,
			},
			out: types.OptionalOf(types.String("seven")),
		},
		{
			name: "nested optional chaining",
			expr: `nested[?"sub"][?42]`,
			in: map[string]any{
				"nested": map[string]any{
					"sub": map[int64]string{42: "answer"},
				},
			},
			out: types.OptionalOf(types.String("answer")),
		},
		{
			name: "nested optional chaining missing middle",
			expr: `nested[?"missing"][?42]`,
			in: map[string]any{
				"nested": map[string]any{},
			},
			out: types.OptionalNone,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast, CostTracking(nil), EvalOptions(OptTrackState))
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			in := tc.in
			if in == nil {
				in = map[string]any{}
			}
			out, det, err := prg.Eval(in)
			if err != nil {
				t.Fatalf("Eval() failed: %v", err)
			}
			if out.Equal(tc.out) != types.True {
				t.Errorf("Eval(%q) got %v, wanted %v", tc.expr, out, tc.out)
			}
			// Verify cost and state tracking
			if det.ActualCost() == nil || *det.ActualCost() == 0 {
				t.Errorf("expected non-zero tracked cost for %q", tc.expr)
			}
			if det.State() == nil || len(det.State().IDs()) == 0 {
				t.Errorf("expected evaluation state to be recorded for %q", tc.expr)
			}
		})
	}

	// 2. Partial attribute / Unknown resolution tests
	partialTests := []struct {
		name string
		expr string
		vars map[string]any
	}{
		{
			name: "partial attribute unknown key",
			expr: `intMap[?kInt]`,
			vars: map[string]any{
				"intMap": map[int64]string{0: "zero"},
			},
		},
		{
			name: "partial attribute unknown map",
			expr: `intMap[?0]`,
			vars: map[string]any{},
		},
	}
	for _, tc := range partialTests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast, EvalOptions(OptPartialEval))
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			act, err := env.PartialVars(tc.vars)
			if err != nil {
				t.Fatalf("PartialVars() failed: %v", err)
			}
			out, _, err := prg.Eval(act)
			if err != nil {
				t.Fatalf("Eval() failed: %v", err)
			}
			if _, isUnk := out.(*types.Unknown); !isUnk {
				t.Errorf("expected Unknown for %q, got %v (%T)", tc.expr, out, out)
			}
		})
	}
}

func BenchmarkOptionalValues(b *testing.B) {
	env := testEnv(b,
		OptionalTypes(),
		Variable("x", OptionalType(IntType)),
		Variable("y", OptionalType(IntType)),
		Variable("z", IntType),
	)
	ast, iss := env.Compile("x.or(y).orValue(z)")
	if iss.Err() != nil {
		b.Fatalf("env.Compile(x.or(y).orValue(z)) failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptOptimize))
	if err != nil {
		b.Errorf("env.Program() failed: %v", err)
	}
	input := map[string]any{
		"x": types.OptionalNone,
		"y": types.OptionalNone,
		"z": 42,
	}
	for b.Loop() {
		prg.Eval(input)
	}
}

func BenchmarkDynamicDispatch(b *testing.B) {
	env := testEnv(b,
		HomogeneousAggregateLiterals(),
		Function("first",
			MemberOverload("first_list_int", []*Type{ListType(IntType)}, IntType,
				UnaryBinding(func(list ref.Val) ref.Val {
					l := list.(traits.Lister)
					if l.Size() == types.IntZero {
						return types.IntZero
					}
					return l.Get(types.IntZero)
				}),
			),
			MemberOverload("first_list_double", []*Type{ListType(DoubleType)}, DoubleType,
				UnaryBinding(func(list ref.Val) ref.Val {
					l := list.(traits.Lister)
					if l.Size() == types.IntZero {
						return types.Double(0.0)
					}
					return l.Get(types.IntZero)
				}),
			),
			MemberOverload("first_list_string", []*Type{ListType(StringType)}, StringType,
				UnaryBinding(func(list ref.Val) ref.Val {
					l := list.(traits.Lister)
					if l.Size() == types.IntZero {
						return types.String("")
					}
					return l.Get(types.IntZero)
				}),
			),
			MemberOverload("first_list_list_string", []*Type{ListType(ListType(StringType))}, ListType(StringType),
				UnaryBinding(func(list ref.Val) ref.Val {
					l := list.(traits.Lister)
					if l.Size() == types.IntZero {
						return types.DefaultTypeAdapter.NativeToValue([]string{})
					}
					return l.Get(types.IntZero)
				}),
			),
		),
	)
	prg := compile(b, env, `
		[].first() == 0
		&& [1, 2].first() == 1
		&& [1.0, 2.0].first() == 1.0
		&& ["hello", "world"].first() == "hello"
		&& [["hello"], ["world", "!"]].first().first() == "hello"`)
	prgDyn := compile(b, env, `
		dyn([]).first() == 0
		&& dyn([1, 2]).first() == 1
		&& dyn([1.0, 2.0]).first() == 1.0
		&& dyn(["hello", "world"]).first() == "hello"
		&& dyn([["hello"], ["world", "!"]]).first().first() == "hello"`)
	b.ResetTimer()
	b.Run("DirectDispatch", func(b *testing.B) {
		for b.Loop() {
			prg.Eval(NoVars())
		}
	})
	b.ResetTimer()
	b.Run("DynamicDispatch", func(b *testing.B) {
		for b.Loop() {
			prgDyn.Eval(NoVars())
		}
	})
}

func BenchmarkProgramPlan(b *testing.B) {
	b.Run("NewEnv", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, err := NewEnv(
				Variable("ai", IntType),
				Variable("ar", MapType(StringType, StringType)),
			)
			if err != nil {
				b.Fatalf("NewEnv() failed: %v", err)
			}
		}
	})

	baseEnv, err := NewEnv()
	if err != nil {
		b.Fatalf("NewEnv() failed: %v", err)
	}

	b.Run("ExtendEnv", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, err := baseEnv.Extend(
				Variable("ai", IntType),
				Variable("ar", MapType(StringType, StringType)),
			)
			if err != nil {
				b.Fatalf("baseEnv.Extend() failed: %v", err)
			}
		}
	})

	env, err := baseEnv.Extend(
		Variable("ai", IntType),
		Variable("ar", MapType(StringType, StringType)),
	)
	if err != nil {
		b.Fatalf("Extend() failed: %v", err)
	}
	astSimple, iss := env.Compile("ai == 20 || ar['foo'] == 'bar'")
	if iss.Err() != nil {
		b.Fatalf("env.Compile() failed: %v", iss.Err())
	}
	astOpt, iss := env.Compile("ai in [10, 20, 30] || 'foo' in ar")
	if iss.Err() != nil {
		b.Fatalf("env.Compile() failed: %v", iss.Err())
	}

	b.Run("Default", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, err := env.Program(astSimple)
			if err != nil {
				b.Fatalf("env.Program() failed: %v", err)
			}
		}
	})

	b.Run("OptimizeUnneeded", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, err := env.Program(astSimple, EvalOptions(OptOptimize))
			if err != nil {
				b.Fatalf("env.Program() failed: %v", err)
			}
		}
	})

	b.Run("OptimizeNeeded", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, err := env.Program(astOpt, EvalOptions(OptOptimize))
			if err != nil {
				b.Fatalf("env.Program() failed: %v", err)
			}
		}
	})
}

func TestAstProgramNilValue(t *testing.T) {
	var ast *Ast = nil
	env := testEnv(t)
	prg, err := env.Program(ast)
	if err == nil || !strings.Contains(err.Error(), "unsupported expr") {
		t.Errorf("env.Program() got (%v,%v) wanted unsupported expr error", prg, err)
	}
}

func TestJSONFieldNames(t *testing.T) {
	tests := []struct {
		name           string
		expr           string
		jsonFieldNames bool
	}{
		{
			name: "proto simple field",
			expr: `msg.single_int32 == 1`,
		},
		{
			name: "proto map field",
			expr: `msg.map_string_string['key'] == 'value'`,
		},
		{
			name:           "json simple field",
			expr:           `msg.singleInt32 == 1`,
			jsonFieldNames: true,
		},
		{
			name:           "json repeated field",
			expr:           `msg.mapStringString['key'] == 'value'`,
			jsonFieldNames: true,
		},
		{
			name:           "message with json field",
			expr:           `TestAllTypes{singleInt32: 1} != msg`,
			jsonFieldNames: true,
		},
		{
			name:           "message with json field and proto fallback",
			expr:           `dyn(TestAllTypes{singleInt32: 2}).single_int32 == 2`,
			jsonFieldNames: true,
		},
		{
			name:           "json with proto fallback",
			expr:           `dyn(msg).single_int32 == dyn(msg).singleInt32`,
			jsonFieldNames: true,
		},
		{
			name:           "proto with extensions",
			expr:           `google.expr.proto2.test.ExampleType{fooBar: 'value'}.fooBar == 'value'`,
			jsonFieldNames: true,
		},
		{
			name: "json opt fields",
			expr: "jsonOptMsg.int32_snake_case_json_name == 1 && " +
				"jsonOptMsg.int64CamelCaseJsonName == 2 && " +
				"jsonOptMsg.uint32DefaultJsonName == 3u && " +
				"jsonOptMsg.`uint64-custom-json-name` == 4u && " +
				"jsonOptMsg.single_string == 'shadows' && " +
				"jsonOptMsg.singleString == 'shadowed'",
			jsonFieldNames: true,
		},
		{
			name: "json opt fields fallback",
			expr: "dyn(jsonOptMsg).int32_snake_case_json_name == 1 && " +
				"dyn(jsonOptMsg).`uint64-custom-json-name` == 4u && " +
				"dyn(jsonOptMsg).single_string == 'shadows' && " +
				"dyn(jsonOptMsg).string_json_name_shadows == 'shadows' && " +
				"dyn(jsonOptMsg).singleString == 'shadowed'",
			jsonFieldNames: true,
		},
	}
	msg := &proto3pb.TestAllTypes{
		SingleInt32: 1,
		MapStringString: map[string]string{
			"key": "value",
		},
	}
	jsonOptMsg := &proto3pb.TestJsonNames{
		Int32SnakeCaseJsonName: 1,
		Int64CamelCaseJsonName: 2,
		Uint32DefaultJsonName:  3,
		Uint64CustomJsonName:   4,
		StringJsonNameShadows:  "shadows",
		SingleString:           "shadowed",
	}
	for _, tst := range tests {
		tc := tst
		t.Run(tc.name, func(t *testing.T) {
			env, err := NewEnv(
				EnableIdentifierEscapeSyntax(),
				JSONFieldNames(tc.jsonFieldNames),
				Types(msg, &proto2pb.ExternalMessageType{}, jsonOptMsg),
				Container(string(msg.ProtoReflect().Descriptor().ParentFile().Package())),
				Variable("msg", ObjectType(string(msg.ProtoReflect().Descriptor().FullName()))),
				Variable("jsonOptMsg", ObjectType(string(jsonOptMsg.ProtoReflect().Descriptor().FullName()))),
			)
			if err != nil {
				t.Fatalf("NewEnv() failed: %v", err)
			}
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile() failed: %v", iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			out, _, err := prg.Eval(map[string]any{"msg": msg, "jsonOptMsg": jsonOptMsg})
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			if out != types.True {
				t.Errorf("prg.Eval() got %v, wanted 'true'", out)
			}

			if tc.jsonFieldNames {
				noJSONEnv, err := env.Extend(JSONFieldNames(false))
				if err != nil {
					t.Fatalf("env.Extend() failed: %v", err)
				}
				_, err = noJSONEnv.Program(ast)
				if err == nil {
					t.Fatal("env with json disabled allowed program with json extension to be planned")
				}
			} else {
				jsonEnv, err := env.Extend(JSONFieldNames(true))
				if err != nil {
					t.Fatalf("env.Extend() failed: %v", err)
				}
				prg, err = jsonEnv.Program(ast)
				if err != nil {
					t.Fatalf("env.Program() failed: %v", err)
				}
				out, _, err := prg.Eval(map[string]any{"msg": msg})
				if err != nil {
					t.Fatalf("prg.Eval() failed: %v", err)
				}
				if out != types.True {
					t.Errorf("prg.Eval() got %v, wanted 'true'", out)
				}
			}
		})
	}
}

func TestJSONFieldNamesInvalidProvider(t *testing.T) {
	type wrapperRegistry struct {
		*types.Registry
	}
	reg, err := types.NewRegistry(types.JSONFieldNames(true))
	if err != nil {
		t.Fatalf("types.NewRegistry() failed: %v", err)
	}
	wrapped := wrapperRegistry{Registry: reg}
	_, err = NewEnv(CustomTypeProvider(wrapped), CustomTypeAdapter(reg), JSONFieldNames(true))
	if err == nil {
		t.Error("NewEnv() created a CEL environment successfully despite incompatible configs")
	}
}

// TODO: ideally testCostEstimator and testRuntimeCostEstimator would be shared in a test fixtures package
type testCostEstimator struct {
	hints map[string]uint64
}

func (tc testCostEstimator) EstimateSize(element cost.AstNode) *cost.SizeEstimate {
	if l, ok := tc.hints[strings.Join(element.Path(), ".")]; ok {
		est := cost.RangedSizeEstimate(0, l)
		return &est
	}
	return nil
}

func (tc testCostEstimator) EstimateCallCost(function, overloadID string, target *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
	return nil
}

func estimateTimestampToYear(estimator cost.Estimator, target *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
	return &cost.CallEstimate{CostEstimate: cost.FixedCostEstimate(7)}
}

type testRuntimeCostEstimator struct{}

var timeToYearCost uint64 = 7

func (e testRuntimeCostEstimator) CallCost(function, overloadID string, args []ref.Val, result ref.Val) *uint64 {
	argsSize := make([]uint64, len(args))
	for i, arg := range args {
		reflectV := reflect.ValueOf(arg.Value())
		switch reflectV.Kind() {
		// Note that the CEL bytes type is implemented with Go byte slices, therefore also supported by the following
		// code.
		case reflect.String, reflect.Array, reflect.Slice, reflect.Map:
			argsSize[i] = uint64(reflectV.Len())
		default:
			argsSize[i] = 1
		}
	}
	return nil
}

func trackTimestampToYear(args []ref.Val, result ref.Val) *uint64 {
	return &timeToYearCost
}

func testEnv(t testing.TB, opts ...EnvOption) *Env {
	t.Helper()
	e, err := NewEnv(opts...)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	return e
}

func compile(t testing.TB, env *Env, expr string) Program {
	t.Helper()
	prg, err := compileOrError(t, env, expr)
	if err != nil {
		t.Fatal(err)
	}
	return prg
}

func compileOrError(t testing.TB, env *Env, expr string) (Program, error) {
	t.Helper()
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		return nil, fmt.Errorf("env.Compile(%s) failed: %v", expr, iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptOptimize))
	if err != nil {
		return nil, fmt.Errorf("env.Program() failed: %v", err)
	}
	return prg, nil
}

func interpret(t testing.TB, env *Env, expr string, vars any) (ref.Val, error) {
	t.Helper()
	prg, err := compileOrError(t, env, expr)
	if err != nil {
		return nil, err
	}
	out, _, err := prg.Eval(vars)
	if err != nil {
		return nil, fmt.Errorf("prg.Eval(%v) failed: %v", vars, err)
	}
	return out, nil
}

func TestExpressionSizeLimitEarlyEnforcement(t *testing.T) {
	env, err := NewEnv(ParserExpressionSizeLimit(1000))
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	tests := []struct {
		name string
		mode string
	}{
		{name: "compile_rejects_oversized", mode: "compile"},
		{name: "parse_rejects_oversized", mode: "parse"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			payload := strings.Repeat("a", 10_000_000)

			var m1, m2 runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&m1)

			switch tc.mode {
			case "compile":
				_, iss := env.Compile(payload)
				if iss == nil || iss.Err() == nil {
					t.Fatal("expected size limit error, got nil")
				}
				if !strings.Contains(iss.Err().Error(), "expression code point size exceeds limit") {
					t.Fatalf("unexpected error: %v", iss.Err())
				}
			case "parse":
				_, iss := env.Parse(payload)
				if iss == nil || iss.Err() == nil {
					t.Fatal("expected size limit error, got nil")
				}
				if !strings.Contains(iss.Err().Error(), "expression code point size exceeds limit") {
					t.Fatalf("unexpected error: %v", iss.Err())
				}
			}

			runtime.ReadMemStats(&m2)
			allocDelta := (m2.TotalAlloc - m1.TotalAlloc) / (1024 * 1024)
			if allocDelta > 5 {
				t.Errorf("excessive memory allocation: %dMiB during %s (expected <5MiB with early enforcement)",
					allocDelta, tc.mode)
			}
			t.Logf("[%s] memory delta: %dMiB", tc.mode, allocDelta)
		})
	}
}

func TestProgramEvalInvalidInput(t *testing.T) {
	env, err := NewEnv()
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("true")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}

	tests := []struct {
		name    string
		input   any
		wantErr string
	}{
		{
			name:    "int input",
			input:   123,
			wantErr: "invalid input, wanted Activation or map[string]any",
		},
		{
			name:    "nil input",
			input:   nil,
			wantErr: "invalid input, wanted Activation or map[string]any",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := prg.Eval(tc.input)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Eval(%v) err = %v, expected error containing %q", tc.input, err, tc.wantErr)
			}
		})
	}
}

func TestProgramContextEvalInvalidInput(t *testing.T) {
	env, err := NewEnv()
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("true")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}

	tests := []struct {
		name    string
		ctx     context.Context
		input   any
		wantErr string
	}{
		{
			name:    "nil context",
			ctx:     nil,
			input:   map[string]any{},
			wantErr: "context can not be nil",
		},
		{
			name:    "invalid input type",
			ctx:     context.Background(),
			input:   123,
			wantErr: "invalid input, wanted Activation or map[string]any",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := prg.ContextEval(tc.ctx, tc.input)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("ContextEval(%v, %v) err = %v, expected error containing %q", tc.ctx, tc.input, err, tc.wantErr)
			}
		})
	}
}

func TestOptionalOperatorsLegacyEval(t *testing.T) {
	tests := []struct {
		name string
		expr interpreter.Interpretable
		want ref.Val
	}{
		{
			name: "optional or",
			expr: &evalOptionalOr{
				id:  1,
				lhs: interpreter.NewConstValue(2, types.OptionalOf(types.True)),
				rhs: interpreter.NewConstValue(3, types.False),
			},
			want: types.OptionalOf(types.True),
		},
		{
			name: "optional or rhs mismatch",
			expr: &evalOptionalOr{
				id:  1,
				lhs: interpreter.NewConstValue(2, types.OptionalNone),
				rhs: interpreter.NewConstValue(3, types.False),
			},
			want: types.NoSuchOverloadErr(),
		},
		{
			name: "optional or rhs err",
			expr: &evalOptionalOr{
				id:  1,
				lhs: interpreter.NewConstValue(2, types.OptionalNone),
				rhs: interpreter.NewConstValue(3, types.NewErr("rhs err")),
			},
			want: types.NewErr("rhs err"),
		},
		{
			name: "optional or rhs unknown",
			expr: &evalOptionalOr{
				id:  1,
				lhs: interpreter.NewConstValue(2, types.OptionalNone),
				rhs: interpreter.NewConstValue(3, types.NewUnknown(1, nil)),
			},
			want: types.NewUnknown(1, nil),
		},
		{
			name: "optional or value mismatch",
			expr: &evalOptionalOrValue{
				id:  4,
				lhs: interpreter.NewConstValue(5, types.True),
				rhs: interpreter.NewConstValue(6, types.False),
			},
			want: types.NoSuchOverloadErr(),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.expr.Eval(NoVars())
			if types.IsError(tc.want) {
				if !types.IsError(got) || got.(*types.Err).Error() != tc.want.(*types.Err).Error() {
					t.Errorf("Eval() = %v, wanted %v", got, tc.want)
				}
				return
			}
			if types.IsUnknown(tc.want) {
				if !types.IsUnknown(got) || !reflect.DeepEqual(got, tc.want) {
					t.Errorf("Eval() = %v, wanted %v", got, tc.want)
				}
				return
			}
			if got.Equal(tc.want) != types.True {
				t.Errorf("Eval() = %v, wanted %v", got, tc.want)
			}
		})
	}
}

func TestNativeTypeForAndAlias(t *testing.T) {
	type CustomAccount struct {
		ID   int64
		Name string
	}

	env, err := NewEnv(
		Types(
			NativeTypeFor[CustomAccount](NativeTypeAlias("custom.Account")),
		),
		Variable("acct", ObjectType("custom.Account")),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	ast, iss := env.Compile(`acct.Name == "Alice" && custom.Account{ID: 100, Name: "Bob"}.ID == 100`)
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}

	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}

	out, _, err := prg.Eval(map[string]any{
		"acct": CustomAccount{ID: 42, Name: "Alice"},
	})
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	if out != types.True {
		t.Errorf("Eval() got %v, wanted true", out)
	}
}

func TestNativeTypeOf(t *testing.T) {
	type CustomAccount struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}

	// Describe a native type which is only known at runtime, with struct tag options.
	refType := reflect.TypeOf(CustomAccount{})
	env, err := NewEnv(
		Types(NativeTypeOf(refType, NativeTypeAlias("custom.Account"), types.ParseStructTag("json"))),
		Variable("acct", ObjectType("custom.Account")),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile(`acct.name == "Alice" && custom.Account{id: 100}.id == 100`)
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	out, _, err := prg.Eval(map[string]any{"acct": CustomAccount{ID: 42, Name: "Alice"}})
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	if out != types.True {
		t.Errorf("Eval() got %v, wanted true", out)
	}
}

func TestTypeParameterInTypeType(t *testing.T) {
	t.Run("type_param_in_type_type_int", func(t *testing.T) {
		env, err := NewEnv(
			Function("cast",
				Overload("cast_val_to_type",
					[]*Type{DynType, types.NewTypeTypeWithParam(TypeParamType("T"))},
					TypeParamType("T"),
				),
			),
		)
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("cast('hello', int)")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		if !ast.OutputType().IsExactType(IntType) {
			t.Errorf("OutputType() = %v, wanted %v", ast.OutputType(), IntType)
		}
	})

	t.Run("type_param_in_type_type_string", func(t *testing.T) {
		env, err := NewEnv(
			Function("cast",
				Overload("cast_val_to_type",
					[]*Type{DynType, types.NewTypeTypeWithParam(TypeParamType("T"))},
					TypeParamType("T"),
				),
			),
		)
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("cast(123, string)")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		if !ast.OutputType().IsExactType(StringType) {
			t.Errorf("OutputType() = %v, wanted %v", ast.OutputType(), StringType)
		}
	})

	t.Run("composite_type_param_in_type_type", func(t *testing.T) {
		env, err := NewEnv(
			Function("first_elem_type",
				Overload("first_elem_type_list",
					[]*Type{DynType, types.NewTypeTypeWithParam(ListType(TypeParamType("T")))},
					TypeParamType("T"),
				),
			),
		)
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("first_elem_type('data', type([1]))")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		if !ast.OutputType().IsExactType(IntType) {
			t.Errorf("OutputType() = %v, wanted %v", ast.OutputType(), IntType)
		}
	})

	t.Run("nested_type_param_in_type_type", func(t *testing.T) {
		env, err := NewEnv(
			Function("unwrap_type",
				Overload("unwrap_type_t",
					[]*Type{types.NewTypeTypeWithParam(types.NewTypeTypeWithParam(TypeParamType("T")))},
					types.NewTypeTypeWithParam(TypeParamType("T")),
				),
			),
		)
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("unwrap_type(type(int))")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		wantType := types.NewTypeTypeWithParam(IntType)
		if !ast.OutputType().IsExactType(wantType) {
			t.Errorf("OutputType() = %v, wanted %v", ast.OutputType(), wantType)
		}
	})

	t.Run("type_map_erasure_comparison", func(t *testing.T) {
		env, err := NewEnv()
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("type({}) == map")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		if !ast.OutputType().IsExactType(BoolType) {
			t.Errorf("OutputType() = %v, wanted bool", ast.OutputType())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("Program() failed: %v", err)
		}
		out, _, err := prg.Eval(NoVars())
		if err != nil {
			t.Fatalf("Eval() failed: %v", err)
		}
		if out != types.True {
			t.Errorf("Eval() = %v, wanted true", out)
		}
	})

	t.Run("type_list_erasure_comparison", func(t *testing.T) {
		env, err := NewEnv()
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("type([1]) == list")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		if !ast.OutputType().IsExactType(BoolType) {
			t.Errorf("OutputType() = %v, wanted bool", ast.OutputType())
		}
	})

	t.Run("composite_type_comparisons", func(t *testing.T) {
		env, err := NewEnv()
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("list == type([1]) && map == type({1:2u})")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		if !ast.OutputType().IsExactType(BoolType) {
			t.Errorf("OutputType() = %v, wanted bool", ast.OutputType())
		}
	})

	t.Run("type_comparisons_between_different_types", func(t *testing.T) {
		env, err := NewEnv()
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		for _, expr := range []string{
			"type(1) == type('a')",
			"type(1) != uint",
			"type(1) != type(1u)",
			"type(1) == type(1u)",
		} {
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Errorf("Compile(%q) failed: %v", expr, iss.Err())
			} else if !ast.OutputType().IsExactType(BoolType) {
				t.Errorf("Compile(%q) OutputType() = %v, wanted bool", expr, ast.OutputType())
			}
		}

		// Verify evaluation of equality/inequality between different types
		ast, iss := env.Compile("type(1) != type(1u)")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("Program() failed: %v", err)
		}
		out, _, err := prg.Eval(NoVars())
		if err != nil {
			t.Fatalf("Eval() failed: %v", err)
		}
		if out != types.True {
			t.Errorf("Eval() = %v, wanted true", out)
		}

		ast, iss = env.Compile("type(1) == type(1u)")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		prg, err = env.Program(ast)
		if err != nil {
			t.Fatalf("Program() failed: %v", err)
		}
		out, _, err = prg.Eval(NoVars())
		if err != nil {
			t.Fatalf("Eval() failed: %v", err)
		}
		if out != types.False {
			t.Errorf("Eval() = %v, wanted false", out)
		}
	})

	t.Run("type_param_equality_unifies_type_params", func(t *testing.T) {
		env, err := NewEnv(
			Variable("x", types.NewTypeTypeWithParam(TypeParamType("T"))),
			Variable("y", types.NewTypeTypeWithParam(types.NewTypeTypeWithParam(TypeParamType("R")))),
		)
		if err != nil {
			t.Fatalf("NewEnv() failed: %v", err)
		}
		ast, iss := env.Compile("x == y")
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		if !ast.OutputType().IsExactType(BoolType) {
			t.Errorf("OutputType() = %v, wanted bool", ast.OutputType())
		}
	})
}

func TestOptionalListTypePermutations(t *testing.T) {
	env, err := NewEnv(OptionalTypes())
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	tests := []string{
		"[type([]), int, type(optional.none())]",
		"[type([]), type(optional.none()), int]",
		"[int, type([]), type(optional.none())]",
		"[int, type(optional.none()), type([])]",
		"[type(optional.none()), type([]), int]",
		"[type(optional.none()), int, type([])]",
	}
	wantListType := ListType(DynType)
	for _, expr := range tests {
		t.Run(expr, func(t *testing.T) {
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", expr, iss.Err())
			}
			if !ast.OutputType().IsExactType(wantListType) {
				t.Errorf("OutputType() = %v, wanted %v", ast.OutputType(), wantListType)
			}
			elements := ast.NativeRep().Expr().AsList().Elements()
			if len(elements) != 3 {
				t.Fatalf("len(elements) = %d, wanted 3", len(elements))
			}
			for i, elem := range elements {
				elemType := ast.NativeRep().GetType(elem.ID())
				if elemType == nil || elemType == types.ErrorType {
					t.Errorf("element %d type = %v, wanted valid type", i, elemType)
				}
			}
		})
	}
}

func TestCostSizingStrategy(t *testing.T) {
	env, err := NewEnv(
		CostSizingStrategy(cost.AggregateSizingStrategy()),
		Variable("str", StringType),
	)
	if err != nil {
		t.Fatalf("NewEnv failed: %v", err)
	}
	ast, iss := env.Compile(`str.startsWith("prefix")`)
	if iss.Err() != nil {
		t.Fatalf("Compile failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, CostTracking(nil))
	if err != nil {
		t.Fatalf("Program failed: %v", err)
	}
	evalDetails := &EvalDetails{}
	res, valDetails, err := prg.Eval(map[string]any{
		"str": "prefix_hello_world",
	})
	if err != nil {
		t.Fatalf("Eval failed: %v", err)
	}
	if res != types.True {
		t.Errorf("got %v, want true", res)
	}
	evalDetails = valDetails
	actualCost := *evalDetails.ActualCost()
	if actualCost == 0 {
		t.Errorf("expected non-zero actual cost, got %d", actualCost)
	}
}

func TestCostModel(t *testing.T) {
	model1 := cost.MemberOverload(overloads.StartsWithString,
		cost.EvalCost(cost.Scale(cost.Arg(0), 0.1)),
	)
	model2 := cost.MemberOverload(overloads.EndsWithString,
		cost.EvalCost(cost.Scale(cost.Arg(0), 0.1)),
	)
	env, err := NewEnv(
		CostModel(model1),
		CostModel(model2),
		CostSizingStrategy(cost.AggregateSizingStrategy()),
		Variable("str", StringType),
	)
	if err != nil {
		t.Fatalf("NewEnv failed: %v", err)
	}
	ast, iss := env.Compile(`str.startsWith("prefix") && str.endsWith("suffix")`)
	if iss.Err() != nil {
		t.Fatalf("Compile failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, CostTracking(nil))
	if err != nil {
		t.Fatalf("Program failed: %v", err)
	}
	res, valDetails, err := prg.Eval(map[string]any{
		"str": "prefix_middle_suffix",
	})
	if err != nil {
		t.Fatalf("Eval failed: %v", err)
	}
	if res != types.True {
		t.Errorf("got %v, want true", res)
	}
	actualCost := *valDetails.ActualCost()
	if actualCost == 0 {
		t.Errorf("expected non-zero actual cost, got %d", actualCost)
	}
}

// TestCostModelValidation covers rejection of a model whose projection has no runtime counterpart.
// Environment construction is the last point at which such a model can be reported.
func TestCostModelValidation(t *testing.T) {
	_, err := NewEnv(CostModel(
		cost.Overload(overloads.InList, cost.EvalCost(cost.ElemOf(cost.Const(3)))),
	))
	if err == nil {
		t.Fatal("NewEnv() succeeded, wanted the unanswerable projection reported")
	}
	if !strings.Contains(err.Error(), "ElemOf is not defined over Const") {
		t.Errorf("NewEnv() errored: %v, wanted the unanswerable projection reported", err)
	}
}

// TestCostModelValueProjections charges an element projection through a real evaluation. The two
// lists have the same length and the same number of literals, so every other term in the total is
// equal and the difference is the projection reading the elements themselves.
func TestCostModelValueProjections(t *testing.T) {
	env, err := NewEnv(CostModel(
		cost.Overload(overloads.InList, cost.EvalCost(cost.ElemTotal(cost.Arg(1)))),
	))
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	costOf := func(expr string) uint64 {
		t.Helper()
		ast, iss := env.Compile(expr)
		if iss.Err() != nil {
			t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
		}
		prg, err := env.Program(ast, CostTracking(nil))
		if err != nil {
			t.Fatalf("env.Program() failed: %v", err)
		}
		_, det, err := prg.Eval(NoVars())
		if err != nil {
			t.Fatalf("prg.Eval() failed: %v", err)
		}
		return *det.ActualCost()
	}
	// Total element sizes of 7 and 3 respectively.
	large := costOf(`'zz' in ['a', 'bbbb', 'cc']`)
	small := costOf(`'zz' in ['a', 'b', 'c']`)
	if large-small != 4 {
		t.Errorf("element projection charged %d - %d = %d, wanted a difference of 4",
			large, small, large-small)
	}
}

func TestCostModelVersion(t *testing.T) {
	// A model with BeforeVersion(1, ...) covers the env compiling user-supplied models at the
	// pinned revision rather than at the latest one.
	model := cost.MemberOverload(overloads.StartsWithString,
		cost.EvalCost(cost.Min(cost.Target(), cost.Arg(0))),
		cost.BeforeVersion(1, cost.EvalCost(cost.Ranged(cost.Const(1), cost.Min(cost.Target(), cost.Arg(0))))),
	)
	const expr = `"abcdef".startsWith("abcdef")`

	tests := []struct {
		name string
		opts []EnvOption
		want cost.CostEstimate
	}{
		{
			name: "latest by default",
			want: cost.FixedCostEstimate(6),
		},
		{
			// Version 0 reports a floor of 1 regardless of the operands' lower bounds.
			name: "pinned to v0",
			opts: []EnvOption{CostModelVersion(0)},
			want: cost.RangedCostEstimate(1, 6),
		},
		{
			name: "pinned to v1",
			opts: []EnvOption{CostModelVersion(1)},
			want: cost.FixedCostEstimate(6),
		},
	}
	var runtimeCosts []uint64
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env, err := NewEnv(append([]EnvOption{CostModel(model)}, tc.opts...)...)
			if err != nil {
				t.Fatalf("NewEnv() failed: %v", err)
			}
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("env.Compile(%q) failed: %v", expr, iss.Err())
			}
			est, err := env.EstimateCost(ast, nil)
			if err != nil {
				t.Fatalf("env.EstimateCost() failed: %v", err)
			}
			if est != tc.want {
				t.Errorf("env.EstimateCost() got %v, wanted %v", est, tc.want)
			}
			prg, err := env.Program(ast, CostTracking(nil))
			if err != nil {
				t.Fatalf("env.Program() failed: %v", err)
			}
			_, det, err := prg.Eval(NoVars())
			if err != nil {
				t.Fatalf("prg.Eval() failed: %v", err)
			}
			runtimeCosts = append(runtimeCosts, *det.ActualCost())
		})
	}
	// Revisions are an estimation concern only; none of them may move what is actually charged.
	for i, got := range runtimeCosts {
		if got != runtimeCosts[0] {
			t.Errorf("runtime cost for %q was %d, wanted %d as under every other revision",
				tests[i].name, got, runtimeCosts[0])
		}
	}
}
func TestLateBoundFunctions(t *testing.T) {
	env, err := NewEnv(
		Variable("x", IntType),
		Variable("y", IntType),
		Function("inc",
			Overload("inc_int", []*Type{IntType}, IntType, LateFunctionBinding()),
		),
		Function("add",
			Overload("add_int_int", []*Type{IntType, IntType}, IntType, LateFunctionBinding()),
		),
		Function("sum",
			Overload("sum_int_int_int", []*Type{IntType, IntType, IntType}, IntType, LateFunctionBinding()),
		),
		Function("now_unix",
			Overload("now_unix_zero", []*Type{}, IntType, LateFunctionBinding()),
		),
		Function("tag",
			MemberOverload("tag_int_string", []*Type{IntType, StringType}, IntType, LateFunctionBinding()),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	tests := []struct {
		name    string
		expr    string
		vars    map[string]any
		funcs   map[string]LateBoundFunction
		want    ref.Val
		wantErr string
	}{
		{
			name: "unary call",
			expr: "inc(x)",
			vars: map[string]any{"x": 5},
			funcs: map[string]LateBoundFunction{
				"inc": func(overloadID string, args ...ref.Val) ref.Val {
					return types.Int(args[0].(types.Int) + 1)
				},
			},
			want: types.Int(6),
		},
		{
			name:    "unary missing from activation",
			expr:    "inc(x)",
			vars:    map[string]any{"x": 5},
			wantErr: "no such overload: inc",
		},
		{
			name: "unary shadowed by a variable of the same name",
			expr: "inc(x)",
			vars: map[string]any{"x": 5, "inc": "not a function"},
			funcs: map[string]LateBoundFunction{
				"inc": func(overloadID string, args ...ref.Val) ref.Val {
					return types.Int(args[0].(types.Int) + 1)
				},
			},
			want: types.Int(6),
		},
		{
			name: "binary call",
			expr: "add(x, y)",
			vars: map[string]any{"x": 3, "y": 4},
			funcs: map[string]LateBoundFunction{
				"add": func(overloadID string, args ...ref.Val) ref.Val {
					return types.Int(args[0].(types.Int) + args[1].(types.Int))
				},
			},
			want: types.Int(7),
		},
		{
			name: "binary member call",
			expr: "x.tag('sample')",
			vars: map[string]any{"x": 42},
			funcs: map[string]LateBoundFunction{
				"tag": func(overloadID string, args ...ref.Val) ref.Val {
					return args[0]
				},
			},
			want: types.Int(42),
		},
		{
			name:    "binary missing from activation",
			expr:    "add(x, y)",
			vars:    map[string]any{"x": 3, "y": 4},
			wantErr: "no such overload: add",
		},
		{
			name: "varargs call",
			expr: "sum(x, y, 10)",
			vars: map[string]any{"x": 1, "y": 2},
			funcs: map[string]LateBoundFunction{
				"sum": func(overloadID string, args ...ref.Val) ref.Val {
					var total int64
					for _, arg := range args {
						total += int64(arg.(types.Int))
					}
					return types.Int(total)
				},
			},
			want: types.Int(13),
		},
		{
			name:    "varargs missing from activation",
			expr:    "sum(x, y, 10)",
			vars:    map[string]any{"x": 1, "y": 2},
			wantErr: "no such overload: sum",
		},
		{
			name: "zero arity call",
			expr: "now_unix()",
			vars: map[string]any{},
			funcs: map[string]LateBoundFunction{
				"now_unix": func(overloadID string, args ...ref.Val) ref.Val {
					return types.Int(1234567890)
				},
			},
			want: types.Int(1234567890),
		},
		{
			name:    "zero arity missing from activation",
			expr:    "now_unix()",
			vars:    map[string]any{},
			wantErr: "no such overload: now_unix",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			vars, err := FunctionVars(tc.vars, tc.funcs)
			if err != nil {
				t.Fatalf("FunctionVars() failed: %v", err)
			}
			out, _, err := prg.Eval(vars)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("Eval() got %v, wanted error %q", out, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("Eval() error = %v, wanted %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Eval() failed: %v", err)
			}
			if out.Equal(tc.want) != types.True {
				t.Errorf("Eval() got %v, wanted %v", out, tc.want)
			}
		})
	}
}

func TestLateBoundTrace(t *testing.T) {
	type traceEntry struct {
		tag string
		val any
	}

	tType := TypeParamType("T")
	env, err := NewEnv(
		Variable("a", IntType),
		Variable("b", IntType),
		Function("trace",
			Overload("trace_val", []*Type{tType}, tType, LateFunctionBinding()),
			Overload("trace_val_tag", []*Type{tType, StringType}, tType, LateFunctionBinding()),
			MemberOverload("trace_val_tag_member", []*Type{tType, StringType}, tType, LateFunctionBinding()),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	ast, iss := env.Compile(`trace(a, "input_a") + (b * 2).trace("calc_b") == trace(17, "expected")`)
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}

	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}

	var traceLogs []traceEntry
	traceFn := func(overloadID string, args ...ref.Val) ref.Val {
		val := args[0]
		tag := ""
		if len(args) > 1 {
			tag = string(args[1].(types.String))
		}
		traceLogs = append(traceLogs, traceEntry{tag: tag, val: val.Value()})
		// Return identity value of the input expression result
		return val
	}

	act, err := FunctionVars(
		map[string]any{"a": 5, "b": 6},
		map[string]LateBoundFunction{"trace": traceFn})
	if err != nil {
		t.Fatalf("FunctionVars() failed: %v", err)
	}
	out, _, err := prg.Eval(act)
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	if out != types.True {
		t.Errorf("Eval() got %v, wanted true", out)
	}

	expectedLogs := []traceEntry{
		{tag: "input_a", val: int64(5)},
		{tag: "calc_b", val: int64(12)},
		{tag: "expected", val: int64(17)},
	}
	if !reflect.DeepEqual(traceLogs, expectedLogs) {
		t.Errorf("traceLogs = %v, wanted %v", traceLogs, expectedLogs)
	}
}

func TestLateBoundFunctionSignatureGuard(t *testing.T) {
	env, err := NewEnv(
		Variable("dyn_val", DynType),
		Function("inc",
			Overload("inc_int", []*Type{IntType}, IntType, LateFunctionBinding()),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	tests := []struct {
		name    string
		expr    string
		parsed  bool
		vars    map[string]any
		want    ref.Val
		wantErr string
	}{
		{
			name: "declared signature satisfied",
			expr: "inc(1)",
			want: types.Int(2),
		},
		{
			name: "dyn argument matching the declaration",
			expr: "inc(dyn_val)",
			vars: map[string]any{"dyn_val": 1},
			want: types.Int(2),
		},
		{
			name:    "dyn argument violating the declaration",
			expr:    "inc(dyn_val)",
			vars:    map[string]any{"dyn_val": "not-an-int"},
			wantErr: "no such overload: inc",
		},
		{
			name:    "unchecked argument violating the declaration",
			expr:    "inc('not-an-int')",
			parsed:  true,
			wantErr: "no such overload: inc",
		},
		{
			name:    "unchecked arity mismatch",
			expr:    "inc(1, 2)",
			parsed:  true,
			wantErr: "no such overload: inc",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var ast *Ast
			var iss *Issues
			if tc.parsed {
				ast, iss = env.Parse(tc.expr)
			} else {
				ast, iss = env.Compile(tc.expr)
			}
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			act, err := FunctionVars(tc.vars, map[string]LateBoundFunction{
				// A binding which would panic if it were invoked with the wrong argument type,
				// proving the guard runs before the implementation.
				"inc": func(overloadID string, args ...ref.Val) ref.Val {
					return types.Int(args[0].(types.Int) + 1)
				},
			})
			if err != nil {
				t.Fatalf("FunctionVars() failed: %v", err)
			}
			out, _, err := prg.Eval(act)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("Eval() got %v, wanted error %q", out, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("Eval() error = %v, wanted %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Eval() failed: %v", err)
			}
			if out.Equal(tc.want) != types.True {
				t.Errorf("Eval() got %v, wanted %v", out, tc.want)
			}
		})
	}
}

func TestLateBoundFunctionOverloadID(t *testing.T) {
	env, err := NewEnv(
		Function("describe",
			Overload("describe_int", []*Type{IntType}, StringType, LateFunctionBinding()),
			Overload("describe_string", []*Type{StringType}, StringType, LateFunctionBinding()),
			MemberOverload("describe_int_member", []*Type{IntType}, StringType, LateFunctionBinding()),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	tests := []struct {
		name   string
		expr   string
		parsed bool
		want   string
	}{
		{name: "global int overload", expr: "describe(1)", want: "describe_int"},
		{name: "global string overload", expr: "describe('a')", want: "describe_string"},
		{name: "member overload", expr: "(1).describe()", want: "describe_int_member"},
		// Without a checked AST the overload is resolved from the runtime argument types and
		// the receiver style of the call.
		{name: "unchecked global int overload", expr: "describe(1)", parsed: true, want: "describe_int"},
		{name: "unchecked global string overload", expr: "describe('a')", parsed: true, want: "describe_string"},
		{name: "unchecked member overload", expr: "(1).describe()", parsed: true, want: "describe_int_member"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var ast *Ast
			var iss *Issues
			if tc.parsed {
				ast, iss = env.Parse(tc.expr)
			} else {
				ast, iss = env.Compile(tc.expr)
			}
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			act, err := FunctionVars(NoVars(), map[string]LateBoundFunction{
				"describe": func(overloadID string, args ...ref.Val) ref.Val {
					return types.String(overloadID)
				},
			})
			if err != nil {
				t.Fatalf("FunctionVars() failed: %v", err)
			}
			out, _, err := prg.Eval(act)
			if err != nil {
				t.Fatalf("Eval() failed: %v", err)
			}
			if out.Equal(types.String(tc.want)) != types.True {
				t.Errorf("Eval() got %v, wanted %v", out, tc.want)
			}
		})
	}
}

func TestLateBoundFunctionVariableNamespace(t *testing.T) {
	// Late bindings are supplied in a namespace which is separate from variables, so the same
	// qualified name may refer to both a variable and a late-bound function.
	env, err := NewEnv(
		Variable("inc", IntType),
		Function("inc", Overload("inc_int", []*Type{IntType}, IntType, LateFunctionBinding())),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("inc(inc)")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	act, err := FunctionVars(map[string]any{"inc": 41}, map[string]LateBoundFunction{
		"inc": func(overloadID string, args ...ref.Val) ref.Val {
			return types.Int(args[0].(types.Int) + 1)
		},
	})
	if err != nil {
		t.Fatalf("FunctionVars() failed: %v", err)
	}
	out, _, err := prg.Eval(act)
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	if out.Equal(types.Int(42)) != types.True {
		t.Errorf("Eval() got %v, wanted 42", out)
	}
}

func TestLateBoundFunctionCost(t *testing.T) {
	env, err := NewEnv(
		Variable("x", IntType),
		Function("rpc",
			Overload("rpc_int", []*Type{IntType}, IntType, LateFunctionBinding()),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("rpc(x)")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}

	// Without a published estimate a late-bound call is charged the standard default for a
	// function call, since nothing about the implementation is known at estimation time.
	est, err := env.EstimateCost(ast, testCostEstimator{hints: map[string]uint64{}})
	if err != nil {
		t.Fatalf("EstimateCost() failed: %v", err)
	}
	if est.Max != 2 { // 1 for the call, 1 for resolving 'x'
		t.Errorf("EstimateCost() got max %d, wanted 2", est.Max)
	}

	// An estimate may be attached to the overload by id, which is how a caller declares the cost
	// of the implementations it intends to bind.
	est, err = env.EstimateCost(ast, testCostEstimator{hints: map[string]uint64{}},
		cost.OverloadCostEstimate("rpc_int", func(estimator cost.Estimator, target *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
			return &cost.CallEstimate{CostEstimate: cost.FixedCostEstimate(42)}
		}))
	if err != nil {
		t.Fatalf("EstimateCost() failed: %v", err)
	}
	if est.Max != 43 { // 42 for the call, 1 for resolving 'x'
		t.Errorf("EstimateCost() got max %d, wanted 43", est.Max)
	}

	// Runtime cost tracking can likewise be attached by overload id.
	prg, err := env.Program(ast, CostTracking(nil),
		CostTrackerOptions(cost.OverloadTracker("rpc_int", func(args []ref.Val, result ref.Val) *uint64 {
			trackedCost := uint64(99)
			return &trackedCost
		})))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	act, err := FunctionVars(map[string]any{"x": 1}, map[string]LateBoundFunction{
		"rpc": func(overloadID string, args ...ref.Val) ref.Val { return args[0] },
	})
	if err != nil {
		t.Fatalf("FunctionVars() failed: %v", err)
	}
	_, det, err := prg.Eval(act)
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	if *det.ActualCost() != 100 { // 99 for the call, 1 for resolving 'x'
		t.Errorf("ActualCost() got %d, wanted 100", *det.ActualCost())
	}
}

type recordingActualCostEstimator struct {
	targetFn string
	seen     []string
}

func (r *recordingActualCostEstimator) CallCost(function, overloadID string, args []ref.Val, result ref.Val) *uint64 {
	if function == r.targetFn {
		r.seen = append(r.seen, overloadID)
		c := uint64(10)
		return &c
	}
	return nil
}

func TestDynOverloadCostEstimator(t *testing.T) {
	env, err := NewEnv(
		Variable("x", DynType),
		Function("tag",
			Overload("tag_int", []*Type{IntType}, StringType,
				UnaryBinding(func(ref.Val) ref.Val { return types.String("int") })),
			Overload("tag_string", []*Type{StringType}, StringType,
				UnaryBinding(func(ref.Val) ref.Val { return types.String("string") })),
			MemberOverload("tag_int_member", []*Type{IntType}, StringType,
				UnaryBinding(func(ref.Val) ref.Val { return types.String("int_member") })),
			MemberOverload("tag_string_member", []*Type{StringType}, StringType,
				UnaryBinding(func(ref.Val) ref.Val { return types.String("string_member") })),
		),
		Function("unguarded",
			decls.DisableTypeGuards(true),
			Overload("unguarded_int", []*Type{IntType}, StringType),
			Overload("unguarded_string", []*Type{StringType}, StringType),
			SingletonUnaryBinding(func(ref.Val) ref.Val { return types.String("ok") }),
		),
		Function("late",
			Overload("late_int", []*Type{IntType}, StringType, LateFunctionBinding()),
			Overload("late_string", []*Type{StringType}, StringType, LateFunctionBinding()),
			MemberOverload("late_int_member", []*Type{IntType}, StringType, LateFunctionBinding()),
			MemberOverload("late_string_member", []*Type{StringType}, StringType, LateFunctionBinding()),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	tests := []struct {
		name         string
		expr         string
		fn           string
		input        any
		wantOverload string
		wantErr      bool
	}{
		{name: "eager_global_int", expr: "tag(x)", fn: "tag", input: int64(1), wantOverload: "tag_int"},
		{name: "eager_global_string", expr: "tag(x)", fn: "tag", input: "a", wantOverload: "tag_string"},
		// Dynamic dispatch invokes the first overload whose signature matches, whatever the
		// receiver style, and the call is charged to the overload it invoked.
		{name: "eager_member_int", expr: "x.tag()", fn: "tag", input: int64(1), wantOverload: "tag_int"},
		{name: "eager_member_string", expr: "x.tag()", fn: "tag", input: "a", wantOverload: "tag_string"},
		{name: "eager_no_such_overload", expr: "tag(x)", fn: "tag", input: true, wantOverload: "", wantErr: true},
		{name: "singleton_size_global", expr: "size(x)", fn: "size", input: "abc", wantOverload: overloads.SizeString},
		{name: "singleton_size_member", expr: "x.size()", fn: "size", input: "abc", wantOverload: overloads.SizeString},
		// Without type guards, the first overload of the call's arity matches.
		{name: "singleton_disable_type_guards", expr: "unguarded(x)", fn: "unguarded", input: "abc", wantOverload: "unguarded_int"},
		{name: "late_global_int", expr: "late(x)", fn: "late", input: int64(1), wantOverload: "late_int"},
		{name: "late_global_string", expr: "late(x)", fn: "late", input: "a", wantOverload: "late_string"},
		{name: "late_member_string", expr: "x.late()", fn: "late", input: "a", wantOverload: "late_string_member"},
		{name: "late_no_such_overload", expr: "late(x)", fn: "late", input: true, wantOverload: "", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			est := &recordingActualCostEstimator{targetFn: tc.fn}
			prg, err := env.Program(ast, CostTracking(est))
			if err != nil {
				t.Fatalf("Program(%q) failed: %v", tc.expr, err)
			}
			act, err := FunctionVars(map[string]any{"x": tc.input}, map[string]LateBoundFunction{
				"late": func(overloadID string, args ...ref.Val) ref.Val {
					return types.String(overloadID)
				},
			})
			if err != nil {
				t.Fatalf("FunctionVars() failed: %v", err)
			}
			_, _, err = prg.Eval(act)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Eval(%q) error = %v, wantErr %v", tc.expr, err, tc.wantErr)
			}
			if !reflect.DeepEqual(est.seen, []string{tc.wantOverload}) {
				t.Errorf("CallCost saw overloads %q, want [%q]", est.seen, tc.wantOverload)
			}
		})
	}
}

func TestLateBoundFunctionNonStrict(t *testing.T) {
	env, err := NewEnv(
		Variable("x", IntType),
		Function("observe",
			Overload("observe_int", []*Type{IntType}, StringType,
				LateFunctionBinding(), OverloadIsNonStrict()),
		),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("observe(x)")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptPartialEval))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	// A non-strict overload accepts unknown arguments, so the signature check must not reject
	// an operand which is unknown rather than the declared type.
	sawUnknown := false
	partial, err := PartialVars(map[string]any{}, AttributePattern("x"))
	if err != nil {
		t.Fatalf("PartialVars() failed: %v", err)
	}
	act, err := FunctionVars(partial, map[string]LateBoundFunction{
		"observe": func(overloadID string, args ...ref.Val) ref.Val {
			sawUnknown = types.IsUnknown(args[0])
			return types.String("observed")
		},
	})
	if err != nil {
		t.Fatalf("FunctionVars() failed: %v", err)
	}
	out, _, err := prg.Eval(act)
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	if !sawUnknown {
		t.Error("non-strict late binding was not invoked with the unknown argument")
	}
	if out.Equal(types.String("observed")) != types.True {
		t.Errorf("Eval() got %v, wanted 'observed'", out)
	}
}

// lateBoundComprehensionEnv declares the late-bound functions exercised by the comprehension
// tests. Comprehensions install a nested scope (a folder) on top of the caller's activation, so
// these cases verify that function resolution reaches through the comprehension scope, through
// the hierarchical activation it is pushed onto, and into the user-supplied bindings.
func lateBoundComprehensionEnv(t *testing.T) *Env {
	t.Helper()
	env, err := NewEnv(
		Variable("x", IntType),
		Function("inc",
			Overload("inc_int", []*Type{IntType}, IntType, LateFunctionBinding()),
		),
		// Deeply nested comprehensions are exercised intentionally.
		ASTValidators(ValidateComprehensionNestingLimit(-1)),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	return env
}

func lateBoundInc(overloadID string, args ...ref.Val) ref.Val {
	return types.Int(args[0].(types.Int) + 1)
}

func TestLateBoundFunctionComprehensions(t *testing.T) {
	env := lateBoundComprehensionEnv(t)
	incFuncs := map[string]LateBoundFunction{"inc": lateBoundInc}

	tests := []struct {
		name    string
		expr    string
		vars    map[string]any
		funcs   map[string]LateBoundFunction
		want    ref.Val
		wantErr string
	}{
		{
			name:  "map over a list literal",
			expr:  "[1, 2, 3].map(i, inc(i))",
			vars:  map[string]any{},
			funcs: incFuncs,
			want:  types.DefaultTypeAdapter.NativeToValue([]int64{2, 3, 4}),
		},
		{
			name:  "map referencing a variable from the outer scope",
			expr:  "[1, 2].map(i, inc(i) + x)",
			vars:  map[string]any{"x": 10},
			funcs: incFuncs,
			want:  types.DefaultTypeAdapter.NativeToValue([]int64{12, 13}),
		},
		{
			name:  "filter",
			expr:  "[1, 2, 3].filter(i, inc(i) > 2)",
			vars:  map[string]any{},
			funcs: incFuncs,
			want:  types.DefaultTypeAdapter.NativeToValue([]int64{2, 3}),
		},
		{
			name:  "exists short circuits",
			expr:  "[1, 2, 3].exists(i, inc(i) == 2)",
			vars:  map[string]any{},
			funcs: incFuncs,
			want:  types.True,
		},
		{
			name:  "all",
			expr:  "[1, 2, 3].all(i, inc(i) > i)",
			vars:  map[string]any{},
			funcs: incFuncs,
			want:  types.True,
		},
		{
			name:  "nested comprehension",
			expr:  "[[1], [2]].map(l, l.map(i, inc(i)))",
			vars:  map[string]any{},
			funcs: incFuncs,
			want:  types.DefaultTypeAdapter.NativeToValue([][]int64{{2}, {3}}),
		},
		{
			name:  "deeply nested comprehension",
			expr:  "[[[[1]]]].map(a, a.map(b, b.map(c, c.map(i, inc(i)))))",
			vars:  map[string]any{},
			funcs: incFuncs,
			want:  types.DefaultTypeAdapter.NativeToValue([][][][]int64{{{{2}}}}),
		},
		{
			// Map key iteration order is not deterministic, so the assertion must not depend on
			// the order in which the late-bound function is applied.
			name:  "comprehension over map keys",
			expr:  "{'a': 1, 'b': 2}.all(k, inc({'a': 1, 'b': 2}[k]) > 1)",
			vars:  map[string]any{},
			funcs: incFuncs,
			want:  types.True,
		},
		{
			name:  "iteration variable shadows the function name",
			expr:  "[1, 2].map(inc, inc(inc))",
			vars:  map[string]any{},
			funcs: incFuncs,
			want:  types.DefaultTypeAdapter.NativeToValue([]int64{2, 3}),
		},
		{
			name:    "missing binding inside a comprehension",
			expr:    "[1, 2, 3].map(i, inc(i))",
			vars:    map[string]any{},
			wantErr: "no such overload: inc",
		},
		{
			// A miss must terminate and report the function name even though each comprehension
			// scope points back at its enclosing frame. See
			// TestLateBoundFunctionResolverTraversal for the bound on how many scopes are visited.
			name:    "missing binding inside a deeply nested comprehension",
			expr:    "[[[[1]]]].map(a, a.map(b, b.map(c, c.map(i, inc(i)))))",
			vars:    map[string]any{},
			wantErr: "no such overload: inc",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			vars, err := FunctionVars(tc.vars, tc.funcs)
			if err != nil {
				t.Fatalf("FunctionVars() failed: %v", err)
			}
			out, _, err := prg.Eval(vars)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("Eval() got %v, wanted error %q", out, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("Eval() error = %v, wanted %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Eval() failed: %v", err)
			}
			if out.Equal(tc.want) != types.True {
				t.Errorf("Eval() got %v, wanted %v", out, tc.want)
			}
		})
	}
}

func TestLateBoundFunctionComprehensionActivations(t *testing.T) {
	env := lateBoundComprehensionEnv(t)
	incFuncs := map[string]LateBoundFunction{"inc": lateBoundInc}

	tests := []struct {
		name string
		// vars builds the activation supplied to Eval.
		vars func(t *testing.T) any
		// opts are additional program options, e.g. default variables or partial evaluation.
		opts []ProgramOption
		want ref.Val
	}{
		{
			name: "function bindings wrapped in a partial activation",
			vars: func(t *testing.T) any {
				t.Helper()
				fnVars, err := FunctionVars(map[string]any{"x": 10}, incFuncs)
				if err != nil {
					t.Fatalf("FunctionVars() failed: %v", err)
				}
				partial, err := PartialVars(fnVars, AttributePattern("unused"))
				if err != nil {
					t.Fatalf("PartialVars() failed: %v", err)
				}
				return partial
			},
			opts: []ProgramOption{EvalOptions(OptPartialEval)},
			want: types.DefaultTypeAdapter.NativeToValue([]int64{12, 13}),
		},
		{
			name: "function bindings layered over a partial activation",
			vars: func(t *testing.T) any {
				t.Helper()
				partial, err := PartialVars(map[string]any{"x": 10}, AttributePattern("unused"))
				if err != nil {
					t.Fatalf("PartialVars() failed: %v", err)
				}
				fnVars, err := FunctionVars(partial, incFuncs)
				if err != nil {
					t.Fatalf("FunctionVars() failed: %v", err)
				}
				return fnVars
			},
			opts: []ProgramOption{EvalOptions(OptPartialEval)},
			want: types.DefaultTypeAdapter.NativeToValue([]int64{12, 13}),
		},
		{
			name: "function bindings supplied as program default variables",
			vars: func(t *testing.T) any {
				t.Helper()
				// The default variables become the parent of the evaluation-time activation, so
				// the comprehension scope must resolve the function through both layers.
				return map[string]any{"x": 10}
			},
			opts: func() []ProgramOption {
				defaults, err := FunctionVars(map[string]any{}, incFuncs)
				if err != nil {
					t.Fatalf("FunctionVars() failed: %v", err)
				}
				return []ProgramOption{Globals(defaults)}
			}(),
			want: types.DefaultTypeAdapter.NativeToValue([]int64{12, 13}),
		},
		{
			name: "function bindings supplied as the hierarchical child",
			vars: func(t *testing.T) any {
				t.Helper()
				// Program default variables become the hierarchical parent and this activation
				// becomes the child, which is the inverse of the case above.
				fnVars, err := FunctionVars(map[string]any{}, incFuncs)
				if err != nil {
					t.Fatalf("FunctionVars() failed: %v", err)
				}
				return fnVars
			},
			opts: []ProgramOption{Globals(map[string]any{"x": 10})},
			want: types.DefaultTypeAdapter.NativeToValue([]int64{12, 13}),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile("[1, 2].map(i, inc(i) + x)")
			if iss.Err() != nil {
				t.Fatalf("Compile() failed: %v", iss.Err())
			}
			prg, err := env.Program(ast, tc.opts...)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			out, _, err := prg.Eval(tc.vars(t))
			if err != nil {
				t.Fatalf("Eval() failed: %v", err)
			}
			if out.Equal(tc.want) != types.True {
				t.Errorf("Eval() got %v, wanted %v", out, tc.want)
			}
		})
	}
}

// countingActivation sits at the root of an activation chain and records how many times function
// resolution reaches it. It never supplies a binding, so every lookup traverses the full chain.
type countingActivation struct {
	Activation
	calls int
}

func (a *countingActivation) ResolveFunction(name string) (LateBoundFunction, bool) {
	a.calls++
	return nil, false
}

// nestedComprehension builds `[[..[1]..]].map(vN, .. v1.map(v0, inc(v0)) ..)` at the given depth.
func nestedComprehension(depth int) string {
	inner := "inc(v0)"
	for i := 1; i < depth; i++ {
		inner = fmt.Sprintf("v%d.map(v%d, %s)", i, i-1, inner)
	}
	list := strings.Repeat("[", depth) + "1" + strings.Repeat("]", depth)
	return fmt.Sprintf("%s.map(v%d, %s)", list, depth-1, inner)
}

// TestLateBoundFunctionResolverTraversal asserts that resolving a late-bound function visits each
// activation scope at most once, regardless of how deeply the call site is nested inside
// comprehensions.
//
// The bindings are located once when the evaluation begins, so a call site performs a single
// lookup no matter how many scopes enclose it. Were resolution performed per call by walking the
// activation hierarchy, the count would instead grow with nesting depth: each comprehension pushes
// a scope whose Parent points back at the enclosing frame rather than at the next link in the
// chain, so a walk which follows that pointer re-visits every ancestor once per level.
func TestLateBoundFunctionResolverTraversal(t *testing.T) {
	env := lateBoundComprehensionEnv(t)
	for _, depth := range []int{1, 2, 4, 8, 12} {
		t.Run(fmt.Sprintf("depth %d", depth), func(t *testing.T) {
			expr := nestedComprehension(depth)
			ast, iss := env.Compile(expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			root := &countingActivation{Activation: NoVars()}
			_, _, err = prg.Eval(root)
			if err == nil || !strings.Contains(err.Error(), "no such overload: inc") {
				t.Fatalf("Eval() error = %v, wanted 'no such overload: inc'", err)
			}
			// The innermost expression is evaluated exactly once, so the root is visited once.
			if root.calls != 1 {
				t.Errorf("resolution reached the root activation %d times at depth %d, wanted 1",
					root.calls, depth)
			}
		})
	}
}

// TestLateBoundFunctionSingleActivation covers the requirement that only one activation in a
// hierarchy supplies late-bound function implementations. Layering them would make the bindings
// which apply depend on the order of composition, which is reported instead.
func TestLateBoundFunctionSingleActivation(t *testing.T) {
	env := lateBoundComprehensionEnv(t)
	fnA := map[string]LateBoundFunction{"inc": lateBoundInc}
	fnB := map[string]LateBoundFunction{"inc": lateBoundInc}
	ast, iss := env.Compile("inc(1)")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}

	t.Run("FunctionVars over FunctionVars", func(t *testing.T) {
		inner, err := FunctionVars(map[string]any{}, fnA)
		if err != nil {
			t.Fatalf("FunctionVars() failed: %v", err)
		}
		if _, err := FunctionVars(inner, fnB); err == nil {
			t.Error("FunctionVars() over existing bindings wanted error, got nil")
		}
	})
	t.Run("Globals applied twice", func(t *testing.T) {
		defaultsA, err := FunctionVars(map[string]any{}, fnA)
		if err != nil {
			t.Fatalf("FunctionVars() failed: %v", err)
		}
		defaultsB, err := FunctionVars(map[string]any{}, fnB)
		if err != nil {
			t.Fatalf("FunctionVars() failed: %v", err)
		}
		if _, err := env.Program(ast, Globals(defaultsA), Globals(defaultsB)); err == nil {
			t.Error("Program() with two sources of bindings wanted error, got nil")
		}
	})
	t.Run("Globals and evaluation-time bindings", func(t *testing.T) {
		defaults, err := FunctionVars(map[string]any{}, fnA)
		if err != nil {
			t.Fatalf("FunctionVars() failed: %v", err)
		}
		prg, err := env.Program(ast, Globals(defaults))
		if err != nil {
			t.Fatalf("Program() failed: %v", err)
		}
		evalVars, err := FunctionVars(map[string]any{}, fnB)
		if err != nil {
			t.Fatalf("FunctionVars() failed: %v", err)
		}
		// The conflict only exists once the two hierarchies are combined, so it is reported by
		// Eval rather than by Program.
		if _, _, err := prg.Eval(evalVars); err == nil {
			t.Error("Eval() with bindings from defaults and input wanted error, got nil")
		}
	})
	t.Run("Globals alone remains valid", func(t *testing.T) {
		defaults, err := FunctionVars(map[string]any{}, fnA)
		if err != nil {
			t.Fatalf("FunctionVars() failed: %v", err)
		}
		prg, err := env.Program(ast, Globals(defaults))
		if err != nil {
			t.Fatalf("Program() failed: %v", err)
		}
		out, _, err := prg.Eval(map[string]any{})
		if err != nil {
			t.Fatalf("Eval() failed: %v", err)
		}
		if out.Equal(types.Int(2)) != types.True {
			t.Errorf("Eval() got %v, wanted 2", out)
		}
	})
}

func TestProtoMessageComprehensions(t *testing.T) {
	allTwoVar := ReceiverMacro("all", 3,
		func(mef MacroExprFactory, target celast.Expr, args []celast.Expr) (celast.Expr, *Error) {
			return mef.NewComprehensionTwoVar(
				target,
				args[0].AsIdent(),
				args[1].AsIdent(),
				mef.AccuIdentName(),
				mef.NewLiteral(types.True),
				mef.NewCall(operators.NotStrictlyFalse, mef.NewAccuIdent()),
				mef.NewCall(operators.LogicalAnd, mef.NewAccuIdent(), args[2]),
				mef.NewAccuIdent(),
			), nil
		})
	existsTwoVar := ReceiverMacro("exists", 3,
		func(mef MacroExprFactory, target celast.Expr, args []celast.Expr) (celast.Expr, *Error) {
			return mef.NewComprehensionTwoVar(
				target,
				args[0].AsIdent(),
				args[1].AsIdent(),
				mef.AccuIdentName(),
				mef.NewLiteral(types.False),
				mef.NewCall(operators.NotStrictlyFalse, mef.NewCall(operators.LogicalNot, mef.NewAccuIdent())),
				mef.NewCall(operators.LogicalOr, mef.NewAccuIdent(), args[2]),
				mef.NewAccuIdent(),
			), nil
		})

	env, err := NewEnv(
		OptionalTypes(),
		Macros(allTwoVar, existsTwoVar),
		Types(&proto3pb.TestAllTypes{}),
		Variable("msg", ObjectType("google.expr.proto3.test.TestAllTypes")),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	anyNested1, err := anypb.New(&proto3pb.TestAllTypes_NestedMessage{Bb: 100})
	if err != nil {
		t.Fatalf("anypb.New() failed: %v", err)
	}
	anyNested2, err := anypb.New(&proto3pb.TestAllTypes_NestedMessage{Bb: 200})
	if err != nil {
		t.Fatalf("anypb.New() failed: %v", err)
	}

	msg := &proto3pb.TestAllTypes{
		RepeatedNestedMessage: []*proto3pb.TestAllTypes_NestedMessage{
			{Bb: 1},
			{Bb: 2},
			{Bb: 3},
		},
		MapInt64NestedType: map[int64]*proto3pb.NestedTestAllTypes{
			1: {
				Payload: &proto3pb.TestAllTypes{
					SingleInt32:        10,
					SingleInt64Wrapper: wrapperspb.Int64(100),
					SingleDuration:     durationpb.New(5 * time.Second),
					SingleTimestamp:    timestamppb.New(time.Unix(1000, 0).UTC()),
					SingleValue:        structpb.NewStringValue("v1"),
					SingleAny:          anyNested1,
					NestedType: &proto3pb.TestAllTypes_SingleNestedMessage{
						SingleNestedMessage: &proto3pb.TestAllTypes_NestedMessage{Bb: 1},
					},
					RepeatedNestedMessage: []*proto3pb.TestAllTypes_NestedMessage{
						{Bb: 11},
					},
				},
			},
			2: {
				Payload: &proto3pb.TestAllTypes{
					SingleInt32:        20,
					SingleInt64Wrapper: wrapperspb.Int64(200),
					SingleDuration:     durationpb.New(10 * time.Second),
					SingleTimestamp:    timestamppb.New(time.Unix(2000, 0).UTC()),
					SingleValue:        structpb.NewStringValue("v2"),
					SingleAny:          anyNested2,
					NestedType: &proto3pb.TestAllTypes_SingleNestedMessage{
						SingleNestedMessage: &proto3pb.TestAllTypes_NestedMessage{Bb: 2},
					},
					RepeatedNestedMessage: []*proto3pb.TestAllTypes_NestedMessage{
						{Bb: 22},
					},
				},
			},
		},
	}

	tests := []struct {
		name string
		expr string
	}{
		{
			name: "1-var repeated message filter and map field selection",
			expr: `msg.repeated_nested_message.filter(m, m.bb > 0).map(m, m.bb) == [1, 2, 3]`,
		},
		{
			name: "1-var repeated message exists presence",
			expr: `msg.repeated_nested_message.exists(m, has(m.bb))`,
		},
		{
			name: "1-var repeated message optional selection",
			expr: `msg.repeated_nested_message.map(m, m.?bb.orValue(0)) == [1, 2, 3]`,
		},
		{
			name: "2-var repeated message all field selection",
			expr: `msg.repeated_nested_message.all(i, m, m.bb > 0)`,
		},
		{
			name: "2-var repeated message all presence and optional selection",
			expr: `msg.repeated_nested_message.all(i, m, has(m.bb) && m.?bb.orValue(0) == i + 1)`,
		},
		{
			name: "1-var proto map message value selection, presence, and optional selection",
			expr: `msg.map_int64_nested_type.all(k, has(msg.map_int64_nested_type[k].payload) && msg.map_int64_nested_type[k].payload.single_int32 > 0 && msg.map_int64_nested_type[k].?payload.single_nested_message.bb.orValue(0) == k)`,
		},
		{
			name: "2-var proto map message value selection, presence, and optional selection",
			expr: `msg.map_int64_nested_type.all(k, m, has(m.payload) && m.payload.single_int32 > 0 && has(m.payload.single_nested_message.bb) && m.payload.single_nested_message.bb > 0 && m.?payload.single_nested_message.bb.orValue(0) == k)`,
		},
		{
			name: "2-var proto map message well-known types and nested repeated comprehension",
			expr: `msg.map_int64_nested_type.all(k, m, m.payload.single_int64_wrapper == k * 100 && m.payload.single_duration >= duration('5s') && m.payload.single_timestamp >= timestamp('1970-01-01T00:00:00Z') && m.payload.single_value != '' && m.payload.single_any.bb == k * 100 && m.payload.repeated_nested_message.all(n, n.bb == k * 11))`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			prg, err := env.Program(ast)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			out, _, err := prg.Eval(map[string]any{"msg": msg})
			if err != nil {
				t.Fatalf("Eval() failed: %v", err)
			}
			if out != types.True {
				t.Errorf("Eval(%q) = %v, wanted true", tc.expr, out)
			}
		})
	}
}

// TestJSONComprehensionVarQualifiers is a regression test for
// https://github.com/cel-expr/cel-go/issues/1585 where comprehension variables bound to raw JSON
// values (e.g. *structpb.Value elements of a *structpb.ListValue) could not be used as index or
// map key qualifiers.
func TestJSONComprehensionVarQualifiers(t *testing.T) {
	allTwoVar := ReceiverMacro("all", 3,
		func(mef MacroExprFactory, target celast.Expr, args []celast.Expr) (celast.Expr, *Error) {
			return mef.NewComprehensionTwoVar(
				target,
				args[0].AsIdent(),
				args[1].AsIdent(),
				mef.AccuIdentName(),
				mef.NewLiteral(types.True),
				mef.NewCall(operators.NotStrictlyFalse, mef.NewAccuIdent()),
				mef.NewCall(operators.LogicalAnd, mef.NewAccuIdent(), args[2]),
				mef.NewAccuIdent(),
			), nil
		})
	env, err := NewEnv(
		OptionalTypes(),
		Macros(allTwoVar),
		Variable("keys", ListType(StringType)),
		Variable("ids", ListType(IntType)),
		Variable("obj", MapType(StringType, StringType)),
		Variable("names", MapType(StringType, StringType)),
		Variable("byID", MapType(IntType, StringType)),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	keys, err := structpb.NewList([]any{"a", "b"})
	if err != nil {
		t.Fatalf("structpb.NewList() failed: %v", err)
	}
	ids, err := structpb.NewList([]any{1, 2})
	if err != nil {
		t.Fatalf("structpb.NewList() failed: %v", err)
	}
	obj, err := structpb.NewStruct(map[string]any{"x": "a", "y": "b"})
	if err != nil {
		t.Fatalf("structpb.NewStruct() failed: %v", err)
	}
	vars := map[string]any{
		"keys":  keys,
		"ids":   ids,
		"obj":   obj,
		"names": map[string]string{"a": "A", "b": "B"},
		"byID":  map[int64]string{1: "A", 2: "B"},
	}

	tests := []struct {
		name    string
		expr    string
		partial bool
	}{
		{
			name: "1-var JSON list element as string map key",
			expr: `keys.map(k, names[k]) == ['A', 'B']`,
		},
		{
			name: "1-var JSON list element as optional string map key",
			expr: `keys.map(k, names[?k].orValue('')) == ['A', 'B']`,
		},
		{
			name: "1-var JSON list element as numeric map key",
			expr: `ids.map(i, byID[i]) == ['A', 'B']`,
		},
		{
			name: "2-var JSON struct value as string map key",
			expr: `obj.all(k, v, names[v] != '')`,
		},
		{
			name:    "1-var JSON list element as string map key with partial eval",
			expr:    `keys.map(k, names[k]) == ['A', 'B']`,
			partial: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, iss := env.Compile(tc.expr)
			if iss.Err() != nil {
				t.Fatalf("Compile(%q) failed: %v", tc.expr, iss.Err())
			}
			var opts []ProgramOption
			var in any = vars
			if tc.partial {
				opts = append(opts, EvalOptions(OptPartialEval))
				in, err = PartialVars(vars, AttributePattern("names").QualString("unknown"))
				if err != nil {
					t.Fatalf("PartialVars() failed: %v", err)
				}
			}
			prg, err := env.Program(ast, opts...)
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			out, _, err := prg.Eval(in)
			if err != nil {
				t.Fatalf("Eval(%q) failed: %v", tc.expr, err)
			}
			if out != types.True {
				t.Errorf("Eval(%q) = %v, wanted true", tc.expr, out)
			}
		})
	}
}

func TestCustomTypeAdapterNil(t *testing.T) {
	_, err := NewEnv(CustomTypeAdapter(nil))
	if err == nil || !strings.Contains(err.Error(), "custom type adapter must not be nil") {
		t.Errorf("NewEnv(CustomTypeAdapter(nil)) got error %v, wanted 'custom type adapter must not be nil'", err)
	}
}

func TestCustomTypeProviderNil(t *testing.T) {
	_, err := NewEnv(CustomTypeProvider(nil))
	if err == nil || !strings.Contains(err.Error(), "custom type provider must not be nil") {
		t.Errorf("NewEnv(CustomTypeProvider(nil)) got error %v, wanted 'custom type provider must not be nil'", err)
	}
}

type testCustomRefValType struct{}

func (testCustomRefValType) HasTrait(int) bool { return false }
func (testCustomRefValType) TypeName() string  { return "cel.TestMoney" }

type testMoneyVal struct{ Amount int64 }

func (m testMoneyVal) ConvertToNative(reflect.Type) (any, error) { return m, nil }
func (m testMoneyVal) ConvertToType(ref.Type) ref.Val            { return m }
func (m testMoneyVal) Equal(other ref.Val) ref.Val               { return types.Bool(other == ref.Val(m)) }
func (testMoneyVal) Type() ref.Type                              { return testCustomRefValType{} }
func (m testMoneyVal) Value() any                                { return m }

type testCustomOrder struct {
	Price testMoneyVal
}

func TestCustomRefValInNativeStruct(t *testing.T) {
	env, err := NewEnv(
		Types(reflect.TypeFor[testCustomOrder]()),
		Variable("order", ObjectType("cel.testCustomOrder")),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}

	ast, iss := env.Compile(`order.Price`)
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	out, _, err := prg.Eval(map[string]any{
		"order": testCustomOrder{Price: testMoneyVal{Amount: 100}},
	})
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	if out != (testMoneyVal{Amount: 100}) {
		t.Errorf("Eval() got %v, wanted %v", out, testMoneyVal{Amount: 100})
	}
}

func TestOptTraceIterations(t *testing.T) {
	env, err := NewEnv(Variable("m", MapType(StringType, IntType)))
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile(`[1, 2].all(x, x < 2) || [3, 4].exists(y, y > 2) && m.all(k, m[k] > 0)`)
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	tests := []struct {
		name string
		opts []EvalOption
		// iterations are the keys of the recorded iterations, in evaluation order.
		iterations []string
	}{
		{
			name: "track_state",
			opts: []EvalOption{OptTrackState},
		},
		{
			// exists() stops at the first true predicate. Map iterations are keyed by map key.
			name:       "trace_iterations",
			opts:       []EvalOption{OptTraceIterations},
			iterations: []string{"0", "1", "0", "a"},
		},
		{
			name:       "trace_iterations_exhaustive",
			opts:       []EvalOption{OptTraceIterations, OptExhaustiveEval},
			iterations: []string{"0", "1", "0", "1", "a"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prg, err := env.Program(ast, EvalOptions(tc.opts...))
			if err != nil {
				t.Fatalf("Program() failed: %v", err)
			}
			out, det, err := prg.Eval(map[string]any{"m": map[string]int64{"a": 2}})
			if err != nil || out != types.True {
				t.Fatalf("Eval() got %v, %v, wanted true", out, err)
			}
			// Tracing does not change the last values reported by the state.
			if v, found := det.State().Value(ast.NativeRep().Expr().ID()); !found || v != types.True {
				t.Errorf("State().Value(root) got %v, %v, wanted true", v, found)
			}
			records, traced := interpreter.TraceRecords(det.State())
			if traced != (tc.iterations != nil) {
				t.Fatalf("TraceRecords() reported traced=%t, wanted %t", traced, tc.iterations != nil)
			}
			var keys []string
			for _, r := range records {
				if r.IsIteration() {
					keys = append(keys, fmt.Sprintf("%v", r.Key))
				}
			}
			if !reflect.DeepEqual(keys, tc.iterations) {
				t.Errorf("iteration keys got %v, wanted %v", keys, tc.iterations)
			}
		})
	}
}
