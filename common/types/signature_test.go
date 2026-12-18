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

package types_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/test/proto3pb"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
)

func newSignatureTestRegistry(t *testing.T) *types.Registry {
	t.Helper()
	reg, err := types.NewRegistry(
		types.ProtoTypeDefs(&proto3pb.TestAllTypes{}),
		types.Types(
			types.NewOpaqueType("bar"),
			types.NewOpaqueType("my.pkg.OpaqueToken"),
			types.NewOpaqueType("my.pkg.Box", types.NewTypeParamType("T")),
			types.NewOpaqueType("my.pkg.Pair", types.NewTypeParamType("A"), types.NewTypeParamType("B")),
			types.NewOpaqueType("my.pkg.Vector", types.NewTypeParamType("T")).WithTraits(traits.SizerType|traits.IndexerType),
		),
	)
	if err != nil {
		t.Fatalf("NewRegistry() failed: %v", err)
	}
	return reg
}

// assertTypesEqual checks Kind, TypeName, DeclaredTypeName (to distinguish
// primitives from nullable wrappers, which IsExactType treats as identical),
// and recursive Parameters.
func assertTypesEqual(t *testing.T, got, want *types.Type) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Fatalf("type mismatch: got %v, want %v", got, want)
		}
		return
	}
	if got.Kind() != want.Kind() {
		t.Fatalf("Kind() = %v (%s), want %v (%s)", got.Kind(), got.String(), want.Kind(), want.String())
	}
	if got.TypeName() != want.TypeName() {
		t.Fatalf("TypeName() = %q, want %q", got.TypeName(), want.TypeName())
	}
	if got.DeclaredTypeName() != want.DeclaredTypeName() {
		t.Fatalf("DeclaredTypeName() = %q, want %q", got.DeclaredTypeName(), want.DeclaredTypeName())
	}
	gotParams := got.Parameters()
	wantParams := want.Parameters()
	if len(gotParams) != len(wantParams) {
		t.Fatalf("len(Parameters()) = %d for %s, want %d for %s", len(gotParams), got.String(), len(wantParams), want.String())
	}
	for i := range gotParams {
		assertTypesEqual(t, gotParams[i], wantParams[i])
	}
}

func wrapListSignature(inner string, depth int) string {
	for range depth {
		inner = "list<" + inner + ">"
	}
	return inner
}

func TestTypeSignaturesConformance(t *testing.T) {
	reg := newSignatureTestRegistry(t)
	testAllTypesName := string((&proto3pb.TestAllTypes{}).ProtoReflect().Descriptor().FullName())
	nestedMsgName := string((&proto3pb.TestAllTypes_NestedMessage{}).ProtoReflect().Descriptor().FullName())

	tests := []struct {
		name              string
		input             string
		wantCanonical     string
		wantType          *types.Type
		wantDeducedProto  *exprpb.Type
		wantStructKind    bool
		wantErrSubstring  string
		skipRoundtripSpec bool
	}{
		// Primitives
		{name: "bool", input: "bool", wantCanonical: "bool", wantType: types.BoolType},
		{name: "int", input: "int", wantCanonical: "int", wantType: types.IntType},
		{name: "uint", input: "uint", wantCanonical: "uint", wantType: types.UintType},
		{name: "double", input: "double", wantCanonical: "double", wantType: types.DoubleType},
		{name: "string", input: "string", wantCanonical: "string", wantType: types.StringType},
		{name: "bytes", input: "bytes", wantCanonical: "bytes", wantType: types.BytesType},

		// Timestamp & Duration
		{name: "timestamp", input: "timestamp", wantCanonical: "timestamp", wantType: types.TimestampType},
		{name: "timestamp_alias", input: "google.protobuf.Timestamp", wantCanonical: "timestamp", wantType: types.TimestampType},
		{name: "duration", input: "duration", wantCanonical: "duration", wantType: types.DurationType},
		{name: "duration_alias", input: "google.protobuf.Duration", wantCanonical: "duration", wantType: types.DurationType},

		// Null & aliases
		{name: "null", input: "null", wantCanonical: "null", wantType: types.NullType},
		{name: "null_type", input: "null_type", wantCanonical: "null", wantType: types.NullType},
		{name: "null_value_alias", input: "google.protobuf.NullValue", wantCanonical: "null", wantType: types.NullType},

		// List & aliases
		{name: "list_int", input: "list<int>", wantCanonical: "list<int>", wantType: types.NewListType(types.IntType)},
		{name: "list_nested", input: "list<list<string>>", wantCanonical: "list<list<string>>", wantType: types.NewListType(types.NewListType(types.StringType))},
		{name: "list_bare", input: "list", wantCanonical: "list<dyn>", wantType: types.NewListType(types.DynType)},
		{name: "list_dyn", input: "list<dyn>", wantCanonical: "list<dyn>", wantType: types.NewListType(types.DynType)},
		{name: "list_value_alias", input: "google.protobuf.ListValue", wantCanonical: "list<dyn>", wantType: types.NewListType(types.DynType)},
		{name: "list_empty_params", input: "list<>", wantErrSubstring: "empty type parameter list"},
		{name: "list_too_many_params", input: "list<int, string>", wantErrSubstring: "list expects at most 1 parameter"},

		// Map & aliases
		{name: "map_basic", input: "map<int, string>", wantCanonical: "map<int,string>", wantType: types.NewMapType(types.IntType, types.StringType)},
		{name: "map_nested", input: "map<string, list<int>>", wantCanonical: "map<string,list<int>>", wantType: types.NewMapType(types.StringType, types.NewListType(types.IntType))},
		{name: "map_bare", input: "map", wantCanonical: "map<dyn,dyn>", wantType: types.NewMapType(types.DynType, types.DynType)},
		{name: "map_dyn_key", input: "map<dyn, string>", wantCanonical: "map<dyn,string>", wantType: types.NewMapType(types.DynType, types.StringType)},
		{name: "map_dyn_value", input: "map<string, dyn>", wantCanonical: "map<string,dyn>", wantType: types.NewMapType(types.StringType, types.DynType)},
		{name: "map_explicit_dyn", input: "map<dyn, dyn>", wantCanonical: "map<dyn,dyn>", wantType: types.NewMapType(types.DynType, types.DynType)},
		{name: "map_struct_alias", input: "google.protobuf.Struct", wantCanonical: "map<string,dyn>", wantType: types.NewMapType(types.StringType, types.DynType)},
		{name: "map_wrong_param_count", input: "map<int>", wantErrSubstring: "map expects 0 or 2 parameters"},
		{name: "map_empty_params", input: "map<>", wantErrSubstring: "empty type parameter list"},
		{name: "map_too_many_params", input: "map<int, string, bool>", wantErrSubstring: "map expects 0 or 2 parameters"},

		// Messages
		{name: "message", input: testAllTypesName, wantCanonical: testAllTypesName, wantType: types.NewObjectType(testAllTypesName), wantStructKind: true},
		{name: "message_nested", input: nestedMsgName, wantCanonical: nestedMsgName, wantType: types.NewObjectType(nestedMsgName), wantStructKind: true},
		{name: "list_of_messages", input: "list<" + testAllTypesName + ">", wantCanonical: "list<" + testAllTypesName + ">", wantType: types.NewListType(types.NewObjectType(testAllTypesName))},
		{name: "map_of_messages", input: "map<string, " + nestedMsgName + ">", wantCanonical: "map<string," + nestedMsgName + ">", wantType: types.NewMapType(types.StringType, types.NewObjectType(nestedMsgName))},

		// Opaque & optional_type
		{name: "opaque_zero_params", input: "my.pkg.OpaqueToken", wantCanonical: "my.pkg.OpaqueToken", wantType: types.NewOpaqueType("my.pkg.OpaqueToken")},
		{name: "opaque_one_param", input: "my.pkg.Box<int>", wantCanonical: "my.pkg.Box<int>", wantType: types.NewOpaqueType("my.pkg.Box", types.IntType)},
		{name: "opaque_two_params", input: "my.pkg.Pair<string, list<int>>", wantCanonical: "my.pkg.Pair<string,list<int>>", wantType: types.NewOpaqueType("my.pkg.Pair", types.StringType, types.NewListType(types.IntType))},
		{name: "optional_dyn", input: "optional_type<dyn>", wantCanonical: "optional_type<dyn>", wantType: types.NewOptionalType(types.DynType)},
		{name: "optional_int", input: "optional_type<int>", wantCanonical: "optional_type<int>", wantType: types.NewOptionalType(types.IntType)},
		{name: "optional_list", input: "optional_type<list<string>>", wantCanonical: "optional_type<list<string>>", wantType: types.NewOptionalType(types.NewListType(types.StringType))},
		{name: "optional_msg", input: "optional_type<" + testAllTypesName + ">", wantCanonical: "optional_type<" + testAllTypesName + ">", wantType: types.NewOptionalType(types.NewObjectType(testAllTypesName))},
		{name: "optional_nested", input: "optional_type<optional_type<int>>", wantCanonical: "optional_type<optional_type<int>>", wantType: types.NewOptionalType(types.NewOptionalType(types.IntType))},
		{name: "optional_missing_param", input: "optional_type", wantErrSubstring: "optional_type expects 1 parameter"},
		{name: "optional_empty_params", input: "optional_type<>", wantErrSubstring: "empty type parameter list"},
		{name: "optional_too_many_params", input: "optional_type<int, string>", wantErrSubstring: "optional_type expects 1 parameter"},

		// Type params
		{name: "type_param_lower", input: "~t", wantCanonical: "~t", wantType: types.NewTypeParamType("t")},
		{name: "type_param_multi", input: "~elem", wantCanonical: "~elem", wantType: types.NewTypeParamType("elem")},
		{name: "type_param_upper", input: "~T", wantCanonical: "~T", wantType: types.NewTypeParamType("T")},
		{name: "type_param_in_box", input: "my.pkg.Box<~T>", wantCanonical: "my.pkg.Box<~T>", wantType: types.NewOpaqueType("my.pkg.Box", types.NewTypeParamType("T"))},

		// Wrappers & aliases
		{name: "bool_wrapper", input: "bool_wrapper", wantCanonical: "bool_wrapper", wantType: types.NewNullableType(types.BoolType)},
		{name: "bytes_wrapper", input: "bytes_wrapper", wantCanonical: "bytes_wrapper", wantType: types.NewNullableType(types.BytesType)},
		{name: "double_wrapper", input: "double_wrapper", wantCanonical: "double_wrapper", wantType: types.NewNullableType(types.DoubleType)},
		{name: "int_wrapper", input: "int_wrapper", wantCanonical: "int_wrapper", wantType: types.NewNullableType(types.IntType)},
		{name: "string_wrapper", input: "string_wrapper", wantCanonical: "string_wrapper", wantType: types.NewNullableType(types.StringType)},
		{name: "uint_wrapper", input: "uint_wrapper", wantCanonical: "uint_wrapper", wantType: types.NewNullableType(types.UintType)},
		{name: "bool_value_alias", input: "google.protobuf.BoolValue", wantCanonical: "bool_wrapper", wantType: types.NewNullableType(types.BoolType)},
		{name: "bytes_value_alias", input: "google.protobuf.BytesValue", wantCanonical: "bytes_wrapper", wantType: types.NewNullableType(types.BytesType)},
		{name: "double_value_alias", input: "google.protobuf.DoubleValue", wantCanonical: "double_wrapper", wantType: types.NewNullableType(types.DoubleType)},
		{name: "float_value_alias", input: "google.protobuf.FloatValue", wantCanonical: "double_wrapper", wantType: types.NewNullableType(types.DoubleType)},
		{name: "int32_value_alias", input: "google.protobuf.Int32Value", wantCanonical: "int_wrapper", wantType: types.NewNullableType(types.IntType)},
		{name: "int64_value_alias", input: "google.protobuf.Int64Value", wantCanonical: "int_wrapper", wantType: types.NewNullableType(types.IntType)},
		{name: "string_value_alias", input: "google.protobuf.StringValue", wantCanonical: "string_wrapper", wantType: types.NewNullableType(types.StringType)},
		{name: "uint32_value_alias", input: "google.protobuf.UInt32Value", wantCanonical: "uint_wrapper", wantType: types.NewNullableType(types.UintType)},
		{name: "uint64_value_alias", input: "google.protobuf.UInt64Value", wantCanonical: "uint_wrapper", wantType: types.NewNullableType(types.UintType)},

		// Dyn & Any
		{name: "dyn", input: "dyn", wantCanonical: "dyn", wantType: types.DynType},
		{name: "dyn_value_alias", input: "google.protobuf.Value", wantCanonical: "dyn", wantType: types.DynType},
		{name: "any", input: "any", wantCanonical: "any", wantType: types.AnyType},
		{name: "any_alias", input: "google.protobuf.Any", wantCanonical: "any", wantType: types.AnyType},

		// Type of type
		{name: "type_alias", input: "type<google.protobuf.Int64Value>", wantCanonical: "type<int_wrapper>", wantType: types.NewTypeTypeWithParam(types.NewNullableType(types.IntType))},
		{
			name:          "type_bare",
			input:         "type",
			wantCanonical: "type",
			wantType:      types.TypeType,
			wantDeducedProto: &exprpb.Type{
				TypeKind: &exprpb.Type_Type{},
			},
		},
		{name: "type_dyn", input: "type<dyn>", wantCanonical: "type", wantType: types.TypeType},
		{name: "type_value_alias", input: "type<google.protobuf.Value>", wantCanonical: "type", wantType: types.TypeType},
		{name: "type_type_param_dyn", input: "type<~dyn>", wantCanonical: "type<~dyn>", wantType: types.NewTypeTypeWithParam(types.NewTypeParamType("dyn"))},
		{name: "type_of_bare_type", input: "type<type>", wantCanonical: "type<type>", wantType: types.NewTypeTypeWithParam(types.TypeType)},
		{name: "type_of_type_dyn", input: "type<type<dyn>>", wantCanonical: "type<type>", wantType: types.NewTypeTypeWithParam(types.TypeType)},
		{name: "type_int", input: "type<int>", wantCanonical: "type<int>", wantType: types.NewTypeTypeWithParam(types.IntType)},
		{name: "type_list", input: "type<list<string>>", wantCanonical: "type<list<string>>", wantType: types.NewTypeTypeWithParam(types.NewListType(types.StringType))},
		{name: "type_msg", input: "type<" + testAllTypesName + ">", wantCanonical: "type<" + testAllTypesName + ">", wantType: types.NewTypeTypeWithParam(types.NewObjectType(testAllTypesName))},
		{name: "type_nested", input: "type<type<int>>", wantCanonical: "type<type<int>>", wantType: types.NewTypeTypeWithParam(types.NewTypeTypeWithParam(types.IntType))},
		{name: "type_empty_params", input: "type<>", wantErrSubstring: "empty type parameter list"},
		{name: "type_too_many_params", input: "type<int, string>", wantErrSubstring: "type expects at most 1 parameter"},

		// Errors
		{name: "unterminated_map", input: "map<int,", wantErrSubstring: "Invalid type signature"},
		{name: "primitive_with_params", input: "bool<int>", wantErrSubstring: "cannot have type parameters"},
		{name: "wrapper_with_params", input: "google.protobuf.Int64Value<int>", wantErrSubstring: "cannot have type parameters"},
		{name: "dyn_with_params", input: "dyn<int>", wantErrSubstring: "cannot have type parameters"},
		{name: "any_with_params", input: "any<int>", wantErrSubstring: "cannot have type parameters"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := types.ParseTypeSpec(tc.input)
			if tc.wantErrSubstring != "" {
				if err == nil {
					t.Fatalf("ParseTypeSpec(%q) succeeded (%v), want error containing %q", tc.input, spec, tc.wantErrSubstring)
				}
				if !strings.Contains(err.Error(), tc.wantErrSubstring) {
					t.Fatalf("ParseTypeSpec(%q) error = %q, want substring %q", tc.input, err.Error(), tc.wantErrSubstring)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseTypeSpec(%q) failed: %v", tc.input, err)
			}

			gotCanonical, err := types.FormatTypeSpec(spec)
			if err != nil {
				t.Fatalf("FormatTypeSpec(%v) failed: %v", spec, err)
			}
			if gotCanonical != tc.wantCanonical {
				t.Errorf("FormatTypeSpec() = %q, want %q", gotCanonical, tc.wantCanonical)
			}
			if spec.String() != tc.wantCanonical {
				t.Errorf("spec.String() = %q, want %q", spec.String(), tc.wantCanonical)
			}

			resolved, err := spec.Resolve(reg)
			if err != nil {
				t.Fatalf("spec.Resolve() failed: %v", err)
			}
			assertTypesEqual(t, resolved, tc.wantType)
			if tc.wantStructKind && resolved.Kind() != types.StructKind {
				t.Errorf("resolved.Kind() = %v, want StructKind", resolved.Kind())
			}

			parsedType, err := types.ParseTypeSignature(tc.input, reg)
			if err != nil {
				t.Fatalf("ParseTypeSignature(%q) failed: %v", tc.input, err)
			}
			assertTypesEqual(t, parsedType, tc.wantType)

			gotFromType, err := types.FormatTypeSignature(resolved)
			if err != nil {
				t.Fatalf("FormatTypeSignature(%v) failed: %v", resolved, err)
			}
			if gotFromType != tc.wantCanonical {
				t.Errorf("FormatTypeSignature() = %q, want %q", gotFromType, tc.wantCanonical)
			}

			if tc.wantDeducedProto != nil {
				gotProto, err := types.TypeToExprType(resolved)
				if err != nil {
					t.Fatalf("TypeToExprType() failed: %v", err)
				}
				if !proto.Equal(gotProto, tc.wantDeducedProto) {
					t.Errorf("TypeToExprType() = %v, want %v", gotProto, tc.wantDeducedProto)
				}
			}

			if !tc.skipRoundtripSpec {
				reparsed, err := types.ParseTypeSpec(gotCanonical)
				if err != nil {
					t.Fatalf("ParseTypeSpec(%q) roundtrip failed: %v", gotCanonical, err)
				}
				if !reparsed.Equal(spec) {
					t.Errorf("roundtrip spec mismatch: got %v, want %v", reparsed, spec)
				}
			}
		})
	}
}

func TestTypeSpecFormattingAndRoundTrip(t *testing.T) {
	reg := newSignatureTestRegistry(t)
	testAllTypesName := string((&proto3pb.TestAllTypes{}).ProtoReflect().Descriptor().FullName())

	tests := []struct {
		name             string
		spec             *types.TypeSpec
		wantSignature    string
		wantErrSubstring string
	}{
		{
			name:          "null",
			spec:          types.NewTypeSpec("null"),
			wantSignature: "null",
		},
		{
			name:          "null_type_alias_spec",
			spec:          types.NewTypeSpec("null_type"),
			wantSignature: "null",
		},
		{
			name:          "bool",
			spec:          types.NewTypeSpec("bool"),
			wantSignature: "bool",
		},
		{
			name:          "int",
			spec:          types.NewTypeSpec("int"),
			wantSignature: "int",
		},
		{
			name:          "uint",
			spec:          types.NewTypeSpec("uint"),
			wantSignature: "uint",
		},
		{
			name:          "double",
			spec:          types.NewTypeSpec("double"),
			wantSignature: "double",
		},
		{
			name:          "string",
			spec:          types.NewTypeSpec("string"),
			wantSignature: "string",
		},
		{
			name:          "bytes",
			spec:          types.NewTypeSpec("bytes"),
			wantSignature: "bytes",
		},
		{
			name:          "message",
			spec:          types.NewTypeSpec(testAllTypesName),
			wantSignature: testAllTypesName,
		},
		{
			name:          "duration",
			spec:          types.NewTypeSpec("duration"),
			wantSignature: "duration",
		},
		{
			name:          "timestamp",
			spec:          types.NewTypeSpec("timestamp"),
			wantSignature: "timestamp",
		},
		{
			name:          "list_string",
			spec:          types.NewTypeSpec("list", types.NewTypeSpec("string")),
			wantSignature: "list<string>",
		},
		{
			name:          "list_type_param",
			spec:          types.NewTypeSpec("list", types.NewTypeParamSpec("A")),
			wantSignature: "list<~A>",
		},
		{
			name:          "list_escaped_type_param_lt",
			spec:          types.NewTypeSpec("list", types.NewTypeParamSpec("A<B")),
			wantSignature: `list<~A\<B>`,
		},
		{
			name:          "list_bare_shorthand",
			spec:          types.NewTypeSpec("list"),
			wantSignature: "list<dyn>",
		},
		{
			name:          "list_nil_elem",
			spec:          types.NewTypeSpec("list", nil),
			wantSignature: "list<dyn>",
		},
		{
			name:          "list_escaped_all_specials",
			spec:          types.NewTypeSpec("list", types.NewTypeParamSpec(`a,b.<C>.(d)\e`)),
			wantSignature: `list<~a\,b\.\<C\>\.\(d\)\\e>`,
		},
		{
			name:          "map_int_dyn",
			spec:          types.NewTypeSpec("map", types.NewTypeSpec("int"), types.NewTypeSpec("dyn")),
			wantSignature: "map<int,dyn>",
		},
		{
			name:          "map_type_params",
			spec:          types.NewTypeSpec("map", types.NewTypeParamSpec("B"), types.NewTypeParamSpec("C")),
			wantSignature: "map<~B,~C>",
		},
		{
			name:          "map_nil_value",
			spec:          types.NewTypeSpec("map", types.NewTypeSpec("int"), nil),
			wantSignature: "map<int,dyn>",
		},
		{
			name:          "map_nil_both",
			spec:          types.NewTypeSpec("map", nil, nil),
			wantSignature: "map<dyn,dyn>",
		},
		{
			name:          "map_bare_shorthand",
			spec:          types.NewTypeSpec("map"),
			wantSignature: "map<dyn,dyn>",
		},
		{
			name:          "type_int",
			spec:          types.NewTypeSpec("type", types.NewTypeSpec("int")),
			wantSignature: "type<int>",
		},
		{
			name:          "type_bare_shorthand",
			spec:          types.NewTypeSpec("type"),
			wantSignature: "type",
		},
		{
			name:          "type_nil_param",
			spec:          types.NewTypeSpec("type", nil),
			wantSignature: "type",
		},
		{
			name:          "type_dyn",
			spec:          types.NewTypeSpec("type", types.NewTypeSpec("dyn")),
			wantSignature: "type",
		},
		{
			name:          "type_value_alias",
			spec:          types.NewTypeSpec("type", types.NewTypeSpec("google.protobuf.Value")),
			wantSignature: "type",
		},
		{
			name:             "type_dyn_with_params",
			spec:             types.NewTypeSpec("type", types.NewTypeSpec("google.protobuf.Value", types.NewTypeSpec("int"))),
			wantErrSubstring: "cannot have type parameters",
		},
		{
			name:          "any",
			spec:          types.NewTypeSpec("any"),
			wantSignature: "any",
		},
		{
			name:          "dyn",
			spec:          types.NewTypeSpec("dyn"),
			wantSignature: "dyn",
		},
		{
			name: "abstract_with_function",
			spec: types.NewTypeSpec(
				"bar",
				types.NewTypeSpec("function", types.NewTypeParamSpec("D"), types.NewTypeSpec("string"), types.NewTypeSpec("bool")),
			),
			wantSignature: "bar<function<~D,string,bool>>",
		},
		{
			name:          "abstract_two_params",
			spec:          types.NewTypeSpec("bar", types.NewTypeSpec("int"), types.NewTypeSpec("string")),
			wantSignature: "bar<int,string>",
		},
		{
			name:          "bool_wrapper",
			spec:          types.NewTypeSpec("bool_wrapper"),
			wantSignature: "bool_wrapper",
		},
		{
			name:          "int_wrapper",
			spec:          types.NewTypeSpec("int_wrapper"),
			wantSignature: "int_wrapper",
		},
		{
			name:          "uint_wrapper",
			spec:          types.NewTypeSpec("uint_wrapper"),
			wantSignature: "uint_wrapper",
		},
		{
			name:          "double_wrapper",
			spec:          types.NewTypeSpec("double_wrapper"),
			wantSignature: "double_wrapper",
		},
		{
			name:          "string_wrapper",
			spec:          types.NewTypeSpec("string_wrapper"),
			wantSignature: "string_wrapper",
		},
		{
			name:          "bytes_wrapper",
			spec:          types.NewTypeSpec("bytes_wrapper"),
			wantSignature: "bytes_wrapper",
		},
		{
			name:          "function_nil_result_one_arg",
			spec:          types.NewTypeSpec("function", nil, types.NewTypeSpec("int")),
			wantSignature: "function<dyn,int>",
		},
		{
			name:          "function_int_no_args",
			spec:          types.NewTypeSpec("function", types.NewTypeSpec("int")),
			wantSignature: "function<int>",
		},
		{
			name:          "function_bare_shorthand",
			spec:          types.NewTypeSpec("function"),
			wantSignature: "function<dyn>",
		},
		{
			name:          "optional_type_int",
			spec:          types.NewTypeSpec("optional_type", types.NewTypeSpec("int")),
			wantSignature: "optional_type<int>",
		},
		{
			name:          "struct_alias_spec",
			spec:          types.NewTypeSpec("google.protobuf.Struct"),
			wantSignature: "map<string,dyn>",
		},
		{
			name:          "list_value_alias_spec",
			spec:          types.NewTypeSpec("google.protobuf.ListValue"),
			wantSignature: "list<dyn>",
		},
		{
			name:             "nil_spec",
			spec:             nil,
			wantErrSubstring: "empty type spec",
		},
		{
			name:             "empty_name_spec",
			spec:             types.NewTypeSpec(""),
			wantErrSubstring: "empty type spec",
		},
		{
			name:             "builtin_with_params",
			spec:             types.NewTypeSpec("int", types.NewTypeSpec("string")),
			wantErrSubstring: "cannot have type parameters",
		},
		{
			name:             "list_too_many_params",
			spec:             types.NewTypeSpec("list", types.NewTypeSpec("int"), types.NewTypeSpec("string")),
			wantErrSubstring: "list expects at most 1 parameter",
		},
		{
			name:             "map_one_param",
			spec:             types.NewTypeSpec("map", types.NewTypeSpec("int")),
			wantErrSubstring: "map expects 0 or 2 parameters",
		},
		{
			name:             "type_too_many_params",
			spec:             types.NewTypeSpec("type", types.NewTypeSpec("int"), types.NewTypeSpec("string")),
			wantErrSubstring: "type expects at most 1 parameter",
		},
		{
			name:             "optional_zero_params",
			spec:             types.NewTypeSpec("optional_type"),
			wantErrSubstring: "optional_type expects 1 parameter",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig, err := types.FormatTypeSpec(tc.spec)
			if tc.wantErrSubstring != "" {
				if err == nil {
					t.Fatalf("FormatTypeSpec(%v) succeeded (%q), want error containing %q", tc.spec, sig, tc.wantErrSubstring)
				}
				if !strings.Contains(err.Error(), tc.wantErrSubstring) {
					t.Fatalf("FormatTypeSpec(%v) error = %q, want substring %q", tc.spec, err.Error(), tc.wantErrSubstring)
				}
				return
			}
			if err != nil {
				t.Fatalf("FormatTypeSpec(%v) failed: %v", tc.spec, err)
			}
			if sig != tc.wantSignature {
				t.Errorf("FormatTypeSpec() = %q, want %q", sig, tc.wantSignature)
			}

			resolvedFromSpec, err := tc.spec.Resolve(reg)
			if err != nil {
				t.Fatalf("spec.Resolve() failed: %v", err)
			}
			sigFromType, err := types.FormatTypeSignature(resolvedFromSpec)
			if err != nil {
				t.Fatalf("FormatTypeSignature() failed: %v", err)
			}
			if sigFromType != tc.wantSignature {
				t.Errorf("FormatTypeSignature() = %q, want %q", sigFromType, tc.wantSignature)
			}

			parsedType, err := types.ParseTypeSignature(tc.wantSignature, reg)
			if err != nil {
				t.Fatalf("ParseTypeSignature(%q) failed: %v", tc.wantSignature, err)
			}
			assertTypesEqual(t, parsedType, resolvedFromSpec)
		})
	}
}

func TestUnsupportedTypesInSignature(t *testing.T) {
	unsupported := []struct {
		name string
		typ  *types.Type
	}{
		{name: "nil", typ: nil},
		{name: "unknown", typ: types.UnknownType},
		{name: "error", typ: types.ErrorType},
		{name: "unspecified", typ: &types.Type{}},
		{name: "empty_type_param", typ: types.NewTypeParamType("")},
		{name: "empty_struct", typ: types.NewObjectType("")},
		{name: "empty_opaque", typ: types.NewOpaqueType("")},
		{name: "list_nil_elem", typ: types.NewListType(nil)},
		{name: "map_nil_val", typ: types.NewMapType(types.StringType, nil)},
		{name: "type_nil_param", typ: types.NewTypeTypeWithParam(nil)},
		{name: "opaque_error_param", typ: types.NewOpaqueType("box", types.ErrorType)},
	}

	for _, tc := range unsupported {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := types.TypeToTypeSpec(tc.typ); err == nil {
				t.Errorf("TypeToTypeSpec(%v) succeeded, want error", tc.typ)
			}
			if _, err := types.FormatTypeSignature(tc.typ); err == nil {
				t.Errorf("FormatTypeSignature(%v) succeeded, want error", tc.typ)
			}
		})
	}

	badTypeParamSpec := types.NewTypeParamSpec("T")
	if got := types.NewTypeSpec("bad", badTypeParamSpec); got.String() != "bad<~T>" {
		t.Errorf("sanity check failed: got %q", got.String())
	}
}

func TestOverloadSignatureFormattingAndParsing(t *testing.T) {
	testAllTypesName := string((&proto3pb.TestAllTypes{}).ProtoReflect().Descriptor().FullName())

	tests := []struct {
		name             string
		fn               string
		args             []*types.TypeSpec
		isMember         bool
		wantSignature    string
		wantErrSubstring string
	}{
		{
			name:          "zero_args",
			fn:            "hello",
			args:          nil,
			wantSignature: "hello()",
		},
		{
			name:          "single_string",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("string")},
			wantSignature: "hello(string)",
		},
		{
			name:          "int_uint",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("int"), types.NewTypeSpec("uint")},
			wantSignature: "hello(int,uint)",
		},
		{
			name:          "list_string",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("list", types.NewTypeSpec("string"))},
			wantSignature: "hello(list<string>)",
		},
		{
			name:          "list_type_param",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("list", types.NewTypeParamSpec("A"))},
			wantSignature: "hello(list<~A>)",
		},
		{
			name:          "map_int_dyn",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("map", types.NewTypeSpec("int"), types.NewTypeSpec("dyn"))},
			wantSignature: "hello(map<int,dyn>)",
		},
		{
			name:          "map_type_params",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("map", types.NewTypeParamSpec("B"), types.NewTypeParamSpec("C"))},
			wantSignature: "hello(map<~B,~C>)",
		},
		{
			name: "nested_function_type",
			fn:   "hello",
			args: []*types.TypeSpec{
				types.NewTypeSpec("bar", types.NewTypeSpec("function", types.NewTypeParamSpec("D"))),
			},
			wantSignature: "hello(bar<function<~D>>)",
		},
		{
			name:          "any",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("any")},
			wantSignature: "hello(any)",
		},
		{
			name:          "duration",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("duration")},
			wantSignature: "hello(duration)",
		},
		{
			name:          "timestamp",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("timestamp")},
			wantSignature: "hello(timestamp)",
		},
		{
			name:          "wrappers",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("bool_wrapper"), types.NewTypeSpec("int_wrapper"), types.NewTypeSpec("uint_wrapper")},
			wantSignature: "hello(bool_wrapper,int_wrapper,uint_wrapper)",
		},
		{
			name:          "message_arg",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec(testAllTypesName)},
			wantSignature: "hello(" + testAllTypesName + ")",
		},
		{
			name:          "member_no_extra_args",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("string")},
			isMember:      true,
			wantSignature: "string.hello()",
		},
		{
			name:          "member_one_extra_arg",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("string"), types.NewTypeSpec("list", types.NewTypeSpec("bool"))},
			isMember:      true,
			wantSignature: "string.hello(list<bool>)",
		},
		{
			name:          "member_two_extra_args",
			fn:            "hello",
			args:          []*types.TypeSpec{types.NewTypeSpec("string"), types.NewTypeSpec("bool"), types.NewTypeSpec("dyn")},
			isMember:      true,
			wantSignature: "string.hello(bool,dyn)",
		},
		{
			name: "member_escaped_dot_in_receiver_param",
			fn:   "hello",
			args: []*types.TypeSpec{
				types.NewTypeSpec("bar", types.NewTypeParamSpec("dummy.type")),
			},
			isMember:      true,
			wantSignature: `bar<~dummy\.type>.hello()`,
		},
		{
			name:          "namespaced_function_escaped_dot",
			fn:            "math.greatest",
			args:          []*types.TypeSpec{types.NewTypeSpec("int"), types.NewTypeSpec("int")},
			wantSignature: `math\.greatest(int,int)`,
		},
		{
			name:          "inspect_type_string",
			fn:            "inspect",
			args:          []*types.TypeSpec{types.NewTypeSpec("type", types.NewTypeSpec("string"))},
			wantSignature: "inspect(type<string>)",
		},
		{
			name: `member_escaped_fn_and_param`,
			fn:   `h.(e),l<l>\o`,
			args: []*types.TypeSpec{
				types.NewTypeSpec("string"),
				types.NewTypeSpec("list", types.NewTypeParamSpec(`a,b.<C>.(d)\e`)),
			},
			isMember:      true,
			wantSignature: `string.h\.\(e\)\,l\<l\>\\o(list<~a\,b\.\<C\>\.\(d\)\\e>)`,
		},
		{
			name:             "member_no_receiver_error",
			fn:               "hello",
			args:             nil,
			isMember:         true,
			wantErrSubstring: "member function with no receiver",
		},
		{
			name:             "empty_function_name_error",
			fn:               "",
			args:             []*types.TypeSpec{types.NewTypeSpec("int")},
			wantErrSubstring: "empty function name",
		},
		{
			name:             "whitespace_in_function_name_error",
			fn:               "hello world",
			args:             nil,
			wantErrSubstring: "Invalid function signature",
		},
		{
			name:             "trailing_space_in_function_name_error",
			fn:               "hello ",
			args:             nil,
			wantErrSubstring: "Invalid function signature",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig, err := types.FormatOverloadSignature(tc.fn, tc.args, tc.isMember)
			if tc.wantErrSubstring != "" {
				if err == nil {
					t.Fatalf("FormatOverloadSignature() succeeded (%q), want error containing %q", sig, tc.wantErrSubstring)
				}
				if !strings.Contains(err.Error(), tc.wantErrSubstring) {
					t.Fatalf("FormatOverloadSignature() error = %q, want substring %q", err.Error(), tc.wantErrSubstring)
				}
				return
			}
			if err != nil {
				t.Fatalf("FormatOverloadSignature() failed: %v", err)
			}
			if sig != tc.wantSignature {
				t.Errorf("FormatOverloadSignature() = %q, want %q", sig, tc.wantSignature)
			}

			parsed, err := types.ParseOverloadSignature(sig)
			if err != nil {
				t.Fatalf("ParseOverloadSignature(%q) failed: %v", sig, err)
			}
			if parsed.Function() != tc.fn {
				t.Errorf("parsed.Function() = %q, want %q", parsed.Function(), tc.fn)
			}
			if parsed.IsMember() != tc.isMember {
				t.Errorf("parsed.IsMember() = %v, want %v", parsed.IsMember(), tc.isMember)
			}
			gotArgs := parsed.Args()
			if len(gotArgs) != len(tc.args) {
				t.Fatalf("len(parsed.Args()) = %d, want %d", len(gotArgs), len(tc.args))
			}
			for i := range tc.args {
				if !gotArgs[i].Equal(tc.args[i]) {
					t.Errorf("parsed.Args()[%d] = %v, want %v", i, gotArgs[i], tc.args[i])
				}
			}
			formatted, err := parsed.Format()
			if err != nil {
				t.Fatalf("parsed.Format() failed: %v", err)
			}
			if formatted != tc.wantSignature {
				t.Errorf("parsed.Format() = %q, want %q", formatted, tc.wantSignature)
			}
			if parsed.String() != tc.wantSignature {
				t.Errorf("parsed.String() = %q, want %q", parsed.String(), tc.wantSignature)
			}
		})
	}
}

func TestFormatTypeOverloadSignature(t *testing.T) {
	testAllTypesName := string((&proto3pb.TestAllTypes{}).ProtoReflect().Descriptor().FullName())
	args := []*types.Type{
		types.IntType,
		types.StringType,
		types.NewListType(types.IntType),
		types.NewObjectType(testAllTypesName),
		types.NewOpaqueType("Foo", types.NewTypeParamType("T")),
	}
	got, err := types.FormatTypeOverloadSignature("foo", args, false)
	if err != nil {
		t.Fatalf("FormatTypeOverloadSignature() failed: %v", err)
	}
	want := "foo(int,string,list<int>," + testAllTypesName + ",Foo<~T>)"
	if got != want {
		t.Errorf("FormatTypeOverloadSignature() = %q, want %q", got, want)
	}

	if _, err := types.FormatTypeOverloadSignature("foo", []*types.Type{types.ErrorType}, false); err == nil {
		t.Error("FormatTypeOverloadSignature(ErrorType) succeeded, want error")
	}
}

func TestParseSignatureEscapesAndWhitespace(t *testing.T) {
	reg := newSignatureTestRegistry(t)
	testAllTypesName := string((&proto3pb.TestAllTypes{}).ProtoReflect().Descriptor().FullName())

	// Escaped backslashes and brackets in type params.
	t1, err := types.ParseTypeSignature(`map<list<~A\<B\>>,map<string,list<~C>>>`, reg)
	if err != nil {
		t.Fatalf("ParseTypeSignature(escaped map) failed: %v", err)
	}
	if t1.Kind() != types.MapKind {
		t.Errorf("t1.Kind() = %v, want MapKind", t1.Kind())
	}

	for _, tc := range []struct {
		input string
		want  string
	}{
		{input: `~abc\`, want: `abc\`},
		{input: `~abc\\`, want: `abc\`},
		{input: `~abc\\\\`, want: `abc\\`},
	} {
		parsed, err := types.ParseTypeSignature(tc.input, reg)
		if err != nil {
			t.Fatalf("ParseTypeSignature(%q) failed: %v", tc.input, err)
		}
		if parsed.Kind() != types.TypeParamKind || parsed.TypeName() != tc.want {
			t.Errorf("ParseTypeSignature(%q) = (%v, %q), want (TypeParamKind, %q)", tc.input, parsed.Kind(), parsed.TypeName(), tc.want)
		}
	}

	// Whitespace handling in types.
	for _, ws := range []string{
		"map <  int ,  string   > ",
		"map\t<\nint\r,\tstring\n>\r",
	} {
		parsed, err := types.ParseTypeSignature(ws, reg)
		if err != nil {
			t.Fatalf("ParseTypeSignature(%q) failed: %v", ws, err)
		}
		assertTypesEqual(t, parsed, types.NewMapType(types.IntType, types.StringType))
	}

	// Whitespace handling in overload signatures.
	for _, ws := range []string{
		"  hello  ( string    )  ",
		"\thello\n(\rstring\t)\n\r",
	} {
		parsed, err := types.ParseOverloadSignature(ws)
		if err != nil {
			t.Fatalf("ParseOverloadSignature(%q) failed: %v", ws, err)
		}
		if parsed.Function() != "hello" || parsed.IsMember() || len(parsed.Args()) != 1 || parsed.Args()[0].Name() != "string" {
			t.Errorf("ParseOverloadSignature(%q) = %+v, want hello(string)", ws, parsed)
		}
	}

	// Dotted receiver splits at last top-level dot.
	fDot, err := types.ParseOverloadSignature("a.b.c()")
	if err != nil {
		t.Fatalf("ParseOverloadSignature(a.b.c()) failed: %v", err)
	}
	if !fDot.IsMember() || fDot.Function() != "c" || len(fDot.Args()) != 1 || fDot.Args()[0].Name() != "a.b" {
		t.Errorf("ParseOverloadSignature(a.b.c()) = %+v, want receiver a.b, fn c", fDot)
	}

	// Dots inside angle brackets do not make it a member function.
	fNestedDot, err := types.ParseOverloadSignature("my_opaque<" + testAllTypesName + ">()")
	if err != nil {
		t.Fatalf("ParseOverloadSignature(nested dot) failed: %v", err)
	}
	if fNestedDot.IsMember() || fNestedDot.Function() != "my_opaque<"+testAllTypesName+">" {
		t.Errorf("ParseOverloadSignature(nested dot) = (member=%v, fn=%q)", fNestedDot.IsMember(), fNestedDot.Function())
	}

	// Member function with complex receiver containing functions and maps.
	fComplex, err := types.ParseOverloadSignature("bar<function<int,list<~A>>,map<string,dyn>>.func(string)")
	if err != nil {
		t.Fatalf("ParseOverloadSignature(complex) failed: %v", err)
	}
	if !fComplex.IsMember() || fComplex.Function() != "func" || len(fComplex.Args()) != 2 {
		t.Errorf("ParseOverloadSignature(complex) = (member=%v, fn=%q, args=%d)", fComplex.IsMember(), fComplex.Function(), len(fComplex.Args()))
	}

	// Parameterized overload from type_signatures.textproto.
	putSig, err := types.ParseOverloadSignature("put(map<~K, ~V>, ~K, ~V)")
	if err != nil {
		t.Fatalf("ParseOverloadSignature(put) failed: %v", err)
	}
	if putSig.String() != "put(map<~K,~V>,~K,~V)" {
		t.Errorf("putSig.String() = %q, want %q", putSig.String(), "put(map<~K,~V>,~K,~V)")
	}
}

func TestParseSignatureErrors(t *testing.T) {
	reg := newSignatureTestRegistry(t)
	testAllTypesName := string((&proto3pb.TestAllTypes{}).ProtoReflect().Descriptor().FullName())

	typeErrors := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "extra_closing_bracket", input: "list<int>>", wantErr: "mismatched brackets"},
		{name: "missing_closing_bracket_nested", input: "list<list<int>", wantErr: "mismatched brackets"},
		{name: "inverted_brackets", input: "list><", wantErr: "mismatched brackets"},
		{name: "mismatched_inside_list", input: "list<a > b < c>", wantErr: "mismatched brackets"},
		{name: "list_two_params", input: "list<int,string>", wantErr: "list expects at most 1 parameter"},
		{name: "map_one_param", input: "map<int>", wantErr: "map expects 0 or 2 parameters"},
		{name: "map_three_params", input: "map<int,string,dyn>", wantErr: "map expects 0 or 2 parameters"},
		{name: "type_two_params", input: "type<int,string>", wantErr: "type expects at most 1 parameter"},
		{name: "optional_no_params", input: "optional_type", wantErr: "optional_type expects 1 parameter"},
		{name: "optional_empty_params", input: "optional_type<>", wantErr: "empty type parameter list"},
		{name: "optional_two_params", input: "optional_type<int,string>", wantErr: "optional_type expects 1 parameter"},
		{name: "tilde_only", input: "~", wantErr: "invalid type parameter name"},
		{name: "tilde_with_params", input: "~A<B,C>", wantErr: "invalid type parameter name"},
		{name: "tilde_list", input: "~list<int>", wantErr: "Invalid type signature"},
		{name: "trailing_chars_after_gt", input: "list<int>foo", wantErr: "missing closing >"},
		{name: "double_opening_bracket", input: "list<<int>", wantErr: "mismatched brackets"},
		{name: "escaped_closing_bracket", input: `map<int, string\>`, wantErr: "mismatched brackets"},
		{name: "missing_opening_bracket", input: "map int, string>", wantErr: "mismatched brackets"},
		{name: "trailing_comma", input: "list<int,>", wantErr: "Empty type signature"},
		{name: "empty_middle_param", input: "list<map<int,,dyn>>", wantErr: "Empty type signature"},
		{name: "builtin_with_params", input: "int<int>", wantErr: "cannot have type parameters"},
		{name: "message_with_params", input: testAllTypesName + "<int>", wantErr: "cannot have type parameters"},
		{name: "registered_opaque_wrong_arity", input: "my.pkg.Box<int,string>", wantErr: "expects 1 type parameter(s), got 2"},
		{name: "empty_string", input: "", wantErr: "Empty type signature"},
		{name: "whitespace_only", input: "   \t\n\r ", wantErr: "Empty type signature"},
		{name: "list_empty", input: "list<>", wantErr: "empty type parameter list"},
		{name: "map_empty", input: "map<>", wantErr: "empty type parameter list"},
		{name: "map_whitespace_empty", input: "map< >", wantErr: "empty type parameter list"},
		{name: "nested_empty", input: "list<map<>>", wantErr: "empty type parameter list"},
		{name: "double_dot_ident", input: "a..b", wantErr: "invalid identifier"},
		{name: "dot_only_ident", input: ".", wantErr: "invalid identifier"},
		{name: "leading_dot_ident", input: ".foo", wantErr: "invalid identifier"},
		{name: "trailing_dot_ident", input: "foo.", wantErr: "invalid identifier"},
		{name: "leading_dot_message", input: "." + testAllTypesName, wantErr: "invalid identifier"},
		{name: "leading_dot_parameterized", input: ".my.pkg.Box<int>", wantErr: "invalid identifier"},
		{name: "trailing_dot_parameterized", input: "my.pkg.Box.<int>", wantErr: "invalid identifier"},
		{name: "digit_leading_ident", input: "1type", wantErr: "invalid identifier"},
		{name: "digit_leading_segment", input: "foo.1bar", wantErr: "invalid identifier"},
		{name: "hyphen_in_ident", input: "int-type", wantErr: "invalid identifier"},
		{name: "space_in_ident", input: "int bool", wantErr: "invalid identifier"},
		{name: "missing_comma_in_map", input: "map<string int>", wantErr: "invalid identifier"},
		{name: "space_after_dot", input: "google. protobuf.Timestamp", wantErr: "invalid identifier"},
		{name: "digit_leading_type_param", input: "~1", wantErr: "invalid type parameter name"},
		{name: "digit_leading_type_param_in_list", input: "list<~1>", wantErr: "invalid type parameter name"},
		{name: "space_in_type_param", input: "~a b", wantErr: "invalid type parameter name"},
		{name: "space_after_tilde", input: "~ T", wantErr: "invalid type parameter name"},
		{name: "hyphen_in_type_param", input: "~a-b", wantErr: "invalid type parameter name"},
		{name: "unescaped_dot_in_type_param", input: "~a.b", wantErr: "invalid type parameter name"},
		{name: "escaped_leading_backslash", input: `\int`, wantErr: "invalid identifier"},
		{name: "escaped_middle_backslash_parameterized", input: `ma\p<int,string>`, wantErr: "invalid identifier"},
		{name: "escaped_dots_in_type", input: `google\.protobuf\.Timestamp`, wantErr: "invalid identifier"},
		{name: "escaped_trailing_space_in_type_param", input: `~abc\ `, wantErr: "invalid type parameter name"},
		{name: "unresolved_type", input: "unknown.pkg.Thing", wantErr: "undefined type name"},
		{name: "unresolved_parameterized_type", input: "unknown.pkg.Thing<int>", wantErr: "undefined type name"},
		{name: "unresolved_nested_type", input: "list<unknown.pkg.Thing>", wantErr: "undefined type name"},
	}

	for _, tc := range typeErrors {
		t.Run("type/"+tc.name, func(t *testing.T) {
			got, err := types.ParseTypeSignature(tc.input, reg)
			if err == nil {
				t.Fatalf("ParseTypeSignature(%q) succeeded (%v), want error containing %q", tc.input, got, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("ParseTypeSignature(%q) error = %q, want substring %q", tc.input, err.Error(), tc.wantErr)
			}
		})
	}

	funcErrors := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "extra_closing_in_arg", input: "hello(list<int>>)", wantErr: "mismatched brackets"},
		{name: "unclosed_in_arg", input: "hello(list<list<int>)", wantErr: "mismatched brackets"},
		{name: "unclosed_in_name", input: "foo<bar", wantErr: "mismatched brackets"},
		{name: "unclosed_before_dot", input: "foo<bar.baz()", wantErr: "mismatched brackets"},
		{name: "parens_inside_angles", input: "<a()>", wantErr: "Invalid function signature"},
		{name: "empty_name", input: "()", wantErr: "empty function name"},
		{name: "empty_member_name", input: "string.()", wantErr: "empty function name"},
		{name: "stray_closing_in_name", input: "hello>(string)", wantErr: "mismatched brackets"},
		{name: "double_dot_receiver", input: "a..b.c()", wantErr: "Invalid type signature"},
		{name: "trailing_dot_receiver", input: "a..f()", wantErr: "invalid identifier"},
		{name: "dot_only_receiver", input: "..f()", wantErr: "invalid identifier"},
		{name: "leading_dot_receiver", input: ".a.f()", wantErr: "invalid identifier"},
		{name: "missing_comma_in_arg", input: "hello(int string)", wantErr: "invalid identifier"},
		{name: "invalid_ident_in_arg", input: "hello(1type)", wantErr: "invalid identifier"},
		{name: "missing_closing_paren", input: "hello(string", wantErr: "Invalid function signature"},
		{name: "missing_opening_paren", input: "hello)", wantErr: "Invalid function signature"},
		{name: "multiple_paren_groups", input: "foo()bar()", wantErr: "Invalid function signature"},
		{name: "extra_closing_paren", input: "foo(int))", wantErr: "Invalid function signature"},
		{name: "nested_unclosed_paren", input: "foo((int)", wantErr: "Invalid function signature"},
		{name: "empty_string", input: "", wantErr: "Empty function signature"},
		{name: "whitespace_only", input: "  \t\n ", wantErr: "Empty function signature"},
		{name: "escaped_backslash_in_receiver", input: `a\b.c()`, wantErr: "invalid identifier"},
		{name: "escaped_trailing_space_in_type_param_arg", input: `f(~abc\ )`, wantErr: "invalid type parameter name"},
		{name: "space_before_member_dot", input: `string .contains(string)`, wantErr: "Invalid function signature"},
		{name: "space_after_member_dot", input: `string. contains(string)`, wantErr: "Invalid function signature"},
		{name: "spaces_around_member_dot", input: `string . contains(string)`, wantErr: "Invalid function signature"},
		{name: "space_in_function_name", input: `hello world()`, wantErr: "Invalid function signature"},
		{name: "escaped_trailing_space_in_function_name", input: `hello\ ()`, wantErr: "Invalid function signature"},
		{name: "escaped_trailing_space_in_member_function_name", input: `string.hello\ ()`, wantErr: "Invalid function signature"},
	}

	for _, tc := range funcErrors {
		t.Run("func/"+tc.name, func(t *testing.T) {
			got, err := types.ParseOverloadSignature(tc.input)
			if err == nil {
				t.Fatalf("ParseOverloadSignature(%q) succeeded (%v), want error containing %q", tc.input, got, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("ParseOverloadSignature(%q) error = %q, want substring %q", tc.input, err.Error(), tc.wantErr)
			}
		})
	}
}

func TestNestingDepthLimit(t *testing.T) {
	maxDepthSig := wrapListSignature("int", 127)
	maxSpec, err := types.ParseTypeSpec(maxDepthSig)
	if err != nil {
		t.Fatalf("ParseTypeSpec(depth 127) failed: %v", err)
	}
	roundtrip, err := types.FormatTypeSpec(maxSpec)
	if err != nil {
		t.Fatalf("FormatTypeSpec(depth 127) failed: %v", err)
	}
	if _, err := types.ParseTypeSpec(roundtrip); err != nil {
		t.Fatalf("ParseTypeSpec(roundtrip depth 127) failed: %v", err)
	}

	overDepthSig := wrapListSignature("int", 128)
	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{
			name: "type",
			fn: func() error {
				_, err := types.ParseTypeSpec(overDepthSig)
				return err
			},
		},
		{
			name: "overload_arg",
			fn: func() error {
				_, err := types.ParseOverloadSignature("f(" + overDepthSig + ")")
				return err
			},
		},
		{
			name: "overload_receiver",
			fn: func() error {
				_, err := types.ParseOverloadSignature(overDepthSig + ".f()")
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn()
			if err == nil || !strings.Contains(err.Error(), "nesting depth exceeds maximum") {
				t.Fatalf("got err = %v, want substring %q", err, "nesting depth exceeds maximum")
			}
		})
	}

	shorthands := []string{
		"list",
		"map",
		"function",
		"google.protobuf.ListValue",
		"google.protobuf.Struct",
	}
	for _, sh := range shorthands {
		t.Run("shorthand/"+sh, func(t *testing.T) {
			okSig := wrapListSignature(sh, 126)
			spec, err := types.ParseTypeSpec(okSig)
			if err != nil {
				t.Fatalf("ParseTypeSpec(%s at 126) failed: %v", sh, err)
			}
			rt, err := types.FormatTypeSpec(spec)
			if err != nil {
				t.Fatalf("FormatTypeSpec(%s at 126) failed: %v", sh, err)
			}
			if _, err := types.ParseTypeSpec(rt); err != nil {
				t.Fatalf("re-parse(%s at 126) failed: %v", sh, err)
			}

			overSig := wrapListSignature(sh, 127)
			if _, err := types.ParseTypeSpec(overSig); err == nil || !strings.Contains(err.Error(), "nesting depth exceeds maximum") {
				t.Fatalf("ParseTypeSpec(%s at 127) err = %v, want nesting depth exceeded", sh, err)
			}
		})
	}

	t.Run("type_depth", func(t *testing.T) {
		okBare := wrapListSignature("type", 127)
		if _, err := types.ParseTypeSpec(okBare); err != nil {
			t.Fatalf("ParseTypeSpec(type at 127) failed: %v", err)
		}
		overBare := wrapListSignature("type", 128)
		if _, err := types.ParseTypeSpec(overBare); err == nil || !strings.Contains(err.Error(), "nesting depth exceeds maximum") {
			t.Fatalf("ParseTypeSpec(type at 128) err = %v, want nesting depth exceeded", err)
		}

		okTypeDyn := wrapListSignature("type<dyn>", 126)
		spec, err := types.ParseTypeSpec(okTypeDyn)
		if err != nil {
			t.Fatalf("ParseTypeSpec(type<dyn> at 126) failed: %v", err)
		}
		rt, err := types.FormatTypeSpec(spec)
		if err != nil {
			t.Fatalf("FormatTypeSpec(type<dyn> at 126) failed: %v", err)
		}
		if want := wrapListSignature("type", 126); rt != want {
			t.Fatalf("FormatTypeSpec(type<dyn> at 126) = %q, want %q", rt, want)
		}
		overTypeDyn := wrapListSignature("type<dyn>", 127)
		if _, err := types.ParseTypeSpec(overTypeDyn); err == nil || !strings.Contains(err.Error(), "nesting depth exceeds maximum") {
			t.Fatalf("ParseTypeSpec(type<dyn> at 127) err = %v, want nesting depth exceeded", err)
		}
	})
}

func TestTypeSpecNormalize(t *testing.T) {
	tests := []struct {
		name    string
		spec    *types.TypeSpec
		want    *types.TypeSpec
		wantErr string
	}{
		{
			name: "wkt_duration_alias",
			spec: types.NewTypeSpec("google.protobuf.Duration"),
			want: types.NewTypeSpec("duration"),
		},
		{
			name: "wkt_struct_alias",
			spec: types.NewTypeSpec("google.protobuf.Struct"),
			want: types.NewTypeSpec("map", types.NewTypeSpec("string"), types.NewTypeSpec("dyn")),
		},
		{
			name: "wkt_list_value_alias",
			spec: types.NewTypeSpec("google.protobuf.ListValue"),
			want: types.NewTypeSpec("list", types.NewTypeSpec("dyn")),
		},
		{
			name: "bare_list",
			spec: types.NewTypeSpec("list"),
			want: types.NewTypeSpec("list", types.NewTypeSpec("dyn")),
		},
		{
			name: "bare_map",
			spec: types.NewTypeSpec("map"),
			want: types.NewTypeSpec("map", types.NewTypeSpec("dyn"), types.NewTypeSpec("dyn")),
		},
		{
			name: "bare_type",
			spec: types.NewTypeSpec("type"),
			want: types.NewTypeSpec("type"),
		},
		{
			name: "type_dyn",
			spec: types.NewTypeSpec("type", types.NewTypeSpec("dyn")),
			want: types.NewTypeSpec("type"),
		},
		{
			name: "type_value_alias",
			spec: types.NewTypeSpec("type", types.NewTypeSpec("google.protobuf.Value")),
			want: types.NewTypeSpec("type"),
		},
		{
			name: "type_nil_param",
			spec: types.NewTypeSpec("type", nil),
			want: types.NewTypeSpec("type"),
		},
		{
			name: "type_param_named_dyn",
			spec: types.NewTypeSpec("type", types.NewTypeParamSpec("dyn")),
			want: types.NewTypeSpec("type", types.NewTypeParamSpec("dyn")),
		},
		{
			name: "nested_type_of_type_dyn",
			spec: types.NewTypeSpec("type", types.NewTypeSpec("type", types.NewTypeSpec("dyn"))),
			want: types.NewTypeSpec("type", types.NewTypeSpec("type")),
		},
		{
			name: "nested_list_alias",
			spec: types.NewTypeSpec("list", types.NewTypeSpec("google.protobuf.Int64Value")),
			want: types.NewTypeSpec("list", types.NewTypeSpec("int_wrapper")),
		},
		{
			name:    "nil_spec",
			spec:    nil,
			wantErr: "empty type spec",
		},
		{
			name:    "empty_name",
			spec:    types.NewTypeSpec(""),
			wantErr: "empty type spec",
		},
		{
			name:    "invalid_identifier",
			spec:    types.NewTypeSpec("in t"),
			wantErr: "invalid identifier",
		},
		{
			name:    "invalid_type_param",
			spec:    types.NewTypeParamSpec("   "),
			wantErr: "invalid type parameter name",
		},
		{
			name:    "builtin_with_params",
			spec:    types.NewTypeSpec("bool", types.NewTypeSpec("int")),
			wantErr: "cannot have type parameters",
		},
		{
			name:    "wrong_arity_map",
			spec:    types.NewTypeSpec("map", types.NewTypeSpec("string")),
			wantErr: "map expects 0 or 2 parameters",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.spec.Normalize()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Normalize() = (%v, %v), want error containing %q", got, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Normalize() failed: %v", err)
			}
			if !got.Equal(tc.want) {
				t.Errorf("Normalize() = %v, want %v", got, tc.want)
			}
			// Idempotency check.
			again, err := got.Normalize()
			if err != nil {
				t.Fatalf("second Normalize() failed: %v", err)
			}
			if !again.Equal(got) {
				t.Errorf("second Normalize() = %v, want %v", again, got)
			}
		})
	}

	// Depth limit check on Normalize().
	deep := types.NewTypeSpec("int")
	for range 128 {
		deep = types.NewTypeSpec("list", deep)
	}
	if _, err := deep.Normalize(); err == nil || !strings.Contains(err.Error(), "nesting depth exceeds maximum") {
		t.Fatalf("deep.Normalize() = %v, want nesting depth exceeded", err)
	}

	// TypeToTypeSpec and FormatTypeSignature for type(dyn) collapse to "type".
	typeDyn := types.NewTypeTypeWithParam(types.DynType)
	specFromType, err := types.TypeToTypeSpec(typeDyn)
	if err != nil {
		t.Fatalf("TypeToTypeSpec(type(dyn)) failed: %v", err)
	}
	if !specFromType.Equal(types.NewTypeSpec("type")) {
		t.Errorf("TypeToTypeSpec(type(dyn)) = %v, want type", specFromType)
	}
	sigFromType, err := types.FormatTypeSignature(typeDyn)
	if err != nil {
		t.Fatalf("FormatTypeSignature(type(dyn)) failed: %v", err)
	}
	if sigFromType != "type" {
		t.Errorf("FormatTypeSignature(type(dyn)) = %q, want %q", sigFromType, "type")
	}
}

func TestTypeSpecAndOverloadHelpers(t *testing.T) {
	// Nil safety for TypeSpec
	var nilSpec *types.TypeSpec
	if nilSpec.Name() != "" || nilSpec.Params() != nil || nilSpec.IsTypeParam() || nilSpec.String() != "" {
		t.Errorf("nil TypeSpec getters did not return zero values")
	}
	if !nilSpec.Equal(nil) || nilSpec.Equal(types.NewTypeSpec("int")) || types.NewTypeSpec("int").Equal(nilSpec) {
		t.Errorf("nil TypeSpec Equal semantics incorrect")
	}
	if _, err := nilSpec.Resolve(nil); err == nil {
		t.Error("nil TypeSpec Resolve() succeeded, want error")
	}

	// Defensive copy on NewTypeSpec / Params
	p := types.NewTypeSpec("int")
	inputParams := []*types.TypeSpec{p}
	listSpec := types.NewTypeSpec("list", inputParams...)
	inputParams[0] = types.NewTypeSpec("string")
	if got := listSpec.Params(); len(got) != 1 || !got[0].Equal(p) {
		t.Fatalf("NewTypeSpec mutated by input slice: %v", got)
	}
	gotParams := listSpec.Params()
	gotParams[0] = types.NewTypeSpec("bool")
	if !listSpec.Params()[0].Equal(p) {
		t.Fatalf("TypeSpec.Params() leaked internal slice")
	}

	// Resolve with nil Provider: built-ins resolve, unresolved names return an error.
	builtinList, err := types.ParseTypeSignature("list<int>", nil)
	if err != nil {
		t.Fatalf("ParseTypeSignature(list<int>) with nil provider failed: %v", err)
	}
	assertTypesEqual(t, builtinList, types.NewListType(types.IntType))

	if _, err := types.ParseTypeSignature("unknown.pkg.Thing<int>", nil); err == nil {
		t.Fatal("ParseTypeSignature(unknown.pkg.Thing<int>) with nil provider succeeded, want error")
	}
	reg := newSignatureTestRegistry(t)
	for _, invalidName := range []string{".", ".foo", "foo.", "a..b", "1type", "foo.1bar", "int-type", "int bool", "." + string((&proto3pb.TestAllTypes{}).ProtoReflect().Descriptor().FullName())} {
		if _, err := types.NewTypeSpec(invalidName).Resolve(reg); err == nil {
			t.Errorf("NewTypeSpec(%q).Resolve() succeeded, want error", invalidName)
		}
		if _, err := types.FormatTypeSpec(types.NewTypeSpec(invalidName)); err == nil {
			t.Errorf("FormatTypeSpec(NewTypeSpec(%q)) succeeded, want error", invalidName)
		}
	}
	for _, invalidParam := range []string{"", "1", "a b", "a-b"} {
		if _, err := types.NewTypeParamSpec(invalidParam).Resolve(reg); err == nil {
			t.Errorf("NewTypeParamSpec(%q).Resolve() succeeded, want error", invalidParam)
		}
		if _, err := types.FormatTypeSpec(types.NewTypeParamSpec(invalidParam)); err == nil {
			t.Errorf("FormatTypeSpec(NewTypeParamSpec(%q)) succeeded, want error", invalidParam)
		}
	}

	vec, err := types.ParseTypeSignature("my.pkg.Vector<string>", reg)
	if err != nil {
		t.Fatalf("ParseTypeSignature(my.pkg.Vector<string>) failed: %v", err)
	}
	if !vec.HasTrait(traits.SizerType) || !vec.HasTrait(traits.IndexerType) {
		t.Errorf("resolved opaque type lost registered traits: %v", vec)
	}

	// Nil safety & defensive copy for OverloadSignature
	var nilOv *types.OverloadSignature
	if nilOv.Function() != "" || nilOv.IsMember() || nilOv.Args() != nil || nilOv.String() != "" {
		t.Errorf("nil OverloadSignature getters did not return zero values")
	}
	if _, err := nilOv.Format(); err == nil {
		t.Error("nil OverloadSignature Format() succeeded, want error")
	}
	if !nilOv.Equal(nil) || nilOv.Equal(types.NewOverloadSignature("f", nil, false)) {
		t.Errorf("nil OverloadSignature Equal semantics incorrect")
	}

	ovArgs := []*types.TypeSpec{types.NewTypeSpec("int")}
	ov := types.NewOverloadSignature("f", ovArgs, false)
	ovArgs[0] = types.NewTypeSpec("string")
	if ov.Args()[0].Name() != "int" {
		t.Errorf("NewOverloadSignature mutated by input slice")
	}
	gotOvArgs := ov.Args()
	gotOvArgs[0] = types.NewTypeSpec("bool")
	if ov.Args()[0].Name() != "int" {
		t.Errorf("OverloadSignature.Args() leaked internal slice")
	}
	if ov.Equal(types.NewOverloadSignature("g", []*types.TypeSpec{types.NewTypeSpec("int")}, false)) {
		t.Errorf("OverloadSignature.Equal matched different function name")
	}
	if diff := cmp.Diff("f(int)", ov.String()); diff != "" {
		t.Errorf("OverloadSignature.String() diff (-want +got):\n%s", diff)
	}
}

func FuzzParseTypeSpec(f *testing.F) {
	seeds := []string{
		"int",
		"list<string>",
		"map<int,dyn>",
		"google.protobuf.BoolValue",
		"~A",
		"list<~A>",
		"map<~B,~C>",
		"bar<function<~D> >",
		"any",
		"timestamp",
		"duration",
		"bool_wrapper",
		"int_wrapper",
		"uint_wrapper",
		"google.expr.proto3.test.TestAllTypes",
		`list<~a\,b\.\<C\>\.\(d\)\\e>`,
		`m      \\                     ap<C>`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, sig string) {
		spec, err := types.ParseTypeSpec(sig)
		if err != nil {
			return
		}
		formatted, err := types.FormatTypeSpec(spec)
		if err != nil {
			return
		}
		reparsed, err := types.ParseTypeSpec(formatted)
		if err != nil {
			t.Fatalf("ParseTypeSpec(%q) failed after formatting %q: %v", formatted, sig, err)
		}
		if !reparsed.Equal(spec) {
			t.Fatalf("ParseTypeSpec(%q) = %v, want %v (from %q)", formatted, reparsed, spec, sig)
		}
	})
}

func FuzzParseOverloadSignature(f *testing.F) {
	seeds := []string{
		"hello(string)",
		"hello(int)",
		"hello(uint)",
		"hello(double)",
		"hello(bytes)",
		"hello(any)",
		"hello(timestamp)",
		"hello(duration)",
		"hello(bool_wrapper)",
		"hello(int_wrapper)",
		"hello(uint_wrapper)",
		"hello(google.expr.proto3.test.TestAllTypes)",
		"string.hello()",
		"string.hello(bool)",
		"string.hello(bool,dyn)",
		`bar<~dummy\.type>.hello()`,
		"inspect(type<string>)",
		`h.(e),l<l>\o(string,bool)`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, sig string) {
		ov, err := types.ParseOverloadSignature(sig)
		if err != nil {
			return
		}
		formatted, err := ov.Format()
		if err != nil {
			return
		}
		reparsed, err := types.ParseOverloadSignature(formatted)
		if err != nil {
			t.Fatalf("ParseOverloadSignature(%q) failed after formatting %q: %v", formatted, sig, err)
		}
		if !reparsed.Equal(ov) {
			t.Fatalf("ParseOverloadSignature(%q) = %v, want %v (from %q)", formatted, reparsed, ov, sig)
		}
	})
}
