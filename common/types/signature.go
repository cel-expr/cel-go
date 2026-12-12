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

package types

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	// maxTypeSignatureDepth bounds nested type parameters in canonical signatures
	// to match cel-cpp (kMaxTypeSignatureDepth = 128).
	maxTypeSignatureDepth = 128
)

var (
	// Error messages retain "Invalid type signature" / "Empty type signature"
	// capitalization for cross-runtime compatibility with cel-cpp and
	// conformance/tests/env/testdata/type_signatures.textproto.
	errEmptyTypeSignature    = errors.New("Empty type signature")
	errEmptyFuncSignature    = errors.New("Empty function signature")
	errInvalidFuncSignature  = errors.New("Invalid function signature")
	errEmptyFuncName         = errors.New("Invalid function signature: empty function name")
	errNestingDepthExceeded  = errors.New("Invalid type signature: nesting depth exceeds maximum")
	errEmptyTypeParamList    = errors.New("Invalid type signature: empty type parameter list")
	errMissingClosingBracket = errors.New("Invalid type signature: missing closing >")
	errInvalidTypeParamName  = errors.New("Invalid type signature: invalid type parameter name")
	errInvalidIdentifier     = errors.New("Invalid type signature: invalid identifier")

	nullableBoolType   = NewNullableType(BoolType)
	nullableBytesType  = NewNullableType(BytesType)
	nullableDoubleType = NewNullableType(DoubleType)
	nullableIntType    = NewNullableType(IntType)
	nullableStringType = NewNullableType(StringType)
	nullableUintType   = NewNullableType(UintType)
	dynListType        = NewListType(DynType)
	stringDynMapType   = NewMapType(StringType, DynType)
)

// TypeSpec represents an unresolved, syntactic CEL type reference such as
// `map<string,int>`, `~T`, or `my.pkg.Box<int>`.
type TypeSpec struct {
	name        string
	params      []*TypeSpec
	isTypeParam bool
}

// NewTypeSpec constructs a TypeSpec with the given type name and optional type
// parameters.
func NewTypeSpec(name string, params ...*TypeSpec) *TypeSpec {
	var cloned []*TypeSpec
	if len(params) > 0 {
		cloned = slices.Clone(params)
	}
	return &TypeSpec{
		name:   name,
		params: cloned,
	}
}

// NewTypeParamSpec constructs a TypeSpec representing a type parameter (e.g. `~T`).
func NewTypeParamSpec(name string) *TypeSpec {
	return &TypeSpec{
		name:        name,
		isTypeParam: true,
	}
}

// Name returns the type or type-parameter name, or "" if the receiver is nil.
func (s *TypeSpec) Name() string {
	if s == nil {
		return ""
	}
	return s.name
}

// Params returns a defensive copy of the type parameters, or nil if the
// receiver is nil or has no parameters.
func (s *TypeSpec) Params() []*TypeSpec {
	if s == nil || len(s.params) == 0 {
		return nil
	}
	return slices.Clone(s.params)
}

// IsTypeParam reports whether the TypeSpec represents a type parameter (`~name`).
func (s *TypeSpec) IsTypeParam() bool {
	if s == nil {
		return false
	}
	return s.isTypeParam
}

// Equal reports whether two TypeSpec values are structurally identical.
func (s *TypeSpec) Equal(other *TypeSpec) bool {
	if s == other {
		return true
	}
	if s == nil || other == nil {
		return false
	}
	if s.name != other.name || s.isTypeParam != other.isTypeParam || len(s.params) != len(other.params) {
		return false
	}
	for i, p := range s.params {
		if !p.Equal(other.params[i]) {
			return false
		}
	}
	return true
}

// String implements fmt.Stringer using the canonical type signature format,
// returning "" if formatting fails.
func (s *TypeSpec) String() string {
	out, err := FormatTypeSpec(s)
	if err != nil {
		return ""
	}
	return out
}

func isDynTypeSpec(s *TypeSpec) bool {
	return s != nil && !s.isTypeParam && s.name == "dyn" && len(s.params) == 0
}

// Normalize validates the TypeSpec and returns a canonical copy with
// well-known aliases and shorthands normalized (e.g., google.protobuf.Duration
// to duration, bare list to list<dyn>, and type<dyn> to type).
func (s *TypeSpec) Normalize() (*TypeSpec, error) {
	return normalizeTypeSpec(s, maxTypeSignatureDepth)
}

func normalizeTypeSpec(s *TypeSpec, remainingDepth int) (*TypeSpec, error) {
	if remainingDepth <= 0 {
		return nil, errNestingDepthExceeded
	}
	if s == nil || s.name == "" {
		return nil, errors.New("unsupported type in signature: empty type spec")
	}
	if s.isTypeParam {
		if len(s.params) > 0 {
			return nil, fmt.Errorf("Invalid type signature: type parameter %q cannot have type parameters", s.name)
		}
		if !isValidTypeParamName(s.name) {
			return nil, errInvalidTypeParamName
		}
		return NewTypeParamSpec(s.name), nil
	}

	if builtin, _, ok := lookupBuiltin(s.name); ok {
		if len(s.params) > 0 {
			return nil, fmt.Errorf("Invalid type signature: %s cannot have type parameters", s.name)
		}
		if (builtin.name == "list" || builtin.name == "map") && remainingDepth <= 1 {
			return nil, errNestingDepthExceeded
		}
		return builtin, nil
	}

	normalizeOrDyn := func(p *TypeSpec) (*TypeSpec, error) {
		if p == nil {
			if remainingDepth <= 1 {
				return nil, errNestingDepthExceeded
			}
			return NewTypeSpec("dyn"), nil
		}
		return normalizeTypeSpec(p, remainingDepth-1)
	}

	switch s.name {
	case "list":
		if len(s.params) > 1 {
			return nil, errors.New("Invalid type signature: list expects at most 1 parameter")
		}
		if len(s.params) == 0 {
			return buildTypeSpec("list", nil, remainingDepth)
		}
		elem, err := normalizeOrDyn(s.params[0])
		if err != nil {
			return nil, err
		}
		return buildTypeSpec("list", []*TypeSpec{elem}, remainingDepth)

	case "map":
		if len(s.params) != 0 && len(s.params) != 2 {
			return nil, errors.New("Invalid type signature: map expects 0 or 2 parameters")
		}
		if len(s.params) == 0 {
			return buildTypeSpec("map", nil, remainingDepth)
		}
		kt, err := normalizeOrDyn(s.params[0])
		if err != nil {
			return nil, err
		}
		vt, err := normalizeOrDyn(s.params[1])
		if err != nil {
			return nil, err
		}
		return buildTypeSpec("map", []*TypeSpec{kt, vt}, remainingDepth)

	case "type":
		if len(s.params) > 1 {
			return nil, errors.New("Invalid type signature: type expects at most 1 parameter")
		}
		if len(s.params) == 0 {
			return buildTypeSpec("type", nil, remainingDepth)
		}
		pt, err := normalizeOrDyn(s.params[0])
		if err != nil {
			return nil, err
		}
		return buildTypeSpec("type", []*TypeSpec{pt}, remainingDepth)

	case "optional_type":
		if len(s.params) != 1 {
			return nil, errors.New("Invalid type signature: optional_type expects 1 parameter")
		}
		elem, err := normalizeTypeSpec(s.params[0], remainingDepth-1)
		if err != nil {
			return nil, err
		}
		return buildTypeSpec("optional_type", []*TypeSpec{elem}, remainingDepth)

	case "function":
		if len(s.params) == 0 {
			return buildTypeSpec("function", nil, remainingDepth)
		}
		params := make([]*TypeSpec, len(s.params))
		ret, err := normalizeOrDyn(s.params[0])
		if err != nil {
			return nil, err
		}
		params[0] = ret
		for i := 1; i < len(s.params); i++ {
			arg, err := normalizeTypeSpec(s.params[i], remainingDepth-1)
			if err != nil {
				return nil, err
			}
			params[i] = arg
		}
		return buildTypeSpec("function", params, remainingDepth)
	}

	if !isValidTypeIdentifier(s.name) {
		return nil, errInvalidIdentifier
	}
	var params []*TypeSpec
	if len(s.params) > 0 {
		params = make([]*TypeSpec, len(s.params))
		for i, p := range s.params {
			np, err := normalizeTypeSpec(p, remainingDepth-1)
			if err != nil {
				return nil, err
			}
			params[i] = np
		}
	}
	return NewTypeSpec(s.name, params...), nil
}

// Resolve converts the TypeSpec into a *Type using p to resolve named struct,
// message, and opaque types. Built-in and well-known types resolve even when p
// is nil; unresolved non-builtin names return an error.
func (s *TypeSpec) Resolve(p Provider) (*Type, error) {
	return s.resolveDepth(p, maxTypeSignatureDepth)
}

func (s *TypeSpec) resolveDepth(p Provider, remainingDepth int) (*Type, error) {
	if remainingDepth <= 0 {
		return nil, errNestingDepthExceeded
	}
	if s == nil || s.name == "" {
		return nil, errors.New("cannot resolve empty type spec")
	}
	if s.isTypeParam {
		if len(s.params) > 0 {
			return nil, fmt.Errorf("Invalid type signature: type parameter %q cannot have type parameters", s.name)
		}
		if !isValidTypeParamName(s.name) {
			return nil, errInvalidTypeParamName
		}
		return NewTypeParamType(s.name), nil
	}

	if builtin, builtinType, ok := lookupBuiltin(s.name); ok {
		if len(s.params) > 0 {
			return nil, fmt.Errorf("Invalid type signature: %s cannot have type parameters", s.name)
		}
		if (builtin.name == "list" || builtin.name == "map") && remainingDepth <= 1 {
			return nil, errNestingDepthExceeded
		}
		return builtinType, nil
	}

	resolveOrDyn := func(param *TypeSpec) (*Type, error) {
		if param == nil {
			if remainingDepth <= 1 {
				return nil, errNestingDepthExceeded
			}
			return DynType, nil
		}
		return param.resolveDepth(p, remainingDepth-1)
	}

	switch s.name {
	case "list":
		if len(s.params) > 1 {
			return nil, errors.New("Invalid type signature: list expects at most 1 parameter")
		}
		if len(s.params) == 0 {
			if remainingDepth <= 1 {
				return nil, errNestingDepthExceeded
			}
			return NewListType(DynType), nil
		}
		elem, err := resolveOrDyn(s.params[0])
		if err != nil {
			return nil, err
		}
		return NewListType(elem), nil

	case "map":
		if len(s.params) != 0 && len(s.params) != 2 {
			return nil, errors.New("Invalid type signature: map expects 0 or 2 parameters")
		}
		if len(s.params) == 0 {
			if remainingDepth <= 1 {
				return nil, errNestingDepthExceeded
			}
			return NewMapType(DynType, DynType), nil
		}
		kt, err := resolveOrDyn(s.params[0])
		if err != nil {
			return nil, err
		}
		vt, err := resolveOrDyn(s.params[1])
		if err != nil {
			return nil, err
		}
		return NewMapType(kt, vt), nil

	case "type":
		if len(s.params) > 1 {
			return nil, errors.New("Invalid type signature: type expects at most 1 parameter")
		}
		if len(s.params) == 0 {
			return TypeType, nil
		}
		pt, err := resolveOrDyn(s.params[0])
		if err != nil {
			return nil, err
		}
		if pt.Kind() == DynKind {
			return TypeType, nil
		}
		return NewTypeTypeWithParam(pt), nil

	case "optional_type":
		if len(s.params) != 1 {
			return nil, errors.New("Invalid type signature: optional_type expects 1 parameter")
		}
		if s.params[0] == nil {
			return nil, errors.New("Invalid type signature: optional_type parameter cannot be nil")
		}
		et, err := s.params[0].resolveDepth(p, remainingDepth-1)
		if err != nil {
			return nil, err
		}
		return NewOptionalType(et), nil

	case "function":
		if len(s.params) == 0 {
			if remainingDepth <= 1 {
				return nil, errNestingDepthExceeded
			}
			return NewOpaqueType("function", DynType), nil
		}
		resolved := make([]*Type, len(s.params))
		ret, err := resolveOrDyn(s.params[0])
		if err != nil {
			return nil, err
		}
		resolved[0] = ret
		for i := 1; i < len(s.params); i++ {
			if s.params[i] == nil {
				return nil, fmt.Errorf("Invalid type signature: function argument %d cannot be nil", i)
			}
			arg, err := s.params[i].resolveDepth(p, remainingDepth-1)
			if err != nil {
				return nil, err
			}
			resolved[i] = arg
		}
		return NewOpaqueType("function", resolved...), nil
	}

	if !isValidTypeIdentifier(s.name) {
		return nil, errInvalidIdentifier
	}

	var resolved *Type
	if p != nil {
		if st, found := p.FindStructType(s.name); found {
			if st.Kind() == TypeKind && len(st.Parameters()) > 0 {
				resolved = st.Parameters()[0]
			} else {
				resolved = st
			}
		} else if ident, found := p.FindIdent(s.name); found {
			if t, ok := ident.(*Type); ok {
				resolved = t
			}
		}
	}

	if resolved == nil {
		return nil, fmt.Errorf("undefined type name: %q", s.name)
	}
	if len(s.params) == 0 {
		return resolved, nil
	}
	if resolved.Kind() != OpaqueKind {
		return nil, fmt.Errorf("type %q cannot have type parameters", s.name)
	}
	if len(resolved.Parameters()) > 0 && len(s.params) != len(resolved.Parameters()) {
		return nil, fmt.Errorf("type %q expects %d type parameter(s), got %d", s.name, len(resolved.Parameters()), len(s.params))
	}

	params := make([]*Type, len(s.params))
	for i, param := range s.params {
		if param == nil {
			return nil, fmt.Errorf("Invalid type signature: type %q parameter %d cannot be nil", s.name, i)
		}
		pt, err := param.resolveDepth(p, remainingDepth-1)
		if err != nil {
			return nil, err
		}
		params[i] = pt
	}

	return NewOpaqueType(resolved.TypeName(), params...).WithTraits(resolved.traitMask), nil
}

// OverloadSignature represents a parsed function overload signature. When
// IsMember is true, Args()[0] is the receiver type.
type OverloadSignature struct {
	function string
	isMember bool
	args     []*TypeSpec
}

// NewOverloadSignature constructs an OverloadSignature for function with the
// given argument types. When isMember is true, args[0] is the receiver type.
func NewOverloadSignature(function string, args []*TypeSpec, isMember bool) *OverloadSignature {
	var cloned []*TypeSpec
	if len(args) > 0 {
		cloned = slices.Clone(args)
	}
	return &OverloadSignature{
		function: function,
		isMember: isMember,
		args:     cloned,
	}
}

// Function returns the unescaped function name, or "" if the receiver is nil.
func (o *OverloadSignature) Function() string {
	if o == nil {
		return ""
	}
	return o.function
}

// IsMember reports whether the signature represents a receiver/member overload.
func (o *OverloadSignature) IsMember() bool {
	if o == nil {
		return false
	}
	return o.isMember
}

// Args returns a defensive copy of the overload argument TypeSpecs (with the
// receiver first when IsMember is true), or nil if nil or empty.
func (o *OverloadSignature) Args() []*TypeSpec {
	if o == nil || len(o.args) == 0 {
		return nil
	}
	return slices.Clone(o.args)
}

// Equal reports whether two OverloadSignature values are structurally identical.
func (o *OverloadSignature) Equal(other *OverloadSignature) bool {
	if o == other {
		return true
	}
	if o == nil || other == nil {
		return false
	}
	if o.function != other.function || o.isMember != other.isMember || len(o.args) != len(other.args) {
		return false
	}
	for i, a := range o.args {
		if !a.Equal(other.args[i]) {
			return false
		}
	}
	return true
}

// Format formats the overload signature in canonical form.
func (o *OverloadSignature) Format() (string, error) {
	if o == nil {
		return "", errors.New("cannot format nil overload signature")
	}
	return FormatOverloadSignature(o.function, o.args, o.isMember)
}

// String implements fmt.Stringer using Format, returning "" on error.
func (o *OverloadSignature) String() string {
	out, err := o.Format()
	if err != nil {
		return ""
	}
	return out
}

// ParseTypeSpec parses a canonical CEL type signature string (e.g.
// `map<string,int>`, `list<~T>`, `int_wrapper`) into an unresolved TypeSpec.
func ParseTypeSpec(sig string) (*TypeSpec, error) {
	return parseTypeSignature(sig)
}

// ParseTypeSignature parses a canonical CEL type signature string and resolves
// it against p into a *Type.
func ParseTypeSignature(sig string, p Provider) (*Type, error) {
	spec, err := ParseTypeSpec(sig)
	if err != nil {
		return nil, err
	}
	return spec.Resolve(p)
}

// FormatTypeSpec formats a TypeSpec into its canonical signature string (e.g.
// `map<string,int>` with no padding spaces).
func FormatTypeSpec(spec *TypeSpec) (string, error) {
	var sb strings.Builder
	if err := appendTypeSpec(&sb, spec, maxTypeSignatureDepth); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// TypeToTypeSpec converts a *Type to its canonical TypeSpec representation.
func TypeToTypeSpec(t *Type) (*TypeSpec, error) {
	if t == nil {
		return nil, errors.New("unsupported type in signature: nil")
	}
	switch t.Kind() {
	case NullTypeKind:
		return NewTypeSpec("null"), nil
	case DynKind:
		return NewTypeSpec("dyn"), nil
	case BoolKind:
		if t.IsAssignableType(NullType) {
			return NewTypeSpec("bool_wrapper"), nil
		}
		return NewTypeSpec("bool"), nil
	case IntKind:
		if t.IsAssignableType(NullType) {
			return NewTypeSpec("int_wrapper"), nil
		}
		return NewTypeSpec("int"), nil
	case UintKind:
		if t.IsAssignableType(NullType) {
			return NewTypeSpec("uint_wrapper"), nil
		}
		return NewTypeSpec("uint"), nil
	case DoubleKind:
		if t.IsAssignableType(NullType) {
			return NewTypeSpec("double_wrapper"), nil
		}
		return NewTypeSpec("double"), nil
	case StringKind:
		if t.IsAssignableType(NullType) {
			return NewTypeSpec("string_wrapper"), nil
		}
		return NewTypeSpec("string"), nil
	case BytesKind:
		if t.IsAssignableType(NullType) {
			return NewTypeSpec("bytes_wrapper"), nil
		}
		return NewTypeSpec("bytes"), nil
	case AnyKind:
		return NewTypeSpec("any"), nil
	case DurationKind:
		return NewTypeSpec("duration"), nil
	case TimestampKind:
		return NewTypeSpec("timestamp"), nil
	case TypeParamKind:
		if t.TypeName() == "" {
			return nil, errors.New("unsupported type in signature: empty type parameter name")
		}
		return NewTypeParamSpec(t.TypeName()), nil
	case ListKind:
		if len(t.Parameters()) != 1 {
			return nil, fmt.Errorf("unsupported list type in signature: expected 1 parameter, got %d", len(t.Parameters()))
		}
		elem, err := TypeToTypeSpec(t.Parameters()[0])
		if err != nil {
			return nil, err
		}
		return NewTypeSpec("list", elem), nil
	case MapKind:
		if len(t.Parameters()) != 2 {
			return nil, fmt.Errorf("unsupported map type in signature: expected 2 parameters, got %d", len(t.Parameters()))
		}
		key, err := TypeToTypeSpec(t.Parameters()[0])
		if err != nil {
			return nil, err
		}
		val, err := TypeToTypeSpec(t.Parameters()[1])
		if err != nil {
			return nil, err
		}
		return NewTypeSpec("map", key, val), nil
	case TypeKind:
		switch len(t.Parameters()) {
		case 0:
			return NewTypeSpec("type"), nil
		case 1:
			param := t.Parameters()[0]
			if param != nil && param.Kind() == DynKind {
				return NewTypeSpec("type"), nil
			}
			inner, err := TypeToTypeSpec(param)
			if err != nil {
				return nil, err
			}
			return NewTypeSpec("type", inner), nil
		default:
			return nil, fmt.Errorf("unsupported type in signature: type expects at most 1 parameter, got %d", len(t.Parameters()))
		}
	case StructKind:
		if t.TypeName() == "" {
			return nil, errors.New("unsupported struct type in signature: empty type name")
		}
		return NewTypeSpec(t.TypeName()), nil
	case OpaqueKind:
		if t.TypeName() == "" {
			return nil, errors.New("unsupported opaque type in signature: empty type name")
		}
		if t.TypeName() == "function" && len(t.Parameters()) == 0 {
			return NewTypeSpec("function", NewTypeSpec("dyn")), nil
		}
		params := make([]*TypeSpec, len(t.Parameters()))
		for i, p := range t.Parameters() {
			ps, err := TypeToTypeSpec(p)
			if err != nil {
				return nil, err
			}
			params[i] = ps
		}
		return NewTypeSpec(t.TypeName(), params...), nil
	case ErrorKind:
		return nil, errors.New("unsupported type in signature: *error*")
	case UnknownKind:
		return nil, errors.New("unsupported type in signature: *unknown*")
	default:
		return nil, fmt.Errorf("unsupported type in signature: kind %d", t.Kind())
	}
}

// FormatTypeSignature formats a *Type into its canonical signature string.
func FormatTypeSignature(t *Type) (string, error) {
	spec, err := TypeToTypeSpec(t)
	if err != nil {
		return "", err
	}
	return FormatTypeSpec(spec)
}

// ParseOverloadSignature parses a canonical function overload signature string
// (e.g. `string.contains(string)` or `size(list<~T>)`) into an
// OverloadSignature.
func ParseOverloadSignature(sig string) (*OverloadSignature, error) {
	trimmed := trimUnescapedWhitespace(sig)
	if trimmed == "" {
		return nil, errEmptyFuncSignature
	}

	parenIdx, err := findTopLevelChar(trimmed, '(', false, "Invalid function signature")
	if err != nil {
		return nil, err
	}
	if parenIdx == -1 {
		return nil, errInvalidFuncSignature
	}
	closeIdx := findMatchingClosingParen(trimmed, parenIdx)
	if closeIdx != len(trimmed)-1 {
		return nil, errInvalidFuncSignature
	}

	prefix := trimUnescapedWhitespace(trimmed[:parenIdx])
	argsStr := trimUnescapedWhitespace(trimmed[parenIdx+1 : len(trimmed)-1])

	dotIdx, err := findTopLevelChar(prefix, '.', true, "Invalid function signature")
	if err != nil {
		return nil, err
	}

	var (
		isMember bool
		funcName string
		args     []*TypeSpec
	)
	if dotIdx != -1 {
		isMember = true
		receiver, err := parseTypeSignature(prefix[:dotIdx])
		if err != nil {
			return nil, err
		}
		args = append(args, receiver)
		funcName = unescape(trimUnescapedWhitespace(prefix[dotIdx+1:]))
	} else {
		funcName = unescape(prefix)
	}

	if funcName == "" {
		return nil, errEmptyFuncName
	}

	if argsStr != "" {
		argStrs, err := splitTopLevel(argsStr, ',', "Invalid type signature")
		if err != nil {
			return nil, err
		}
		for _, argStr := range argStrs {
			argSpec, err := parseTypeSignature(argStr)
			if err != nil {
				return nil, err
			}
			args = append(args, argSpec)
		}
	}

	return NewOverloadSignature(funcName, args, isMember), nil
}

// FormatOverloadSignature formats a function overload signature from its name,
// argument TypeSpecs, and member flag. When isMember is true, args[0] is the
// receiver type and is formatted before the function name (`recv.fn(arg1,...)`).
func FormatOverloadSignature(functionName string, args []*TypeSpec, isMember bool) (string, error) {
	if functionName == "" {
		return "", errEmptyFuncName
	}
	var sb strings.Builder
	start := 0
	if isMember {
		if len(args) == 0 {
			return "", errors.New("Invalid function signature: member function with no receiver")
		}
		if err := appendTypeSpec(&sb, args[0], maxTypeSignatureDepth); err != nil {
			return "", err
		}
		sb.WriteByte('.')
		start = 1
	}
	appendEscaped(&sb, functionName, true)
	sb.WriteByte('(')
	for i := start; i < len(args); i++ {
		if i > start {
			sb.WriteByte(',')
		}
		if err := appendTypeSpec(&sb, args[i], maxTypeSignatureDepth); err != nil {
			return "", err
		}
	}
	sb.WriteByte(')')
	return sb.String(), nil
}

// FormatTypeOverloadSignature formats a function overload signature from *Type
// arguments. When isMember is true, args[0] is the receiver type.
func FormatTypeOverloadSignature(functionName string, args []*Type, isMember bool) (string, error) {
	specs := make([]*TypeSpec, len(args))
	for i, arg := range args {
		spec, err := TypeToTypeSpec(arg)
		if err != nil {
			return "", err
		}
		specs[i] = spec
	}
	return FormatOverloadSignature(functionName, specs, isMember)
}

func appendEscaped(sb *strings.Builder, s string, escapeDot bool) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\', '(', ')', '<', '>', '"', ',', '~':
			sb.WriteByte('\\')
		case '.':
			if escapeDot {
				sb.WriteByte('\\')
			}
		}
		sb.WriteByte(c)
	}
}

func appendTypeSpec(sb *strings.Builder, spec *TypeSpec, remainingDepth int) error {
	if remainingDepth <= 0 {
		return errNestingDepthExceeded
	}
	if spec == nil || spec.name == "" {
		return errors.New("unsupported type in signature: empty type spec")
	}
	if spec.isTypeParam {
		if len(spec.params) > 0 {
			return fmt.Errorf("Invalid type signature: type parameter %q cannot have type parameters", spec.name)
		}
		if !isValidTypeParamName(spec.name) {
			return errInvalidTypeParamName
		}
		sb.WriteByte('~')
		appendEscaped(sb, spec.name, true)
		return nil
	}

	if builtin, _, ok := lookupBuiltin(spec.name); ok {
		if len(spec.params) > 0 {
			return fmt.Errorf("Invalid type signature: %s cannot have type parameters", spec.name)
		}
		switch builtin.name {
		case "list":
			if remainingDepth <= 1 {
				return errNestingDepthExceeded
			}
			sb.WriteString("list<dyn>")
		case "map":
			if remainingDepth <= 1 {
				return errNestingDepthExceeded
			}
			sb.WriteString("map<string,dyn>")
		default:
			sb.WriteString(builtin.name)
		}
		return nil
	}

	appendOrDyn := func(p *TypeSpec) error {
		if p == nil {
			if remainingDepth <= 1 {
				return errNestingDepthExceeded
			}
			sb.WriteString("dyn")
			return nil
		}
		return appendTypeSpec(sb, p, remainingDepth-1)
	}

	switch spec.name {
	case "list":
		if len(spec.params) > 1 {
			return errors.New("Invalid type signature: list expects at most 1 parameter")
		}
		if len(spec.params) == 0 {
			if remainingDepth <= 1 {
				return errNestingDepthExceeded
			}
			sb.WriteString("list<dyn>")
			return nil
		}
		sb.WriteString("list<")
		if err := appendOrDyn(spec.params[0]); err != nil {
			return err
		}
		sb.WriteByte('>')
		return nil

	case "map":
		if len(spec.params) != 0 && len(spec.params) != 2 {
			return errors.New("Invalid type signature: map expects 0 or 2 parameters")
		}
		if len(spec.params) == 0 {
			if remainingDepth <= 1 {
				return errNestingDepthExceeded
			}
			sb.WriteString("map<dyn,dyn>")
			return nil
		}
		sb.WriteString("map<")
		if err := appendOrDyn(spec.params[0]); err != nil {
			return err
		}
		sb.WriteByte(',')
		if err := appendOrDyn(spec.params[1]); err != nil {
			return err
		}
		sb.WriteByte('>')
		return nil

	case "type":
		if len(spec.params) > 1 {
			return errors.New("Invalid type signature: type expects at most 1 parameter")
		}
		if len(spec.params) == 0 {
			sb.WriteString("type")
			return nil
		}
		if remainingDepth <= 1 {
			return errNestingDepthExceeded
		}
		param := spec.params[0]
		if param == nil {
			sb.WriteString("type")
			return nil
		}
		if !param.isTypeParam {
			if builtin, _, ok := lookupBuiltin(param.name); ok {
				if len(param.params) > 0 {
					return fmt.Errorf("Invalid type signature: %s cannot have type parameters", param.name)
				}
				if builtin.name == "dyn" {
					sb.WriteString("type")
					return nil
				}
			}
		}
		sb.WriteString("type<")
		if err := appendTypeSpec(sb, param, remainingDepth-1); err != nil {
			return err
		}
		sb.WriteByte('>')
		return nil

	case "function":
		if len(spec.params) == 0 {
			if remainingDepth <= 1 {
				return errNestingDepthExceeded
			}
			sb.WriteString("function<dyn>")
			return nil
		}
		sb.WriteString("function<")
		if err := appendOrDyn(spec.params[0]); err != nil {
			return err
		}
		for i := 1; i < len(spec.params); i++ {
			sb.WriteByte(',')
			if err := appendTypeSpec(sb, spec.params[i], remainingDepth-1); err != nil {
				return err
			}
		}
		sb.WriteByte('>')
		return nil

	case "optional_type":
		if len(spec.params) != 1 {
			return errors.New("Invalid type signature: optional_type expects 1 parameter")
		}
		sb.WriteString("optional_type<")
		if err := appendTypeSpec(sb, spec.params[0], remainingDepth-1); err != nil {
			return err
		}
		sb.WriteByte('>')
		return nil
	}

	if !isValidTypeIdentifier(spec.name) {
		return errInvalidIdentifier
	}
	appendEscaped(sb, spec.name, false)
	if len(spec.params) > 0 {
		sb.WriteByte('<')
		for i, p := range spec.params {
			if i > 0 {
				sb.WriteByte(',')
			}
			if err := appendTypeSpec(sb, p, remainingDepth-1); err != nil {
				return err
			}
		}
		sb.WriteByte('>')
	}
	return nil
}

func isASCIIWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func isASCIIAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isASCIIAlphaNum(c byte) bool {
	return isASCIIAlpha(c) || (c >= '0' && c <= '9')
}

func isEscapableSignatureChar(c byte, includeDot bool) bool {
	switch c {
	case '\\', '(', ')', '<', '>', '"', ',', '~':
		return true
	case '.':
		return includeDot
	}
	return false
}

func trimUnescapedWhitespace(s string) string {
	start := 0
	for start < len(s) && isASCIIWhitespace(s[start]) {
		start++
	}
	end := len(s)
	for end > start && isASCIIWhitespace(s[end-1]) {
		backslashes := 0
		for i := end - 2; i >= start && s[i] == '\\'; i-- {
			backslashes++
		}
		if backslashes%2 == 1 {
			break
		}
		end--
	}
	return s[start:end]
}

func unescape(s string) string {
	firstEscape := strings.IndexByte(s, '\\')
	if firstEscape == -1 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	sb.WriteString(s[:firstEscape])
	escaped := false
	for i := firstEscape; i < len(s); i++ {
		c := s[i]
		if escaped {
			sb.WriteByte(c)
			escaped = false
		} else if c == '\\' {
			escaped = true
		} else {
			sb.WriteByte(c)
		}
	}
	if escaped {
		sb.WriteByte('\\')
	}
	return sb.String()
}

func findMatchingClosingParen(input string, openIdx int) int {
	depth := 1
	escaped := false
	for i := openIdx + 1; i < len(input); i++ {
		c := input[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findTopLevelChar(input string, target byte, findLast bool, errPrefix string) (int, error) {
	foundIdx := -1
	nesting := 0
	escaped := false
	for i := 0; i < len(input); i++ {
		c := input[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == target && nesting == 0 {
			if findLast || foundIdx == -1 {
				foundIdx = i
			}
		}
		if c == '<' {
			nesting++
		} else if c == '>' {
			nesting--
			if nesting < 0 {
				return -1, fmt.Errorf("%s: mismatched brackets", errPrefix)
			}
		}
	}
	if nesting != 0 {
		return -1, fmt.Errorf("%s: mismatched brackets", errPrefix)
	}
	return foundIdx, nil
}

func splitTopLevel(input string, delim byte, errPrefix string) ([]string, error) {
	var result []string
	nesting := 0
	escaped := false
	start := 0
	for i := 0; i < len(input); i++ {
		c := input[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == delim && nesting == 0 {
			result = append(result, input[start:i])
			start = i + 1
		}
		if c == '<' {
			nesting++
		} else if c == '>' {
			nesting--
			if nesting < 0 {
				return nil, fmt.Errorf("%s: mismatched brackets", errPrefix)
			}
		}
	}
	if nesting != 0 {
		return nil, fmt.Errorf("%s: mismatched brackets", errPrefix)
	}
	result = append(result, input[start:])
	return result, nil
}

func lookupBuiltin(name string) (*TypeSpec, *Type, bool) {
	switch name {
	case "null", "null_type", "google.protobuf.NullValue":
		return NewTypeSpec("null"), NullType, true
	case "bool":
		return NewTypeSpec("bool"), BoolType, true
	case "int":
		return NewTypeSpec("int"), IntType, true
	case "uint":
		return NewTypeSpec("uint"), UintType, true
	case "double":
		return NewTypeSpec("double"), DoubleType, true
	case "string":
		return NewTypeSpec("string"), StringType, true
	case "bytes":
		return NewTypeSpec("bytes"), BytesType, true
	case "any", "google.protobuf.Any":
		return NewTypeSpec("any"), AnyType, true
	case "timestamp", "google.protobuf.Timestamp":
		return NewTypeSpec("timestamp"), TimestampType, true
	case "duration", "google.protobuf.Duration":
		return NewTypeSpec("duration"), DurationType, true
	case "dyn", "google.protobuf.Value":
		return NewTypeSpec("dyn"), DynType, true
	case "bool_wrapper", "google.protobuf.BoolValue":
		return NewTypeSpec("bool_wrapper"), nullableBoolType, true
	case "int_wrapper", "google.protobuf.Int64Value", "google.protobuf.Int32Value":
		return NewTypeSpec("int_wrapper"), nullableIntType, true
	case "uint_wrapper", "google.protobuf.UInt64Value", "google.protobuf.UInt32Value":
		return NewTypeSpec("uint_wrapper"), nullableUintType, true
	case "double_wrapper", "google.protobuf.DoubleValue", "google.protobuf.FloatValue":
		return NewTypeSpec("double_wrapper"), nullableDoubleType, true
	case "string_wrapper", "google.protobuf.StringValue":
		return NewTypeSpec("string_wrapper"), nullableStringType, true
	case "bytes_wrapper", "google.protobuf.BytesValue":
		return NewTypeSpec("bytes_wrapper"), nullableBytesType, true
	case "google.protobuf.ListValue":
		return NewTypeSpec("list", NewTypeSpec("dyn")), dynListType, true
	case "google.protobuf.Struct":
		return NewTypeSpec("map", NewTypeSpec("string"), NewTypeSpec("dyn")), stringDynMapType, true
	default:
		return nil, nil, false
	}
}

func buildTypeSpec(name string, params []*TypeSpec, remainingDepth int) (*TypeSpec, error) {
	if builtin, _, ok := lookupBuiltin(name); ok {
		if len(params) > 0 {
			return nil, fmt.Errorf("Invalid type signature: %s cannot have type parameters", name)
		}
		if (builtin.name == "list" || builtin.name == "map") && remainingDepth <= 1 {
			return nil, errNestingDepthExceeded
		}
		return builtin, nil
	}

	switch name {
	case "type":
		if len(params) > 1 {
			return nil, errors.New("Invalid type signature: type expects at most 1 parameter")
		}
		if len(params) == 0 || isDynTypeSpec(params[0]) {
			return NewTypeSpec("type"), nil
		}
		return NewTypeSpec("type", params[0]), nil

	case "list":
		if len(params) > 1 {
			return nil, errors.New("Invalid type signature: list expects at most 1 parameter")
		}
		if len(params) == 0 {
			if remainingDepth <= 1 {
				return nil, errNestingDepthExceeded
			}
			return NewTypeSpec("list", NewTypeSpec("dyn")), nil
		}
		return NewTypeSpec("list", params[0]), nil

	case "map":
		if len(params) != 0 && len(params) != 2 {
			return nil, errors.New("Invalid type signature: map expects 0 or 2 parameters")
		}
		if len(params) == 0 {
			if remainingDepth <= 1 {
				return nil, errNestingDepthExceeded
			}
			return NewTypeSpec("map", NewTypeSpec("dyn"), NewTypeSpec("dyn")), nil
		}
		return NewTypeSpec("map", params[0], params[1]), nil

	case "optional_type":
		if len(params) != 1 {
			return nil, errors.New("Invalid type signature: optional_type expects 1 parameter")
		}
		return NewTypeSpec("optional_type", params[0]), nil

	case "function":
		if len(params) == 0 {
			if remainingDepth <= 1 {
				return nil, errNestingDepthExceeded
			}
			return NewTypeSpec("function", NewTypeSpec("dyn")), nil
		}
		return NewTypeSpec("function", params...), nil
	}

	if !isValidTypeIdentifier(name) {
		return nil, errInvalidIdentifier
	}
	return NewTypeSpec(name, params...), nil
}

func isValidTypeIdentifier(name string) bool {
	if name == "" {
		return false
	}
	segStart := true
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '.' {
			if segStart {
				return false
			}
			segStart = true
			continue
		}
		if segStart {
			if !isASCIIAlpha(c) && c != '_' {
				return false
			}
			segStart = false
		} else if !isASCIIAlphaNum(c) && c != '_' {
			return false
		}
	}
	return !segStart
}

func isValidTypeParamRaw(raw string) bool {
	if raw == "" {
		return false
	}
	if !isASCIIAlpha(raw[0]) && raw[0] != '_' {
		return false
	}
	for i := 1; i < len(raw); i++ {
		c := raw[i]
		if c == '\\' {
			if i+1 == len(raw) {
				// Trailing backslash is preserved as literal '\' by unescape.
				return true
			}
			i++
			if !isEscapableSignatureChar(raw[i], true) {
				return false
			}
			continue
		}
		if !isASCIIAlphaNum(c) && c != '_' {
			return false
		}
	}
	return true
}

func isValidTypeParamName(name string) bool {
	if name == "" {
		return false
	}
	if !isASCIIAlpha(name[0]) && name[0] != '_' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !isASCIIAlphaNum(c) && c != '_' && !isEscapableSignatureChar(c, true) {
			return false
		}
	}
	return true
}

type parseFrame struct {
	nameStr        string
	paramList      []string
	params         []*TypeSpec
	nextParam      int
	remainingDepth int
}

// parseTypeSignature parses a type signature iteratively using an explicit
// stack to enforce maxTypeSignatureDepth without Go stack overflow.
func parseTypeSignature(sig string) (*TypeSpec, error) {
	var stack []parseFrame
	currentSig := sig
	remainingDepth := maxTypeSignatureDepth

	for {
		if remainingDepth <= 0 {
			return nil, errNestingDepthExceeded
		}
		currentSig = trimUnescapedWhitespace(currentSig)
		if currentSig == "" {
			return nil, errEmptyTypeSignature
		}

		var completed *TypeSpec
		if currentSig[0] == '~' {
			paramName := currentSig[1:]
			if paramName == "" {
				return nil, errInvalidTypeParamName
			}
			lessIdx, err := findTopLevelChar(paramName, '<', false, "Invalid signature")
			if err != nil {
				return nil, err
			}
			commaIdx, err := findTopLevelChar(paramName, ',', false, "Invalid signature")
			if err != nil {
				return nil, err
			}
			if lessIdx != -1 || commaIdx != -1 || !isValidTypeParamRaw(paramName) {
				return nil, errInvalidTypeParamName
			}
			completed = NewTypeParamSpec(unescape(paramName))
		} else {
			lessIdx, err := findTopLevelChar(currentSig, '<', false, "Invalid type signature")
			if err != nil {
				return nil, err
			}
			if lessIdx != -1 {
				if currentSig[len(currentSig)-1] != '>' {
					return nil, errMissingClosingBracket
				}
				paramsStr := trimUnescapedWhitespace(currentSig[lessIdx+1 : len(currentSig)-1])
				if paramsStr == "" {
					return nil, errEmptyTypeParamList
				}
				paramList, err := splitTopLevel(paramsStr, ',', "Invalid type signature")
				if err != nil {
					return nil, err
				}
				frame := parseFrame{
					nameStr:        unescape(trimUnescapedWhitespace(currentSig[:lessIdx])),
					paramList:      paramList,
					params:         make([]*TypeSpec, 0, len(paramList)),
					nextParam:      1,
					remainingDepth: remainingDepth,
				}
				currentSig = frame.paramList[0]
				remainingDepth = frame.remainingDepth - 1
				stack = append(stack, frame)
				continue
			}
			completed, err = buildTypeSpec(unescape(currentSig), nil, remainingDepth)
			if err != nil {
				return nil, err
			}
		}

		for {
			if len(stack) == 0 {
				return completed, nil
			}
			top := &stack[len(stack)-1]
			top.params = append(top.params, completed)
			if top.nextParam < len(top.paramList) {
				currentSig = top.paramList[top.nextParam]
				top.nextParam++
				remainingDepth = top.remainingDepth - 1
				break
			}
			frame := *top
			stack = stack[:len(stack)-1]
			var err error
			completed, err = buildTypeSpec(frame.nameStr, frame.params, frame.remainingDepth)
			if err != nil {
				return nil, err
			}
		}
	}
}
