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

// Package runtime provides a CEL evaluation environment which does not depend on the CEL parser,
// type-checker, or AST optimizer.
package runtime

import (
	"fmt"

	"cel.dev/cel-go/common/containers"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

// Env encapsulates the runtime context necessary to plan and evaluate CEL ASTs.
type Env struct {
	Container *containers.Container
	adapter   types.Adapter
	provider  types.Provider

	jsonFieldNames bool
}

func defaultRegistry() (*types.Registry, error) {
	return types.NewRegistry()
}

// NewCustomEnv creates a runtime environment configured with the provided options.
//
// See the EnvOption helper functions for the options that can be used to configure the environment.
func NewCustomEnv(opts ...EnvOption) (*Env, error) {
	return newCustomEnv(defaultRegistry, opts...)
}

func newCustomEnv(newReg func() (*types.Registry, error), opts ...EnvOption) (*Env, error) {
	registry, err := newReg()
	if err != nil {
		return nil, err
	}
	return (&Env{
		Container: containers.DefaultContainer,
		adapter:   registry,
		provider:  registry,
	}).configure(opts)
}

// Extend creates a new runtime environment by extending the current one with additional options.
//
// The extended Env does not share mutable state with the original. A types.Registry used as the
// adapter or provider is copied via Registry.Copy().
func (e *Env) Extend(opts ...EnvOption) (*Env, error) {
	// Copy the adapter / provider if they appear to be mutable.
	adapter := e.adapter
	provider := e.provider
	adapterReg, isAdapterReg := e.adapter.(*types.Registry)
	providerReg, isProviderReg := e.provider.(*types.Registry)
	// In most cases the provider and adapter will be a ref.TypeRegistry;
	// however, in the rare cases where they are not, they are assumed to
	// be immutable. Since it is possible to set the TypeProvider separately
	// from the TypeAdapter, the possible configurations which could use a
	// TypeRegistry as the base implementation are captured below.
	if isAdapterReg && isProviderReg {
		reg := providerReg.Copy()
		provider = reg
		// If the adapter and provider are the same object, set the adapter
		// to the same ref.TypeRegistry as the provider.
		if adapterReg == providerReg {
			adapter = reg
		} else {
			// Otherwise, make a copy of the adapter.
			adapter = adapterReg.Copy()
		}
	} else if isProviderReg {
		provider = providerReg.Copy()
	} else if isAdapterReg {
		adapter = adapterReg.Copy()
	}

	ext := &Env{
		Container:      e.Container,
		adapter:        adapter,
		provider:       provider,
		jsonFieldNames: e.jsonFieldNames,
	}
	return ext.configure(opts)
}

// configure applies a series of EnvOptions to the current environment.
func (e *Env) configure(opts []EnvOption) (*Env, error) {
	var err error
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		e, err = opt(e)
		if err != nil {
			return nil, err
		}
	}
	// JSON field names are applied once all options have run so that the setting also applies to
	// a provider configured after the JSONFieldNames option.
	if e.jsonFieldNames {
		if err := e.applyJSONFieldNames(); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// JSONFieldNames reports whether JSON field names are enabled on the environment.
func (e *Env) JSONFieldNames() bool {
	return e.jsonFieldNames
}

// CELTypeAdapter returns the `types.Adapter` configured for the environment.
func (e *Env) CELTypeAdapter() types.Adapter {
	return e.adapter
}

// CELTypeProvider returns the `types.Provider` configured for the environment.
func (e *Env) CELTypeProvider() types.Provider {
	return e.provider
}

// TypeAdapter returns the `ref.TypeAdapter` configured for the environment.
//
// Deprecated: use CELTypeAdapter()
func (e *Env) TypeAdapter() ref.TypeAdapter {
	return e.adapter
}

// TypeProvider returns the `ref.TypeProvider` configured for the environment.
//
// Deprecated: use CELTypeProvider()
func (e *Env) TypeProvider() ref.TypeProvider {
	if legacyProvider, ok := e.provider.(ref.TypeProvider); ok {
		return legacyProvider
	}
	return &interopLegacyTypeProvider{Provider: e.provider}
}

// applyJSONFieldNames enables JSON field names on a proto-based *types.Registry provider.
func (e *Env) applyJSONFieldNames() error {
	reg, isReg := e.provider.(*types.Registry)
	if !isReg {
		return fmt.Errorf("JSONFieldNames() option is only compatible with *types.Registry providers")
	}
	return reg.WithJSONFieldNames(true)
}
