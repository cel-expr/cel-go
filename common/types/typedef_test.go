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

package types_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

type aspectSnapshot struct {
	Properties map[string]ref.Val
}

type fieldSnapshot struct {
	Name            string
	Type            *types.Type
	Doc             string
	HasDefaultValue bool
	DefaultValue    ref.Val
	Aspects         map[string]*types.Aspect
}

type enumConstantSnapshot struct {
	Name    string
	ID      int32
	Doc     string
	Aspects map[string]*types.Aspect
}

var cmpOpts = cmp.Options{
	// Compare both *types.Type and scalar ref.Val values in a single comparer:
	//  1. *types.Type implements ref.Val, so registering separate comparers for
	//     *types.Type and ref.Val causes go-cmp to panic with ambiguous options
	//     on Field.Type. Using IsExactType preserves type parameters (unlike
	//     (*types.Type).Equal, which only checks type names).
	//  2. CEL's Equal performs cross-numeric comparisons (Int(1) == Uint(1) ==
	//     Double(1.0)), whereas schema field defaults must match the exact CEL
	//     scalar type, so a.Type() != b.Type() is rejected first.
	//  3. CEL's Double.Equal follows IEEE-754 (NaN != NaN), so NaN is handled
	//     explicitly to satisfy cmp.Comparer's reflexivity contract.
	cmp.Comparer(func(a, b ref.Val) bool {
		if a == nil || b == nil {
			return a == nil && b == nil
		}
		ta, aIsType := a.(*types.Type)
		tb, bIsType := b.(*types.Type)
		if aIsType || bIsType {
			if !aIsType || !bIsType {
				return false
			}
			if ta == nil || tb == nil {
				return ta == tb
			}
			return ta.IsExactType(tb)
		}
		if a.Type() != b.Type() {
			return false
		}
		if da, ok := a.(types.Double); ok && math.IsNaN(float64(da)) {
			db, ok := b.(types.Double)
			return ok && math.IsNaN(float64(db))
		}
		return a.Equal(b) == types.True
	}),
	cmp.Transformer("Aspect", func(a *types.Aspect) *aspectSnapshot {
		if a == nil {
			return nil
		}
		return &aspectSnapshot{
			Properties: a.Properties(),
		}
	}),
	cmp.Transformer("Field", func(f *types.Field) *fieldSnapshot {
		if f == nil {
			return nil
		}
		return &fieldSnapshot{
			Name:            f.Name(),
			Type:            f.Type(),
			Doc:             f.Doc(),
			HasDefaultValue: f.HasDefaultValue(),
			DefaultValue:    f.DefaultValue(),
			Aspects:         f.Aspects(),
		}
	}),
	cmp.Transformer("EnumConstant", func(c *types.EnumConstant) *enumConstantSnapshot {
		if c == nil {
			return nil
		}
		return &enumConstantSnapshot{
			Name:    c.Name(),
			ID:      c.ID(),
			Doc:     c.Doc(),
			Aspects: c.Aspects(),
		}
	}),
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

func TestTypeDefKindString(t *testing.T) {
	cases := []struct {
		kind types.TypeDefKind
		want string
	}{
		{kind: types.UnspecifiedTypeDefKind, want: "unspecified"},
		{kind: types.StructTypeDefKind, want: "struct"},
		{kind: types.EnumTypeDefKind, want: "enum"},
		{kind: types.TypeDefKind(99), want: "unspecified"},
	}
	for _, tc := range cases {
		if got := tc.kind.String(); got != tc.want {
			t.Errorf("TypeDefKind(%d).String() = %q, want %q", int(tc.kind), got, tc.want)
		}
	}
}

func TestZeroValueTypeDef(t *testing.T) {
	var def types.TypeDef
	if got := def.Kind(); got != types.UnspecifiedTypeDefKind {
		t.Errorf("def.Kind() = %v, want %v", got, types.UnspecifiedTypeDefKind)
	}
	if got := def.Name(); got != "" {
		t.Errorf("def.Name() = %q, want \"\"", got)
	}
	if got := def.Doc(); got != "" {
		t.Errorf("def.Doc() = %q, want \"\"", got)
	}
	if got := def.Aspects(); got != nil {
		t.Errorf("def.Aspects() = %v, want nil", got)
	}
	if got, ok := def.Aspect("json"); ok || got != nil {
		t.Errorf("def.Aspect(\"json\") = (%v, %v), want (nil, false)", got, ok)
	}
	if def.IsStruct() {
		t.Errorf("def.IsStruct() = true, want false")
	}
	if def.IsEnum() {
		t.Errorf("def.IsEnum() = true, want false")
	}
	if got := def.StructType(); got != nil {
		t.Errorf("def.StructType() = %v, want nil", got)
	}
	if got := def.EnumType(); got != nil {
		t.Errorf("def.EnumType() = %v, want nil", got)
	}
}

func TestFromStructNil(t *testing.T) {
	def := types.FromStruct(nil)
	if got := def.Kind(); got != types.StructTypeDefKind {
		t.Errorf("def.Kind() = %v, want %v", got, types.StructTypeDefKind)
	}
	if got := def.Name(); got != "" {
		t.Errorf("def.Name() = %q, want \"\"", got)
	}
	if got := def.Doc(); got != "" {
		t.Errorf("def.Doc() = %q, want \"\"", got)
	}
	if got := def.Aspects(); got != nil {
		t.Errorf("def.Aspects() = %v, want nil", got)
	}
	if got, ok := def.Aspect("json"); ok || got != nil {
		t.Errorf("def.Aspect(\"json\") = (%v, %v), want (nil, false)", got, ok)
	}
	if !def.IsStruct() {
		t.Errorf("def.IsStruct() = false, want true")
	}
	if def.IsEnum() {
		t.Errorf("def.IsEnum() = true, want false")
	}
	if got := def.EnumType(); got != nil {
		t.Errorf("def.EnumType() = %v, want nil", got)
	}
	st := def.StructType()
	if st == nil {
		t.Fatalf("def.StructType() = nil, want non-nil empty StructTypeDef")
	}
	if def.StructType() != st {
		t.Errorf("def.StructType() returned distinct pointers across calls")
	}
	if got := st.Name(); got != "" {
		t.Errorf("st.Name() = %q, want \"\"", got)
	}
	if got := st.Doc(); got != "" {
		t.Errorf("st.Doc() = %q, want \"\"", got)
	}
	if got := st.Aspects(); got != nil {
		t.Errorf("st.Aspects() = %v, want nil", got)
	}
	if got := st.Fields(); got != nil {
		t.Errorf("st.Fields() = %v, want nil", got)
	}
	if f, ok := st.FindField("id"); ok || f != nil {
		t.Errorf("st.FindField(\"id\") = (%v, %v), want (nil, false)", f, ok)
	}
	// Mutating the underlying empty struct persists across StructType() calls.
	if err := st.AddField(mustField(t, "id", types.IntType)); err != nil {
		t.Fatalf("st.AddField(id) unexpected error: %v", err)
	}
	if _, ok := def.StructType().FindField("id"); !ok {
		t.Errorf("def.StructType().FindField(\"id\") = false, want true")
	}
}

func TestFromEnumNil(t *testing.T) {
	def := types.FromEnum(nil)
	if got := def.Kind(); got != types.EnumTypeDefKind {
		t.Errorf("def.Kind() = %v, want %v", got, types.EnumTypeDefKind)
	}
	if got := def.Name(); got != "" {
		t.Errorf("def.Name() = %q, want \"\"", got)
	}
	if got := def.Doc(); got != "" {
		t.Errorf("def.Doc() = %q, want \"\"", got)
	}
	if got := def.Aspects(); got != nil {
		t.Errorf("def.Aspects() = %v, want nil", got)
	}
	if got, ok := def.Aspect("proto2"); ok || got != nil {
		t.Errorf("def.Aspect(\"proto2\") = (%v, %v), want (nil, false)", got, ok)
	}
	if def.IsStruct() {
		t.Errorf("def.IsStruct() = true, want false")
	}
	if !def.IsEnum() {
		t.Errorf("def.IsEnum() = false, want true")
	}
	if got := def.StructType(); got != nil {
		t.Errorf("def.StructType() = %v, want nil", got)
	}
	en := def.EnumType()
	if en == nil {
		t.Fatalf("def.EnumType() = nil, want non-nil empty EnumTypeDef")
	}
	if def.EnumType() != en {
		t.Errorf("def.EnumType() returned distinct pointers across calls")
	}
	if got := en.Name(); got != "" {
		t.Errorf("en.Name() = %q, want \"\"", got)
	}
	if got := en.Doc(); got != "" {
		t.Errorf("en.Doc() = %q, want \"\"", got)
	}
	if got := en.Aspects(); got != nil {
		t.Errorf("en.Aspects() = %v, want nil", got)
	}
	if got := en.Constants(); got != nil {
		t.Errorf("en.Constants() = %v, want nil", got)
	}
	if c, ok := en.FindConstant("ANY"); ok || c != nil {
		t.Errorf("en.FindConstant(\"ANY\") = (%v, %v), want (nil, false)", c, ok)
	}
}

func TestStructTypeDefConstructionAndLookup(t *testing.T) {
	personJSONAspect := mustAspect(t, map[string]ref.Val{
		"custom_name": types.String("Person"),
	})
	person, err := types.NewStruct(
		"com.example.Person",
		types.StructDoc("User account profile entity."),
		types.StructAspects(map[string]*types.Aspect{
			"json": personJSONAspect,
		}),
	)
	if err != nil {
		t.Fatalf("NewStruct() unexpected error: %v", err)
	}

	idField := mustField(t, "id", types.IntType, types.FieldDoc("Unique user identifier."))
	displayNameField := mustField(
		t,
		"display_name",
		types.StringType,
		types.FieldDoc("Display name."),
		types.FieldDefaultValue(types.String("Anonymous")),
		types.FieldAspects(map[string]*types.Aspect{
			"json": mustAspect(t, map[string]ref.Val{
				"json_name": types.String("displayName"),
			}),
		}),
		types.FieldAspect("proto3", mustAspect(t, map[string]ref.Val{
			"json_name":    types.String("display_name"),
			"field_number": types.Int(2),
		})),
	)
	avatarField := mustField(
		t,
		"avatar",
		types.BytesType,
		types.FieldDefaultValue(types.Bytes([]byte{0x01, 0x02})),
	)
	tagsField := mustField(t, "tags", types.NewListType(types.StringType))
	untypedField := mustField(t, "untyped", nil)
	if untypedField.Type() == nil || untypedField.Type().Kind() != types.UnspecifiedKind {
		t.Errorf("untypedField.Type() = %v, want non-nil UnspecifiedKind", untypedField.Type())
	}
	var zeroField types.Field
	if zeroField.Type() == nil || zeroField.Type().Kind() != types.UnspecifiedKind {
		t.Errorf("zeroField.Type() = %v, want non-nil UnspecifiedKind", zeroField.Type())
	}

	for _, f := range []*types.Field{idField, displayNameField, avatarField, tagsField, untypedField} {
		if err := person.AddField(f); err != nil {
			t.Fatalf("person.AddField(%q) unexpected error: %v", f.Name(), err)
		}
	}

	wantFields := []*types.Field{idField, displayNameField, avatarField, tagsField, untypedField}
	if diff := cmp.Diff(wantFields, person.Fields(), cmpOpts); diff != "" {
		t.Errorf("person.Fields() mismatch (-want +got):\n%s", diff)
	}

	wantAspects := map[string]*types.Aspect{
		"json": personJSONAspect,
	}
	if diff := cmp.Diff(wantAspects, person.Aspects(), cmpOpts); diff != "" {
		t.Errorf("person.Aspects() mismatch (-want +got):\n%s", diff)
	}

	gotNameField, ok := person.FindField("display_name")
	if !ok {
		t.Fatalf("person.FindField(\"display_name\") = false, want true")
	}
	if diff := cmp.Diff(displayNameField, gotNameField, cmpOpts); diff != "" {
		t.Errorf("FindField(\"display_name\") mismatch (-want +got):\n%s", diff)
	}
	proto3Aspect, ok := gotNameField.Aspect("proto3")
	if !ok {
		t.Fatalf("gotNameField.Aspect(\"proto3\") = false, want true")
	}
	if gotNum, ok := proto3Aspect.Property("field_number"); !ok || gotNum != types.Int(2) {
		t.Errorf("proto3Aspect.Property(\"field_number\") = (%v, %v), want (2, true)", gotNum, ok)
	}

	if f, ok := person.FindField("nonexistent"); ok || f != nil {
		t.Errorf("person.FindField(\"nonexistent\") = (%v, %v), want (nil, false)", f, ok)
	}

	typeDef := person.AsTypeDef()
	if got := typeDef.Kind(); got != types.StructTypeDefKind {
		t.Errorf("typeDef.Kind() = %v, want %v", got, types.StructTypeDefKind)
	}
	if !typeDef.IsStruct() {
		t.Errorf("typeDef.IsStruct() = false, want true")
	}
	if typeDef.IsEnum() {
		t.Errorf("typeDef.IsEnum() = true, want false")
	}
	if got := typeDef.EnumType(); got != nil {
		t.Errorf("typeDef.EnumType() = %v, want nil", got)
	}
	if got := typeDef.Name(); got != "com.example.Person" {
		t.Errorf("typeDef.Name() = %q, want \"com.example.Person\"", got)
	}
	if got := typeDef.Doc(); got != "User account profile entity." {
		t.Errorf("typeDef.Doc() = %q, want \"User account profile entity.\"", got)
	}
	if diff := cmp.Diff(wantAspects, typeDef.Aspects(), cmpOpts); diff != "" {
		t.Errorf("typeDef.Aspects() mismatch (-want +got):\n%s", diff)
	}
	if gotAspect, ok := typeDef.Aspect("json"); !ok || diffAspect(personJSONAspect, gotAspect) != "" {
		t.Errorf("typeDef.Aspect(\"json\") = (%v, %v), want (%v, true)", gotAspect, ok, personJSONAspect)
	}
	if gotAspect, ok := typeDef.Aspect("missing"); ok || gotAspect != nil {
		t.Errorf("typeDef.Aspect(\"missing\") = (%v, %v), want (nil, false)", gotAspect, ok)
	}
	if got := typeDef.StructType().Name(); got != "com.example.Person" {
		t.Errorf("typeDef.StructType().Name() = %q, want \"com.example.Person\"", got)
	}
	if got := typeDef.StructType().Doc(); got != "User account profile entity." {
		t.Errorf("typeDef.StructType().Doc() = %q, want \"User account profile entity.\"", got)
	}
	if diff := cmp.Diff(wantFields, typeDef.StructType().Fields(), cmpOpts); diff != "" {
		t.Errorf("typeDef.StructType().Fields() mismatch (-want +got):\n%s", diff)
	}
}

func TestEnumTypeDefConstructionAndLookup(t *testing.T) {
	unspecifiedConst := mustEnumConstant(
		t,
		"ORDER_STATUS_UNSPECIFIED",
		0,
		types.EnumConstantDoc("Default unspecified state."),
	)
	shippedConst := mustEnumConstant(
		t,
		"SHIPPED",
		2,
		types.EnumConstantDoc("Order has been dispatched."),
		types.EnumConstantAspects(map[string]*types.Aspect{
			"json": mustAspect(t, map[string]ref.Val{
				"custom_name": types.String("shipped"),
			}),
		}),
	)
	// Aliasing numeric IDs is allowed when constant names are unique.
	dispatchedConst := mustEnumConstant(
		t,
		"DISPATCHED",
		2,
		types.EnumConstantAspect("proto3", mustAspect(t, map[string]ref.Val{
			"alias": types.Bool(true),
		})),
	)

	proto2Aspect := mustAspect(t, map[string]ref.Val{
		"allow_alias": types.Bool(true),
	})
	statusEnum, err := types.NewEnum(
		"com.example.OrderStatus",
		types.EnumDoc("Lifecycle state of a customer order."),
		types.EnumAspects(map[string]*types.Aspect{
			"proto2": proto2Aspect,
		}),
		types.EnumConstants(unspecifiedConst, shippedConst, dispatchedConst),
	)
	if err != nil {
		t.Fatalf("NewEnum() unexpected error: %v", err)
	}

	wantConstants := []*types.EnumConstant{unspecifiedConst, shippedConst, dispatchedConst}
	if diff := cmp.Diff(wantConstants, statusEnum.Constants(), cmpOpts); diff != "" {
		t.Errorf("statusEnum.Constants() mismatch (-want +got):\n%s", diff)
	}

	wantAspects := map[string]*types.Aspect{
		"proto2": proto2Aspect,
	}
	if diff := cmp.Diff(wantAspects, statusEnum.Aspects(), cmpOpts); diff != "" {
		t.Errorf("statusEnum.Aspects() mismatch (-want +got):\n%s", diff)
	}

	gotShipped, ok := statusEnum.FindConstant("SHIPPED")
	if !ok {
		t.Fatalf("statusEnum.FindConstant(\"SHIPPED\") = false, want true")
	}
	if diff := cmp.Diff(shippedConst, gotShipped, cmpOpts); diff != "" {
		t.Errorf("FindConstant(\"SHIPPED\") mismatch (-want +got):\n%s", diff)
	}

	if c, ok := statusEnum.FindConstant("UNKNOWN"); ok || c != nil {
		t.Errorf("statusEnum.FindConstant(\"UNKNOWN\") = (%v, %v), want (nil, false)", c, ok)
	}

	var emptyEnum types.EnumTypeDef
	if c, ok := emptyEnum.FindConstant("ORDER_STATUS_UNSPECIFIED"); ok || c != nil {
		t.Errorf("emptyEnum.FindConstant() = (%v, %v), want (nil, false)", c, ok)
	}

	typeDef := statusEnum.AsTypeDef()
	if got := typeDef.Kind(); got != types.EnumTypeDefKind {
		t.Errorf("typeDef.Kind() = %v, want %v", got, types.EnumTypeDefKind)
	}
	if typeDef.IsStruct() {
		t.Errorf("typeDef.IsStruct() = true, want false")
	}
	if !typeDef.IsEnum() {
		t.Errorf("typeDef.IsEnum() = false, want true")
	}
	if got := typeDef.StructType(); got != nil {
		t.Errorf("typeDef.StructType() = %v, want nil", got)
	}
	if got := typeDef.Name(); got != "com.example.OrderStatus" {
		t.Errorf("typeDef.Name() = %q, want \"com.example.OrderStatus\"", got)
	}
	if got := typeDef.Doc(); got != "Lifecycle state of a customer order." {
		t.Errorf("typeDef.Doc() = %q, want \"Lifecycle state of a customer order.\"", got)
	}
	if diff := cmp.Diff(wantAspects, typeDef.Aspects(), cmpOpts); diff != "" {
		t.Errorf("typeDef.Aspects() mismatch (-want +got):\n%s", diff)
	}
	if gotAspect, ok := typeDef.Aspect("proto2"); !ok || diffAspect(proto2Aspect, gotAspect) != "" {
		t.Errorf("typeDef.Aspect(\"proto2\") = (%v, %v), want (%v, true)", gotAspect, ok, proto2Aspect)
	}
	if gotAspect, ok := typeDef.Aspect("missing"); ok || gotAspect != nil {
		t.Errorf("typeDef.Aspect(\"missing\") = (%v, %v), want (nil, false)", gotAspect, ok)
	}
	if got := typeDef.EnumType().Name(); got != "com.example.OrderStatus" {
		t.Errorf("typeDef.EnumType().Name() = %q, want \"com.example.OrderStatus\"", got)
	}
	if got := typeDef.EnumType().Doc(); got != "Lifecycle state of a customer order." {
		t.Errorf("typeDef.EnumType().Doc() = %q, want \"Lifecycle state of a customer order.\"", got)
	}
	if diff := cmp.Diff(wantConstants, typeDef.EnumType().Constants(), cmpOpts); diff != "" {
		t.Errorf("typeDef.EnumType().Constants() mismatch (-want +got):\n%s", diff)
	}
}

func TestStructTypeDefPreservesInsertionOrder(t *testing.T) {
	def, err := types.NewStruct("com.example.TestStruct")
	if err != nil {
		t.Fatalf("NewStruct() unexpected error: %v", err)
	}

	inputFields := []*types.Field{
		mustField(t, "zeta", types.IntType),
		mustField(t, "alpha", types.StringType),
		mustField(t, "mu", types.BoolType),
		mustField(t, "beta", types.DoubleType),
		mustField(t, "omega", types.BytesType),
	}
	for _, f := range inputFields {
		if err := def.AddField(f); err != nil {
			t.Fatalf("def.AddField(%q) unexpected error: %v", f.Name(), err)
		}
	}

	fields := def.Fields()
	if len(fields) != len(inputFields) {
		t.Fatalf("len(def.Fields()) = %d, want %d", len(fields), len(inputFields))
	}
	for i, want := range inputFields {
		if fields[i] != want {
			t.Errorf("def.Fields()[%d] = %v, want %v", i, fields[i], want)
		}
		got, ok := def.FindField(want.Name())
		if !ok || got != want {
			t.Errorf("def.FindField(%q) = (%v, %v), want (%v, true)", want.Name(), got, ok, want)
		}
	}
	if got, ok := def.FindField("missing"); ok || got != nil {
		t.Errorf("def.FindField(\"missing\") = (%v, %v), want (nil, false)", got, ok)
	}
}

func TestEnumTypeDefPreservesInsertionOrder(t *testing.T) {
	def, err := types.NewEnum("com.example.TestEnum")
	if err != nil {
		t.Fatalf("NewEnum() unexpected error: %v", err)
	}

	inputConstants := []*types.EnumConstant{
		mustEnumConstant(t, "ZETA", 10),
		mustEnumConstant(t, "ALPHA", 0),
		mustEnumConstant(t, "MU", 5),
		mustEnumConstant(t, "BETA", 5),
		mustEnumConstant(t, "OMEGA", -1),
	}
	for _, c := range inputConstants {
		if err := def.AddConstant(c); err != nil {
			t.Fatalf("def.AddConstant(%q) unexpected error: %v", c.Name(), err)
		}
	}

	constants := def.Constants()
	if len(constants) != len(inputConstants) {
		t.Fatalf("len(def.Constants()) = %d, want %d", len(constants), len(inputConstants))
	}
	for i, want := range inputConstants {
		if constants[i] != want {
			t.Errorf("def.Constants()[%d] = %v, want %v", i, constants[i], want)
		}
		got, ok := def.FindConstant(want.Name())
		if !ok || got != want {
			t.Errorf("def.FindConstant(%q) = (%v, %v), want (%v, true)", want.Name(), got, ok, want)
		}
	}
	if got, ok := def.FindConstant("MISSING"); ok || got != nil {
		t.Errorf("def.FindConstant(\"MISSING\") = (%v, %v), want (nil, false)", got, ok)
	}
}

func TestTypeDefSetConstructionLookupAndErrors(t *testing.T) {
	var zeroSet types.TypeDefSet
	if got := zeroSet.Types(); got != nil {
		t.Errorf("zeroSet.Types() = %v, want nil", got)
	}
	if got, ok := zeroSet.FindTypeDef("com.example.Person"); ok || got != nil {
		t.Errorf("zeroSet.FindTypeDef(\"com.example.Person\") = (%v, %v), want (nil, false)", got, ok)
	}

	set, err := types.NewTypeDefSet()
	if err != nil {
		t.Fatalf("NewTypeDefSet() unexpected error: %v", err)
	}
	if got := set.Types(); got != nil {
		t.Errorf("set.Types() = %v, want nil", got)
	}
	if got, ok := set.FindTypeDef("com.example.Person"); ok || got != nil {
		t.Errorf("set.FindTypeDef(\"com.example.Person\") = (%v, %v), want (nil, false)", got, ok)
	}

	person, err := types.NewStruct("com.example.Person")
	if err != nil {
		t.Fatalf("NewStruct() unexpected error: %v", err)
	}
	status, err := types.NewEnum("com.example.Status")
	if err != nil {
		t.Fatalf("NewEnum() unexpected error: %v", err)
	}
	personDef := person.AsTypeDef()
	statusDef := status.AsTypeDef()

	if err := set.AddTypeDef(personDef); err != nil {
		t.Fatalf("set.AddTypeDef(person) unexpected error: %v", err)
	}
	if err := set.AddTypeDef(statusDef); err != nil {
		t.Fatalf("set.AddTypeDef(status) unexpected error: %v", err)
	}

	gotTypes := set.Types()
	if len(gotTypes) != 2 || gotTypes[0] != personDef || gotTypes[1] != statusDef {
		t.Fatalf("set.Types() = %v, want [personDef, statusDef]", gotTypes)
	}
	// Mutating returned Types() slice must not affect the TypeDefSet.
	gotTypes[0] = nil
	if found, ok := set.FindTypeDef("com.example.Person"); !ok || found != personDef {
		t.Errorf("set.FindTypeDef(\"com.example.Person\") = (%v, %v), want (personDef, true)", found, ok)
	}
	if found, ok := set.FindTypeDef("com.example.Status"); !ok || found != statusDef {
		t.Errorf("set.FindTypeDef(\"com.example.Status\") = (%v, %v), want (statusDef, true)", found, ok)
	}
	if found, ok := set.FindTypeDef("com.example.Missing"); ok || found != nil {
		t.Errorf("set.FindTypeDef(\"com.example.Missing\") = (%v, %v), want (nil, false)", found, ok)
	}

	// Zero-value TypeDefSet also supports AddTypeDef without NewTypeDefSet.
	if err := zeroSet.AddTypeDef(personDef); err != nil {
		t.Fatalf("zeroSet.AddTypeDef(personDef) unexpected error: %v", err)
	}
	if found, ok := zeroSet.FindTypeDef("com.example.Person"); !ok || found != personDef {
		t.Errorf("zeroSet.FindTypeDef(\"com.example.Person\") = (%v, %v), want (personDef, true)", found, ok)
	}

	// NewTypeDefSet with initial elements preserves order and validates.
	populated, err := types.NewTypeDefSet(personDef, statusDef)
	if err != nil {
		t.Fatalf("NewTypeDefSet(personDef, statusDef) unexpected error: %v", err)
	}
	if len(populated.Types()) != 2 {
		t.Errorf("len(populated.Types()) = %d, want 2", len(populated.Types()))
	}

	dupPersonEnum, err := types.NewEnum("com.example.Person")
	if err != nil {
		t.Fatalf("NewEnum(dup) unexpected error: %v", err)
	}
	unnamedStruct, err := types.NewStruct("")
	if err != nil {
		t.Fatalf("NewStruct(\"\") unexpected error: %v", err)
	}
	unnamedEnum, err := types.NewEnum("")
	if err != nil {
		t.Fatalf("NewEnum(\"\") unexpected error: %v", err)
	}

	errorCases := []struct {
		name    string
		target  *types.TypeDefSet
		td      *types.TypeDef
		wantErr error
	}{
		{
			name:    "nil_set_receiver",
			target:  nil,
			td:      personDef,
			wantErr: types.ErrBadTypeDef,
		},
		{
			name:    "nil_typedef",
			target:  set,
			td:      nil,
			wantErr: types.ErrBadTypeDef,
		},
		{
			name:    "unspecified_typedef",
			target:  set,
			td:      &types.TypeDef{},
			wantErr: types.ErrBadTypeDef,
		},
		{
			name:    "empty_struct_name",
			target:  set,
			td:      unnamedStruct.AsTypeDef(),
			wantErr: types.ErrBadTypeDef,
		},
		{
			name:    "empty_enum_name",
			target:  set,
			td:      unnamedEnum.AsTypeDef(),
			wantErr: types.ErrBadTypeDef,
		},
		{
			name:    "duplicate_name_same_kind",
			target:  set,
			td:      personDef,
			wantErr: types.ErrAlreadyExists,
		},
		{
			name:    "duplicate_name_across_struct_and_enum",
			target:  set,
			td:      dupPersonEnum.AsTypeDef(),
			wantErr: types.ErrAlreadyExists,
		},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.target.AddTypeDef(tc.td); !errors.Is(err, tc.wantErr) {
				t.Errorf("AddTypeDef(%v) error = %v, want %v", tc.td, err, tc.wantErr)
			}
		})
	}

	if _, err := types.NewTypeDefSet(personDef, dupPersonEnum.AsTypeDef()); !errors.Is(err, types.ErrAlreadyExists) {
		t.Errorf("NewTypeDefSet(duplicate) error = %v, want ErrAlreadyExists", err)
	}
	if _, err := types.NewTypeDefSet(nil); !errors.Is(err, types.ErrBadTypeDef) {
		t.Errorf("NewTypeDefSet(nil) error = %v, want ErrBadTypeDef", err)
	}
}

func TestDefaultAndNilAspect(t *testing.T) {
	var zeroAspect types.Aspect
	if got := zeroAspect.Properties(); got != nil {
		t.Errorf("zeroAspect.Properties() = %v, want nil", got)
	}
	if got, ok := zeroAspect.Property("missing"); ok || got != nil {
		t.Errorf("zeroAspect.Property(\"missing\") = (%v, %v), want (nil, false)", got, ok)
	}

	emptyFromNil := mustAspect(t, nil)
	if got := emptyFromNil.Properties(); got != nil {
		t.Errorf("emptyFromNil.Properties() = %v, want nil", got)
	}
	if got, ok := emptyFromNil.Property("missing"); ok || got != nil {
		t.Errorf("emptyFromNil.Property(\"missing\") = (%v, %v), want (nil, false)", got, ok)
	}

	emptyFromMap := mustAspect(t, map[string]ref.Val{})
	if got := emptyFromMap.Properties(); got != nil {
		t.Errorf("emptyFromMap.Properties() = %v, want nil", got)
	}

	var nilAspect *types.Aspect
	if got := nilAspect.Properties(); got != nil {
		t.Errorf("nilAspect.Properties() = %v, want nil", got)
	}
	if got, ok := nilAspect.Property("missing"); ok || got != nil {
		t.Errorf("nilAspect.Property(\"missing\") = (%v, %v), want (nil, false)", got, ok)
	}
}

func TestAspectConstructionPropertyAndDefensiveCopies(t *testing.T) {
	rawBytes := []byte{0xde, 0xad}
	inProps := map[string]ref.Val{
		"null":        types.NullValue,
		"bool":        types.Bool(true),
		"int":         types.Int(2),
		"uint":        types.Uint(7),
		"double":      types.Double(1.5),
		"double_nan":  types.Double(math.NaN()),
		"bytes":       types.Bytes(rawBytes),
		"bytes_nil":   types.Bytes(nil),
		"bytes_empty": types.Bytes{},
		"string":      types.String("displayName"),
		"duration":    types.Duration{Duration: 5 * time.Second},
		"timestamp":   types.Timestamp{Time: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)},
	}
	aspect := mustAspect(t, inProps)

	// Mutating caller's input map or byte slice must not mutate Aspect.
	inProps["injected"] = types.Bool(false)
	rawBytes[0] = 0x00

	gotStr, ok := aspect.Property("string")
	if !ok || gotStr != types.String("displayName") {
		t.Errorf("aspect.Property(\"string\") = (%v, %v), want (\"displayName\", true)", gotStr, ok)
	}
	if got, ok := aspect.Property("nonexistent"); ok || got != nil {
		t.Errorf("aspect.Property(\"nonexistent\") = (%v, %v), want (nil, false)", got, ok)
	}

	// Mutating returned bytes from Property or Properties() must not mutate Aspect.
	gotBytesVal, ok := aspect.Property("bytes")
	if !ok {
		t.Fatalf("aspect.Property(\"bytes\") = false, want true")
	}
	gotBytes := gotBytesVal.(types.Bytes)
	gotBytes[1] = 0xff

	outProps := aspect.Properties()
	outProps["mutated"] = types.Int(99)
	outProps["bytes"].(types.Bytes)[0] = 0x99

	wantProps := map[string]ref.Val{
		"null":        types.NullValue,
		"bool":        types.Bool(true),
		"int":         types.Int(2),
		"uint":        types.Uint(7),
		"double":      types.Double(1.5),
		"double_nan":  types.Double(math.NaN()),
		"bytes":       types.Bytes([]byte{0xde, 0xad}),
		"bytes_nil":   types.Bytes(nil),
		"bytes_empty": types.Bytes{},
		"string":      types.String("displayName"),
		"duration":    types.Duration{Duration: 5 * time.Second},
		"timestamp":   types.Timestamp{Time: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)},
	}
	if diff := cmp.Diff(wantProps, aspect.Properties(), cmpOpts); diff != "" {
		t.Errorf("aspect.Properties() mismatch (-want +got):\n%s", diff)
	}

	var typedNilErr *types.Err
	var typedNilDuration *types.Duration
	var typedNilTimestamp *types.Timestamp
	invalidProps := []struct {
		name string
		val  ref.Val
	}{
		{name: "nil", val: nil},
		{name: "list", val: types.DefaultTypeAdapter.NativeToValue([]string{"a"})},
		{name: "map", val: types.DefaultTypeAdapter.NativeToValue(map[string]int{"a": 1})},
		{name: "type_val", val: types.IntType},
		{name: "err_val", val: types.NewErr("boom")},
		{name: "unknown_val", val: types.NewUnknown(1, nil)},
		{name: "optional_none", val: types.OptionalNone},
		{name: "typed_nil_err", val: typedNilErr},
		{name: "typed_nil_duration_ptr", val: typedNilDuration},
		{name: "typed_nil_timestamp_ptr", val: typedNilTimestamp},
	}
	for _, tc := range invalidProps {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			_, err := types.NewAspect(map[string]ref.Val{"bad": tc.val})
			if !errors.Is(err, types.ErrBadTypeDef) {
				t.Errorf("NewAspect(%s) error = %v, want ErrBadTypeDef", tc.name, err)
			}
		})
	}
}

func TestFieldDefaultValues(t *testing.T) {
	validCases := []struct {
		name    string
		val     ref.Val
		wantHas bool
	}{
		{name: "unset_nil", val: nil, wantHas: false},
		{name: "null", val: types.NullValue, wantHas: true},
		{name: "bool", val: types.Bool(true), wantHas: true},
		{name: "int", val: types.Int(-42), wantHas: true},
		{name: "uint", val: types.Uint(100), wantHas: true},
		{name: "double", val: types.Double(3.25), wantHas: true},
		{name: "double_nan", val: types.Double(math.NaN()), wantHas: true},
		{name: "bytes", val: types.Bytes([]byte{0xff, 0x00, 0x01}), wantHas: true},
		{name: "bytes_nil", val: types.Bytes(nil), wantHas: true},
		{name: "bytes_empty", val: types.Bytes{}, wantHas: true},
		{name: "string", val: types.String("hello"), wantHas: true},
		{name: "duration", val: types.Duration{Duration: 90 * time.Second}, wantHas: true},
		{name: "timestamp", val: types.Timestamp{Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}, wantHas: true},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := types.NewField("f", types.DynType, types.FieldDefaultValue(tc.val))
			if err != nil {
				t.Fatalf("NewField() unexpected error: %v", err)
			}
			if got := f.HasDefaultValue(); got != tc.wantHas {
				t.Errorf("f.HasDefaultValue() = %v, want %v", got, tc.wantHas)
			}
			if diff := cmp.Diff(tc.val, f.DefaultValue(), cmpOpts); diff != "" {
				t.Errorf("f.DefaultValue() mismatch (-want +got):\n%s", diff)
			}
		})
	}

	var typedNilErr *types.Err
	var typedNilDuration *types.Duration
	var typedNilTimestamp *types.Timestamp
	invalidCases := []struct {
		name string
		val  ref.Val
	}{
		{name: "list", val: types.DefaultTypeAdapter.NativeToValue([]string{"a"})},
		{name: "map", val: types.DefaultTypeAdapter.NativeToValue(map[string]int{"a": 1})},
		{name: "type_val", val: types.IntType},
		{name: "err_val", val: types.NewErr("boom")},
		{name: "unknown_val", val: types.NewUnknown(1, nil)},
		{name: "optional_none", val: types.OptionalNone},
		{name: "typed_nil_err", val: typedNilErr},
		{name: "typed_nil_duration_ptr", val: typedNilDuration},
		{name: "typed_nil_timestamp_ptr", val: typedNilTimestamp},
	}

	for _, tc := range invalidCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			_, err := types.NewField("f", types.DynType, types.FieldDefaultValue(tc.val))
			if !errors.Is(err, types.ErrBadTypeDef) {
				t.Errorf("NewField(FieldDefaultValue(%T)) error = %v, want ErrBadTypeDef", tc.val, err)
			}
		})
	}
}

func TestNewFieldEmptyName(t *testing.T) {
	if _, err := types.NewField("", types.StringType); !errors.Is(err, types.ErrBadTypeDef) {
		t.Errorf("NewField(\"\") error = %v, want ErrBadTypeDef", err)
	}
}

func TestAddFieldValidationErrors(t *testing.T) {
	dupStruct, err := types.NewStruct(
		"com.example.Dup",
		types.StructFields(mustField(t, "id", types.IntType)),
	)
	if err != nil {
		t.Fatalf("NewStruct() unexpected error: %v", err)
	}

	addFieldCases := []struct {
		name    string
		target  *types.StructTypeDef
		field   *types.Field
		wantErr error
	}{
		{
			name:    "nil_struct_receiver",
			target:  nil,
			field:   mustField(t, "id", types.IntType),
			wantErr: types.ErrBadTypeDef,
		},
		{
			name:    "nil_field",
			target:  &types.StructTypeDef{},
			field:   nil,
			wantErr: types.ErrBadTypeDef,
		},
		{
			name:    "zero_value_field_empty_name",
			target:  &types.StructTypeDef{},
			field:   &types.Field{},
			wantErr: types.ErrBadTypeDef,
		},
		{
			name:    "duplicate_field_name",
			target:  dupStruct,
			field:   mustField(t, "id", types.StringType),
			wantErr: types.ErrAlreadyExists,
		},
	}

	for _, tc := range addFieldCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.target.AddField(tc.field); !errors.Is(err, tc.wantErr) {
				t.Errorf("AddField(%v) error = %v, want %v", tc.field, err, tc.wantErr)
			}
		})
	}
}

func TestNewStructDuplicateFields(t *testing.T) {
	_, err := types.NewStruct(
		"com.example.Bad",
		types.StructFields(
			mustField(t, "dup", types.IntType),
			mustField(t, "dup", types.StringType),
		),
	)
	if !errors.Is(err, types.ErrAlreadyExists) {
		t.Errorf("NewStruct(duplicate fields) error = %v, want ErrAlreadyExists", err)
	}
}

func TestNewEnumConstantEmptyName(t *testing.T) {
	if _, err := types.NewEnumConstant("", 0); !errors.Is(err, types.ErrBadTypeDef) {
		t.Errorf("NewEnumConstant(\"\") error = %v, want ErrBadTypeDef", err)
	}
}

func TestNewEnumConstantOptionError(t *testing.T) {
	badOpt := func(*types.EnumConstant) error {
		return types.ErrBadTypeDef
	}
	if _, err := types.NewEnumConstant("OK", 0, badOpt); !errors.Is(err, types.ErrBadTypeDef) {
		t.Errorf("NewEnumConstant(badOpt) error = %v, want ErrBadTypeDef", err)
	}
}

func TestAddConstantValidationErrors(t *testing.T) {
	dupEnum, err := types.NewEnum(
		"com.example.DupEnum",
		types.EnumConstants(mustEnumConstant(t, "A", 0)),
	)
	if err != nil {
		t.Fatalf("NewEnum() unexpected error: %v", err)
	}

	addConstCases := []struct {
		name     string
		target   *types.EnumTypeDef
		constant *types.EnumConstant
		wantErr  error
	}{
		{
			name:     "nil_enum_receiver",
			target:   nil,
			constant: mustEnumConstant(t, "A", 0),
			wantErr:  types.ErrBadTypeDef,
		},
		{
			name:     "nil_constant",
			target:   &types.EnumTypeDef{},
			constant: nil,
			wantErr:  types.ErrBadTypeDef,
		},
		{
			name:     "zero_value_constant_empty_name",
			target:   &types.EnumTypeDef{},
			constant: &types.EnumConstant{},
			wantErr:  types.ErrBadTypeDef,
		},
		{
			name:     "duplicate_constant_name",
			target:   dupEnum,
			constant: mustEnumConstant(t, "A", 1),
			wantErr:  types.ErrAlreadyExists,
		},
	}

	for _, tc := range addConstCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.target.AddConstant(tc.constant); !errors.Is(err, tc.wantErr) {
				t.Errorf("AddConstant(%v) error = %v, want %v", tc.constant, err, tc.wantErr)
			}
		})
	}
}

func TestNewEnumDuplicateConstants(t *testing.T) {
	_, err := types.NewEnum(
		"com.example.BadEnum",
		types.EnumConstants(
			mustEnumConstant(t, "DUP", 0),
			mustEnumConstant(t, "DUP", 1),
		),
	)
	if !errors.Is(err, types.ErrAlreadyExists) {
		t.Errorf("NewEnum(duplicate constants) error = %v, want ErrAlreadyExists", err)
	}
}

func TestStructAspectsAndDefensiveCopies(t *testing.T) {
	v1Aspect := mustAspect(t, map[string]ref.Val{"v": types.String("v1")})
	oldAspect := mustAspect(t, map[string]ref.Val{"v": types.String("old")})
	newAspect := mustAspect(t, map[string]ref.Val{"v": types.String("new")})

	in := map[string]*types.Aspect{"k1": v1Aspect, "override": oldAspect, "nil_in_map": nil}
	s, err := types.NewStruct(
		"com.example.Safe",
		nil,
		types.StructAspects(nil),
		types.StructAspects(in),
		types.StructAspect("override", newAspect),
		types.StructAspect("nil_single", nil),
		types.StructFields(mustField(t, "f1", types.BoolType)),
	)
	if err != nil {
		t.Fatalf("NewStruct() unexpected error: %v", err)
	}
	in["injected"] = v1Aspect
	out := s.Aspects()
	out["mutated"] = v1Aspect
	want := map[string]*types.Aspect{
		"k1":         v1Aspect,
		"override":   newAspect,
		"nil_in_map": mustAspect(t, nil),
		"nil_single": mustAspect(t, nil),
	}
	if diff := cmp.Diff(want, s.Aspects(), cmpOpts); diff != "" {
		t.Errorf("s.Aspects() mismatch (-want +got):\n%s", diff)
	}
	if got, ok := s.Aspect("override"); !ok || diffAspect(newAspect, got) != "" {
		t.Errorf("s.Aspect(\"override\") = (%v, %v), want (%v, true)", got, ok, newAspect)
	}
	if got, ok := s.Aspect("nil_single"); !ok || got == nil {
		t.Errorf("s.Aspect(\"nil_single\") = (%v, %v), want (non-nil empty Aspect, true)", got, ok)
	}
	if got, ok := s.Aspect("missing"); ok || got != nil {
		t.Errorf("s.Aspect(\"missing\") = (%v, %v), want (nil, false)", got, ok)
	}

	fields := s.Fields()
	fields[0] = nil
	if f, ok := s.FindField("f1"); !ok || f == nil {
		t.Errorf("mutating returned Fields() slice affected StructTypeDef")
	}
}

func TestFieldAspectsAndBytesDefaultCopy(t *testing.T) {
	v1Aspect := mustAspect(t, map[string]ref.Val{"v": types.String("v1")})
	oldAspect := mustAspect(t, map[string]ref.Val{"v": types.String("old")})
	newAspect := mustAspect(t, map[string]ref.Val{"v": types.String("new")})

	in := map[string]*types.Aspect{"k1": v1Aspect, "override": oldAspect, "nil_in_map": nil}
	rawBytes := []byte{0x0a, 0x0b}
	f := mustField(
		t,
		"payload",
		types.BytesType,
		nil,
		types.FieldAspects(nil),
		types.FieldAspects(in),
		types.FieldAspect("override", newAspect),
		types.FieldAspect("nil_single", nil),
		types.FieldDefaultValue(types.Bytes(rawBytes)),
	)
	in["injected"] = v1Aspect
	rawBytes[0] = 0xff

	out := f.Aspects()
	out["mutated"] = v1Aspect
	want := map[string]*types.Aspect{
		"k1":         v1Aspect,
		"override":   newAspect,
		"nil_in_map": mustAspect(t, nil),
		"nil_single": mustAspect(t, nil),
	}
	if diff := cmp.Diff(want, f.Aspects(), cmpOpts); diff != "" {
		t.Errorf("f.Aspects() mismatch (-want +got):\n%s", diff)
	}
	if got, ok := f.Aspect("override"); !ok || diffAspect(newAspect, got) != "" {
		t.Errorf("f.Aspect(\"override\") = (%v, %v), want (%v, true)", got, ok, newAspect)
	}
	if got, ok := f.Aspect("nil_single"); !ok || got == nil {
		t.Errorf("f.Aspect(\"nil_single\") = (%v, %v), want (non-nil empty Aspect, true)", got, ok)
	}
	if got, ok := f.Aspect("missing"); ok || got != nil {
		t.Errorf("f.Aspect(\"missing\") = (%v, %v), want (nil, false)", got, ok)
	}

	gotBytes := f.DefaultValue().(types.Bytes)
	gotBytes[1] = 0xee
	if diff := cmp.Diff(types.Bytes([]byte{0x0a, 0x0b}), f.DefaultValue(), cmpOpts); diff != "" {
		t.Errorf("f.DefaultValue() bytes defensive copy failed (-want +got):\n%s", diff)
	}
}

func TestEnumAndConstantAspectsAndDefensiveCopies(t *testing.T) {
	v1Aspect := mustAspect(t, map[string]ref.Val{"v": types.String("v1")})
	oldAspect := mustAspect(t, map[string]ref.Val{"v": types.String("old")})
	newAspect := mustAspect(t, map[string]ref.Val{"v": types.String("new")})

	constIn := map[string]*types.Aspect{"k1": v1Aspect, "override": oldAspect, "nil_in_map": nil}
	c := mustEnumConstant(
		t,
		"ZERO",
		0,
		nil,
		types.EnumConstantAspects(nil),
		types.EnumConstantAspects(constIn),
		types.EnumConstantAspect("override", newAspect),
		types.EnumConstantAspect("nil_single", nil),
	)
	constIn["injected"] = v1Aspect
	cOut := c.Aspects()
	cOut["mutated"] = v1Aspect
	want := map[string]*types.Aspect{
		"k1":         v1Aspect,
		"override":   newAspect,
		"nil_in_map": mustAspect(t, nil),
		"nil_single": mustAspect(t, nil),
	}
	if diff := cmp.Diff(want, c.Aspects(), cmpOpts); diff != "" {
		t.Errorf("c.Aspects() mismatch (-want +got):\n%s", diff)
	}
	if got, ok := c.Aspect("override"); !ok || diffAspect(newAspect, got) != "" {
		t.Errorf("c.Aspect(\"override\") = (%v, %v), want (%v, true)", got, ok, newAspect)
	}
	if got, ok := c.Aspect("nil_single"); !ok || got == nil {
		t.Errorf("c.Aspect(\"nil_single\") = (%v, %v), want (non-nil empty Aspect, true)", got, ok)
	}
	if got, ok := c.Aspect("missing"); ok || got != nil {
		t.Errorf("c.Aspect(\"missing\") = (%v, %v), want (nil, false)", got, ok)
	}

	enumIn := map[string]*types.Aspect{"k1": v1Aspect, "override": oldAspect, "nil_in_map": nil}
	e, err := types.NewEnum(
		"com.example.SafeEnum",
		nil,
		types.EnumAspects(nil),
		types.EnumAspects(enumIn),
		types.EnumAspect("override", newAspect),
		types.EnumAspect("nil_single", nil),
		types.EnumConstants(c),
	)
	if err != nil {
		t.Fatalf("NewEnum() unexpected error: %v", err)
	}
	enumIn["injected"] = v1Aspect
	eOut := e.Aspects()
	eOut["mutated"] = v1Aspect
	if diff := cmp.Diff(want, e.Aspects(), cmpOpts); diff != "" {
		t.Errorf("e.Aspects() mismatch (-want +got):\n%s", diff)
	}
	if got, ok := e.Aspect("override"); !ok || diffAspect(newAspect, got) != "" {
		t.Errorf("e.Aspect(\"override\") = (%v, %v), want (%v, true)", got, ok, newAspect)
	}
	if got, ok := e.Aspect("nil_single"); !ok || got == nil {
		t.Errorf("e.Aspect(\"nil_single\") = (%v, %v), want (non-nil empty Aspect, true)", got, ok)
	}
	if got, ok := e.Aspect("missing"); ok || got != nil {
		t.Errorf("e.Aspect(\"missing\") = (%v, %v), want (nil, false)", got, ok)
	}

	consts := e.Constants()
	consts[0] = nil
	if found, ok := e.FindConstant("ZERO"); !ok || found == nil {
		t.Errorf("mutating returned Constants() slice affected EnumTypeDef")
	}
}

func TestNilTypeDef(t *testing.T) {
	var td *types.TypeDef
	if got := td.Kind(); got != types.UnspecifiedTypeDefKind {
		t.Errorf("nil TypeDef.Kind() = %v, want %v", got, types.UnspecifiedTypeDefKind)
	}
	if got := td.Name(); got != "" {
		t.Errorf("nil TypeDef.Name() = %q, want \"\"", got)
	}
	if got := td.Doc(); got != "" {
		t.Errorf("nil TypeDef.Doc() = %q, want \"\"", got)
	}
	if got := td.Aspects(); got != nil {
		t.Errorf("nil TypeDef.Aspects() = %v, want nil", got)
	}
	if got, ok := td.Aspect("x"); ok || got != nil {
		t.Errorf("nil TypeDef.Aspect(\"x\") = (%v, %v), want (nil, false)", got, ok)
	}
	if td.IsStruct() {
		t.Errorf("nil TypeDef.IsStruct() = true, want false")
	}
	if td.IsEnum() {
		t.Errorf("nil TypeDef.IsEnum() = true, want false")
	}
	if got := td.StructType(); got != nil {
		t.Errorf("nil TypeDef.StructType() = %v, want nil", got)
	}
	if got := td.EnumType(); got != nil {
		t.Errorf("nil TypeDef.EnumType() = %v, want nil", got)
	}
}

func TestNilTypeDefSet(t *testing.T) {
	var set *types.TypeDefSet
	if got := set.Types(); got != nil {
		t.Errorf("nil TypeDefSet.Types() = %v, want nil", got)
	}
	if got, ok := set.FindTypeDef("x"); ok || got != nil {
		t.Errorf("nil TypeDefSet.FindTypeDef(\"x\") = (%v, %v), want (nil, false)", got, ok)
	}
}

func TestNilStructTypeDef(t *testing.T) {
	var s *types.StructTypeDef
	if got := s.Name(); got != "" {
		t.Errorf("nil StructTypeDef.Name() = %q, want \"\"", got)
	}
	if got := s.Doc(); got != "" {
		t.Errorf("nil StructTypeDef.Doc() = %q, want \"\"", got)
	}
	if got := s.Fields(); got != nil {
		t.Errorf("nil StructTypeDef.Fields() = %v, want nil", got)
	}
	if got := s.Aspects(); got != nil {
		t.Errorf("nil StructTypeDef.Aspects() = %v, want nil", got)
	}
	if got, ok := s.Aspect("x"); ok || got != nil {
		t.Errorf("nil StructTypeDef.Aspect(\"x\") = (%v, %v), want (nil, false)", got, ok)
	}
	if got, ok := s.FindField("x"); ok || got != nil {
		t.Errorf("nil StructTypeDef.FindField(\"x\") = (%v, %v), want (nil, false)", got, ok)
	}
	if got := s.AsTypeDef(); got != nil {
		t.Errorf("nil StructTypeDef.AsTypeDef() = %v, want nil", got)
	}
}

func TestNilField(t *testing.T) {
	var f *types.Field
	if got := f.Name(); got != "" {
		t.Errorf("nil Field.Name() = %q, want \"\"", got)
	}
	if got := f.Type(); got == nil || got.Kind() != types.UnspecifiedKind {
		t.Errorf("nil Field.Type() = %v, want non-nil UnspecifiedKind", got)
	}
	if got := f.Doc(); got != "" {
		t.Errorf("nil Field.Doc() = %q, want \"\"", got)
	}
	if got := f.DefaultValue(); got != nil {
		t.Errorf("nil Field.DefaultValue() = %v, want nil", got)
	}
	if f.HasDefaultValue() {
		t.Errorf("nil Field.HasDefaultValue() = true, want false")
	}
	if got := f.Aspects(); got != nil {
		t.Errorf("nil Field.Aspects() = %v, want nil", got)
	}
	if got, ok := f.Aspect("x"); ok || got != nil {
		t.Errorf("nil Field.Aspect(\"x\") = (%v, %v), want (nil, false)", got, ok)
	}
}

func TestNilEnumTypeDef(t *testing.T) {
	var e *types.EnumTypeDef
	if got := e.Name(); got != "" {
		t.Errorf("nil EnumTypeDef.Name() = %q, want \"\"", got)
	}
	if got := e.Doc(); got != "" {
		t.Errorf("nil EnumTypeDef.Doc() = %q, want \"\"", got)
	}
	if got := e.Constants(); got != nil {
		t.Errorf("nil EnumTypeDef.Constants() = %v, want nil", got)
	}
	if got := e.Aspects(); got != nil {
		t.Errorf("nil EnumTypeDef.Aspects() = %v, want nil", got)
	}
	if got, ok := e.Aspect("x"); ok || got != nil {
		t.Errorf("nil EnumTypeDef.Aspect(\"x\") = (%v, %v), want (nil, false)", got, ok)
	}
	if got, ok := e.FindConstant("x"); ok || got != nil {
		t.Errorf("nil EnumTypeDef.FindConstant(\"x\") = (%v, %v), want (nil, false)", got, ok)
	}
	if got := e.AsTypeDef(); got != nil {
		t.Errorf("nil EnumTypeDef.AsTypeDef() = %v, want nil", got)
	}
}

func TestNilEnumConstant(t *testing.T) {
	var c *types.EnumConstant
	if got := c.Name(); got != "" {
		t.Errorf("nil EnumConstant.Name() = %q, want \"\"", got)
	}
	if got := c.ID(); got != 0 {
		t.Errorf("nil EnumConstant.ID() = %d, want 0", got)
	}
	if got := c.Doc(); got != "" {
		t.Errorf("nil EnumConstant.Doc() = %q, want \"\"", got)
	}
	if got := c.Aspects(); got != nil {
		t.Errorf("nil EnumConstant.Aspects() = %v, want nil", got)
	}
	if got, ok := c.Aspect("x"); ok || got != nil {
		t.Errorf("nil EnumConstant.Aspect(\"x\") = (%v, %v), want (nil, false)", got, ok)
	}
}

func diffAspect(want, got *types.Aspect) string {
	return cmp.Diff(want, got, cmpOpts)
}
