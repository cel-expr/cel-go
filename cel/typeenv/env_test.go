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

package typeenv

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"cel.dev/cel-go/common/containers"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"

	proto3pb "cel.dev/cel-go/test/proto3pb"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const testType = "google.expr.proto3.test.TestAllTypes"

func mustNewEnv(t *testing.T, opts ...TypeEnvOption) *Env {
	t.Helper()
	env, err := NewEnv(opts...)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	return env
}

func mustSeal(t *testing.T, env *Env, opts ...TypeEnvOption) *Env {
	t.Helper()
	if err := env.Seal(opts...); err != nil {
		t.Fatalf("Seal() failed: %v", err)
	}
	return env
}

func newRegistry(t *testing.T, opts ...any) *types.Registry {
	t.Helper()
	reg, err := types.NewRegistry(opts...)
	if err != nil {
		t.Fatalf("types.NewRegistry() failed: %v", err)
	}
	return reg
}

func hasTestType(p types.Provider) bool {
	_, found := p.FindStructType(testType)
	return found
}

func hasJSONField(p types.Provider) bool {
	_, found := p.FindStructFieldType(testType, "singleInt64")
	return found
}

func sameRegistry(e *Env) bool {
	return any(e.CELTypeAdapter()) == any(e.CELTypeProvider())
}

func TestContainerOptions(t *testing.T) {
	base := mustNewEnv(t, Container("base.pkg"))
	tests := []struct {
		name    string
		opts    []TypeEnvOption
		want    string
		wantErr bool
	}{
		{name: "default", want: ""},
		{name: "container", opts: []TypeEnvOption{Container("test.pkg")}, want: "test.pkg"},
		{name: "nil option", opts: []TypeEnvOption{nil, Container("test.pkg")}, want: "test.pkg"},
		{name: "with container", opts: []TypeEnvOption{WithContainer(base.Container())}, want: "base.pkg"},
		{name: "with nil container", opts: []TypeEnvOption{Container("test.pkg"), WithContainer(nil)}, want: ""},
		{name: "bad container", opts: []TypeEnvOption{Container(".bad")}, wantErr: true},
		{name: "bad abbreviation", opts: []TypeEnvOption{Abbrevs("bad")}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env, err := NewEnv(tc.opts...)
			if tc.wantErr {
				if err == nil {
					t.Fatal("NewEnv() succeeded, wanted error")
				}
				return
			}
			if err != nil {
				t.Fatalf("NewEnv() failed: %v", err)
			}
			if got := env.Container().Name(); got != tc.want {
				t.Errorf("Container().Name() got %q, wanted %q", got, tc.want)
			}
		})
	}
	abbrevs := mustNewEnv(t, Abbrevs(testType))
	if got := abbrevs.Container().ResolveCandidateNames("TestAllTypes"); len(got) != 1 || got[0] != testType {
		t.Errorf("ResolveCandidateNames('TestAllTypes') got %v, wanted the abbreviation", got)
	}
	if mustNewEnv(t, WithContainer(nil)).Container() != containers.DefaultContainer {
		t.Error("WithContainer(nil) did not set the default container")
	}
}

func TestTypes(t *testing.T) {
	type nativeItem struct{ ID int64 }
	type aliased struct{ Name string }
	env := mustNewEnv(t, Types(
		&proto3pb.TestAllTypes{},
		types.NewObjectType("custom.Type"),
		reflect.TypeOf(nativeItem{}),
		NativeTypeFor[aliased](NativeTypeAlias("my.Struct")),
		NativeTypeOf(reflect.TypeOf(aliased{}), NativeTypeAlias("my.Other")),
	))
	for _, typeName := range []string{testType, "my.Struct", "my.Other"} {
		if _, found := env.CELTypeProvider().FindStructType(typeName); !found {
			t.Errorf("FindStructType(%q) not found", typeName)
		}
	}
	if _, found := env.CELTypeProvider().FindIdent("custom.Type"); !found {
		t.Error("FindIdent('custom.Type') not found")
	}

	errReg := &errProtoRegistry{err: errors.New("registry failure")}
	tests := []struct {
		name string
		opts []TypeEnvOption
	}{
		{name: "unsupported type", opts: []TypeEnvOption{Types(123)}},
		{name: "unsupported provider", opts: []TypeEnvOption{CustomTypeProvider(&celOnlyProvider{}), Types(types.IntType)}},
		{name: "proto registry error", opts: []TypeEnvOption{CustomTypeProvider(errReg), Types(&proto3pb.TestAllTypes{})}},
		{name: "type registry error", opts: []TypeEnvOption{CustomTypeProvider(errReg), Types(types.IntType)}},
		{name: "native registry error", opts: []TypeEnvOption{CustomTypeProvider(errReg), Types(reflect.TypeOf(struct{}{}))}},
		{name: "native desc registry error", opts: []TypeEnvOption{CustomTypeProvider(errReg), Types(NativeTypeFor[struct{}]())}},
		{name: "native types unsupported", opts: []TypeEnvOption{CustomTypeProvider(&protoOnlyRegistry{}), Types(reflect.TypeOf(struct{}{}))}},
		{name: "native desc unsupported", opts: []TypeEnvOption{CustomTypeProvider(&protoOnlyRegistry{}), Types(NativeTypeFor[struct{}]())}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewEnv(tc.opts...); err == nil {
				t.Error("NewEnv() succeeded, wanted error")
			}
		})
	}
}

func TestCustomTypeAdapterAndProvider(t *testing.T) {
	var nilReg *types.Registry
	for name, opt := range map[string]TypeEnvOption{
		"nil adapter":        CustomTypeAdapter(nil),
		"typed nil adapter":  CustomTypeAdapter(nilReg),
		"nil provider":       CustomTypeProvider(nil),
		"typed nil provider": CustomTypeProvider(nilReg),
	} {
		if _, err := NewEnv(opt); err == nil {
			t.Errorf("NewEnv(%s) succeeded, wanted error", name)
		}
	}
	provider := &celOnlyProvider{}
	env := mustNewEnv(t, CustomTypeAdapter(types.DefaultTypeAdapter), CustomTypeProvider(provider))
	if env.CELTypeAdapter() != types.DefaultTypeAdapter || env.CELTypeProvider() != types.Provider(provider) {
		t.Error("CELTypeAdapter() / CELTypeProvider() did not return the custom adapter and provider")
	}
	wantErr := errors.New("registry failure")
	if _, err := newEnv(func() (*types.Registry, error) { return nil, wantErr }); !errors.Is(err, wantErr) {
		t.Errorf("newEnv() got %v, wanted %v", err, wantErr)
	}
}

func TestCustomRegistries(t *testing.T) {
	adapterThenProvider := func(r *types.Registry) []TypeEnvOption {
		return []TypeEnvOption{CustomTypeAdapter(r), CustomTypeProvider(r)}
	}
	providerThenAdapter := func(r *types.Registry) []TypeEnvOption {
		return []TypeEnvOption{CustomTypeProvider(r), CustomTypeAdapter(r)}
	}
	for name, opts := range map[string]func(*types.Registry) []TypeEnvOption{
		"adapter then provider": adapterThenProvider,
		"provider then adapter": providerThenAdapter,
	} {
		t.Run(name, func(t *testing.T) {
			reg := newRegistry(t)
			env := mustNewEnv(t, append(opts(reg), Types(&proto3pb.TestAllTypes{}))...)
			// The caller's registry is copied, never modified, and the adapter and provider share
			// the copy.
			if env.CELTypeProvider() == types.Provider(reg) || hasTestType(reg) || !hasTestType(env.CELTypeProvider()) {
				t.Error("Types() did not register the type with a copy of the caller's registry")
			}
			if !sameRegistry(env) {
				t.Error("the adapter and provider do not share a copy of the caller's registry")
			}
			// Re-passing the environment's own registry, as either, reuses it.
			owned := env.CELTypeProvider().(*types.Registry)
			for _, opt := range []TypeEnvOption{CustomTypeAdapter(owned), CustomTypeProvider(owned)} {
				if err := opt(env); err != nil {
					t.Fatalf("re-passing the owned registry failed: %v", err)
				}
			}
			if env.CELTypeProvider() != types.Provider(owned) || !sameRegistry(env) {
				t.Error("re-passing the owned registry copied it")
			}
			// Re-passing the caller's registry after the copy was modified makes a fresh copy.
			for _, opt := range opts(reg) {
				if err := opt(env); err != nil {
					t.Fatalf("re-passing the caller's registry failed: %v", err)
				}
			}
			if env.CELTypeProvider() == types.Provider(owned) || hasTestType(env.CELTypeProvider()) || !sameRegistry(env) {
				t.Error("re-passing the caller's registry did not make a fresh, shared copy")
			}
		})
	}

	t.Run("unmodified copy is reused", func(t *testing.T) {
		reg := newRegistry(t)
		env := mustNewEnv(t, CustomTypeAdapter(reg), CustomTypeAdapter(reg), CustomTypeProvider(reg), CustomTypeProvider(reg))
		if !sameRegistry(env) || env.CELTypeProvider() == types.Provider(reg) {
			t.Error("re-passing the caller's registry did not reuse its unmodified copy")
		}
	})

	t.Run("adapter shares the owned provider", func(t *testing.T) {
		env := mustNewEnv(t, CustomTypeAdapter(types.DefaultTypeAdapter))
		owned := env.CELTypeProvider().(*types.Registry)
		if err := CustomTypeAdapter(owned)(env); err != nil {
			t.Fatalf("CustomTypeAdapter() failed: %v", err)
		}
		if !sameRegistry(env) {
			t.Error("CustomTypeAdapter(provider) did not share the provider")
		}
		if err := CustomTypeProvider(&celOnlyProvider{})(env); err != nil {
			t.Fatalf("CustomTypeProvider() failed: %v", err)
		}
		if err := CustomTypeProvider(owned)(env); err != nil {
			t.Fatalf("CustomTypeProvider() failed: %v", err)
		}
		if !sameRegistry(env) {
			t.Error("CustomTypeProvider(adapter) did not share the adapter")
		}
	})

	t.Run("compose types", func(t *testing.T) {
		reg := newRegistry(t)
		compose := func(e *Env) error {
			p, a, err := types.ComposeTypes(e.CELTypeProvider(), e.CELTypeAdapter(), &proto3pb.TestAllTypes{})
			if err != nil {
				return err
			}
			if err := CustomTypeProvider(p)(e); err != nil {
				return err
			}
			return CustomTypeAdapter(a)(e)
		}
		env := mustNewEnv(t, CustomTypeAdapter(reg), CustomTypeProvider(reg), compose)
		if hasTestType(reg) || !hasTestType(env.CELTypeProvider()) || !sameRegistry(env) {
			t.Error("composing types modified the caller's registry or split the adapter and provider")
		}
	})
}

func TestExtend(t *testing.T) {
	r1, r2 := newRegistry(t), newRegistry(t)
	tests := []struct {
		name string
		opts []TypeEnvOption
	}{
		{name: "shared registry"},
		{name: "split registries", opts: []TypeEnvOption{CustomTypeAdapter(r1), CustomTypeProvider(r2)}},
		{name: "registry provider", opts: []TypeEnvOption{CustomTypeAdapter(types.DefaultTypeAdapter)}},
		{name: "registry adapter", opts: []TypeEnvOption{CustomTypeProvider(&celOnlyProvider{})}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parent := mustNewEnv(t, tc.opts...)
			child, err := parent.Extend()
			if err != nil {
				t.Fatalf("Extend() failed: %v", err)
			}
			if sameRegistry(parent) != sameRegistry(child) {
				t.Error("Extend() changed whether the adapter and provider share a registry")
			}
			if reg, isReg := parent.CELTypeAdapter().(*types.Registry); isReg && child.CELTypeAdapter() == types.Adapter(reg) {
				t.Error("Extend() did not copy the adapter registry")
			}
			if reg, isReg := parent.CELTypeProvider().(*types.Registry); isReg && child.CELTypeProvider() == types.Provider(reg) {
				t.Error("Extend() did not copy the provider registry")
			}
		})
	}
	parent := mustNewEnv(t)
	child, err := parent.Extend(nil, Types(&proto3pb.TestAllTypes{}))
	if err != nil {
		t.Fatalf("Extend(Types()) failed: %v", err)
	}
	if !hasTestType(child.CELTypeProvider()) || hasTestType(parent.CELTypeProvider()) {
		t.Error("a type registered with the child is not isolated from the parent")
	}
}

func TestSeal(t *testing.T) {
	env := mustNewEnv(t)
	if env.Sealed() {
		t.Fatal("NewEnv() returned a sealed environment")
	}
	mustSeal(t, env, Container("test.pkg"))
	if !env.Sealed() || env.Container().Name() != "test.pkg" {
		t.Errorf("Seal(Container()) got (sealed=%t, container=%q), wanted (true, 'test.pkg')", env.Sealed(), env.Container().Name())
	}
	// The registry is sealed, and any further configuration is rejected.
	reg := env.CELTypeProvider().(*types.Registry)
	if !reg.Sealed() || !sameRegistry(env) {
		t.Error("Seal() did not seal the shared adapter / provider registry")
	}
	if err := reg.RegisterMessage(&proto3pb.TestAllTypes{}); err == nil {
		t.Error("RegisterMessage() on the registry of a sealed environment succeeded, wanted error")
	}
	mustSeal(t, env)
	for i, opt := range []TypeEnvOption{
		Container("other.pkg"), Abbrevs(testType), WithContainer(nil),
		CustomTypeAdapter(types.DefaultTypeAdapter), CustomTypeProvider(&celOnlyProvider{}),
		Types(&proto3pb.TestAllTypes{}), JSONFieldNames(true),
	} {
		if err := opt(env); !errors.Is(err, errSealed) {
			t.Errorf("option[%d] on a sealed environment got %v, wanted %v", i, err, errSealed)
		}
	}
	if err := env.Seal(JSONFieldNames(true)); !errors.Is(err, errSealed) {
		t.Errorf("Seal(JSONFieldNames(true)) of a sealed environment got %v, wanted %v", err, errSealed)
	}
	// Extending a sealed environment produces one which may be configured.
	child, err := env.Extend(Container("child.pkg"), Types(&proto3pb.TestAllTypes{}))
	if err != nil {
		t.Fatalf("Extend() of a sealed environment failed: %v", err)
	}
	if child.Sealed() || child.CELTypeProvider().(*types.Registry).Sealed() || env.Container().Name() != "test.pkg" {
		t.Error("Extend() of a sealed environment is sealed, or modified its parent")
	}

	// Sealing never seals a registry the environment did not create.
	r1, r2 := newRegistry(t), newRegistry(t)
	custom := mustSeal(t, mustNewEnv(t, CustomTypeAdapter(r1), CustomTypeProvider(r2)))
	if r1.Sealed() || r2.Sealed() || !custom.CELTypeAdapter().(*types.Registry).Sealed() {
		t.Error("Seal() sealed a caller's registry, or did not seal its copy")
	}
	nonRegistry := mustSeal(t, mustNewEnv(t, CustomTypeAdapter(types.DefaultTypeAdapter), CustomTypeProvider(&celOnlyProvider{})))
	if !nonRegistry.Sealed() {
		t.Error("Seal() of an environment without registries did not seal it")
	}
}

func TestSealIsAtomic(t *testing.T) {
	reg := newRegistry(t)
	tests := []struct {
		name string
		opts []TypeEnvOption
		seal []TypeEnvOption
	}{
		{name: "failing option", seal: []TypeEnvOption{Types(&proto3pb.TestAllTypes{}), Types(123)}},
		{name: "incompatible option", seal: []TypeEnvOption{CustomTypeProvider(&celOnlyProvider{}), JSONFieldNames(true)}},
		{name: "incompatible configuration", opts: []TypeEnvOption{CustomTypeAdapter(reg), CustomTypeProvider(&celOnlyProvider{}), JSONFieldNames(true)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := mustNewEnv(t, tc.opts...)
			before := *env
			if err := env.Seal(tc.seal...); err == nil {
				t.Fatal("Seal() succeeded, wanted error")
			}
			if *env != before {
				t.Error("a failed Seal() modified the environment")
			}
			if _, isReg := env.CELTypeProvider().(*types.Registry); isReg && hasTestType(env.CELTypeProvider()) {
				t.Error("a failed Seal() registered types with the environment's registry")
			}
		})
	}
	if reg.Sealed() {
		t.Error("a failed Seal() sealed the caller's registry")
	}
}

func TestJSONFieldNames(t *testing.T) {
	jsonReg := newRegistry(t, &proto3pb.TestAllTypes{}, types.JSONFieldNames(true))
	plainReg := newRegistry(t, &proto3pb.TestAllTypes{})
	jsonParent := mustSeal(t, mustNewEnv(t, Types(&proto3pb.TestAllTypes{})), JSONFieldNames(true))
	derivedParent := mustSeal(t, mustNewEnv(t, CustomTypeProvider(jsonReg)))
	tests := []struct {
		name       string
		env        func() (*Env, error)
		wantBefore bool
		want       bool
		wantErr    bool
	}{
		{name: "default", env: func() (*Env, error) { return NewEnv(Types(&proto3pb.TestAllTypes{})) }},
		{name: "enabled", env: func() (*Env, error) {
			return NewEnv(JSONFieldNames(true), Types(&proto3pb.TestAllTypes{}))
		}, wantBefore: true, want: true},
		{name: "enabled before custom registry", env: func() (*Env, error) {
			return NewEnv(JSONFieldNames(true), CustomTypeProvider(plainReg))
		}, wantBefore: true, want: true},
		{name: "derived from registry", env: func() (*Env, error) {
			return NewEnv(CustomTypeProvider(jsonReg))
		}, wantBefore: true, want: true},
		{name: "disabled for registry", env: func() (*Env, error) {
			return NewEnv(CustomTypeProvider(jsonReg), JSONFieldNames(false))
		}},
		{name: "inherited", env: func() (*Env, error) { return jsonParent.Extend() }, wantBefore: true, want: true},
		{name: "disabled in child", env: func() (*Env, error) { return jsonParent.Extend(JSONFieldNames(false)) }},
		{name: "re-enabled in child", env: func() (*Env, error) {
			return jsonParent.Extend(JSONFieldNames(false), JSONFieldNames(true))
		}, wantBefore: true, want: true},
		{name: "derived setting with non-registry provider", env: func() (*Env, error) {
			return derivedParent.Extend(CustomTypeProvider(&celOnlyProvider{}))
		}},
		{name: "disabled with non-registry provider", env: func() (*Env, error) {
			return NewEnv(JSONFieldNames(false), CustomTypeProvider(&celOnlyProvider{}))
		}},
		{name: "unset with non-registry provider", env: func() (*Env, error) {
			return NewEnv(CustomTypeProvider(&celOnlyProvider{}))
		}},
		{name: "enabled with non-registry provider", env: func() (*Env, error) {
			return NewEnv(CustomTypeProvider(&celOnlyProvider{}), JSONFieldNames(true))
		}, wantBefore: true, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env, err := tc.env()
			if err != nil {
				t.Fatalf("env() failed: %v", err)
			}
			if got := env.JSONFieldNames(); got != tc.wantBefore {
				t.Errorf("JSONFieldNames() before Seal() got %t, wanted %t", got, tc.wantBefore)
			}
			err = env.Seal()
			if tc.wantErr {
				if err == nil {
					t.Fatal("Seal() succeeded, wanted error")
				}
				return
			}
			if err != nil {
				t.Fatalf("Seal() failed: %v", err)
			}
			if got := env.JSONFieldNames(); got != tc.want {
				t.Errorf("JSONFieldNames() got %t, wanted %t", got, tc.want)
			}
			if _, isReg := env.CELTypeProvider().(*types.Registry); isReg && hasJSONField(env.CELTypeProvider()) != tc.want {
				t.Errorf("JSON field found got %t, wanted %t", !tc.want, tc.want)
			}
		})
	}
	if plainReg.JSONFieldNames() || !hasJSONField(jsonParent.CELTypeProvider()) {
		t.Error("JSON field names modified a caller's registry or a sealed parent")
	}
}

func TestSealedEnvConcurrentExtend(t *testing.T) {
	parent := mustSeal(t, mustNewEnv(t, Types(&proto3pb.TestAllTypes{}), JSONFieldNames(true)))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				child, err := parent.Extend(Types(&proto3pb.NestedTestAllTypes{}))
				if err == nil {
					err = child.Seal(JSONFieldNames(i%2 == 0))
				}
				if err != nil {
					t.Errorf("Extend() / Seal() failed: %v", err)
					return
				}
				hasJSONField(parent.CELTypeProvider())
			}
		}()
	}
	wg.Wait()
	if !hasJSONField(parent.CELTypeProvider()) {
		t.Error("extending and sealing children modified the sealed parent")
	}
}

// celOnlyProvider implements the types.Provider interface without type registration.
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
