// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package typedef

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	"cel.dev/cel-go/common/types"

	celpb "cel.dev/expr"
)

func TestTypeProtoRoundTrip(t *testing.T) {
	tests := []struct {
		name      string
		textproto string
	}{
		{name: "empty", textproto: ``},
		{name: "dyn", textproto: `dyn {}`},
		{name: "null", textproto: `null: NULL_VALUE`},
		{name: "bool", textproto: `primitive: BOOL`},
		{name: "int64", textproto: `primitive: INT64`},
		{name: "uint64", textproto: `primitive: UINT64`},
		{name: "double", textproto: `primitive: DOUBLE`},
		{name: "string", textproto: `primitive: STRING`},
		{name: "bytes", textproto: `primitive: BYTES`},
		{name: "wrapper_bool", textproto: `wrapper: BOOL`},
		{name: "wrapper_int64", textproto: `wrapper: INT64`},
		{name: "wrapper_uint64", textproto: `wrapper: UINT64`},
		{name: "wrapper_double", textproto: `wrapper: DOUBLE`},
		{name: "wrapper_string", textproto: `wrapper: STRING`},
		{name: "wrapper_bytes", textproto: `wrapper: BYTES`},
		{name: "any", textproto: `well_known: ANY`},
		{name: "timestamp", textproto: `well_known: TIMESTAMP`},
		{name: "duration", textproto: `well_known: DURATION`},
		{name: "list_int64", textproto: `list_type { elem_type { primitive: INT64 } }`},
		{name: "list_unspecified_elem", textproto: `list_type { elem_type {} }`},
		{name: "map_string_double", textproto: `map_type { key_type { primitive: STRING } value_type { primitive: DOUBLE } }`},
		{name: "map_unspecified_key", textproto: `map_type { key_type {} value_type { primitive: INT64 } }`},
		{name: "function_with_args", textproto: `function { result_type { primitive: BOOL } arg_types { primitive: INT64 } arg_types { primitive: BYTES } }`},
		{name: "function_no_args", textproto: `function { result_type { primitive: BOOL } }`},
		{name: "message", textproto: `message_type: "com.example.Message"`},
		{name: "type_param", textproto: `type_param: "T"`},
		{name: "type_uint64", textproto: `type { primitive: UINT64 }`},
		{name: "type_unparameterized", textproto: `type {}`},
		{name: "error", textproto: `error {}`},
		{name: "abstract", textproto: `abstract_type { name: "MyType" }`},
		{name: "abstract_with_param", textproto: `abstract_type { name: "MyType" parameter_types { primitive: STRING } }`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := &celpb.Type{}
			if err := prototext.Unmarshal([]byte(tc.textproto), input); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.textproto, err)
			}
			native, err := typeFromProto(input)
			if err != nil {
				t.Fatalf("typeFromProto(%q) failed: %v", tc.textproto, err)
			}
			roundTrip, err := typeToProto(native)
			if err != nil {
				t.Fatalf("typeToProto(%q) failed: %v", tc.textproto, err)
			}
			if !proto.Equal(roundTrip, input) {
				t.Errorf("typeToProto(typeFromProto(%q)) = %v, want %v", tc.textproto, roundTrip, input)
			}
		})
	}
}

func TestTypeFromProto(t *testing.T) {
	tests := []struct {
		name string
		in   *celpb.Type
		want *types.Type
	}{
		{name: "nil", in: nil, want: &types.Type{}},
		{name: "function", in: &celpb.Type{TypeKind: &celpb.Type_Function{Function: &celpb.Type_FunctionType{
			ResultType: &celpb.Type{TypeKind: &celpb.Type_Primitive{Primitive: celpb.Type_BOOL}},
			ArgTypes:   []*celpb.Type{{TypeKind: &celpb.Type_Primitive{Primitive: celpb.Type_INT64}}},
		}}}, want: types.NewOpaqueType("function", types.BoolType, types.IntType)},
		{name: "type_unparameterized", in: &celpb.Type{TypeKind: &celpb.Type_Type{Type: &celpb.Type{}}}, want: types.TypeType},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := typeFromProto(tc.in)
			if err != nil {
				t.Fatalf("typeFromProto(%v) failed: %v", tc.in, err)
			}
			if !got.IsExactType(tc.want) || got.Kind() != tc.want.Kind() {
				t.Errorf("typeFromProto(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestTypeFromProtoWrapperIsNullable(t *testing.T) {
	got, err := typeFromProto(&celpb.Type{TypeKind: &celpb.Type_Wrapper{Wrapper: celpb.Type_STRING}})
	if err != nil {
		t.Fatalf("typeFromProto() failed: %v", err)
	}
	if got.Kind() != types.StringKind || !got.IsAssignableType(types.NullType) {
		t.Errorf("typeFromProto(wrapper: STRING) = %v, want nullable string", got)
	}
}

func TestTypeFromProtoErrors(t *testing.T) {
	tests := []struct {
		name      string
		textproto string
		wantErr   string
	}{
		{name: "invalid_primitive", textproto: `primitive: 999`, wantErr: "PrimitiveType"},
		{name: "unspecified_primitive", textproto: `primitive: PRIMITIVE_TYPE_UNSPECIFIED`, wantErr: "PrimitiveType"},
		{name: "invalid_wrapper", textproto: `wrapper: 999`, wantErr: "PrimitiveType"},
		{name: "unspecified_wrapper", textproto: `wrapper: PRIMITIVE_TYPE_UNSPECIFIED`, wantErr: "PrimitiveType"},
		{name: "invalid_well_known", textproto: `well_known: 999`, wantErr: "WellKnownType"},
		{name: "unspecified_well_known", textproto: `well_known: WELL_KNOWN_TYPE_UNSPECIFIED`, wantErr: "WellKnownType"},
		{name: "nested_list_elem", textproto: `list_type { elem_type { primitive: 999 } }`, wantErr: "PrimitiveType"},
		{name: "nested_map_key", textproto: `map_type { key_type { primitive: 999 } }`, wantErr: "PrimitiveType"},
		{name: "nested_map_value", textproto: `map_type { value_type { well_known: 999 } }`, wantErr: "WellKnownType"},
		{name: "nested_function_result", textproto: `function { result_type { primitive: 999 } }`, wantErr: "PrimitiveType"},
		{name: "nested_function_arg", textproto: `function { arg_types { primitive: 999 } }`, wantErr: "PrimitiveType"},
		{name: "nested_type_param", textproto: `type { primitive: 999 }`, wantErr: "PrimitiveType"},
		{name: "nested_abstract_param", textproto: `abstract_type { name: "A" parameter_types { primitive: 999 } }`, wantErr: "PrimitiveType"},
		{name: "reserved_abstract_name", textproto: `abstract_type { name: "function" }`, wantErr: "reserved"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := &celpb.Type{}
			if err := prototext.Unmarshal([]byte(tc.textproto), in); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.textproto, err)
			}
			_, err := typeFromProto(in)
			if !errors.Is(err, types.ErrBadTypeDef) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("typeFromProto(%q) got error %v, want types.ErrBadTypeDef containing %q", tc.textproto, err, tc.wantErr)
			}
		})
	}
}

func TestTypeProtoMaxDepth(t *testing.T) {
	pb := &celpb.Type{TypeKind: &celpb.Type_Dyn{}}
	native := types.DynType
	for range maxTypeDepth {
		pb = &celpb.Type{TypeKind: &celpb.Type_ListType_{ListType: &celpb.Type_ListType{ElemType: pb}}}
		native = types.NewListType(native)
	}
	if _, err := typeFromProto(pb); err != nil {
		t.Errorf("typeFromProto() at max depth failed: %v", err)
	}
	if _, err := typeToProto(native); err != nil {
		t.Errorf("typeToProto() at max depth failed: %v", err)
	}

	pb = &celpb.Type{TypeKind: &celpb.Type_ListType_{ListType: &celpb.Type_ListType{ElemType: pb}}}
	native = types.NewListType(native)
	if _, err := typeFromProto(pb); !errors.Is(err, types.ErrBadTypeDef) || !strings.Contains(err.Error(), "max depth") {
		t.Errorf("typeFromProto() beyond max depth got error %v, want types.ErrBadTypeDef", err)
	}
	if _, err := typeToProto(native); !errors.Is(err, types.ErrBadTypeDef) || !strings.Contains(err.Error(), "max depth") {
		t.Errorf("typeToProto() beyond max depth got error %v, want types.ErrBadTypeDef", err)
	}
}

func TestTypeToProto(t *testing.T) {
	tests := []struct {
		name string
		in   *types.Type
		want string
	}{
		{name: "nil", in: nil, want: ``},
		{name: "unspecified", in: &types.Type{}, want: ``},
		{name: "type_without_param", in: types.TypeType, want: `type {}`},
		{name: "type_with_param", in: types.NewTypeTypeWithParam(types.IntType), want: `type { primitive: INT64 }`},
		{name: "object", in: types.NewObjectType("com.example.Message"), want: `message_type: "com.example.Message"`},
		{name: "nullable", in: types.NewNullableType(types.IntType), want: `wrapper: INT64`},
		{name: "opaque", in: types.NewOpaqueType("A", types.StringType), want: `abstract_type { name: "A" parameter_types { primitive: STRING } }`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			want := &celpb.Type{}
			if err := prototext.Unmarshal([]byte(tc.want), want); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.want, err)
			}
			got, err := typeToProto(tc.in)
			if err != nil {
				t.Fatalf("typeToProto(%v) failed: %v", tc.in, err)
			}
			if !proto.Equal(got, want) {
				t.Errorf("typeToProto(%v) = %v, want %v", tc.in, got, want)
			}
		})
	}
}

func TestTypeToProtoInitializesEmptyMessages(t *testing.T) {
	dynPB, err := typeToProto(types.DynType)
	if err != nil {
		t.Fatalf("typeToProto(DynType) failed: %v", err)
	}
	if dynPB.GetDyn() == nil {
		t.Error("typeToProto(DynType).GetDyn() = nil, want non-nil *emptypb.Empty")
	}

	errPB, err := typeToProto(types.ErrorType)
	if err != nil {
		t.Fatalf("typeToProto(ErrorType) failed: %v", err)
	}
	if errPB.GetError() == nil {
		t.Error("typeToProto(ErrorType).GetError() = nil, want non-nil *emptypb.Empty")
	}
}

// Message types naming protobuf well-known types are canonicalized by
// types.NewObjectType, so they intentionally do not round-trip as
// message_type.
func TestTypeProtoCanonicalizesWellKnownMessageTypes(t *testing.T) {
	tests := []struct {
		name      string
		textproto string
		want      string
	}{
		{name: "int64_value", textproto: `message_type: "google.protobuf.Int64Value"`, want: `wrapper: INT64`},
		{name: "duration", textproto: `message_type: "google.protobuf.Duration"`, want: `well_known: DURATION`},
		{name: "struct", textproto: `message_type: "google.protobuf.Struct"`, want: `map_type { key_type { primitive: STRING } value_type { dyn {} } }`},
		{name: "list_value", textproto: `message_type: "google.protobuf.ListValue"`, want: `list_type { elem_type { dyn {} } }`},
		{name: "value", textproto: `message_type: "google.protobuf.Value"`, want: `dyn {}`},
		{name: "null_value", textproto: `message_type: "google.protobuf.NullValue"`, want: `null: NULL_VALUE`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := &celpb.Type{}
			if err := prototext.Unmarshal([]byte(tc.textproto), in); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.textproto, err)
			}
			want := &celpb.Type{}
			if err := prototext.Unmarshal([]byte(tc.want), want); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.want, err)
			}
			native, err := typeFromProto(in)
			if err != nil {
				t.Fatalf("typeFromProto(%q) failed: %v", tc.textproto, err)
			}
			got, err := typeToProto(native)
			if err != nil {
				t.Fatalf("typeToProto(%q) failed: %v", tc.textproto, err)
			}
			if !proto.Equal(got, want) {
				t.Errorf("typeToProto(typeFromProto(%q)) = %v, want %v", tc.textproto, got, want)
			}
		})
	}
}

func TestTypeToProtoErrors(t *testing.T) {
	tests := []struct {
		name    string
		in      *types.Type
		wantErr string
	}{
		{name: "unknown_kind", in: types.UnknownType, wantErr: "unsupported type kind"},
		{name: "function_without_result", in: types.NewOpaqueType("function"), wantErr: "missing a result type"},
		{name: "nested_list_elem", in: types.NewListType(types.UnknownType), wantErr: "unsupported type kind"},
		{name: "nested_map_key", in: types.NewMapType(types.UnknownType, types.IntType), wantErr: "unsupported type kind"},
		{name: "nested_map_value", in: types.NewMapType(types.IntType, types.UnknownType), wantErr: "unsupported type kind"},
		{name: "nested_type_param", in: types.NewTypeTypeWithParam(types.UnknownType), wantErr: "unsupported type kind"},
		{name: "nested_opaque_param", in: types.NewOpaqueType("A", types.UnknownType), wantErr: "unsupported type kind"},
		{name: "nested_function_arg", in: types.NewOpaqueType("function", types.BoolType, types.UnknownType), wantErr: "unsupported type kind"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typeToProto(tc.in)
			if !errors.Is(err, types.ErrBadTypeDef) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("typeToProto(%v) got error %v, want types.ErrBadTypeDef containing %q", tc.in, err, tc.wantErr)
			}
		})
	}
}
