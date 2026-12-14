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

package runtime

import (
	"errors"
	"reflect"
	"testing"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"

	proto3pb "cel.dev/cel-go/test/proto3pb"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	descpb "google.golang.org/protobuf/types/descriptorpb"
)

func TestContainerAndAbbrevs(t *testing.T) {
	env, err := NewCustomEnv(
		Container("test.pkg"),
		Abbrevs("google.expr.proto3.test.TestAllTypes"),
	)
	if err != nil {
		t.Fatalf("NewCustomEnv() failed: %v", err)
	}
	if got := env.Container.Name(); got != "test.pkg" {
		t.Errorf("Container.Name() got %q, wanted 'test.pkg'", got)
	}
	if got := env.Container.ResolveCandidateNames("TestAllTypes"); len(got) != 1 || got[0] != "google.expr.proto3.test.TestAllTypes" {
		t.Errorf("ResolveCandidateNames('TestAllTypes') got %v, wanted the abbreviation", got)
	}
	if _, err := NewCustomEnv(Container(".bad")); err == nil {
		t.Error("Container('.bad') succeeded, wanted error")
	}
	if _, err := NewCustomEnv(Abbrevs("bad")); err == nil {
		t.Error("Abbrevs('bad') succeeded, wanted error")
	}
}

func TestTypes(t *testing.T) {
	type nativeItem struct{ ID int64 }
	type aliased struct{ Name string }
	env, err := NewCustomEnv(Types(
		&proto3pb.TestAllTypes{},
		types.IntType,
		reflect.TypeOf(nativeItem{}),
		NativeTypeFor[aliased](NativeTypeAlias("my.Struct")),
	))
	if err != nil {
		t.Fatalf("NewCustomEnv(Types) failed: %v", err)
	}
	for _, typeName := range []string{"google.expr.proto3.test.TestAllTypes", "my.Struct"} {
		if _, found := env.CELTypeProvider().FindStructType(typeName); !found {
			t.Errorf("FindStructType(%q) not found", typeName)
		}
		if _, found := env.TypeProvider().FindType(typeName); !found {
			t.Errorf("TypeProvider().FindType(%q) not found", typeName)
		}
	}
	if _, err := NewCustomEnv(Types(123)); err == nil {
		t.Error("Types(123) succeeded, wanted error")
	}
}

func TestTypeDescs(t *testing.T) {
	selfFD := &descpb.FileDescriptorProto{
		Name:    proto.String("self.proto"),
		Package: proto.String("self"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descpb.DescriptorProto{{
			Name: proto.String("Msg"),
			Field: []*descpb.FieldDescriptorProto{{
				Name:     proto.String("id"),
				Number:   proto.Int32(1),
				Label:    descpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descpb.FieldDescriptorProto_TYPE_INT64.Enum(),
				JsonName: proto.String("id"),
			}},
		}},
	}
	fd := (&proto3pb.TestAllTypes{}).ProtoReflect().Descriptor().ParentFile()
	var files protoregistry.Files
	if err := files.RegisterFile(fd); err != nil {
		t.Fatalf("RegisterFile() failed: %v", err)
	}
	env, err := NewCustomEnv(TypeDescs(
		fd,
		&files,
		selfFD,
		&descpb.FileDescriptorSet{File: []*descpb.FileDescriptorProto{selfFD}},
	))
	if err != nil {
		t.Fatalf("NewCustomEnv(TypeDescs) failed: %v", err)
	}
	for _, typeName := range []string{"google.expr.proto3.test.TestAllTypes", "self.Msg"} {
		if _, found := env.CELTypeProvider().FindStructType(typeName); !found {
			t.Errorf("FindStructType(%q) not found", typeName)
		}
	}
	if _, err := NewCustomEnv(TypeDescs(&descpb.FileDescriptorSet{
		File: []*descpb.FileDescriptorProto{{Name: proto.String("bad.proto"), Dependency: []string{"missing.proto"}}},
	})); err == nil {
		t.Error("TypeDescs(missing import) succeeded, wanted error")
	}
	if _, err := NewCustomEnv(TypeDescs(&descpb.FileDescriptorProto{
		Name: proto.String("bad.proto"), Dependency: []string{"missing.proto"},
	})); err == nil {
		t.Error("TypeDescs(FileDescriptorProto with missing import) succeeded, wanted error")
	}
	if _, err := NewCustomEnv(TypeDescs(123)); err == nil {
		t.Error("TypeDescs(123) succeeded, wanted error")
	}
}

func TestNewCustomEnvRegistryError(t *testing.T) {
	wantErr := errors.New("registry failure")
	if _, err := newCustomEnv(func() (*types.Registry, error) { return nil, wantErr }); !errors.Is(err, wantErr) {
		t.Errorf("newCustomEnv() got %v, wanted %v", err, wantErr)
	}
}

func TestNilEnvOption(t *testing.T) {
	env, err := NewCustomEnv(nil, Container("test.pkg"))
	if err != nil {
		t.Fatalf("NewCustomEnv(nil, Container()) failed: %v", err)
	}
	if got := env.Container.Name(); got != "test.pkg" {
		t.Errorf("Container.Name() got %q, wanted 'test.pkg'", got)
	}
	if _, err := env.Extend(nil); err != nil {
		t.Errorf("Extend(nil) failed: %v", err)
	}
}

func TestTypeRegistrationErrors(t *testing.T) {
	msg := &proto3pb.TestAllTypes{}
	fd := msg.ProtoReflect().Descriptor().ParentFile()
	var files protoregistry.Files
	if err := files.RegisterFile(fd); err != nil {
		t.Fatalf("RegisterFile() failed: %v", err)
	}

	t.Run("registry errors", func(t *testing.T) {
		errReg := &errProtoRegistry{err: errors.New("reg fail")}
		for i, opt := range []EnvOption{
			Types(msg),
			Types(types.IntType),
			Types(reflect.TypeOf(struct{}{})),
			Types(NativeTypeFor[struct{}]()),
			TypeDescs(fd),
			TypeDescs(&files),
		} {
			if _, err := NewCustomEnv(CustomTypeProvider(errReg), opt); err == nil {
				t.Errorf("option[%d] succeeded, wanted registry error", i)
			}
		}
	})

	t.Run("native types unsupported", func(t *testing.T) {
		protoOnly := &protoOnlyRegistry{}
		for i, opt := range []EnvOption{
			Types(reflect.TypeOf(struct{}{})),
			Types(NativeTypeFor[struct{}]()),
		} {
			if _, err := NewCustomEnv(CustomTypeProvider(protoOnly), opt); err == nil {
				t.Errorf("option[%d] succeeded, wanted native type unsupported error", i)
			}
		}
	})

	t.Run("custom types unsupported", func(t *testing.T) {
		customEnv, err := NewCustomEnv(CustomTypeProvider(&mockLegacyTypeProvider{}))
		if err != nil {
			t.Fatalf("NewCustomEnv(CustomTypeProvider) failed: %v", err)
		}
		if _, err := customEnv.Extend(Types(types.IntType)); err == nil {
			t.Error("Types() on custom provider succeeded, wanted error")
		}
		if _, err := customEnv.Extend(TypeDescs(fd)); err == nil {
			t.Error("TypeDescs() on custom provider succeeded, wanted error")
		}
	})
}

func TestCustomTypeAdapterAndProvider(t *testing.T) {
	if _, err := NewCustomEnv(CustomTypeAdapter(nil)); err == nil {
		t.Error("CustomTypeAdapter(nil) succeeded, wanted error")
	}
	if _, err := NewCustomEnv(CustomTypeProvider(nil)); err == nil {
		t.Error("CustomTypeProvider(nil) succeeded, wanted error")
	}
	if _, err := NewCustomEnv(CustomTypeProvider(123)); err == nil {
		t.Error("CustomTypeProvider(123) succeeded, wanted error")
	}
	env, err := NewCustomEnv(
		CustomTypeAdapter(types.DefaultTypeAdapter),
		CustomTypeProvider(&mockLegacyTypeProvider{}),
	)
	if err != nil {
		t.Fatalf("NewCustomEnv() failed: %v", err)
	}
	if env.CELTypeAdapter() != types.DefaultTypeAdapter || env.TypeAdapter() != types.DefaultTypeAdapter {
		t.Error("CELTypeAdapter() / TypeAdapter() did not return the custom adapter")
	}
	if _, ok := env.CELTypeProvider().(*interopCELTypeProvider); !ok {
		t.Errorf("CELTypeProvider() got %T, wanted *interopCELTypeProvider", env.CELTypeProvider())
	}

	reg, err := types.NewRegistry()
	if err != nil {
		t.Fatalf("types.NewRegistry() failed: %v", err)
	}
	celEnv, err := NewCustomEnv(CustomTypeProvider(&celOnlyProvider{Provider: reg}))
	if err != nil {
		t.Fatalf("NewCustomEnv() failed: %v", err)
	}
	if _, ok := celEnv.TypeProvider().(*interopLegacyTypeProvider); !ok {
		t.Errorf("TypeProvider() got %T, wanted *interopLegacyTypeProvider", celEnv.TypeProvider())
	}
}

func TestExtendCopiesRegistries(t *testing.T) {
	t.Run("shared registry", func(t *testing.T) {
		parent, err := NewCustomEnv()
		if err != nil {
			t.Fatalf("NewCustomEnv() failed: %v", err)
		}
		child, err := parent.Extend(Types(&proto3pb.TestAllTypes{}))
		if err != nil {
			t.Fatalf("Extend() failed: %v", err)
		}
		if any(child.CELTypeAdapter()) != any(child.CELTypeProvider()) {
			t.Error("Extend() did not preserve a shared adapter / provider registry")
		}
		const typeName = "google.expr.proto3.test.TestAllTypes"
		if _, found := child.CELTypeProvider().FindStructType(typeName); !found {
			t.Errorf("child FindStructType(%q) not found", typeName)
		}
		if _, found := parent.CELTypeProvider().FindStructType(typeName); found {
			t.Errorf("parent FindStructType(%q) found a type registered on the child", typeName)
		}
	})

	t.Run("split registries", func(t *testing.T) {
		r1, _ := types.NewRegistry()
		r2, _ := types.NewRegistry()
		parent, err := NewCustomEnv(CustomTypeAdapter(r1), CustomTypeProvider(r2))
		if err != nil {
			t.Fatalf("NewCustomEnv() failed: %v", err)
		}
		child, err := parent.Extend()
		if err != nil {
			t.Fatalf("Extend() failed: %v", err)
		}
		if child.CELTypeAdapter() == types.Adapter(r1) || child.CELTypeProvider() == types.Provider(r2) {
			t.Error("Extend() did not copy the adapter and provider registries")
		}
		if any(child.CELTypeAdapter()) == any(child.CELTypeProvider()) {
			t.Error("Extend() merged distinct adapter and provider registries")
		}
	})

	t.Run("registry provider only", func(t *testing.T) {
		r, _ := types.NewRegistry()
		parent, err := NewCustomEnv(CustomTypeAdapter(types.DefaultTypeAdapter), CustomTypeProvider(r))
		if err != nil {
			t.Fatalf("NewCustomEnv() failed: %v", err)
		}
		child, err := parent.Extend()
		if err != nil {
			t.Fatalf("Extend() failed: %v", err)
		}
		if child.CELTypeAdapter() != types.DefaultTypeAdapter || child.CELTypeProvider() == r {
			t.Error("Extend() did not copy only the provider registry")
		}
	})

	t.Run("registry adapter only", func(t *testing.T) {
		r, _ := types.NewRegistry()
		parent, err := NewCustomEnv(CustomTypeAdapter(r), CustomTypeProvider(&mockLegacyTypeProvider{}))
		if err != nil {
			t.Fatalf("NewCustomEnv() failed: %v", err)
		}
		child, err := parent.Extend()
		if err != nil {
			t.Fatalf("Extend() failed: %v", err)
		}
		if child.CELTypeAdapter() == r {
			t.Error("Extend() did not copy the adapter registry")
		}
	})
}

func TestJSONFieldNames(t *testing.T) {
	env, err := NewCustomEnv(JSONFieldNames(true), Types(&proto3pb.TestAllTypes{}))
	if err != nil {
		t.Fatalf("NewCustomEnv(JSONFieldNames(true)) failed: %v", err)
	}
	const typeName = "google.expr.proto3.test.TestAllTypes"
	if _, found := env.CELTypeProvider().FindStructFieldType(typeName, "singleInt64"); !found {
		t.Error("FindStructFieldType(singleInt64) not found with JSONFieldNames(true)")
	}
	child, err := env.Extend()
	if err != nil {
		t.Fatalf("Extend() failed: %v", err)
	}
	if _, found := child.CELTypeProvider().FindStructFieldType(typeName, "singleInt64"); !found {
		t.Error("FindStructFieldType(singleInt64) not found in the extended environment")
	}

	if _, err := NewCustomEnv(JSONFieldNames(false)); err != nil {
		t.Errorf("JSONFieldNames(false) failed: %v", err)
	}
	if _, err := NewCustomEnv(CustomTypeProvider(&mockLegacyTypeProvider{}), JSONFieldNames(true)); err == nil {
		t.Error("CustomTypeProvider + JSONFieldNames(true) succeeded, wanted error")
	}
	// The JSONFieldNames setting also applies to a provider configured after the option.
	if _, err := NewCustomEnv(JSONFieldNames(true), CustomTypeProvider(&mockLegacyTypeProvider{})); err == nil {
		t.Error("JSONFieldNames(true) + CustomTypeProvider succeeded, wanted error")
	}
}

func TestJSONFieldNamesAppliedOnce(t *testing.T) {
	// A registry configured after JSONFieldNames(true) is indexed by JSON name, as the setting is
	// applied once all options have run.
	reg, err := types.NewRegistry(&proto3pb.TestAllTypes{})
	if err != nil {
		t.Fatalf("types.NewRegistry() failed: %v", err)
	}
	env, err := NewCustomEnv(JSONFieldNames(true), CustomTypeProvider(reg))
	if err != nil {
		t.Fatalf("NewCustomEnv() failed: %v", err)
	}
	const typeName = "google.expr.proto3.test.TestAllTypes"
	if _, found := env.CELTypeProvider().FindStructFieldType(typeName, "singleInt64"); !found {
		t.Error("FindStructFieldType(singleInt64) not found on a provider configured after JSONFieldNames(true)")
	}
	// The option itself only records the setting.
	lazy, err := JSONFieldNames(true)(&Env{provider: &celOnlyProvider{}})
	if err != nil || !lazy.jsonFieldNames {
		t.Errorf("JSONFieldNames(true) got (%v, %v), wanted the setting recorded without error", lazy, err)
	}
}

func TestJSONFieldNamesDisabledInExtendedEnv(t *testing.T) {
	parent, err := NewCustomEnv(JSONFieldNames(true))
	if err != nil {
		t.Fatalf("NewCustomEnv() failed: %v", err)
	}
	child, err := parent.Extend(JSONFieldNames(false))
	if err != nil {
		t.Fatalf("Extend() failed: %v", err)
	}
	if child.JSONFieldNames() {
		t.Error("Extend(JSONFieldNames(false)) did not clear the JSON field names setting")
	}
	if !parent.JSONFieldNames() {
		t.Error("Extend(JSONFieldNames(false)) modified the parent environment")
	}
	if _, err := child.Extend(CustomTypeProvider(&mockLegacyTypeProvider{})); err != nil {
		t.Errorf("child.Extend(CustomTypeProvider(legacy)) failed after disabling JSONFieldNames: %v", err)
	}
	if _, err := parent.Extend(CustomTypeProvider(&mockLegacyTypeProvider{}), JSONFieldNames(false)); err != nil {
		t.Errorf("parent.Extend(CustomTypeProvider(legacy), JSONFieldNames(false)) failed: %v", err)
	}
}

func TestMaybeInteropProvider(t *testing.T) {
	if _, err := maybeInteropProvider(123); err == nil {
		t.Error("maybeInteropProvider(int) should return error")
	}
	p, err := maybeInteropProvider(&mockLegacyTypeProvider{})
	if err != nil {
		t.Fatalf("maybeInteropProvider(mockLegacyTypeProvider) failed: %v", err)
	}
	if _, ok := p.(*interopCELTypeProvider); !ok {
		t.Errorf("expected *interopCELTypeProvider, got %T", p)
	}
	reg, _ := types.NewRegistry()
	if p, err := maybeInteropProvider(reg); err != nil || p != reg {
		t.Errorf("maybeInteropProvider(registry) got (%v, %v), wanted the registry", p, err)
	}
}

func TestInteropProviders(t *testing.T) {
	reg, err := types.NewRegistry(&proto3pb.TestAllTypes{})
	if err != nil {
		t.Fatalf("types.NewRegistry() failed: %v", err)
	}
	const typeName = "google.expr.proto3.test.TestAllTypes"

	t.Run("cel over legacy", func(t *testing.T) {
		ip := &interopCELTypeProvider{TypeProvider: reg}
		if _, found := ip.FindStructType(typeName); !found {
			t.Errorf("FindStructType(%q) not found", typeName)
		}
		if ft, found := ip.FindStructFieldType(typeName, "single_int64"); !found || ft.Type != types.IntType {
			t.Errorf("FindStructFieldType(single_int64) got (%v, %t), wanted int", ft, found)
		}
		if _, found := ip.FindStructType("missing"); found {
			t.Error("FindStructType(missing) found")
		}
		if _, found := ip.FindStructFieldType(typeName, "missing"); found {
			t.Error("FindStructFieldType(missing) found")
		}
		if _, found := ip.FindStructFieldNames(typeName); found {
			t.Error("FindStructFieldNames() returned true, wanted false")
		}
		bad := &interopCELTypeProvider{TypeProvider: &badInteropProvider{}}
		if _, found := bad.FindStructType("bad"); found {
			t.Error("FindStructType(bad) returned true")
		}
		if _, found := bad.FindStructFieldType("bad", "f"); found {
			t.Error("FindStructFieldType(bad) returned true")
		}
	})

	t.Run("legacy over cel", func(t *testing.T) {
		lp := &interopLegacyTypeProvider{Provider: reg}
		if _, found := lp.FindType(typeName); !found {
			t.Errorf("FindType(%q) not found", typeName)
		}
		if _, found := lp.FindFieldType(typeName, "single_int64"); !found {
			t.Error("FindFieldType(single_int64) not found")
		}
		if _, found := lp.FindType("missing"); found {
			t.Error("FindType(missing) found")
		}
		if _, found := lp.FindFieldType(typeName, "missing"); found {
			t.Error("FindFieldType(missing) found")
		}
		bad := &interopLegacyTypeProvider{Provider: &badCELProvider{}}
		if _, found := bad.FindType("bad"); found {
			t.Error("FindType(bad) returned true")
		}
		if _, found := bad.FindFieldType("bad", "f"); found {
			t.Error("FindFieldType(bad) returned true")
		}
	})
}

// mockLegacyTypeProvider implements only the deprecated ref.TypeProvider interface.
type mockLegacyTypeProvider struct {
	ref.TypeProvider
}

// celOnlyProvider implements only the types.Provider interface.
type celOnlyProvider struct {
	types.Provider
}

type protoOnlyRegistry struct{ types.Provider }

func (r *protoOnlyRegistry) RegisterDescriptor(protoreflect.FileDescriptor) error { return nil }
func (r *protoOnlyRegistry) RegisterType(...ref.Type) error                       { return nil }

type errProtoRegistry struct {
	types.Provider
	err error
}

func (r *errProtoRegistry) RegisterDescriptor(protoreflect.FileDescriptor) error { return r.err }
func (r *errProtoRegistry) RegisterType(...ref.Type) error                       { return r.err }
func (r *errProtoRegistry) RegisterNativeType(reflect.Type, ...types.NativeTypeOption) error {
	return r.err
}
func (r *errProtoRegistry) RegisterNativeTypeDesc(*types.NativeTypeDesc) error { return r.err }

type badInteropProvider struct {
	ref.TypeProvider
}

func (b *badInteropProvider) FindType(string) (*exprpb.Type, bool) { return &exprpb.Type{}, true }
func (b *badInteropProvider) FindFieldType(string, string) (*ref.FieldType, bool) {
	return &ref.FieldType{Type: &exprpb.Type{}}, true
}

type badCELProvider struct {
	types.Provider
}

func (b *badCELProvider) FindStructType(string) (*types.Type, bool) {
	return &types.Type{}, true
}

func (b *badCELProvider) FindStructFieldType(string, string) (*types.FieldType, bool) {
	return &types.FieldType{Type: &types.Type{}}, true
}
