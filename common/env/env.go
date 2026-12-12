// Copyright 2025 Google LLC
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

// Package env provides a representation of a CEL environment.
package env

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/decls"
	"cel.dev/cel-go/common/types"
)

// NewConfig creates an instance of a YAML/JSON serializable CEL environment configuration.
func NewConfig(name string) *Config {
	return &Config{
		Name: name,
	}
}

// Config represents a serializable form of the CEL environment configuration.
//
// Note: custom validations, feature flags, and performance tuning parameters are not (yet)
// considered part of the core CEL environment configuration and should be managed separately
// until a common convention for such settings is developed.
type Config struct {
	Name            string           `yaml:"name,omitempty" json:"name,omitempty"`
	Description     string           `yaml:"description,omitempty" json:"description,omitempty"`
	Container       string           `yaml:"container,omitempty" json:"container,omitempty" jsonschema_description:"Protobuf container namespace for type resolution"`
	Imports         []*Import        `yaml:"imports,omitempty" json:"imports,omitempty" jsonschema_description:"Fully qualified type names imported by simple name"`
	StdLib          *LibrarySubset   `yaml:"stdlib,omitempty" json:"stdlib,omitempty" jsonschema_description:"Standard library macro and function subset configuration"`
	Extensions      []*Extension     `yaml:"extensions,omitempty" json:"extensions,omitempty"`
	ContextVariable *ContextVariable `yaml:"context_variable,omitempty" json:"contextVariable,omitempty" jsonschema_description:"Protobuf message type whose fields are exposed as top-level variables"`
	Variables       []*Variable      `yaml:"variables,omitempty" json:"variables,omitempty"`
	Functions       []*Function      `yaml:"functions,omitempty" json:"functions,omitempty"`
	Validators      []*Validator     `yaml:"validators,omitempty" json:"validators,omitempty"`
	Features        []*Feature       `yaml:"features,omitempty" json:"features,omitempty"`
	Limits          []*Limit         `yaml:"limits,omitempty" json:"limits,omitempty"`
}

// Validate validates the whole configuration is well-formed.
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var errs []error
	for _, imp := range c.Imports {
		if err := imp.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := c.StdLib.Validate(); err != nil {
		errs = append(errs, err)
	}
	for _, ext := range c.Extensions {
		if err := ext.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := c.ContextVariable.Validate(); err != nil {
		errs = append(errs, err)
	}
	if c.ContextVariable != nil && len(c.Variables) != 0 {
		errs = append(errs, errors.New("invalid config: either context variable or variables may be set, but not both"))
	}
	for _, v := range c.Variables {
		if err := v.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, fn := range c.Functions {
		if err := fn.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, feat := range c.Features {
		if err := feat.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, limit := range c.Limits {
		if err := limit.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, val := range c.Validators {
		if err := val.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// SetContainer configures the container name for this configuration.
func (c *Config) SetContainer(container string) *Config {
	c.Container = container
	return c
}

// AddVariableDecls adds one or more variables to the config, converting them to serializable values first.
//
// VariableDecl inputs are expected to be well-formed.
func (c *Config) AddVariableDecls(vars ...*decls.VariableDecl) *Config {
	convVars := make([]*Variable, len(vars))
	for i, v := range vars {
		if v == nil {
			continue
		}
		cv := NewVariable(v.Name(), SerializeTypeDesc(v.Type()))
		cv.Description = v.Description()
		convVars[i] = cv
	}
	return c.AddVariables(convVars...)
}

// AddVariables adds one or more variables to the config.
func (c *Config) AddVariables(vars ...*Variable) *Config {
	c.Variables = append(c.Variables, vars...)
	return c
}

// SetContextVariable configures the ContextVariable for this configuration.
func (c *Config) SetContextVariable(ctx *ContextVariable) *Config {
	c.ContextVariable = ctx
	return c
}

// AddFunctionDecls adds one or more functions to the config, converting them to serializable values first.
//
// FunctionDecl inputs are expected to be well-formed.
func (c *Config) AddFunctionDecls(funcs ...*decls.FunctionDecl) *Config {
	convFuncs := make([]*Function, len(funcs))
	for i, fn := range funcs {
		if fn == nil {
			continue
		}
		overloads := make([]*Overload, 0, len(fn.OverloadDecls()))
		for _, o := range fn.OverloadDecls() {
			overloadID := o.ID()
			args := make([]*TypeDesc, 0, len(o.ArgTypes()))
			for _, a := range o.ArgTypes() {
				args = append(args, SerializeTypeDesc(a))
			}
			ret := SerializeTypeDesc(o.ResultType())
			var overload *Overload
			if o.IsMemberFunction() {
				overload = NewMemberOverload(overloadID, args[0], args[1:], ret)
			} else {
				overload = NewOverload(overloadID, args, ret)
			}
			exampleCount := len(o.Examples())
			if exampleCount > 0 {
				overload.Examples = o.Examples()
			}
			overloads = append(overloads, overload)
		}
		cf := NewFunction(fn.Name(), overloads...)
		cf.Description = fn.Description()
		convFuncs[i] = cf
	}
	return c.AddFunctions(convFuncs...)
}

// AddFunctions adds one or more functions to the config.
func (c *Config) AddFunctions(funcs ...*Function) *Config {
	c.Functions = append(c.Functions, funcs...)
	return c
}

// SetStdLib configures the LibrarySubset for the standard library.
func (c *Config) SetStdLib(subset *LibrarySubset) *Config {
	c.StdLib = subset
	return c
}

// AddImports appends a set of imports to the config.
func (c *Config) AddImports(imps ...*Import) *Config {
	c.Imports = append(c.Imports, imps...)
	return c
}

// AddExtensions appends a set of extensions to the config.
func (c *Config) AddExtensions(exts ...*Extension) *Config {
	c.Extensions = append(c.Extensions, exts...)
	return c
}

// AddValidators appends one or more validators to the config.
func (c *Config) AddValidators(vals ...*Validator) *Config {
	c.Validators = append(c.Validators, vals...)
	return c
}

// AddFeatures appends one or more features to the config.
func (c *Config) AddFeatures(feats ...*Feature) *Config {
	c.Features = append(c.Features, feats...)
	return c
}

// AddLimits appends one or more limits to the config.
func (c *Config) AddLimits(limits ...*Limit) *Config {
	c.Limits = append(c.Limits, limits...)
	return c
}

// NewImport returns a serializable import value from the qualified type name.
func NewImport(name string) *Import {
	return &Import{Name: name}
}

// Import represents a type name that will be appreviated by its simple name using
// the cel.Abbrevs() option.
type Import struct {
	Name string `yaml:"name" json:"name" jsonschema_description:"Fully qualified protobuf message or enum name"`
}

// Validate validates the import configuration is well-formed.
func (imp *Import) Validate() error {
	if imp == nil {
		return errors.New("invalid import: nil")
	}
	if imp.Name == "" {
		return errors.New("invalid import: missing type name")
	}
	return nil
}

// NewVariable returns a serializable variable from a name and type definition
func NewVariable(name string, t *TypeDesc) *Variable {
	return NewVariableWithDoc(name, t, "")
}

// NewVariableWithDoc returns a serializable variable from a name, type definition, and doc string.
func NewVariableWithDoc(name string, t *TypeDesc, doc string) *Variable {
	return &Variable{Name: name, TypeDesc: t, Description: doc}
}

// Variable represents a typed variable declaration which will be published via the
// cel.VariableDecls() option.
type Variable struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`

	// Type represents the type declaration for the variable.
	//
	// When serialized, 'type' is used for shorthand specifier string.
	//
	// Use GetType() for getting the effective type.
	Type *TypeDesc `yaml:"type,omitempty" json:"type,omitempty" jsonschema_description:"Type specifier formatted as TypeName or namespace.TypeName with optional type parameters in angle brackets <>"`

	// TypeDesc is an embedded set of fields allowing for the specification of the Variable type.
	*TypeDesc `yaml:",inline"`
}

func (v *Variable) validateTypeSpec() (*types.TypeSpec, error) {
	if v == nil {
		return nil, errors.New("invalid variable: nil")
	}
	if v.Name == "" {
		return nil, errors.New("invalid variable: missing variable name")
	}
	td := v.GetType()
	spec, err := td.canonicalTypeSpec()
	if err != nil {
		return nil, fmt.Errorf("invalid variable %q: %w", v.Name, err)
	}
	if td.IsTypeParam {
		return nil, fmt.Errorf("invalid variable %q: variables cannot be type parameters", v.Name)
	}
	return spec, nil
}

// Validate validates the variable configuration is well-formed.
func (v *Variable) Validate() error {
	_, err := v.validateTypeSpec()
	return err
}

// GetType returns the variable type description.
//
// Note, if both the embedded TypeDesc and the field Type are non-nil, the embedded TypeDesc will
// take precedence.
func (v *Variable) GetType() *TypeDesc {
	if v == nil {
		return nil
	}
	if v.TypeDesc != nil {
		return v.TypeDesc
	}
	if v.Type != nil {
		return v.Type
	}
	return nil
}

// AsCELVariable converts the serializable form of the Variable into a CEL environment declaration.
func (v *Variable) AsCELVariable(tp types.Provider) (*decls.VariableDecl, error) {
	spec, err := v.validateTypeSpec()
	if err != nil {
		return nil, err
	}
	t, err := spec.Resolve(tp)
	if err != nil {
		return nil, fmt.Errorf("invalid variable %q: %w", v.Name, err)
	}
	return decls.NewVariableWithDoc(v.Name, t, v.Description), nil
}

// NewContextVariable returns a serializable context variable with a specific type name.
func NewContextVariable(typeName string) *ContextVariable {
	return &ContextVariable{TypeName: typeName}
}

// ContextVariable represents a structured message whose fields are to be treated as the top-level
// variable identifiers within CEL expressions.
type ContextVariable struct {
	// TypeName represents the fully qualified typename of the context variable.
	// Currently, only protobuf types are supported.
	TypeName string `yaml:"type_name" json:"typeName" jsonschema_description:"Fully qualified protobuf message type name"`
}

// Validate validates the context-variable configuration is well-formed.
func (ctx *ContextVariable) Validate() error {
	if ctx == nil {
		return nil
	}
	if ctx.TypeName == "" {
		return errors.New("invalid context variable: missing type name")
	}
	return nil
}

// NewFunction creates a serializable function and overload set.
func NewFunction(name string, overloads ...*Overload) *Function {
	return &Function{Name: name, Overloads: overloads}
}

// NewFunctionWithDoc creates a serializable function and overload set.
func NewFunctionWithDoc(name, doc string, overloads ...*Overload) *Function {
	return &Function{Name: name, Description: doc, Overloads: overloads}
}

// Function represents the serializable format of a function and its overloads.
type Function struct {
	Name        string      `yaml:"name" json:"name" jsonschema_description:"camelCase function name, either standalone or namespace.functionName"`
	Description string      `yaml:"description,omitempty" json:"description,omitempty"`
	Overloads   []*Overload `yaml:"overloads,omitempty" json:"overloads,omitempty"`
}

func (fn *Function) validateOverloadSpecs() ([]*overloadTypeSpecs, error) {
	if fn == nil {
		return nil, errors.New("invalid function: nil")
	}
	if fn.Name == "" {
		return nil, errors.New("invalid function: missing function name")
	}
	if len(fn.Overloads) == 0 {
		return nil, fmt.Errorf("invalid function %q: missing overloads", fn.Name)
	}
	specs := make([]*overloadTypeSpecs, len(fn.Overloads))
	var errs []error
	for i, o := range fn.Overloads {
		s, err := o.canonicalSpecs()
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid function %q: %w", fn.Name, err))
		} else {
			specs[i] = s
		}
	}
	if len(errs) != 0 {
		return nil, errors.Join(errs...)
	}
	return specs, nil
}

// Validate validates the function configuration is well-formed.
func (fn *Function) Validate() error {
	_, err := fn.validateOverloadSpecs()
	return err
}

// AsCELFunction converts the serializable form of the Function into CEL environment declaration.
func (fn *Function) AsCELFunction(tp types.Provider) (*decls.FunctionDecl, error) {
	specs, err := fn.validateOverloadSpecs()
	if err != nil {
		return nil, err
	}
	opts := make([]decls.FunctionOpt, 0, len(fn.Overloads)+1)
	for i, o := range fn.Overloads {
		opt, err := o.resolveFunctionOption(specs[i], tp)
		opts = append(opts, opt)
		if err != nil {
			return nil, fmt.Errorf("invalid function %q: %w", fn.Name, err)
		}
	}
	if len(fn.Description) != 0 {
		opts = append(opts, decls.FunctionDocs(fn.Description))
	}
	return decls.NewFunction(fn.Name, opts...)
}

// NewOverload returns a new serializable representation of a global overload.
func NewOverload(id string, args []*TypeDesc, ret *TypeDesc, examples ...string) *Overload {
	return &Overload{ID: id, Args: args, Return: ret, Examples: examples}
}

// NewMemberOverload returns a new serializable representation of a member (receiver) overload.
func NewMemberOverload(id string, target *TypeDesc, args []*TypeDesc, ret *TypeDesc, examples ...string) *Overload {
	return &Overload{ID: id, Target: target, Args: args, Return: ret, Examples: examples}
}

// Overload represents the serializable format of a function overload.
type Overload struct {
	ID       string      `yaml:"id" json:"id" jsonschema_description:"Overload ID formatted as function_name_type1_..._typeN or target_type_function_name_type1_..._typeN"`
	Examples []string    `yaml:"examples,omitempty" json:"examples,omitempty"`
	Target   *TypeDesc   `yaml:"target,omitempty" json:"target,omitempty" jsonschema_description:"Receiver type specifier for member functions"`
	Args     []*TypeDesc `yaml:"args,omitempty" json:"args,omitempty"`
	Return   *TypeDesc   `yaml:"return,omitempty" json:"return,omitempty"`
}

type overloadTypeSpecs struct {
	target *types.TypeSpec
	args   []*types.TypeSpec
	ret    *types.TypeSpec
}

func (od *Overload) canonicalSpecs() (*overloadTypeSpecs, error) {
	if od == nil {
		return nil, errors.New("invalid overload: nil")
	}
	if od.ID == "" {
		return nil, errors.New("invalid overload: missing overload id")
	}
	specs := &overloadTypeSpecs{
		args: make([]*types.TypeSpec, len(od.Args)),
	}
	var errs []error
	if od.Target != nil {
		target, err := od.Target.canonicalTypeSpec()
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid overload %q target: %w", od.ID, err))
		} else {
			specs.target = target
		}
	}
	for i, arg := range od.Args {
		argSpec, err := arg.canonicalTypeSpec()
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid overload %q arg[%d]: %w", od.ID, i, err))
		} else {
			specs.args[i] = argSpec
		}
	}
	ret, err := od.Return.canonicalTypeSpec()
	if err != nil {
		errs = append(errs, fmt.Errorf("invalid overload %q return: %w", od.ID, err))
	} else {
		specs.ret = ret
	}
	if len(errs) != 0 {
		return nil, errors.Join(errs...)
	}
	return specs, nil
}

// Validate validates the overload configuration is well-formed.
func (od *Overload) Validate() error {
	_, err := od.canonicalSpecs()
	return err
}

// AsFunctionOption converts the serializable form of the Overload into a function declaration option.
func (od *Overload) AsFunctionOption(tp types.Provider) (decls.FunctionOpt, error) {
	specs, err := od.canonicalSpecs()
	if err != nil {
		return nil, err
	}
	return od.resolveFunctionOption(specs, tp)
}

func (od *Overload) resolveFunctionOption(specs *overloadTypeSpecs, tp types.Provider) (decls.FunctionOpt, error) {
	args := make([]*types.Type, len(specs.args))
	var errs []error
	for i, a := range specs.args {
		var err error
		args[i], err = a.Resolve(tp)
		if err != nil {
			errs = append(errs, err)
		}
	}
	result, err := specs.ret.Resolve(tp)
	if err != nil {
		errs = append(errs, err)
	}
	if specs.target != nil {
		t, err := specs.target.Resolve(tp)
		if err != nil {
			errs = append(errs, err)
		}
		args = append([]*types.Type{t}, args...)
	}
	if len(errs) != 0 {
		return nil, errors.Join(errs...)
	}
	if specs.target != nil {
		return decls.MemberOverload(od.ID, args, result, decls.OverloadExamples(od.Examples...)), nil
	}
	return decls.Overload(od.ID, args, result, decls.OverloadExamples(od.Examples...)), nil
}

// NewExtension creates a serializable Extension from a name and version string.
func NewExtension(name string, version uint32) *Extension {
	versionString := "latest"
	if version < math.MaxUint32 {
		versionString = strconv.FormatUint(uint64(version), 10)
	}
	return &Extension{
		Name:    name,
		Version: versionString,
	}
}

// Extension represents a named and optionally versioned extension library configured in the environment.
type Extension struct {
	// Name is either the LibraryName() or some short-hand simple identifier which is understood by the config-handler.
	Name string `yaml:"name" json:"name"`

	// Version may either be an unsigned long value or the string 'latest'. If empty, the value is treated as '0'.
	Version string `yaml:"version,omitempty" json:"version,omitempty" jsonschema_description:"Extension version number or 'latest'"`

	// Config represents an optional map-based configuration object for the extension library.
	//
	// Note: the map-keys must directly correspond to the configuration options understood by the
	// extension factory, and should only use primitive scalar types as values at this time.
	Config map[string]any `yaml:"config,omitempty" json:"config,omitempty" jsonschema_description:"Extension-specific configuration key-value pairs"`

	// Subset indicates a subset of the macros and functions supported by the extension library.
	Subset *LibrarySubset `yaml:"subset,omitempty" json:"subset,omitempty" jsonschema_description:"Extension library macro and function subset configuration"`
}

// Validate validates the extension configuration is well-formed.
func (e *Extension) Validate() error {
	if _, err := e.VersionNumber(); err != nil {
		return err
	}
	return e.Subset.Validate()
}

// SetConfig sets the map key-value pairs associated with this extension's configuration.
func (e *Extension) SetConfig(config map[string]any) *Extension {
	e.Config = config
	return e
}

// ConfigValue retrieves the value associated with the config key name, if one exists.
func (e *Extension) ConfigValue(name string) (any, bool) {
	if e == nil {
		return nil, false
	}
	value, found := e.Config[name]
	return value, found
}

// SetSubset configures the LibrarySubset for this extension.
func (e *Extension) SetSubset(subset *LibrarySubset) *Extension {
	e.Subset = subset
	return e
}

// VersionNumber returns the parsed version string, or an error if the version cannot be parsed.
func (e *Extension) VersionNumber() (uint32, error) {
	if e == nil {
		return 0, fmt.Errorf("invalid extension: nil")
	}
	if e.Name == "" {
		return 0, fmt.Errorf("invalid extension: missing name")
	}
	if e.Version == "latest" {
		return math.MaxUint32, nil
	}
	if e.Version == "" {
		return 0, nil
	}
	ver, err := strconv.ParseUint(e.Version, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid extension %q version: %w", e.Name, err)
	}
	return uint32(ver), nil
}

// NewLibrarySubset returns an empty library subsetting config which permits all library features.
func NewLibrarySubset() *LibrarySubset {
	return &LibrarySubset{}
}

// LibrarySubset indicates a subset of the macros and function supported by a subsettable library.
type LibrarySubset struct {
	// Disabled indicates whether the library has been disabled, typically only used for
	// default-enabled libraries like stdlib.
	Disabled bool `yaml:"disabled,omitempty" json:"disabled,omitempty"`

	// DisableMacros disables macros for the given library.
	DisableMacros bool `yaml:"disable_macros,omitempty" json:"disableMacros,omitempty"`

	// IncludeMacros specifies a set of macro function names to include in the subset.
	IncludeMacros []string `yaml:"include_macros,omitempty" json:"includeMacros,omitempty"`

	// ExcludeMacros specifies a set of macro function names to exclude from the subset.
	// Note: if IncludeMacros is non-empty, then ExcludeFunctions is ignored.
	ExcludeMacros []string `yaml:"exclude_macros,omitempty" json:"excludeMacros,omitempty"`

	// IncludeFunctions specifies a set of functions to include in the subset.
	//
	// Note: the overloads specified in the subset need only specify their ID.
	// Note: if IncludeFunctions is non-empty, then ExcludeFunctions is ignored.
	IncludeFunctions []*Function `yaml:"include_functions,omitempty" json:"includeFunctions,omitempty" jsonschema_description:"Functions and optional overload IDs to include"`

	// ExcludeFunctions specifies the set of functions to exclude from the subset.
	//
	// Note: the overloads specified in the subset need only specify their ID.
	ExcludeFunctions []*Function `yaml:"exclude_functions,omitempty" json:"excludeFunctions,omitempty" jsonschema_description:"Functions and optional overload IDs to exclude"`
}

// Validate validates the library configuration is well-formed.
//
// For example, setting both the IncludeMacros and ExcludeMacros together could be confusing
// and create a broken expectation, likewise for IncludeFunctions and ExcludeFunctions.
func (lib *LibrarySubset) Validate() error {
	if lib == nil {
		return nil
	}
	var errs []error
	if len(lib.IncludeMacros) != 0 && len(lib.ExcludeMacros) != 0 {
		errs = append(errs, errors.New("invalid subset: cannot both include and exclude macros"))
	}
	if len(lib.IncludeFunctions) != 0 && len(lib.ExcludeFunctions) != 0 {
		errs = append(errs, errors.New("invalid subset: cannot both include and exclude functions"))
	}
	return errors.Join(errs...)
}

// SubsetFunction produces a function declaration which matches the supported subset, or nil
// if the function is not supported by the LibrarySubset.
//
// For IncludeFunctions, if the function does not specify a set of overloads to include, the
// whole function definition is included. If overloads are set, then a new function which
// includes only the specified overloads is produced.
//
// For ExcludeFunctions, if the function does not specify a set of overloads to exclude, the
// whole function definition is excluded. If overloads are set, then a new function which
// includes only the permitted overloads is produced.
func (lib *LibrarySubset) SubsetFunction(fn *decls.FunctionDecl) (*decls.FunctionDecl, bool) {
	// When lib is null, it should indicate that all values are included in the subset.
	if lib == nil {
		return fn, true
	}
	if lib.Disabled {
		return nil, false
	}
	if len(lib.IncludeFunctions) != 0 {
		for _, include := range lib.IncludeFunctions {
			if include.Name != fn.Name() {
				continue
			}
			if len(include.Overloads) == 0 {
				return fn, true
			}
			overloadIDs := make([]string, len(include.Overloads))
			for i, o := range include.Overloads {
				overloadIDs[i] = o.ID
			}
			return fn.Subset(decls.IncludeOverloads(overloadIDs...)), true
		}
		return nil, false
	}
	if len(lib.ExcludeFunctions) != 0 {
		for _, exclude := range lib.ExcludeFunctions {
			if exclude.Name != fn.Name() {
				continue
			}
			if len(exclude.Overloads) == 0 {
				return nil, false
			}
			overloadIDs := make([]string, len(exclude.Overloads))
			for i, o := range exclude.Overloads {
				overloadIDs[i] = o.ID
			}
			return fn.Subset(decls.ExcludeOverloads(overloadIDs...)), true
		}
		return fn, true
	}
	return fn, true
}

// SubsetMacro indicates whether the macro function should be included in the library subset.
func (lib *LibrarySubset) SubsetMacro(macroFunction string) bool {
	// When lib is null, it should indicate that all values are included in the subset.
	if lib == nil {
		return true
	}
	if lib.Disabled || lib.DisableMacros {
		return false
	}
	if len(lib.IncludeMacros) != 0 {
		return slices.Contains(lib.IncludeMacros, macroFunction)
	}
	if len(lib.ExcludeMacros) != 0 {
		return !slices.Contains(lib.ExcludeMacros, macroFunction)
	}
	return true
}

// SetDisabled disables or enables the library.
func (lib *LibrarySubset) SetDisabled(value bool) *LibrarySubset {
	lib.Disabled = value
	return lib
}

// SetDisableMacros disables the macros for the library.
func (lib *LibrarySubset) SetDisableMacros(value bool) *LibrarySubset {
	lib.DisableMacros = value
	return lib
}

// AddIncludedMacros allow-lists one or more macros by function name.
//
// Note, this option will override any excluded macros.
func (lib *LibrarySubset) AddIncludedMacros(macros ...string) *LibrarySubset {
	lib.IncludeMacros = append(lib.IncludeMacros, macros...)
	return lib
}

// AddExcludedMacros deny-lists one or more macros by function name.
func (lib *LibrarySubset) AddExcludedMacros(macros ...string) *LibrarySubset {
	lib.ExcludeMacros = append(lib.ExcludeMacros, macros...)
	return lib
}

// AddIncludedFunctions allow-lists one or more functions from the subset.
//
// Note, this option will override any excluded functions.
func (lib *LibrarySubset) AddIncludedFunctions(funcs ...*Function) *LibrarySubset {
	lib.IncludeFunctions = append(lib.IncludeFunctions, funcs...)
	return lib
}

// AddExcludedFunctions deny-lists one or more functions from the subset.
func (lib *LibrarySubset) AddExcludedFunctions(funcs ...*Function) *LibrarySubset {
	lib.ExcludeFunctions = append(lib.ExcludeFunctions, funcs...)
	return lib
}

// NewValidator returns a named Validator instance.
func NewValidator(name string) *Validator {
	return &Validator{Name: name}
}

// Validator represents a named validator with an optional map-based configuration object.
//
// Note: the map-keys must directly correspond to the internal representation of the original
// validator, and should only use primitive scalar types as values at this time.
type Validator struct {
	Name   string         `yaml:"name" json:"name"`
	Config map[string]any `yaml:"config,omitempty" json:"config,omitempty"`
}

// Validate validates the configuration of the validator object.
func (v *Validator) Validate() error {
	if v == nil {
		return errors.New("invalid validator: nil")
	}
	if v.Name == "" {
		return errors.New("invalid validator: missing name")
	}
	return nil
}

// SetConfig sets the set of map key-value pairs associated with this validator's configuration.
func (v *Validator) SetConfig(config map[string]any) *Validator {
	v.Config = config
	return v
}

// ConfigValue retrieves the value associated with the config key name, if one exists.
func (v *Validator) ConfigValue(name string) (any, bool) {
	if v == nil {
		return nil, false
	}
	value, found := v.Config[name]
	return value, found
}

// NewFeature creates a new feature flag with a boolean enablement flag.
func NewFeature(name string, enabled bool) *Feature {
	return &Feature{Name: name, Enabled: enabled}
}

// Feature represents a named boolean feature flag supported by CEL.
type Feature struct {
	Name    string `yaml:"name" json:"name"`
	Enabled bool   `yaml:"enabled" json:"enabled"`
}

// Validate validates whether the feature is well-configured.
func (feat *Feature) Validate() error {
	if feat == nil {
		return errors.New("invalid feature: nil")
	}
	if feat.Name == "" {
		return errors.New("invalid feature: missing name")
	}
	return nil
}

// Limit represents a named limit in the CEL environment. This is used to control
// the complexity tolerated before failing parsing, type checking, or planning.
type Limit struct {
	Name  string `yaml:"name" json:"name"`
	Value int    `yaml:"value" json:"value"`
}

// NewLimit creates a new limit.
func NewLimit(name string, value int) *Limit {
	return &Limit{name, value}
}

// Validate validates a limit.
func (l *Limit) Validate() error {
	if l == nil {
		return errors.New("invalid limit: nil")
	}
	if l.Name == "" {
		return errors.New("invalid limit: missing name")
	}
	return nil
}

// NewTypeDesc describes a simple or complex type with parameters.
func NewTypeDesc(typeName string, params ...*TypeDesc) *TypeDesc {
	return &TypeDesc{TypeName: typeName, Params: params}
}

// NewTypeParam describe a type-param type.
func NewTypeParam(paramName string) *TypeDesc {
	return &TypeDesc{TypeName: paramName, IsTypeParam: true}
}

// TypeDesc represents the serializable format of a CEL *types.Type value.
type TypeDesc struct {
	TypeName    string      `yaml:"type_name" json:"typeName"`
	Params      []*TypeDesc `yaml:"params,omitempty" json:"params,omitempty"`
	IsTypeParam bool        `yaml:"is_type_param,omitempty" json:"isTypeParam,omitempty"`
}

// String implements the strings.Stringer interface method.
func (td *TypeDesc) String() string {
	ps := make([]string, len(td.Params))
	for i, p := range td.Params {
		ps[i] = p.String()
	}
	typeName := td.TypeName
	if len(ps) != 0 {
		typeName = fmt.Sprintf("%s(%s)", typeName, strings.Join(ps, ","))
	}
	return typeName
}

func typeSpecToTypeDesc(spec *types.TypeSpec) *TypeDesc {
	if spec == nil {
		return nil
	}
	if spec.IsTypeParam() {
		return NewTypeParam(spec.Name())
	}
	specParams := spec.Params()
	var params []*TypeDesc
	if len(specParams) > 0 {
		params = make([]*TypeDesc, len(specParams))
		for i, p := range specParams {
			params[i] = typeSpecToTypeDesc(p)
		}
	}
	return NewTypeDesc(spec.Name(), params...)
}

const maxTypeDescDepth = 128

func (td *TypeDesc) toTypeSpec() (*types.TypeSpec, error) {
	return td.toTypeSpecDepth(1)
}

func (td *TypeDesc) toTypeSpecDepth(depth int) (*types.TypeSpec, error) {
	if depth > maxTypeDescDepth {
		return nil, errors.New("invalid type: Invalid type signature: nesting depth exceeds maximum")
	}
	if td == nil {
		return nil, errors.New("invalid type: nil")
	}
	if td.TypeName == "" {
		return nil, errors.New("invalid type: missing type name")
	}
	if td.IsTypeParam {
		if len(td.Params) != 0 {
			return nil, errors.New("invalid type: param type cannot have parameters")
		}
		return types.NewTypeParamSpec(td.TypeName), nil
	}
	var params []*types.TypeSpec
	if len(td.Params) > 0 {
		params = make([]*types.TypeSpec, len(td.Params))
		for i, p := range td.Params {
			ps, err := p.toTypeSpecDepth(depth + 1)
			if err != nil {
				return nil, err
			}
			params[i] = ps
		}
	}
	return types.NewTypeSpec(td.TypeName, params...), nil
}

func (td *TypeDesc) canonicalTypeSpec() (*types.TypeSpec, error) {
	spec, err := td.toTypeSpec()
	if err != nil {
		return nil, err
	}
	canonical, err := spec.Normalize()
	if err != nil {
		return nil, fmt.Errorf("invalid type: %w", err)
	}
	return canonical, nil
}

func (td *TypeDesc) normalize() {
	if td == nil || td.TypeName == "" || td.IsTypeParam {
		return
	}
	if len(td.Params) == 0 {
		canonical, err := types.NewTypeSpec(td.TypeName).Normalize()
		if err != nil {
			return
		}
		if canonical.Name() != td.TypeName || len(canonical.Params()) > 0 {
			*td = *typeSpecToTypeDesc(canonical)
		}
		return
	}
	if td.TypeName == "type" && len(td.Params) == 1 {
		p := td.Params[0]
		if p != nil && !p.IsTypeParam && p.TypeName == "dyn" && len(p.Params) == 0 {
			td.Params = nil
		}
	}
}

// Validate validates the type configuration is well-formed.
func (td *TypeDesc) Validate() error {
	_, err := td.canonicalTypeSpec()
	return err
}

func formatSpecifierFallback(td *TypeDesc, sb *strings.Builder) {
	if td == nil {
		return
	}
	if td.IsTypeParam {
		sb.WriteRune('~')
		sb.WriteString(td.TypeName)
		return
	}
	sb.WriteString(td.TypeName)
	l := len(td.Params)
	if l < 1 {
		return
	}
	sb.WriteRune('<')
	for i, p := range td.Params {
		formatSpecifierFallback(p, sb)
		if i < l-1 {
			sb.WriteByte(',')
		}
	}
	sb.WriteRune('>')
}

// SpecifierFormat returns the canonical type signature representation of the type, e.g. "map<string,int>".
func (td *TypeDesc) SpecifierFormat() string {
	if td == nil {
		return ""
	}
	if spec, err := td.toTypeSpec(); err == nil {
		if formatted, err := types.FormatTypeSpec(spec); err == nil {
			return formatted
		}
	}
	var sb strings.Builder
	formatSpecifierFallback(td, &sb)
	return sb.String()
}

// AsCELType converts the serializable object to a *types.Type value.
func (td *TypeDesc) AsCELType(tp types.Provider) (*types.Type, error) {
	spec, err := td.canonicalTypeSpec()
	if err != nil {
		return nil, err
	}
	return spec.Resolve(tp)
}

// SerializeTypeDesc converts a CEL native *types.Type to a serializable TypeDesc.
func SerializeTypeDesc(t *types.Type) *TypeDesc {
	if spec, err := types.TypeToTypeSpec(t); err == nil {
		return typeSpecToTypeDesc(spec)
	}
	// Special types that cannot be represented in canonical type signatures.
	if t == nil {
		return NewTypeDesc("*unspecified type*")
	}
	typeName := t.TypeName()
	switch t.Kind() {
	case types.ErrorKind:
		typeName = "*error*"
	case types.UnknownKind:
		typeName = "*unknown*"
	case types.UnspecifiedKind:
		typeName = "*unspecified type*"
	}
	var params []*TypeDesc
	for _, p := range t.Parameters() {
		params = append(params, SerializeTypeDesc(p))
	}
	return NewTypeDesc(typeName, params...)
}
