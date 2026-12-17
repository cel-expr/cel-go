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

package typedef_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/internal/typedef"
	"cel.dev/cel-go/internal/typedef/typedefpb"
)

// invalidTimestamp is outside the range representable by
// google.protobuf.Timestamp, so encoding it fails.
var invalidTimestamp = types.Timestamp{Time: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}

func TestTypeDefProtoRoundTrip(t *testing.T) {
	tests := []struct {
		name      string
		textproto string
		// want is the expected re-encoded textproto; defaults to textproto.
		want string
	}{
		{name: "empty_struct", textproto: `struct_type {}`},
		{name: "empty_enum", textproto: `enum_type {}`},
		{
			name: "unset_field_type",
			textproto: `struct_type {
				name: "com.example.UnsetFieldType"
				fields { name: "unset_type_field" type {} }
			}`,
			want: `struct_type {
				name: "com.example.UnsetFieldType"
				fields { name: "unset_type_field" }
			}`,
		},
		{
			name: "unset_field_default",
			textproto: `struct_type {
				name: "com.example.UnsetFieldDefault"
				fields { name: "unset_default_field" default_value {} }
			}`,
			want: `struct_type {
				name: "com.example.UnsetFieldDefault"
				fields { name: "unset_default_field" }
			}`,
		},
		{
			name: "struct_with_fields_and_aspects",
			textproto: `struct_type {
				name: "com.example.Order"
				doc: "Customer order entity."
				fields {
					name: "order_id"
					type { primitive: STRING }
					doc: "Unique order ID."
					aspects {
						key: "proto"
						value {
							properties { key: "id" value { int64_value: 1 } }
							properties { key: "json_name" value { string_value: "orderId" } }
							properties { key: "name" value { string_value: "order_id_proto" } }
						}
					}
				}
				fields {
					name: "empty_aspect_field"
					type { primitive: STRING }
					aspects { key: "proto" value {} }
				}
				aspects {
					key: "custom"
					value { properties { key: "version" value { int64_value: 2 } } }
				}
				aspects {
					key: "proto"
					value { properties { key: "name" value { string_value: "com.example.proto.Order" } } }
				}
			}`,
		},
		{
			name: "enum_with_constants_and_aspects",
			textproto: `enum_type {
				name: "com.example.OrderStatus"
				doc: "Lifecycle status of an order."
				constants {
					name: "ORDER_STATUS_ACTIVE"
					id: 1
					doc: "Active status."
					aspects {
						key: "proto"
						value { properties { key: "name" value { string_value: "STATUS_ACTIVE" } } }
					}
				}
				constants {
					name: "ORDER_STATUS_LEGACY"
					id: -1
					aspects { key: "proto" value {} }
				}
				aspects {
					key: "proto"
					value {
						properties { key: "allow_alias" value { bool_value: true } }
						properties { key: "name" value { string_value: "com.example.proto.OrderStatus" } }
					}
				}
			}`,
		},
		{
			name: "enum_constant_zero_id",
			textproto: `enum_type {
				name: "com.example.Zero"
				constants { name: "ZERO" id: 0 }
			}`,
		},
		{
			name: "enum_constant_unset_id",
			textproto: `enum_type {
				name: "com.example.Unset"
				constants { name: "UNSET" }
			}`,
			want: `enum_type {
				name: "com.example.Unset"
				constants { name: "UNSET" id: 0 }
			}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := &typedefpb.TypeDef{}
			if err := prototext.Unmarshal([]byte(tc.textproto), input); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.textproto, err)
			}
			decoded, err := typedef.TypeDefFromProto(input)
			if err != nil {
				t.Fatalf("TypeDefFromProto(%q) failed: %v", tc.textproto, err)
			}
			encoded, err := typedef.TypeDefToProto(decoded)
			if err != nil {
				t.Fatalf("TypeDefToProto(%q) failed: %v", tc.textproto, err)
			}
			wantText := tc.want
			if wantText == "" {
				wantText = tc.textproto
			}
			want := &typedefpb.TypeDef{}
			if err := prototext.Unmarshal([]byte(wantText), want); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", wantText, err)
			}
			if !proto.Equal(encoded, want) {
				t.Errorf("TypeDefToProto(TypeDefFromProto(%q)) = %v, want %v", tc.textproto, encoded, want)
			}
		})
	}
}

func TestTypeDefFromProtoDecodesValues(t *testing.T) {
	input := &typedefpb.TypeDef{}
	err := prototext.Unmarshal([]byte(`struct_type {
		name: "com.example.Order"
		doc: "Order."
		fields {
			name: "count"
			type { primitive: INT64 }
			doc: "Item count."
			default_value { int64_value: 3 }
			aspects { key: "proto" value { properties { key: "id" value { int64_value: 1 } } } }
		}
		aspects { key: "proto" value { properties { key: "name" value { string_value: "pb.Order" } } } }
	}`), input)
	if err != nil {
		t.Fatalf("prototext.Unmarshal() failed: %v", err)
	}
	td, err := typedef.TypeDefFromProto(input)
	if err != nil {
		t.Fatalf("TypeDefFromProto() failed: %v", err)
	}
	s := td.StructType()
	if s.Name() != "com.example.Order" || s.Doc() != "Order." {
		t.Errorf("struct name, doc = %q, %q, want %q, %q", s.Name(), s.Doc(), "com.example.Order", "Order.")
	}
	if a, ok := s.Aspect("proto"); !ok {
		t.Error("struct aspect \"proto\" not found")
	} else if v, _ := a.Property("name"); v != types.String("pb.Order") {
		t.Errorf("struct aspect property \"name\" = %v, want %q", v, "pb.Order")
	}
	f, ok := s.FindField("count")
	if !ok {
		t.Fatal("field \"count\" not found")
	}
	if !f.Type().IsExactType(types.IntType) || f.Doc() != "Item count." || f.DefaultValue() != types.Int(3) {
		t.Errorf("field = (%v, %q, %v), want (int, %q, 3)", f.Type(), f.Doc(), f.DefaultValue(), "Item count.")
	}
	if a, ok := f.Aspect("proto"); !ok {
		t.Error("field aspect \"proto\" not found")
	} else if v, _ := a.Property("id"); v != types.Int(1) {
		t.Errorf("field aspect property \"id\" = %v, want 1", v)
	}
}

func TestTypeDefFromProtoErrors(t *testing.T) {
	tests := []struct {
		name      string
		textproto string
		wantErr   error
		wantMsg   string
	}{
		{
			name:    "missing_kind",
			wantErr: types.ErrBadTypeDef,
			wantMsg: "cel.types.TypeDef must specify 'struct_type' or 'enum_type'",
		},
		{
			name:      "empty_field_name",
			textproto: `struct_type { name: "com.example.EmptyFieldName" fields { name: "" } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   "field name cannot be empty",
		},
		{
			name:      "duplicate_fields",
			textproto: `struct_type { name: "com.example.DupFields" fields { name: "dup" } fields { name: "dup" } }`,
			wantErr:   types.ErrAlreadyExists,
			wantMsg:   `field "dup"`,
		},
		{
			name:      "empty_enum_constant_name",
			textproto: `enum_type { name: "com.example.EmptyConstantName" constants { name: "" } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   "enum constant name cannot be empty",
		},
		{
			name:      "duplicate_enum_constants",
			textproto: `enum_type { name: "com.example.DupConstants" constants { name: "DUP_VAL" } constants { name: "DUP_VAL" } }`,
			wantErr:   types.ErrAlreadyExists,
			wantMsg:   `enum constant "DUP_VAL"`,
		},
		{
			name:      "invalid_primitive_field_type",
			textproto: `struct_type { name: "com.example.BadPrim" fields { name: "f" type { primitive: 999 } } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   "PrimitiveType",
		},
		{
			name:      "invalid_well_known_field_type",
			textproto: `struct_type { name: "com.example.BadWk" fields { name: "f" type { well_known: 999 } } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   "WellKnownType",
		},
		{
			name:      "invalid_field_default",
			textproto: `struct_type { name: "com.example.BadDefault" fields { name: "f" default_value { duration_value { nanos: -1 seconds: 1 } } } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   "invalid duration",
		},
		{
			name:      "invalid_struct_aspect",
			textproto: `struct_type { name: "com.example.BadAspect" aspects { key: "proto" value { properties { key: "d" value { timestamp_value { seconds: 253402300800 } } } } } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   `aspect "proto"`,
		},
		{
			name:      "invalid_field_aspect",
			textproto: `struct_type { name: "com.example.BadFieldAspect" fields { name: "f" aspects { key: "proto" value { properties { key: "d" value { timestamp_value { seconds: 253402300800 } } } } } } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   `aspect property "d"`,
		},
		{
			name:      "unset_field_aspect_property",
			textproto: `struct_type { name: "com.example.UnsetFieldAspectProp" fields { name: "f" aspects { key: "proto" value { properties { key: "unset" value {} } } } } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   `aspect property "unset"`,
		},
		{
			name:      "invalid_enum_aspect",
			textproto: `enum_type { name: "com.example.BadEnumAspect" aspects { key: "proto" value { properties { key: "d" value { timestamp_value { seconds: 253402300800 } } } } } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   `aspect "proto"`,
		},
		{
			name:      "invalid_enum_constant_aspect",
			textproto: `enum_type { name: "com.example.BadEnumConstAspect" constants { name: "C" aspects { key: "proto" value { properties { key: "d" value { timestamp_value { seconds: 253402300800 } } } } } } }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   `aspect property "d"`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := &typedefpb.TypeDef{}
			if err := prototext.Unmarshal([]byte(tc.textproto), input); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.textproto, err)
			}
			_, err := typedef.TypeDefFromProto(input)
			if !errors.Is(err, tc.wantErr) || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("TypeDefFromProto(%q) got error %v, want %v containing %q", tc.textproto, err, tc.wantErr, tc.wantMsg)
			}
		})
	}
}

func TestTypeDefToProtoErrors(t *testing.T) {
	invalidAspect := map[string]*types.Aspect{
		"proto": mustAspect(t, map[string]ref.Val{"d": invalidTimestamp}),
	}
	mustStruct := func(name string, opts ...types.StructOpt) *types.TypeDef {
		t.Helper()
		s, err := types.NewStruct(name, opts...)
		if err != nil {
			t.Fatalf("NewStruct(%q) failed: %v", name, err)
		}
		return s.AsTypeDef()
	}
	mustEnum := func(name string, opts ...types.EnumOpt) *types.TypeDef {
		t.Helper()
		e, err := types.NewEnum(name, opts...)
		if err != nil {
			t.Fatalf("NewEnum(%q) failed: %v", name, err)
		}
		return e.AsTypeDef()
	}
	tests := []struct {
		name    string
		typeDef *types.TypeDef
		wantMsg string
	}{
		{name: "nil", typeDef: nil, wantMsg: "nil or unspecified"},
		{name: "unspecified", typeDef: &types.TypeDef{}, wantMsg: "nil or unspecified"},
		{
			name:    "unsupported_field_type",
			typeDef: mustStruct("com.example.BadType", types.StructFields(mustField(t, "f", types.UnknownType))),
			wantMsg: "unsupported type kind",
		},
		{
			name: "invalid_field_default",
			typeDef: mustStruct("com.example.BadFieldDefault", types.StructFields(
				mustField(t, "f", types.TimestampType, types.FieldDefaultValue(invalidTimestamp)))),
			wantMsg: "default value",
		},
		{
			name:    "invalid_struct_aspect",
			typeDef: mustStruct("com.example.BadStructAspect", types.StructAspects(invalidAspect)),
			wantMsg: `aspect "proto"`,
		},
		{
			name: "invalid_field_aspect",
			typeDef: mustStruct("com.example.BadFieldAspect", types.StructFields(
				mustField(t, "f", nil, types.FieldAspects(invalidAspect)))),
			wantMsg: `field "f": aspect "proto"`,
		},
		{
			name:    "invalid_enum_aspect",
			typeDef: mustEnum("com.example.BadEnumAspect", types.EnumAspects(invalidAspect)),
			wantMsg: `aspect "proto"`,
		},
		{
			name: "invalid_enum_constant_aspect",
			typeDef: mustEnum("com.example.BadEnumConstAspect", types.EnumConstants(
				mustEnumConstant(t, "C", 0, types.EnumConstantAspects(invalidAspect)))),
			wantMsg: `constant "C": aspect "proto"`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typedef.TypeDefToProto(tc.typeDef)
			if !errors.Is(err, types.ErrBadTypeDef) || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("TypeDefToProto() got error %v, want ErrBadTypeDef containing %q", err, tc.wantMsg)
			}
		})
	}
}

func TestTypeDefSetProtoTextProtoRoundTrip(t *testing.T) {
	contents, err := os.ReadFile("testdata/cel_types.txtproto")
	if err != nil {
		t.Fatalf("os.ReadFile() failed: %v", err)
	}
	input := &typedefpb.TypeDefSet{}
	if err := prototext.Unmarshal(contents, input); err != nil {
		t.Fatalf("prototext.Unmarshal() failed: %v", err)
	}
	if len(input.GetTypes()) == 0 {
		t.Fatal("testdata/cel_types.txtproto contains no types")
	}
	set, err := typedef.TypeDefSetFromProto(input)
	if err != nil {
		t.Fatalf("TypeDefSetFromProto() failed: %v", err)
	}
	if got, want := len(set.Types()), len(input.GetTypes()); got != want {
		t.Errorf("len(TypeDefSet.Types()) = %d, want %d", got, want)
	}
	if _, found := set.FindTypeDef("com.example.store.Order"); !found {
		t.Error("FindTypeDef(\"com.example.store.Order\") not found")
	}
	roundTrip, err := typedef.TypeDefSetToProto(set)
	if err != nil {
		t.Fatalf("TypeDefSetToProto() failed: %v", err)
	}
	if !proto.Equal(roundTrip, input) {
		t.Errorf("TypeDefSetToProto(TypeDefSetFromProto()) = %v, want %v", roundTrip, input)
	}
}

func TestTypeDefSetToProtoNil(t *testing.T) {
	got, err := typedef.TypeDefSetToProto(nil)
	if err != nil {
		t.Fatalf("TypeDefSetToProto(nil) failed: %v", err)
	}
	if !proto.Equal(got, &typedefpb.TypeDefSet{}) {
		t.Errorf("TypeDefSetToProto(nil) = %v, want empty", got)
	}
}

func TestTypeDefSetProtoErrors(t *testing.T) {
	fromProtoTests := []struct {
		name      string
		textproto string
		wantErr   error
		wantMsg   string
	}{
		{
			name:      "unnamed_type",
			textproto: `types { struct_type {} }`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   "type name cannot be empty",
		},
		{
			name:      "duplicate_type",
			textproto: `types { struct_type { name: "com.example.Dup" } } types { enum_type { name: "com.example.Dup" } }`,
			wantErr:   types.ErrAlreadyExists,
			wantMsg:   `type "com.example.Dup"`,
		},
		{
			name:      "invalid_element",
			textproto: `types { struct_type { name: "com.example.Valid" } } types {}`,
			wantErr:   types.ErrBadTypeDef,
			wantMsg:   "types[1]: invalid typedef: cel.types.TypeDef must specify 'struct_type' or 'enum_type'",
		},
	}
	for _, tc := range fromProtoTests {
		t.Run(tc.name, func(t *testing.T) {
			input := &typedefpb.TypeDefSet{}
			if err := prototext.Unmarshal([]byte(tc.textproto), input); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.textproto, err)
			}
			_, err := typedef.TypeDefSetFromProto(input)
			if !errors.Is(err, tc.wantErr) || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("TypeDefSetFromProto(%q) got error %v, want %v containing %q", tc.textproto, err, tc.wantErr, tc.wantMsg)
			}
		})
	}

	valid, err := types.NewStruct("com.example.Valid")
	if err != nil {
		t.Fatalf("NewStruct() failed: %v", err)
	}
	badAspect, err := types.NewStruct("com.example.BadAspect",
		types.StructAspect("proto", mustAspect(t, map[string]ref.Val{"d": invalidTimestamp})))
	if err != nil {
		t.Fatalf("NewStruct() failed: %v", err)
	}
	set, err := types.NewTypeDefSet(valid.AsTypeDef(), badAspect.AsTypeDef())
	if err != nil {
		t.Fatalf("NewTypeDefSet() failed: %v", err)
	}
	if _, err := typedef.TypeDefSetToProto(set); !errors.Is(err, types.ErrBadTypeDef) || !strings.Contains(err.Error(), "types[1]") {
		t.Errorf("TypeDefSetToProto() got error %v, want ErrBadTypeDef for types[1]", err)
	}
}

func mustAspect(t *testing.T, props map[string]ref.Val) *types.Aspect {
	t.Helper()
	a, err := types.NewAspect(props)
	if err != nil {
		t.Fatalf("NewAspect(%v) unexpected error: %v", props, err)
	}
	return a
}

func mustField(t *testing.T, name string, ft *types.Type, opts ...types.FieldOpt) *types.Field {
	t.Helper()
	f, err := types.NewField(name, ft, opts...)
	if err != nil {
		t.Fatalf("NewField(%q) unexpected error: %v", name, err)
	}
	return f
}

func mustEnumConstant(t *testing.T, name string, id int32, opts ...types.EnumConstantOpt) *types.EnumConstant {
	t.Helper()
	c, err := types.NewEnumConstant(name, id, opts...)
	if err != nil {
		t.Fatalf("NewEnumConstant(%q, %d) unexpected error: %v", name, id, err)
	}
	return c
}
