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
	"fmt"
	"reflect"

	"cel.dev/cel-go/common/containers"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/pb"
	"cel.dev/cel-go/common/types/ref"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// TypeEnvOption is a functional interface for configuring a type environment.
//
// An option configures the environment it is given in place. Options may only be applied while
// the environment is being configured: once the environment has been sealed, every option returns
// an error.
type TypeEnvOption func(e *Env) error

// option wraps the configuration function f so that it is rejected once the environment has been
// sealed.
func option(f func(e *Env) error) TypeEnvOption {
	return func(e *Env) error {
		if e.sealed {
			return errSealed
		}
		return f(e)
	}
}

// Container sets the container for resolving variable names. Defaults to an empty container.
//
// If all references within an expression are relative to a protocol buffer package, then
// specifying a container of `google.type` would make it possible to write expressions such as
// `Expr{expression: 'a < b'}` instead of having to write `google.type.Expr{...}`.
func Container(name string) TypeEnvOption {
	return option(func(e *Env) error {
		cont, err := e.container.Extend(containers.Name(name))
		if err != nil {
			return err
		}
		e.container = cont
		return nil
	})
}

// Abbrevs configures a set of simple names as abbreviations for fully-qualified names.
//
// See cel.Abbrevs for the rules which govern abbreviations.
func Abbrevs(qualifiedNames ...string) TypeEnvOption {
	return option(func(e *Env) error {
		cont, err := e.container.Extend(containers.Abbrevs(qualifiedNames...))
		if err != nil {
			return err
		}
		e.container = cont
		return nil
	})
}

// WithContainer replaces the container used to resolve names within the environment.
//
// A nil container is equivalent to containers.DefaultContainer.
func WithContainer(cont *containers.Container) TypeEnvOption {
	return option(func(e *Env) error {
		e.container = cont
		return nil
	})
}

// CustomTypeAdapter swaps the default types.Adapter implementation with a custom one.
//
// A *types.Registry adapter is copied when configured so the environment never modifies the
// caller's registry. Passing the same *types.Registry to both CustomTypeAdapter and
// CustomTypeProvider shares a single copy.
//
// Note: This option must be specified before the Types option when used together.
func CustomTypeAdapter(adapter types.Adapter) TypeEnvOption {
	return option(func(e *Env) error {
		if adapter == nil {
			return errors.New("custom type adapter must not be nil")
		}
		if reg, isReg := adapter.(*types.Registry); isReg && reg == nil {
			return errors.New("custom type adapter must not be nil")
		}
		e.setAdapter(adapter)
		return nil
	})
}

// CustomTypeProvider replaces the types.Provider implementation with a custom one.
//
// A *types.Registry provider is copied when configured so the environment never modifies the
// caller's registry. Passing the same *types.Registry to both CustomTypeAdapter and
// CustomTypeProvider shares a single copy.
//
// Note: This option must be specified before the Types option when used together.
func CustomTypeProvider(provider types.Provider) TypeEnvOption {
	return option(func(e *Env) error {
		if provider == nil {
			return errors.New("custom type provider must not be nil")
		}
		if reg, isReg := provider.(*types.Registry); isReg && reg == nil {
			return errors.New("custom type provider must not be nil")
		}
		e.setProvider(provider)
		return nil
	})
}

// NativeTypeDesc describes a native Go struct type for registration with CEL.
type NativeTypeDesc = types.NativeTypeDesc

// NativeTypeOption is a functional option for configuring handling of native types.
type NativeTypeOption = types.NativeTypeOption

// NativeTypeAlias configures a custom CEL type name (alias) for a native type descriptor.
var NativeTypeAlias = types.NativeTypeAlias

// NativeTypeFor constructs a NativeTypeDesc for a Go struct type T with the given options.
func NativeTypeFor[T any](opts ...NativeTypeOption) *NativeTypeDesc {
	return types.NativeTypeFor[T](opts...)
}

// NativeTypeOf constructs a NativeTypeDesc for a Go struct reflect.Type with the given options.
//
// Use NativeTypeOf for types which are only known at runtime, and NativeTypeFor otherwise.
func NativeTypeOf(refType reflect.Type, opts ...NativeTypeOption) *NativeTypeDesc {
	return types.NativeTypeOf(refType, opts...)
}

// protoTypeRegistry is an internal-only interface containing the minimum methods required to support
// custom types. It is a subset of methods from ref.TypeRegistry.
type protoTypeRegistry interface {
	RegisterDescriptor(protoreflect.FileDescriptor) error
	RegisterType(...ref.Type) error
}

type nativeTypeRegistry interface {
	RegisterNativeType(reflect.Type, ...types.NativeTypeOption) error
	RegisterNativeTypeDesc(*types.NativeTypeDesc) error
}

// Types adds one or more type declarations to the environment, allowing for construction of
// type-literals whose definitions are included in the common expression built-in set.
//
// The input types may either be instances of `proto.Message`, `ref.Type`, `reflect.Type`, or `*NativeTypeDesc`.
// Any other type provided to this option will result in an error.
//
// Well-known protobuf types within the `google.protobuf.*` package are included in the standard
// environment by default.
//
// Note: This option must be specified after the CustomTypeProvider option when used together.
func Types(addTypes ...any) TypeEnvOption {
	return option(func(e *Env) error {
		reg, isReg := e.provider.(protoTypeRegistry)
		if !isReg {
			return fmt.Errorf("custom types not supported by provider: %T", e.provider)
		}
		if r, ok := e.provider.(*types.Registry); ok {
			e.clearSourceFor(r)
		}
		for _, t := range addTypes {
			switch v := t.(type) {
			case proto.Message:
				fdMap := pb.CollectFileDescriptorSet(v)
				for _, fd := range fdMap {
					err := reg.RegisterDescriptor(fd)
					if err != nil {
						return err
					}
				}
			case ref.Type:
				err := reg.RegisterType(v)
				if err != nil {
					return err
				}
			case reflect.Type:
				nreg, isNReg := e.provider.(nativeTypeRegistry)
				if !isNReg {
					return fmt.Errorf("native types not supported by provider: %T", e.provider)
				}
				err := nreg.RegisterNativeType(v)
				if err != nil {
					return err
				}
			case *types.NativeTypeDesc:
				nreg, isNReg := e.provider.(nativeTypeRegistry)
				if !isNReg {
					return fmt.Errorf("native types not supported by provider: %T", e.provider)
				}
				err := nreg.RegisterNativeTypeDesc(v)
				if err != nil {
					return err
				}
			default:
				return fmt.Errorf("unsupported type: %T", t)
			}
		}
		return nil
	})
}

// JSONFieldNames supports accessing protocol buffer fields by json-name.
//
// The setting is applied when the environment is sealed, regardless of the order of the options:
// the *types.Registry provider is then indexed by JSON field name when enabled, or by protobuf
// field name when disabled, including when a parent environment or the registry itself enabled
// JSON field names. Sealing an environment with JSON field names enabled fails if its provider is
// not a *types.Registry.
//
// Without this option, the environment inherits the setting of its parent, if any, or of its
// *types.Registry provider.
func JSONFieldNames(enabled bool) TypeEnvOption {
	return option(func(e *Env) error {
		e.jsonFieldNames = enabled
		e.jsonFieldNamesSet = true
		return nil
	})
}
