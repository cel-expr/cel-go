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

// Package typeenv provides the type environment shared by the CEL compiler and runtime.
//
// A type environment owns the container used to resolve names, the type adapter and provider,
// the protobuf and native Go types registered with them, and whether protobuf fields are
// accessed by their JSON names.
//
// A type environment has two phases. While it is being configured, TypeEnvOption values may
// register types or replace the adapter, provider, or container, and the environment may be
// read, e.g. by options which compose over the current provider. Seal completes the
// configuration: it applies the settings which are deferred until all options have run, such as
// JSON field names, and makes the environment and its *types.Registry adapter and provider
// immutable. A sealed environment may be shared by any number of compilers and runtimes, and used
// concurrently. Extend creates a new environment, in the configuration phase, from either a
// configured or a sealed one.
//
// An environment which is being configured is not safe for concurrent use: it must not be
// extended or sealed while another goroutine configures it.
//
// A type environment never modifies a *types.Registry it did not create: registries supplied via
// CustomTypeAdapter or CustomTypeProvider are copied when they are configured.
package typeenv

import (
	"errors"

	"cel.dev/cel-go/common/containers"
	"cel.dev/cel-go/common/types"
)

// Env is a CEL type environment.
type Env struct {
	container *containers.Container
	adapter   types.Adapter
	provider  types.Provider

	// adapterSource and providerSource record the caller-supplied *types.Registry values from which
	// the current owned adapter and provider were copied while those copies remain unmodified, so
	// passing the same registry to both CustomTypeAdapter and CustomTypeProvider shares one copy.
	// Every *types.Registry stored in adapter or provider is owned by this environment.
	adapterSource  *types.Registry
	providerSource *types.Registry

	// jsonFieldNames reports whether protobuf fields are accessed by their JSON names, and
	// jsonFieldNamesSet whether the JSONFieldNames option has configured the setting.
	jsonFieldNames    bool
	jsonFieldNamesSet bool

	sealed bool
}

var errSealed = errors.New("the type environment is sealed")

func defaultRegistry() (*types.Registry, error) {
	return types.NewRegistry()
}

// NewEnv creates a type environment configured with the provided options.
//
// The environment uses a *types.Registry as its adapter and provider unless the options replace
// them. See the TypeEnvOption helper functions for the options that can be used to configure
// the environment.
func NewEnv(opts ...TypeEnvOption) (*Env, error) {
	return newEnv(defaultRegistry, opts...)
}

func newEnv(newReg func() (*types.Registry, error), opts ...TypeEnvOption) (*Env, error) {
	registry, err := newReg()
	if err != nil {
		return nil, err
	}
	return (&Env{
		container: containers.DefaultContainer,
		adapter:   registry,
		provider:  registry,
	}).configure(opts)
}

// Extend creates a new type environment by extending the current one with additional options.
//
// The extended environment is in the configuration phase, whether or not the current one is
// sealed, and does not share mutable state with it: a *types.Registry used as the adapter or
// provider is copied via Registry.Copy(), which is a constant-time, copy-on-write operation.
func (e *Env) Extend(opts ...TypeEnvOption) (*Env, error) {
	adapter, provider := e.adapter, e.provider
	if providerReg, isReg := provider.(*types.Registry); isReg && providerReg != nil {
		cpy := providerReg.Copy()
		if adapter == types.Adapter(providerReg) {
			adapter = cpy
		}
		provider = cpy
	}
	if adapterReg, isReg := adapter.(*types.Registry); isReg && adapterReg != nil && provider != types.Provider(adapterReg) {
		adapter = adapterReg.Copy()
	}
	ext := &Env{
		container:         e.container,
		adapter:           adapter,
		provider:          provider,
		adapterSource:     e.adapterSource,
		providerSource:    e.providerSource,
		jsonFieldNames:    e.jsonFieldNames,
		jsonFieldNamesSet: e.jsonFieldNamesSet,
	}
	return ext.configure(opts)
}

// configure applies a series of TypeEnvOptions to the current environment.
func (e *Env) configure(opts []TypeEnvOption) (*Env, error) {
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// setAdapter replaces the environment's adapter, eagerly copying a caller-supplied *types.Registry
// so options composing over it cannot modify the caller's registry.
func (e *Env) setAdapter(adapter types.Adapter) {
	reg, isReg := adapter.(*types.Registry)
	if !isReg || reg == nil {
		e.adapter = adapter
		e.adapterSource = nil
		return
	}
	if e.adapter == types.Adapter(reg) {
		e.clearSourceFor(reg)
		return
	}
	if e.provider == types.Provider(reg) {
		e.adapter = reg
		e.adapterSource = e.providerSource
		return
	}
	if e.adapterSource == reg {
		return
	}
	if e.providerSource == reg {
		e.adapter = e.provider.(*types.Registry)
		e.adapterSource = reg
		return
	}
	e.adapter = reg.Copy()
	e.adapterSource = reg
}

// setProvider replaces the environment's provider, eagerly copying a caller-supplied
// *types.Registry so options composing over it cannot modify the caller's registry.
func (e *Env) setProvider(provider types.Provider) {
	reg, isReg := provider.(*types.Registry)
	if !isReg || reg == nil {
		e.provider = provider
		e.providerSource = nil
		return
	}
	if e.provider == types.Provider(reg) {
		e.clearSourceFor(reg)
		return
	}
	if e.adapter == types.Adapter(reg) {
		e.provider = reg
		e.providerSource = e.adapterSource
		return
	}
	if e.providerSource == reg {
		return
	}
	if e.adapterSource == reg {
		e.provider = e.adapter.(*types.Registry)
		e.providerSource = reg
		return
	}
	e.provider = reg.Copy()
	e.providerSource = reg
}

// clearSourceFor clears recorded caller-registry sources for reg after it may have been modified,
// so a later reset with the original caller registry produces a fresh copy.
func (e *Env) clearSourceFor(reg *types.Registry) {
	if e.adapter == types.Adapter(reg) {
		e.adapterSource = nil
	}
	if e.provider == types.Provider(reg) {
		e.providerSource = nil
	}
}

// Seal applies the given options, completes the configuration of the environment, and makes it
// immutable.
//
// Settings which depend on the final configuration are applied once, here: see JSONFieldNames.
// The *types.Registry adapter and provider are then sealed, so any later attempt to register
// types with them returns an error rather than modifying an environment which may be shared.
//
// Seal either succeeds or leaves the environment unchanged. Options applied after the environment
// has been sealed return an error. Sealing a sealed environment without options has no effect.
func (e *Env) Seal(opts ...TypeEnvOption) error {
	if e.sealed {
		if len(opts) == 0 {
			return nil
		}
		return errSealed
	}
	var target *Env
	if len(opts) != 0 {
		// Configure a copy so that a failing option leaves the environment unchanged.
		ext, err := e.Extend(opts...)
		if err != nil {
			return err
		}
		target = ext
	} else {
		// Operate on a shallow copy so that a failing applyJSONFieldNames leaves e unchanged.
		cpy := *e
		target = &cpy
	}
	if err := target.applyJSONFieldNames(); err != nil {
		return err
	}
	if reg, isReg := target.adapter.(*types.Registry); isReg && reg != nil {
		reg.Seal()
	}
	if reg, isReg := target.provider.(*types.Registry); isReg && reg != nil {
		reg.Seal()
	}
	target.adapterSource = nil
	target.providerSource = nil
	target.sealed = true
	*e = *target
	return nil
}

// applyJSONFieldNames reconciles the JSON field name setting with the *types.Registry provider.
//
// When the JSONFieldNames option has configured the setting, the provider is indexed, or
// re-indexed, to match it. Otherwise the setting reflects the provider, e.g. a registry created
// with types.JSONFieldNames(true), and is disabled for a provider which is not a *types.Registry.
//
// The environment is not modified when the setting is incompatible with the provider.
func (e *Env) applyJSONFieldNames() error {
	reg, isReg := e.provider.(*types.Registry)
	if !isReg || reg == nil {
		if e.jsonFieldNamesSet && e.jsonFieldNames {
			return errors.New("JSONFieldNames() option is only compatible with *types.Registry providers")
		}
		e.jsonFieldNames = false
		return nil
	}
	if !e.jsonFieldNamesSet {
		e.jsonFieldNames = reg.JSONFieldNames()
		return nil
	}
	return reg.WithJSONFieldNames(e.jsonFieldNames)
}

// Sealed reports whether the environment has been sealed.
func (e *Env) Sealed() bool {
	return e.sealed
}

// Container returns the container used to resolve names within the environment.
func (e *Env) Container() *containers.Container {
	return e.container
}

// JSONFieldNames reports whether protobuf fields are accessed by their JSON names.
func (e *Env) JSONFieldNames() bool {
	if e.jsonFieldNamesSet || e.sealed {
		return e.jsonFieldNames
	}
	if reg, isReg := e.provider.(*types.Registry); isReg && reg != nil {
		return reg.JSONFieldNames()
	}
	return false
}

// CELTypeAdapter returns the `types.Adapter` configured for the environment.
func (e *Env) CELTypeAdapter() types.Adapter {
	return e.adapter
}

// CELTypeProvider returns the `types.Provider` configured for the environment.
func (e *Env) CELTypeProvider() types.Provider {
	return e.provider
}
