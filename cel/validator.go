// Copyright 2023 Google LLC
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

package cel

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/env"
	"cel.dev/cel-go/common/overloads"
	"cel.dev/cel-go/common/types"
)

const (
	durationValidatorName              = "cel.validator.duration"
	regexValidatorName                 = "cel.validator.matches"
	timestampValidatorName             = "cel.validator.timestamp"
	homogeneousValidatorName           = "cel.validator.homogeneous_literals"
	nestingLimitValidatorName          = "cel.validator.comprehension_nesting_limit"
	bindNestingLimitValidatorName      = "cel.validator.bind_nesting_limit"
	regexProgramSizeLimitValidatorName = "cel.validator.regex_program_size_limit"

	// HomogeneousAggregateLiteralExemptFunctions is the ValidatorConfig key used to configure
	// the set of function names which are exempt from homogeneous type checks. The expected type
	// is a string list of function names.
	//
	// As an example, the `<string>.format([args])` call expects the input arguments list to be
	// comprised of a variety of types which correspond to the types expected by the format control
	// clauses; however, all other uses of a mixed element type list, would be unexpected.
	HomogeneousAggregateLiteralExemptFunctions = homogeneousValidatorName + ".exempt"

	// DefaultComprehensionNestingLimit is the comprehension nesting limit configured by default on
	// all environments created with NewEnv or NewCustomEnv. It bounds the number of comprehensions
	// on any path through an expression, whether nested or chained:
	//
	//   - A comprehension is nested within another when it appears in the loop body of the other:
	//     its loop condition, loop step, or result, as in xs.all(x, ys.exists(y, x == y)).
	//   - A comprehension is chained to another when it appears in the iteration range or
	//     accumulator initializer of the other, as in xs.filter(...).map(...).
	//
	// Both count, since a chained stage can multiply the size of its input as a nested
	// comprehension does, as in xs.map(x, xs).flatten(). Comprehensions with an empty iteration
	// range, such as cel.bind(), do not count toward the limit.
	//
	// Override it with ASTValidators(ValidateComprehensionNestingLimit(n)) when creating or
	// extending an environment. Setting a limit of -1 disables the check and restores the behavior
	// prior to the introduction of this default; however, setting an explicit limit is strongly
	// encouraged as deeply nested comprehensions can take high polynomial time to evaluate.
	//
	// The default accommodates the deeper comprehension nesting seen in practice.
	DefaultComprehensionNestingLimit = 5

	// DefaultBindNestingLimit is the local variable nesting limit configured by default on all
	// environments created with NewEnv or NewCustomEnv. Local variables are introduced by
	// cel.bind(), and by macros which bind intermediate values, such as optMap(), optFlatMap(), and
	// sortBy(). The limit bounds the number of local variables on any path through an expression,
	// whether nested, where a variable appears in the expression another variable is in scope for,
	// or chained, where it appears in the value bound to another, as in chained optMap() calls.
	//
	// Each call the user writes counts once. Some macros bind a hidden variable internally, named
	// with a leading '@' which the CEL grammar does not permit in an identifier, such as the input
	// of sortBy(), which counts like any other local variable. optMap() and optFlatMap() on a
	// computed receiver bind both a hidden variable, @target, and the user's variable, whose value
	// reads @target; the user's variable belongs to the same call and does not count again.
	//
	// Override it with ASTValidators(ValidateBindNestingLimit(n)) when creating or extending an
	// environment. Setting a limit of -1 disables the check and restores the behavior prior to the
	// introduction of this default; however, setting an explicit limit is strongly encouraged.
	//
	// The local variable limit applies to the expressions users write. It is not applied when a
	// StaticOptimizer rechecks its output, since optimizers such as inlining may introduce local
	// variables of their own.
	DefaultBindNestingLimit = 5
)

// defaultValidators returns the ASTValidators configured on every new environment.
func defaultValidators() []ASTValidator {
	return []ASTValidator{
		ValidateComprehensionNestingLimit(DefaultComprehensionNestingLimit),
		ValidateBindNestingLimit(DefaultBindNestingLimit),
	}
}

var (
	astValidatorFactoriesOnce sync.Once
	astValidatorFactoriesMap  map[string]ASTValidatorFactory
)

func astValidatorFactories() map[string]ASTValidatorFactory {
	astValidatorFactoriesOnce.Do(initASTValidatorFactories)
	return astValidatorFactoriesMap
}

func initASTValidatorFactories() {
	astValidatorFactoriesMap = map[string]ASTValidatorFactory{
		nestingLimitValidatorName: func(val *env.Validator) (ASTValidator, error) {
			limit, err := validatorIntConfig(val, "limit")
			if err != nil {
				return nil, err
			}
			return ValidateComprehensionNestingLimit(limit), nil
		},
		bindNestingLimitValidatorName: func(val *env.Validator) (ASTValidator, error) {
			limit, err := validatorIntConfig(val, "limit")
			if err != nil {
				return nil, err
			}
			return ValidateBindNestingLimit(limit), nil
		},
		regexProgramSizeLimitValidatorName: func(val *env.Validator) (ASTValidator, error) {
			limit, err := validatorIntConfig(val, "limit")
			if err != nil {
				return nil, err
			}
			return ValidateRegexProgramSizeLimit(limit), nil
		},
		durationValidatorName: func(*env.Validator) (ASTValidator, error) {
			return ValidateDurationLiterals(), nil
		},
		regexValidatorName: func(*env.Validator) (ASTValidator, error) {
			return ValidateRegexLiterals(), nil
		},
		timestampValidatorName: func(*env.Validator) (ASTValidator, error) {
			return ValidateTimestampLiterals(), nil
		},
		homogeneousValidatorName: func(*env.Validator) (ASTValidator, error) {
			return ValidateHomogeneousAggregateLiterals(), nil
		},
	}
}

// ASTValidatorFactory creates an ASTValidator as configured by the input map
type ASTValidatorFactory func(*env.Validator) (ASTValidator, error)

// ASTValidators configures a set of ASTValidator instances into the target environment.
//
// Validators are applied in the order in which they are specified.
// If an ASTValidator with the same name is already configured, it will be replaced.
func ASTValidators(validators ...ASTValidator) EnvOption {
	return func(e *Env) (*Env, error) {
		for _, v := range validators {
			found := false
			for i, existing := range e.validators {
				if existing.Name() == v.Name() {
					e.validators[i] = v
					found = true
					break
				}
			}
			if !found {
				e.validators = append(e.validators, v)
			}
		}
		return e, nil
	}
}

// ASTValidator defines a singleton interface for validating a type-checked Ast against an environment.
//
// Note: the Issues argument is mutable in the sense that it is intended to collect errors which will be
// reported to the caller.
type ASTValidator interface {
	// Name returns the name of the validator. Names must be unique.
	Name() string

	// Validate validates a given Ast within an Environment and collects a set of potential issues.
	//
	// The ValidatorConfig is generated from the set of ASTValidatorConfigurer instances prior to
	// the invocation of the Validate call. The expectation is that the validator configuration
	// is created in sequence and immutable once provided to the Validate call.
	//
	// See individual validators for more information on their configuration keys and configuration
	// properties.
	Validate(*Env, ValidatorConfig, *ast.AST, *Issues)
}

// ConfigurableASTValidator supports conversion of an object to an `env.Validator` instance used for
// YAML serialization.
type ConfigurableASTValidator interface {
	// ToConfig converts the internal configuration of an ASTValidator into an env.Validator instance
	// which minimally must include the validator name, but may also include a map[string]any config
	// object to be serialized to YAML. The string keys represent the configuration parameter name,
	// and the any value must mirror the internally supported type associated with the config key.
	//
	// Note: only primitive CEL types are supported by CEL validators at this time.
	ToConfig() *env.Validator
}

// ValidatorConfig provides an accessor method for querying validator configuration state.
type ValidatorConfig interface {
	GetOrDefault(name string, value any) any
}

// MutableValidatorConfig provides mutation methods for querying and updating validator configuration
// settings.
type MutableValidatorConfig interface {
	ValidatorConfig
	Set(name string, value any) error
}

// ASTValidatorConfigurer indicates that this object, currently expected to be an ASTValidator,
// participates in validator configuration settings.
//
// This interface may be split from the expectation of being an ASTValidator instance in the future.
type ASTValidatorConfigurer interface {
	Configure(MutableValidatorConfig) error
}

// validatorConfig implements the ValidatorConfig and MutableValidatorConfig interfaces.
type validatorConfig struct {
	data map[string]any
}

// newValidatorConfig initializes the validator config with default values for core CEL validators.
func newValidatorConfig() *validatorConfig {
	return &validatorConfig{
		data: map[string]any{
			HomogeneousAggregateLiteralExemptFunctions: []string{},
		},
	}
}

// GetOrDefault returns the configured value for the name, if present, else the input default value.
//
// Note, the type-agreement between the input default and configured value is not checked on read.
func (config *validatorConfig) GetOrDefault(name string, value any) any {
	v, found := config.data[name]
	if !found {
		return value
	}
	return v
}

// Set configures a validator option with the given name and value.
//
// If the value had previously been set, the new value must have the same reflection type as the old one,
// or the call will error.
func (config *validatorConfig) Set(name string, value any) error {
	v, found := config.data[name]
	if found && reflect.TypeOf(v) != reflect.TypeOf(value) {
		return fmt.Errorf("incompatible configuration type for %s, got %T, wanted %T", name, value, v)
	}
	config.data[name] = value
	return nil
}

// ExtendedValidations collects a set of common AST validations which reduce the likelihood of runtime errors.
//
// - Validate duration and timestamp literals
// - Ensure regex strings are valid
// - Disable mixed type list and map literals
func ExtendedValidations() EnvOption {
	return ASTValidators(
		ValidateDurationLiterals(),
		ValidateTimestampLiterals(),
		ValidateRegexLiterals(),
		ValidateHomogeneousAggregateLiterals(),
	)
}

// ValidateDurationLiterals ensures that duration literal arguments are valid immediately after type-check.
func ValidateDurationLiterals() ASTValidator {
	return newFormatValidator(overloads.TypeConvertDuration, 0, evalCall)
}

// ValidateTimestampLiterals ensures that timestamp literal arguments are valid immediately after type-check.
func ValidateTimestampLiterals() ASTValidator {
	return newFormatValidator(overloads.TypeConvertTimestamp, 0, evalCall)
}

// ValidateRegexLiterals ensures that regex patterns are validated after type-check.
func ValidateRegexLiterals() ASTValidator {
	return newFormatValidator(overloads.Matches, 0, compileRegex)
}

// ValidateHomogeneousAggregateLiterals checks that all list and map literals entries have the same types, i.e.
// no mixed list element types or mixed map key or map value types.
//
// Note: the string format call relies on a mixed element type list for ease of use, so this check skips all
// literals which occur within string format calls.
func ValidateHomogeneousAggregateLiterals() ASTValidator {
	return homogeneousAggregateLiteralValidator{}
}

// ValidateComprehensionNestingLimit ensures that the number of comprehensions on any path through an
// expression, whether nested or chained, does not exceed the specified limit.
//
// This validator can be useful for preventing arbitrarily nested comprehensions which can take high polynomial
// time to complete.
//
// A comprehension is nested within another when it appears in the loop condition, loop step, or result of
// the other, and chained to another when it appears in the iteration range or accumulator initializer of the
// other, as in xs.filter(...).map(...). Both count toward the limit. Each violation is reported once, at the
// comprehension where the limit is first exceeded.
//
// Note, this limit does not apply to comprehensions with an empty iteration range, as these comprehensions have
// no actual looping cost. The cel.bind() utilizes the comprehension structure to perform local variable
// assignments and supplies an empty iteration range, so they won't count against the nesting limit either.
//
// A limit of -1 (or any negative value) disables the check, while a limit of zero disallows
// comprehensions entirely.
// Environments are configured with DefaultComprehensionNestingLimit unless overridden.
func ValidateComprehensionNestingLimit(limit int) ASTValidator {
	return nestingLimitValidator{limit: limit}
}

// ValidateBindNestingLimit ensures that the number of local variables on any path through an
// expression, whether nested or chained, does not exceed the specified limit.
//
// Local variables are introduced by cel.bind(), and by macros which bind intermediate values, such as
// optMap(), optFlatMap(), and sortBy(). A local variable is nested within another when it appears in the
// expression the other variable is in scope for, and chained to another when it appears in the value bound
// to the other, as in chained optMap() calls. Both count toward the limit, and each call the user writes
// counts once, even when its expansion also binds a hidden variable. See DefaultBindNestingLimit. Each
// violation is reported once, at the local variable where the limit is first exceeded.
//
// A limit of -1 (or any negative value) disables the check, while a limit of zero disallows
// local variables entirely.
// Environments are configured with DefaultBindNestingLimit unless overridden.
func ValidateBindNestingLimit(limit int) ASTValidator {
	return bindNestingLimitValidator{limit: limit}
}

// ValidateRegexProgramSizeLimit ensures that regex pattern literals do not exceed the specified regex program size limit.
func ValidateRegexProgramSizeLimit(limit int) ASTValidator {
	return regexProgramSizeLimitValidator{limit: limit}
}

type argChecker func(env *Env, call, arg ast.Expr) error

func newFormatValidator(funcName string, argNum int, check argChecker) formatValidator {
	return formatValidator{
		funcName: funcName,
		check:    check,
		argNum:   argNum,
	}
}

type formatValidator struct {
	funcName string
	argNum   int
	check    argChecker
}

// Name returns the unique name of this function format validator.
func (v formatValidator) Name() string {
	return fmt.Sprintf("cel.validator.%s", v.funcName)
}

// ToConfig converts the ASTValidator to an env.Validator specifying the validator name.
func (v formatValidator) ToConfig() *env.Validator {
	return env.NewValidator(v.Name())
}

// Validate searches the AST for uses of a given function name with a constant argument and performs a check
// on whether the argument is a valid literal value.
func (v formatValidator) Validate(e *Env, _ ValidatorConfig, a *ast.AST, iss *Issues) {
	root := ast.NavigateAST(a)
	funcCalls := ast.MatchDescendants(root, ast.FunctionMatcher(v.funcName))
	for _, call := range funcCalls {
		c := call.AsCall()
		argNum := v.argNum
		if v.funcName == overloads.Matches && !c.IsMemberFunction() {
			argNum++
		}
		callArgs := c.Args()
		if len(callArgs) <= argNum {
			continue
		}
		litArg := callArgs[argNum]
		if litArg.Kind() != ast.LiteralKind {
			continue
		}
		if err := v.check(e, call, litArg); err != nil {
			iss.ReportErrorAtID(litArg.ID(), "invalid %s argument: %v", v.funcName, err)
		}
	}
}

func evalCall(env *Env, call, arg ast.Expr) error {
	ast := &Ast{impl: ast.NewAST(call, ast.NewSourceInfo(nil))}
	prg, err := env.Program(ast, BypassAsyncProtection())
	if err != nil {
		return err
	}
	_, _, err = prg.Eval(NoVars())
	return err
}

func compileRegex(_ *Env, _, arg ast.Expr) error {
	pattern := arg.AsLiteral().Value().(string)
	_, err := regexp.Compile(pattern)
	return err
}

type homogeneousAggregateLiteralValidator struct{}

// Name returns the unique name of the homogeneous type validator.
func (homogeneousAggregateLiteralValidator) Name() string {
	return homogeneousValidatorName
}

// ToConfig converts the ASTValidator to an env.Validator specifying the validator name.
func (v homogeneousAggregateLiteralValidator) ToConfig() *env.Validator {
	return env.NewValidator(v.Name())
}

// Validate validates that all lists and map literals have homogeneous types, i.e. don't contain dyn types.
//
// This validator makes an exception for list and map literals which occur at any level of nesting within
// string format calls.
func (v homogeneousAggregateLiteralValidator) Validate(_ *Env, c ValidatorConfig, a *ast.AST, iss *Issues) {
	var exemptedFunctions []string
	exemptedFunctions = c.GetOrDefault(HomogeneousAggregateLiteralExemptFunctions, exemptedFunctions).([]string)
	root := ast.NavigateAST(a)
	listExprs := ast.MatchDescendants(root, ast.KindMatcher(ast.ListKind))
	for _, listExpr := range listExprs {
		if inExemptFunction(listExpr, exemptedFunctions) {
			continue
		}
		l := listExpr.AsList()
		elements := l.Elements()
		optIndices := l.OptionalIndices()
		var elemType *Type
		for i, e := range elements {
			et := a.GetType(e.ID())
			if isOptionalIndex(i, optIndices) {
				et = maybeUnwrapOptional(et)
			}
			if elemType == nil {
				elemType = et
				continue
			}
			if !elemType.IsEquivalentType(et) {
				v.typeMismatch(iss, e.ID(), elemType, et)
				break
			}
		}
	}
	mapExprs := ast.MatchDescendants(root, ast.KindMatcher(ast.MapKind))
	for _, mapExpr := range mapExprs {
		if inExemptFunction(mapExpr, exemptedFunctions) {
			continue
		}
		m := mapExpr.AsMap()
		entries := m.Entries()
		var keyType, valType *Type
		for _, e := range entries {
			mapEntry := e.AsMapEntry()
			key, val := mapEntry.Key(), mapEntry.Value()
			kt, vt := a.GetType(key.ID()), a.GetType(val.ID())
			if mapEntry.IsOptional() {
				vt = maybeUnwrapOptional(vt)
			}
			if keyType == nil && valType == nil {
				keyType, valType = kt, vt
				continue
			}
			if !keyType.IsEquivalentType(kt) {
				v.typeMismatch(iss, key.ID(), keyType, kt)
			}
			if !valType.IsEquivalentType(vt) {
				v.typeMismatch(iss, val.ID(), valType, vt)
			}
		}
	}
}

func inExemptFunction(e ast.NavigableExpr, exemptFunctions []string) bool {
	parent, found := e.Parent()
	for found {
		if parent.Kind() == ast.CallKind {
			fnName := parent.AsCall().FunctionName()
			if slices.Contains(exemptFunctions, fnName) {
				return true
			}
		}
		parent, found = parent.Parent()
	}
	return false
}

func isOptionalIndex(i int, optIndices []int32) bool {
	for _, optInd := range optIndices {
		if i == int(optInd) {
			return true
		}
	}
	return false
}

// maybeUnwrapOptional returns the wrapped element type when t is optional_type(T), or t unchanged
// otherwise (for example, when the type-checker accepts dyn or google.protobuf.Any at an optional
// aggregate index or entry without wrapping it in optional_type).
func maybeUnwrapOptional(t *Type) *Type {
	if t.Kind() == types.OpaqueKind && t.TypeName() == "optional_type" && len(t.Parameters()) == 1 {
		return t.Parameters()[0]
	}
	return t
}

func (homogeneousAggregateLiteralValidator) typeMismatch(iss *Issues, id int64, expected, actual *Type) {
	iss.ReportErrorAtID(id, "expected type '%s' but found '%s'", FormatCELType(expected), FormatCELType(actual))
}

type nestingLimitValidator struct {
	limit int
}

// Name returns the name of the comprehension nesting limit validator.
func (v nestingLimitValidator) Name() string {
	return nestingLimitValidatorName
}

// ToConfig converts the ASTValidator to an env.Validator specifying the validator name and the nesting limit
// as an integer value: {"limit": int}
func (v nestingLimitValidator) ToConfig() *env.Validator {
	return env.NewValidator(v.Name()).SetConfig(map[string]any{"limit": v.limit})
}

// Validate implements the ASTValidator interface method.
func (v nestingLimitValidator) Validate(e *Env, _ ValidatorConfig, a *ast.AST, iss *Issues) {
	comprehensionLimit{
		limit:   v.limit,
		counted: isLoopComprehension,
		message: "comprehension exceeds nesting and chaining limit",
	}.validate(a, iss)
}

type bindNestingLimitValidator struct {
	limit int
}

// Name returns the name of the local variable nesting limit validator.
func (v bindNestingLimitValidator) Name() string {
	return bindNestingLimitValidatorName
}

// ToConfig converts the ASTValidator to an env.Validator specifying the validator name and the nesting limit
// as an integer value: {"limit": int}
func (v bindNestingLimitValidator) ToConfig() *env.Validator {
	return env.NewValidator(v.Name()).SetConfig(map[string]any{"limit": v.limit})
}

// Validate implements the ASTValidator interface method.
func (v bindNestingLimitValidator) Validate(e *Env, _ ValidatorConfig, a *ast.AST, iss *Issues) {
	comprehensionLimit{
		limit:     v.limit,
		counted:   isLocalVarBinding,
		localVars: true,
		message:   "local variable exceeds nesting and chaining limit",
	}.validate(a, iss)
}

// comprehensionLimit checks the number of comprehensions selected by counted on any path through an
// expression against a limit, reporting message at each comprehension where the limit is first
// exceeded.
type comprehensionLimit struct {
	limit   int
	counted func(ast.Expr) bool
	// localVars enables the treatment of the local variable bindings which a single macro call
	// expands into: see walk.
	localVars bool
	message   string
}

func (l comprehensionLimit) validate(a *ast.AST, iss *Issues) {
	if l.limit < 0 {
		return
	}
	l.walk(a.Expr(), 0, "", iss)
}

// walk checks the limit with a single walk over the plain expression tree, tracking the number of
// counted comprehensions on the path to e. Unlike ast.NavigateAST, the walk allocates nothing unless
// the limit is exceeded.
//
// A counted comprehension adds one to the depth of all its parts, whether chained through its
// iteration range and accumulator initializer, or nested in its loop condition, loop step, and
// result. Comprehensions which are not counted pass the depth through unchanged.
//
// For local variables, each macro call counts once. optMap() and optFlatMap() on a computed
// receiver bind the receiver to a hidden variable, such as @target, and then bind the user's
// variable to its value, as in cel.bind(@target, recv, ... cel.bind(x, @target.value(), ...)). The
// hidden binding counts, and the binding of the user's variable, which appears in the body of the
// hidden binding and whose value reads the hidden variable, belongs to the same call and does not.
// hidden is the name of the hidden variable when e is within the body of a counted hidden binding,
// with no other comprehension in between, and is empty otherwise.
//
// Each violation is reported once, at the comprehension where the depth first exceeds the limit.
// Every counted comprehension within it is deeper still, so the walk does not descend into it.
func (l comprehensionLimit) walk(e ast.Expr, depth int, hidden string, iss *Issues) {
	switch e.Kind() {
	case ast.CallKind:
		c := e.AsCall()
		if c.IsMemberFunction() {
			l.walk(c.Target(), depth, hidden, iss)
		}
		for _, arg := range c.Args() {
			l.walk(arg, depth, hidden, iss)
		}
	case ast.ComprehensionKind:
		c := e.AsComprehension()
		if !l.counted(e) || (hidden != "" && readsVariable(c.AccuInit(), hidden)) {
			l.walk(c.IterRange(), depth, "", iss)
			l.walk(c.AccuInit(), depth, "", iss)
			l.walk(c.LoopCondition(), depth, "", iss)
			l.walk(c.LoopStep(), depth, "", iss)
			l.walk(c.Result(), depth, "", iss)
			return
		}
		inner := depth + 1
		if inner > l.limit {
			iss.ReportErrorAtID(e.ID(), "%s", l.message)
			return
		}
		bodyHidden := ""
		if l.localVars && isHiddenVariable(c.AccuVar()) {
			bodyHidden = c.AccuVar()
		}
		l.walk(c.IterRange(), inner, "", iss)
		l.walk(c.AccuInit(), inner, "", iss)
		l.walk(c.LoopCondition(), inner, bodyHidden, iss)
		l.walk(c.LoopStep(), inner, bodyHidden, iss)
		l.walk(c.Result(), inner, bodyHidden, iss)
	case ast.ListKind:
		for _, elem := range e.AsList().Elements() {
			l.walk(elem, depth, hidden, iss)
		}
	case ast.MapKind:
		for _, entry := range e.AsMap().Entries() {
			me := entry.AsMapEntry()
			l.walk(me.Key(), depth, hidden, iss)
			l.walk(me.Value(), depth, hidden, iss)
		}
	case ast.SelectKind:
		l.walk(e.AsSelect().Operand(), depth, hidden, iss)
	case ast.StructKind:
		for _, field := range e.AsStruct().Fields() {
			l.walk(field.AsStructField().Value(), depth, hidden, iss)
		}
	}
}

// isLoopComprehension reports whether e is a comprehension with an iteration range which is not
// empty, and so has a looping cost.
func isLoopComprehension(e ast.Expr) bool {
	return e.Kind() == ast.ComprehensionKind && !isEmptyRangeComprehension(e)
}

type regexProgramSizeLimitValidator struct {
	limit int
}

// Name returns the name of the regex program size limit validator.
func (v regexProgramSizeLimitValidator) Name() string {
	return regexProgramSizeLimitValidatorName
}

// ToConfig converts the ASTValidator to an env.Validator specifying the validator name and the limit.
func (v regexProgramSizeLimitValidator) ToConfig() *env.Validator {
	return env.NewValidator(v.Name()).SetConfig(map[string]any{"limit": v.limit})
}

func (v regexProgramSizeLimitValidator) Validate(e *Env, _ ValidatorConfig, a *ast.AST, iss *Issues) {
	if v.limit <= 0 {
		return
	}
	root := ast.NavigateAST(a)
	callExprs := ast.MatchDescendants(root, ast.KindMatcher(ast.CallKind))
	for _, call := range callExprs {
		c := call.AsCall()
		fn := c.FunctionName()
		if !isRegexFunctionName(fn) {
			continue
		}
		args := c.Args()
		// The pattern is the only argument of a receiver-style s.matches(re) call, and the second
		// argument of a global matches(s, re) call and of the regex extension functions.
		regexArgIndex := 1
		if fn == overloads.Matches && c.IsMemberFunction() {
			regexArgIndex = 0
		}
		if len(args) <= regexArgIndex {
			continue
		}
		arg := args[regexArgIndex]
		if arg.Kind() != ast.LiteralKind {
			continue
		}
		pattern, ok := arg.AsLiteral().Value().(string)
		if !ok {
			continue
		}
		sz, err := types.RegexProgramSize(pattern)
		if err != nil {
			// Invalid regex literals are handled in a different validator.
			continue
		}
		if sz > v.limit {
			iss.ReportErrorAtID(arg.ID(), "regex program size %d exceeds limit of %d", sz, v.limit)
		}
	}
}

func isEmptyRangeComprehension(e ast.Expr) bool {
	if e.Kind() != ast.ComprehensionKind {
		return false
	}
	iterRange := e.AsComprehension().IterRange()
	return iterRange.Kind() == ast.ListKind && iterRange.AsList().Size() == 0
}

// isLocalVarBinding reports whether e is a comprehension which binds a local variable, as produced by
// cel.bind() and by macros which bind intermediate values, such as optMap() and sortBy().
func isLocalVarBinding(e ast.Expr) bool {
	if !isEmptyRangeComprehension(e) {
		return false
	}
	compre := e.AsComprehension()
	loopCond := compre.LoopCondition()
	loopStep := compre.LoopStep()
	return compre.IterVar() == unusedIterVar &&
		loopCond.Kind() == ast.LiteralKind && loopCond.AsLiteral().Value() == false &&
		loopStep.Kind() == ast.IdentKind && loopStep.AsIdent() == compre.AccuVar()
}

// isHiddenVariable reports whether name is a hidden variable which a macro introduces to hold an
// intermediate value, such as the computed receiver of optMap() or the input of sortBy(), as opposed
// to a variable which the user named. Hidden variable names begin with '@', which the CEL grammar
// does not permit in an identifier.
func isHiddenVariable(name string) bool {
	return strings.HasPrefix(name, "@")
}

// readsVariable reports whether e reads the variable name, either directly or through a member call
// with no arguments, such as name.value().
func readsVariable(e ast.Expr, name string) bool {
	if e.Kind() == ast.CallKind {
		call := e.AsCall()
		if !call.IsMemberFunction() || len(call.Args()) != 0 {
			return false
		}
		e = call.Target()
	}
	return e.Kind() == ast.IdentKind && e.AsIdent() == name
}

func isRegexFunctionName(fn string) bool {
	return fn == overloads.Matches || fn == "matches" || fn == "regex.extract" || fn == "regex.extractAll" || fn == "regex.replace"
}

func validatorIntConfig(val *env.Validator, configKey string) (int, error) {
	if limit, found := val.ConfigValue(configKey); found {
		// In case of protos, config value is of type google.protobuf.Value, which numeric values are always a double.
		if v, isDouble := limit.(float64); isDouble {
			if v != float64(int64(v)) {
				return 0, fmt.Errorf("invalid validator: %s, %s value is not a whole number: %v", val.Name, configKey, limit)
			}
			return int(v), nil
		}

		if v, isInt := limit.(int); isInt {
			return v, nil
		}
		return 0, fmt.Errorf("invalid validator: %s unsupported %s type: %v", val.Name, configKey, limit)
	}
	return 0, fmt.Errorf("invalid validator: %s missing %s", val.Name, configKey)
}
