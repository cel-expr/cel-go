// Copyright 2022 Google LLC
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
// See the License for the me.
// limitations under the License.

package types

import (
	"errors"
	"fmt"
	"iter"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"google.golang.org/protobuf/reflect/protoreflect"

	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"

	structpb "google.golang.org/protobuf/types/known/structpb"
)

var (
	nativeObjTraitMask = traits.FieldTesterType | traits.IndexerType
	jsonValueType      = reflect.TypeFor[*structpb.Value]()
	jsonStructType     = reflect.TypeFor[*structpb.Struct]()

	pbMsgInterfaceType = reflect.TypeFor[protoreflect.ProtoMessage]()
	refValType         = reflect.TypeFor[ref.Val]()
	timestampType      = reflect.TypeFor[time.Time]()
	durationType       = reflect.TypeFor[time.Duration]()

	errDuplicatedFieldName = errors.New("field name already exists in struct")
)

// NewNativeType constructs a NativeType instance for a Go struct reflect.Type.
func NewNativeType(rawType reflect.Type, opts ...NativeTypeOption) (*NativeType, error) {
	tpOptions := NativeTypeOptions{}
	for _, opt := range opts {
		if err := opt(&tpOptions); err != nil {
			return nil, err
		}
	}
	return newNativeType(rawType, tpOptions)
}

// NativeTypesFieldNameHandler is a handler for mapping a reflect.StructField to a CEL field name.
// This can be used to override the default Go struct field to CEL field name mapping.
type NativeTypesFieldNameHandler = func(field reflect.StructField) string

// fieldNameResolver maps a struct field to its CEL name and whether it is skipped, keeping a
// literal quoted "-" field name (e.g. `cel:"'-'"` or `json:"'-'"`) distinct from a skip tag (`"-"`).
type fieldNameResolver func(field reflect.StructField) (name string, skip bool)

// NativeTypeOptions holds options for native types.
type NativeTypeOptions struct {
	fieldNameHandler fieldNameResolver
	typeName         string
	adapter          Adapter
}

// NativeTypeOption is a functional option for configuring handling of native types.
type NativeTypeOption func(*NativeTypeOptions) error

// NativeTypeAdapter sets the TypeAdapter to use when adapting nested dynamic fields for a NativeType.
func NativeTypeAdapter(adapter Adapter) NativeTypeOption {
	return func(opts *NativeTypeOptions) error {
		opts.adapter = adapter
		return nil
	}
}

// NativeTypeAlias configures a custom CEL type name (alias) for a native type.
func NativeTypeAlias(alias string) NativeTypeOption {
	return func(opts *NativeTypeOptions) error {
		opts.typeName = alias
		return nil
	}
}

// NativeTypeDesc describes a native Go struct type for registration with CEL.
type NativeTypeDesc struct {
	refType reflect.Type
	options []NativeTypeOption
}

// ReflectType returns the reflect.Type wrapped by this descriptor.
func (d *NativeTypeDesc) ReflectType() reflect.Type {
	return d.refType
}

// Options returns the NativeTypeOption slice for this descriptor.
func (d *NativeTypeDesc) Options() []NativeTypeOption {
	return d.options
}

// NativeTypeFor constructs a NativeTypeDesc for a Go struct type T with the given options.
func NativeTypeFor[T any](opts ...NativeTypeOption) *NativeTypeDesc {
	return NativeTypeOf(reflect.TypeFor[T](), opts...)
}

// NativeTypeOf constructs a NativeTypeDesc for a Go struct reflect.Type with the given options.
//
// Use NativeTypeOf for types which are only known at runtime, and NativeTypeFor otherwise.
func NativeTypeOf(refType reflect.Type, opts ...NativeTypeOption) *NativeTypeDesc {
	return &NativeTypeDesc{
		refType: refType,
		options: opts,
	}
}

// ParseStructTags configures if native types field names should be overridable by CEL struct tags.
// This is equivalent to ParseStructTag("cel").
//
// A tag starting with "-" (e.g. `cel:"-"` or `cel:"-,"`) marks the field as skipped.
// A literal "-" can be specified by single-quoting the name (e.g. `cel:"'-'"`).
//
// Skipping an embedded struct also skips the fields promoted from it, so they cannot be
// reached through the enclosing struct.
//
// A field skipped by the configured CEL tag (e.g. `cel:"-"`) is hidden from CEL expressions
// and excluded from CEL JSON/YAML serialization and parsing (`ConvertToNative` to a protobuf
// `Struct`/`Value`, `json.encode`, `json.parse`, `yaml.encode`, `yaml.parse`). A field tagged
// `json:"-"` is excluded from JSON/YAML serialization while remaining visible to CEL unless it
// is also skipped from CEL. Configuring ParseStructTag("json") makes CEL visibility and
// serialization agree.
func ParseStructTags(enabled bool) NativeTypeOption {
	if enabled {
		return ParseStructTag("cel")
	}
	return ParseStructField(nil)
}

// ParseStructTag configures the struct tag to parse. The 0th item in the tag is used as the name of the CEL field.
//
// A tag starting with "-" (e.g. `cel:"-"` or `cel:"-,"`) marks the field as skipped.
// A literal "-" can be specified by single-quoting the name (e.g. `cel:"'-'"`).
//
// Skipping an embedded struct also skips the fields promoted from it, so they cannot be
// reached through the enclosing struct.
//
// Fields skipped by the configured tag are hidden from CEL and excluded from CEL JSON/YAML
// serialization and parsing; fields tagged `json:"-"` are excluded from serialization.
// See ParseStructTags for details.
func ParseStructTag(tag string) NativeTypeOption {
	return func(opts *NativeTypeOptions) error {
		opts.fieldNameHandler = func(field reflect.StructField) (string, bool) {
			tagInfo := parseStructTag(field, tag, field.Name)
			return tagInfo.Name, tagInfo.Skip
		}
		return nil
	}
}

// ParseStructField configures how to parse Go struct fields. It can be used to customize struct
// field parsing. Returning "" or "-" skips the field from CEL visibility, nested type registration,
// and CEL JSON/YAML serialization and parsing.
func ParseStructField(handler NativeTypesFieldNameHandler) NativeTypeOption {
	return func(opts *NativeTypeOptions) error {
		if handler == nil {
			opts.fieldNameHandler = nil
			return nil
		}
		opts.fieldNameHandler = func(field reflect.StructField) (string, bool) {
			name := handler(field)
			return name, isSkippedFieldName(name)
		}
		return nil
	}
}

func isSkippedFieldName(name string) bool {
	return name == "" || name == "-"
}

type nativeJSONField struct {
	index     []int
	jsonName  string
	omitEmpty bool
	hasTag    bool
	fieldType reflect.Type
}

// NativeType represents a CEL struct type descriptor generated from a native Go struct.
type NativeType struct {
	typeName     string
	refType      reflect.Type
	fields       []reflect.StructField
	fieldsByName map[string]reflect.StructField
	jsonFields   []nativeJSONField
	adapter      Adapter
}

// Clone creates a copy of the NativeType with optional configuration overrides.
func (t *NativeType) Clone(opts ...NativeTypeOption) (*NativeType, error) {
	if t == nil {
		return nil, nil
	}
	if len(opts) == 0 {
		cpy := *t
		return &cpy, nil
	}
	tpOptions := NativeTypeOptions{
		typeName: t.typeName,
		adapter:  t.adapter,
	}
	for _, opt := range opts {
		if err := opt(&tpOptions); err != nil {
			return nil, err
		}
	}
	if tpOptions.fieldNameHandler == nil {
		return &NativeType{
			typeName:     tpOptions.typeName,
			refType:      t.refType,
			fields:       t.fields,
			fieldsByName: t.fieldsByName,
			jsonFields:   t.jsonFields,
			adapter:      tpOptions.adapter,
		}, nil
	}
	return newNativeType(t.refType, tpOptions)
}

// ReflectType implements StructTypeDescriptor.
func (t *NativeType) ReflectType() reflect.Type {
	return t.refType
}

// Adapt implements StructTypeDescriptor.
func (t *NativeType) Adapt(adapter Adapter, value any) ref.Val {
	if value == nil {
		return NullValue
	}
	refVal := reflect.ValueOf(value)
	var structPtr unsafe.Pointer
	if refVal.Kind() == reflect.Pointer {
		if refVal.IsNil() {
			return NullValue
		}
		structPtr = unsafe.Pointer(refVal.Pointer())
		refVal = refVal.Elem()
	} else if refVal.Kind() == reflect.Struct {
		if !isDirectIface(t.refType) {
			structPtr = anyDataPtr(value)
		} else {
			ptr := reflect.New(t.refType)
			ptr.Elem().Set(refVal)
			structPtr = unsafe.Pointer(ptr.Pointer())
		}
	}
	return &nativeObj{
		adapter:   adapter,
		val:       value,
		valType:   t,
		refValue:  refVal,
		structPtr: structPtr,
	}
}

// ConvertToNative implements ref.Val.ConvertToNative.
func (t *NativeType) ConvertToNative(typeDesc reflect.Type) (any, error) {
	return nil, fmt.Errorf("type conversion error for type to '%v'", typeDesc)
}

// MarshalJSON implements json.Marshaler to ensure type values do not participate in JSON encoding.
func (t *NativeType) MarshalJSON() ([]byte, error) {
	return nil, fmt.Errorf("type conversion not supported for 'type'")
}

// ConvertToType implements ref.Val.ConvertToType.
func (t *NativeType) ConvertToType(typeVal ref.Type) ref.Val {
	switch typeVal {
	case TypeType:
		return TypeType
	}
	return NewErr("type conversion error from '%s' to '%s'", TypeType, typeVal)
}

// Equal returns true if both type names are equal to each other.
func (t *NativeType) Equal(other ref.Val) ref.Val {
	otherType, ok := other.(ref.Type)
	return Bool(ok && t.TypeName() == otherType.TypeName())
}

// HasTrait implements the ref.Type interface method.
func (t *NativeType) HasTrait(trait int) bool {
	return nativeObjTraitMask&trait == trait
}

// String implements the fmt.Stringer interface method.
func (t *NativeType) String() string {
	return t.typeName
}

// Type implements the ref.Val interface method.
func (t *NativeType) Type() ref.Type {
	return TypeType
}

// TypeName implements the ref.Type interface method.
func (t *NativeType) TypeName() string {
	return t.typeName
}

// Value implements the ref.Val interface method.
func (t *NativeType) Value() any {
	return t.typeName
}

// NativeToValue implements the ref.TypeAdapter interface method.
func (t *NativeType) NativeToValue(value any) ref.Val {
	return t.adapterFrom(nil).NativeToValue(value)
}

func (t *NativeType) hasField(fieldName string) (reflect.StructField, bool) {
	f, found := t.fieldsByName[fieldName]
	if !found {
		return reflect.StructField{}, false
	}
	return f, true
}

// FieldNames provides the list of field names for this type.
func (t *NativeType) FieldNames() []string {
	fields := make([]string, 0, len(t.fieldsByName))
	for fieldName := range t.fieldsByName {
		fields = append(fields, fieldName)
	}
	return fields
}

// FindFieldType looks up a field by name and provides the type and accessors.
func (t *NativeType) FindFieldType(fieldName string) (*FieldType, bool) {
	reg, _ := t.adapter.(*Registry)
	return t.findFieldType(reg, fieldName)
}

func (t *NativeType) findFieldType(reg *Registry, fieldName string) (*FieldType, bool) {
	refField, found := t.hasField(fieldName)
	if !found {
		return nil, false
	}
	celType, ok := convertToCelType(reg, refField.Type)
	if !ok {
		return nil, false
	}
	// Accessors adapt raw field values with t.adapter when the object is not a *nativeObj, so bind
	// them to reg as well to keep GetFrom consistent with celType when reg is a copy of t.adapter.
	accessors := t
	if reg != nil && t.adapter != Adapter(reg) {
		accessors, _ = t.Clone(NativeTypeAdapter(reg))
	}
	return &FieldType{
		Type:    celType,
		IsSet:   accessors.makeFieldTester(refField),
		GetFrom: accessors.makeFieldGetter(refField),
	}, true
}

// NewValue constructs a new native Go struct instance populated with given field values.
func (t *NativeType) NewValue(adapter Adapter, fields map[string]ref.Val) ref.Val {
	refPtr := reflect.New(t.refType)
	refVal := refPtr.Elem()
	for fieldName, val := range fields {
		refFieldDef, isDefined := t.hasField(fieldName)
		if !isDefined {
			return NewErr("no such field: %s", fieldName)
		}
		fieldVal, err := val.ConvertToNative(refFieldDef.Type)
		if err != nil {
			return NewErrFromString(err.Error())
		}
		refField := safeSetFieldByIndex(refVal, refFieldDef.Index)
		if !refField.IsValid() {
			return NewErr("cannot set field: %s", fieldName)
		}
		refField.Set(reflect.ValueOf(fieldVal))
	}
	return adapter.NativeToValue(refPtr.Interface())
}

type nativeObj struct {
	adapter   Adapter
	val       any
	valType   *NativeType
	refValue  reflect.Value
	structPtr unsafe.Pointer
	aggSize   uint32
}

func (o *nativeObj) ConvertToNative(typeDesc reflect.Type) (any, error) {
	if o.refValue.Type() == typeDesc {
		if reflect.TypeOf(o.val) == typeDesc {
			return o.val, nil
		}
		return o.refValue.Interface(), nil
	}
	if typeDesc.Kind() == reflect.Pointer && o.refValue.Type() == typeDesc.Elem() {
		if reflect.TypeOf(o.val) == typeDesc {
			return o.val, nil
		}
		ptr := reflect.New(o.refValue.Type())
		ptr.Elem().Set(o.refValue)
		return ptr.Interface(), nil
	}
	switch typeDesc {
	case jsonValueType:
		jsonStruct, err := o.ConvertToNative(jsonStructType)
		if err != nil {
			return nil, err
		}
		return structpb.NewStructValue(jsonStruct.(*structpb.Struct)), nil
	case jsonStructType:
		fields := make(map[string]*structpb.Value, len(o.valType.jsonFields))
		for name, fieldCELVal := range o.JSONFields() {
			fieldJSONVal, err := fieldCELVal.ConvertToNative(jsonValueType)
			if err != nil {
				return nil, err
			}
			fields[name] = fieldJSONVal.(*structpb.Value)
		}
		return &structpb.Struct{Fields: fields}, nil
	}
	return nil, fmt.Errorf("type conversion error from '%v' to '%v'", o.Type(), typeDesc)
}

// JSONFields returns the members of the native struct which are included when serializing it as a
// JSON object, in struct field order, as pairs of JSON member name and CEL field value. The member
// name is the `json` struct tag name when present, otherwise the CEL field name.
//
// A field is omitted when it is skipped by its `json` tag or by the configured CEL field name
// handler (e.g. `cel:"-"`), or when its value is zero and the field has no `json` tag, is tagged
// `omitempty`, or is a pointer, slice, map, or interface.
func (o *nativeObj) JSONFields() iter.Seq2[string, ref.Val] {
	return func(yield func(string, ref.Val) bool) {
		refVal := reflect.Indirect(o.refValue)
		adapter := o.adapterFrom()
		for _, jf := range o.valType.jsonFields {
			fieldValue := safeGetFieldByIndex(refVal, jf.index)
			if !fieldValue.IsValid() {
				continue
			}
			if !jf.hasTag || jf.omitEmpty || fieldValue.Kind() == reflect.Pointer || fieldValue.Kind() == reflect.Slice || fieldValue.Kind() == reflect.Map || fieldValue.Kind() == reflect.Interface {
				if isNativeValueZero(adapter, fieldValue, true) {
					continue
				}
			}
			if !yield(jf.jsonName, adapter.NativeToValue(fieldValue.Interface())) {
				return
			}
		}
	}
}

// JSONFieldType returns the CEL type of the field which is serialized as the JSON object member
// with the given name, using the same Go to CEL type mapping as the struct's CEL fields. Names are
// matched exactly, and the result is false when no field is serialized under the name.
func (o *nativeObj) JSONFieldType(name string) (*Type, bool) {
	jf, found := o.valType.findJSONField(name)
	if !found {
		return nil, false
	}
	reg, _ := o.adapterFrom().(*Registry)
	return convertToCelType(reg, jf.fieldType)
}

// WithJSONFields returns a new value of the native struct type with each field set from the value
// of the JSON object member it is serialized as, keyed by member name. The receiver's own field
// values are not used. Each value is converted to the Go type of its field with ConvertToNative,
// and fields without a value (or whose converted value is nil) are left unset. An error value is
// returned if a name has no field or a value cannot be converted to the field's type.
func (o *nativeObj) WithJSONFields(fields map[string]ref.Val) ref.Val {
	refPtr := reflect.New(o.valType.refType)
	refVal := refPtr.Elem()
	for name, val := range fields {
		jf, found := o.valType.findJSONField(name)
		if !found {
			return NewErr("no such field: %s", name)
		}
		if val == nil {
			continue
		}
		fieldVal, err := val.ConvertToNative(jf.fieldType)
		if err != nil {
			return NewErrFromString(err.Error())
		}
		if fieldVal == nil {
			continue
		}
		refField := safeSetFieldByIndex(refVal, jf.index)
		if !refField.IsValid() {
			return NewErr("cannot set field: %s", name)
		}
		refField.Set(reflect.ValueOf(fieldVal))
	}
	return o.adapterFrom().NativeToValue(refPtr.Interface())
}

func (t *NativeType) findJSONField(name string) (nativeJSONField, bool) {
	for _, jf := range t.jsonFields {
		if jf.jsonName == name {
			return jf, true
		}
	}
	return nativeJSONField{}, false
}

// NativeToValue implements the ref.TypeAdapter interface method.
func (o *nativeObj) NativeToValue(value any) ref.Val {
	return o.adapterFrom().NativeToValue(value)
}

type structTagInfo struct {
	Name      string
	OmitEmpty bool
	Skip      bool
	HasTag    bool
}

// parseStructTag parses a struct field's tag for the given tagName (e.g. "cel" or "json").
//
// If the tag name or leading comma-separated segment is "-" (such as `json:"-"` or `json:"-,"`),
// the field is marked as skipped. To specify a literal "-" as the field name, single quotes
// can be used, such as `json:"'-'"`.
func parseStructTag(field reflect.StructField, tagName, defaultName string) structTagInfo {
	tag, found := field.Tag.Lookup(tagName)
	if !found {
		return structTagInfo{Name: defaultName}
	}
	parts := strings.Split(tag, ",")
	if parts[0] == "-" {
		return structTagInfo{Skip: true, HasTag: true}
	}
	name := strings.Trim(parts[0], "'")
	if name == "" {
		name = defaultName
	}
	omitEmpty := false
	for _, opt := range parts[1:] {
		if opt == "omitempty" {
			omitEmpty = true
		}
	}
	return structTagInfo{
		Name:      name,
		OmitEmpty: omitEmpty,
		HasTag:    true,
	}
}

func (o *nativeObj) ConvertToType(typeVal ref.Type) ref.Val {
	switch typeVal {
	case TypeType:
		return o.valType
	default:
		if typeVal.TypeName() == o.valType.typeName {
			return o
		}
	}
	return NewErr("type conversion error from '%s' to '%s'", o.Type(), typeVal)
}

// Equal implements the ref.Val interface method.
//
// Two values are equal when they have the same type and every field visible to CEL is equal under
// CEL equality. Fields hidden from CEL (unexported, tagged `cel:"-"`, or of unsupported types)
// never affect the result, including within nested values. Fields promoted through a nil embedded
// pointer read as zero values.
func (o *nativeObj) Equal(other ref.Val) ref.Val {
	otherNtv, ok := other.(*nativeObj)
	if !ok || o.valType.refType != otherNtv.valType.refType {
		return False
	}
	adapter := o.adapterFrom()
	for _, field := range o.valType.fieldsByName {
		fieldVal := safeGetFieldByIndex(o.refValue, field.Index)
		otherFieldVal := safeGetFieldByIndex(otherNtv.refValue, field.Index)
		if fieldVal.IsZero() && otherFieldVal.IsZero() {
			continue
		}
		if adaptFieldValue(adapter, fieldVal).Equal(adaptFieldValue(adapter, otherFieldVal)) != True {
			return False
		}
	}
	return True
}

// IsZeroValue implements the traits.Zeroer interface method. Only the fields visible to CEL are
// considered, recursing into registered nested value-typed native structs.
func (o *nativeObj) IsZeroValue() bool {
	if !o.refValue.IsValid() || o.refValue.IsZero() {
		return true
	}
	adapter := o.adapterFrom()
	for _, field := range o.valType.fieldsByName {
		if !isNativeValueZero(adapter, safeGetFieldByIndex(o.refValue, field.Index), false) {
			return false
		}
	}
	return true
}

func (o *nativeObj) IsSet(field ref.Val) ref.Val {
	refField, refErr := o.getReflectedField(field)
	if refErr != nil {
		return refErr
	}
	return Bool(refField.IsValid() && !isNativeValueZero(o.adapterFrom(), refField, false))
}

func isSpecialStructType(rt reflect.Type) bool {
	return rt == timestampType ||
		rt.Implements(refValType) ||
		reflect.PointerTo(rt).Implements(refValType) ||
		rt.Implements(pbMsgInterfaceType) ||
		reflect.PointerTo(rt).Implements(pbMsgInterfaceType)
}

func findNativeType(adapter Adapter, rt reflect.Type) *NativeType {
	for reg, ok := adapter.(*Registry); ok && reg != nil; reg, ok = reg.adapter.(*Registry) {
		if st, found := reg.findStructDescriptorByReflectType(rt); found {
			nt, _ := st.(*NativeType)
			return nt
		}
	}
	return nil
}

// isNativeValueZero reports whether v is zero with respect to its visible fields, recursing into
// registered nested value-typed native structs. When forJSON is true, JSON-visible fields are
// checked instead of CEL-visible fields.
func isNativeValueZero(adapter Adapter, v reflect.Value, forJSON bool) bool {
	if !v.IsValid() || v.IsZero() {
		return true
	}
	if v.Kind() != reflect.Struct || isSpecialStructType(v.Type()) {
		return false
	}
	nt := findNativeType(adapter, v.Type())
	if nt == nil {
		return false
	}
	if forJSON {
		for _, jf := range nt.jsonFields {
			if !isNativeValueZero(adapter, safeGetFieldByIndex(v, jf.index), true) {
				return false
			}
		}
		return true
	}
	for _, field := range nt.fieldsByName {
		if !isNativeValueZero(adapter, safeGetFieldByIndex(v, field.Index), false) {
			return false
		}
	}
	return true
}

func (o *nativeObj) Get(field ref.Val) ref.Val {
	refField, refErr := o.getReflectedField(field)
	if refErr != nil {
		return refErr
	}
	return adaptFieldValue(o.adapterFrom(), refField)
}

func (o *nativeObj) adapterFrom() Adapter {
	if o.adapter != nil {
		return o.adapter
	}
	return o.valType.adapterFrom(nil)
}

func (o *nativeObj) getReflectedField(field ref.Val) (reflect.Value, ref.Val) {
	fieldName, ok := field.(String)
	if !ok {
		return reflect.Value{}, MaybeNoSuchOverloadErr(field)
	}
	fieldNameStr := string(fieldName)
	refField, isDefined := o.valType.hasField(fieldNameStr)
	if !isDefined {
		return reflect.Value{}, NewErr("no such field: %s", fieldName)
	}
	refVal := reflect.Indirect(o.refValue)
	return safeGetFieldByIndex(refVal, refField.Index), nil
}

func (o *nativeObj) Type() ref.Type {
	return o.valType
}

func (o *nativeObj) Value() any {
	return o.val
}

// AggregateSize implements the AggregateSizeVisitor interface method.
func (o *nativeObj) AggregateSize(sizer AggregateSizer) uint32 {
	if sz := atomic.LoadUint32(&o.aggSize); sz != 0 {
		return sz
	}
	refVal := reflect.Indirect(o.refValue)
	if !refVal.IsValid() {
		return 1
	}
	total := uint32(1)
	adapter := o.adapterFrom()
	for _, fieldType := range o.valType.fieldsByName {
		fieldValue := safeGetFieldByIndex(refVal, fieldType.Index)
		if isNativeValueZero(adapter, fieldValue, false) {
			continue
		}
		if total = safeAddUint32(total, sizer.AggregateSize(fieldValue)); total == math.MaxUint32 {
			break
		}
	}
	if cacheableAggregateSize(sizer) {
		atomic.StoreUint32(&o.aggSize, total)
	}
	return total
}

func getNativeTypeName(refType reflect.Type, customName string) string {
	if customName != "" {
		return customName
	}
	return fmt.Sprintf("%s.%s", simplePkgAlias(refType.PkgPath()), refType.Name())
}

func newNativeTypes(rawType reflect.Type, options NativeTypeOptions) ([]*NativeType, error) {
	nt, err := newNativeType(rawType, options)
	if err != nil {
		return nil, err
	}
	result := []*NativeType{nt}

	unwrappedRaw := rawType
	if unwrappedRaw.Kind() == reflect.Pointer {
		unwrappedRaw = unwrappedRaw.Elem()
	}
	alreadySeen := map[string]struct{}{
		unwrappedRaw.String(): {},
	}
	var iterateStructMembers func(reflect.Type)
	iterateStructMembers = func(t reflect.Type) {
		if t.Implements(reflect.TypeFor[ref.Val]()) {
			return
		}
		k := t.Kind()
		if k == reflect.Pointer || k == reflect.Slice || k == reflect.Array {
			iterateStructMembers(t.Elem())
			return
		}
		if k == reflect.Map {
			iterateStructMembers(t.Key())
			iterateStructMembers(t.Elem())
			return
		}
		if t.Kind() != reflect.Struct {
			return
		}
		if _, seen := alreadySeen[t.String()]; seen {
			return
		}
		alreadySeen[t.String()] = struct{}{}
		// Nested member structs use fieldNameHandler only (custom typeName applies to root rawType)
		nestedOpts := NativeTypeOptions{
			fieldNameHandler: options.fieldNameHandler,
			adapter:          options.adapter,
		}
		nestedNT, ntErr := newNativeType(t, nestedOpts)
		if ntErr != nil {
			err = ntErr
			return
		}
		result = append(result, nestedNT)

		for _, field := range nestedNT.fields {
			iterateStructMembers(field.Type)
		}
	}
	for _, field := range nt.fields {
		iterateStructMembers(field.Type)
	}

	return result, err
}

func resolveFieldName(f reflect.StructField, handler fieldNameResolver) (string, bool) {
	if handler == nil {
		return f.Name, false
	}
	return handler(f)
}

func newNativeType(rawType reflect.Type, options NativeTypeOptions) (*NativeType, error) {
	refType := rawType
	if refType.Kind() == reflect.Pointer {
		refType = refType.Elem()
	}
	if !isValidObjectType(refType) {
		return nil, fmt.Errorf("unsupported reflect.Type %v, must be reflect.Struct", rawType)
	}
	fields, fieldsByName, err := celFields(refType, options.fieldNameHandler)
	if err != nil {
		return nil, err
	}
	return &NativeType{
		typeName:     getNativeTypeName(refType, options.typeName),
		refType:      refType,
		fields:       fields,
		fieldsByName: fieldsByName,
		jsonFields:   jsonFieldsOf(refType, options.fieldNameHandler),
		adapter:      options.adapter,
	}, nil
}

// celFields determines the fields of a struct which are visible to CEL authors, returning them in
// deterministic struct declaration order alongside a map keyed by their CEL field name.
//
// A field is visible unless it is skipped according to the configured field name handler, which
// consults the configured struct tag (e.g. `cel:"-"`).
func celFields(refType reflect.Type, handler fieldNameResolver) ([]reflect.StructField, map[string]reflect.StructField, error) {
	skipped := func(f reflect.StructField) bool {
		_, skip := resolveFieldName(f, handler)
		return skip
	}
	fields := visibleFields(refType, skipped)
	fieldsByName := make(map[string]reflect.StructField, len(fields))
	for _, field := range fields {
		fieldName, _ := resolveFieldName(field, handler)
		if _, found := fieldsByName[fieldName]; found {
			return nil, nil, fmt.Errorf("invalid field name `%s` in struct `%s`: %w", fieldName, refType.Name(), errDuplicatedFieldName)
		}
		fieldsByName[fieldName] = field
	}
	return fields, fieldsByName, nil
}

// jsonFieldsOf determines the fields of a struct which are included when serializing to JSON
// (and by extension YAML), along with their serialized names.
//
// A field is serialized unless it is skipped by the `json` struct tag (`json:"-"`) or by the
// configured CEL field name handler (e.g. `cel:"-"`). Embedded structs follow encoding/json
// conventions: those without a json name are serialized inline via their promoted fields, those
// with a json name are serialized as a nested object. The serialized name is the json tag name
// when present, otherwise the CEL field name.
func jsonFieldsOf(refType reflect.Type, handler fieldNameResolver) []nativeJSONField {
	skipped := func(f reflect.StructField) bool {
		if parseStructTag(f, "json", "").Skip {
			return true
		}
		_, skip := resolveFieldName(f, handler)
		return skip
	}
	var jsonFields []nativeJSONField
	for _, field := range visibleFields(refType, skipped) {
		if field.Anonymous && !hasJSONName(field) {
			continue
		}
		if isPromotedThroughNamedJSONField(refType, field) {
			continue
		}
		defaultName, _ := resolveFieldName(field, handler)
		tagInfo := parseStructTag(field, "json", defaultName)
		jsonFields = append(jsonFields, nativeJSONField{
			index:     field.Index,
			jsonName:  tagInfo.Name,
			omitEmpty: tagInfo.OmitEmpty,
			hasTag:    tagInfo.HasTag,
			fieldType: field.Type,
		})
	}
	return jsonFields
}

// visibleFields returns the exported, supported fields of a struct which are not skipped.
//
// A field is skipped when the predicate holds for the field itself or for any embedded struct
// through which the field is promoted, so that a skipped embedded struct cannot be reached via
// its members.
func visibleFields(refType reflect.Type, skipped func(reflect.StructField) bool) []reflect.StructField {
	var fields []reflect.StructField
	for _, field := range reflect.VisibleFields(refType) {
		if !field.IsExported() || !isSupportedType(field.Type) {
			continue
		}
		if isSkippedField(refType, field, skipped) {
			continue
		}
		fields = append(fields, field)
	}
	return fields
}

// isSkippedField reports whether the field, or any embedded struct through which it is
// promoted, satisfies the skip predicate.
func isSkippedField(refType reflect.Type, field reflect.StructField, skipped func(reflect.StructField) bool) bool {
	if skipped(field) {
		return true
	}
	return slices.ContainsFunc(embeddedAncestors(refType, field), skipped)
}

// embeddedAncestors returns the chain of embedded struct fields through which a promoted
// field is reached, from outermost to innermost. The result is empty for direct fields.
func embeddedAncestors(refType reflect.Type, field reflect.StructField) []reflect.StructField {
	if len(field.Index) <= 1 {
		return nil
	}
	ancestors := make([]reflect.StructField, 0, len(field.Index)-1)
	cur := refType
	for _, idx := range field.Index[:len(field.Index)-1] {
		if cur.Kind() == reflect.Pointer {
			cur = cur.Elem()
		}
		if cur.Kind() != reflect.Struct || idx >= cur.NumField() {
			return ancestors
		}
		parent := cur.Field(idx)
		ancestors = append(ancestors, parent)
		cur = parent.Type
	}
	return ancestors
}

// hasJSONName reports whether the field carries a json tag with an explicit name.
func hasJSONName(field reflect.StructField) bool {
	tagInfo := parseStructTag(field, "json", "")
	return tagInfo.HasTag && tagInfo.Name != ""
}

// isPromotedThroughNamedJSONField reports whether a promoted field is reached through an
// embedded struct with a json name, in which case the field is serialized within that
// struct's nested object rather than inline.
func isPromotedThroughNamedJSONField(refType reflect.Type, field reflect.StructField) bool {
	return slices.ContainsFunc(embeddedAncestors(refType, field), hasJSONName)
}

func adaptFieldValue(adapter Adapter, refField reflect.Value) ref.Val {
	return adapter.NativeToValue(getFieldValue(adapter, refField))
}

func safeSetFieldByIndex(v reflect.Value, index []int) reflect.Value {
	for _, i := range index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct || i >= v.NumField() {
			return reflect.Value{}
		}
		v = v.Field(i)
	}
	return v
}

func safeGetFieldByIndex(v reflect.Value, index []int) reflect.Value {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return reflect.Value{}
		}
		v = v.Elem()
	}
	if len(index) == 1 {
		if v.Kind() != reflect.Struct || index[0] >= v.NumField() {
			return reflect.Value{}
		}
		return v.Field(index[0])
	}
	for _, i := range index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v = reflect.Zero(v.Type().Elem())
			} else {
				v = v.Elem()
			}
		}
		if v.Kind() != reflect.Struct || i >= v.NumField() {
			return reflect.Value{}
		}
		v = v.Field(i)
	}
	return v
}

func structFieldOffset(rootType reflect.Type, index []int) (uintptr, bool) {
	var offset uintptr
	cur := rootType
	for i, idx := range index {
		if cur.Kind() != reflect.Struct || idx >= cur.NumField() {
			return 0, false
		}
		sf := cur.Field(idx)
		offset += sf.Offset
		if i < len(index)-1 {
			cur = sf.Type
		}
	}
	return offset, true
}

func (t *NativeType) expectedTypePtrs() (ptrTyp, structTyp unsafe.Pointer) {
	ptrTyp = runtimeTypePtr(reflect.PointerTo(t.refType))
	if !isDirectIface(t.refType) {
		structTyp = runtimeTypePtr(t.refType)
	}
	return ptrTyp, structTyp
}

func (t *NativeType) structPtrFrom(obj any, expectedPtrTyp, expectedStructTyp unsafe.Pointer) (unsafe.Pointer, bool) {
	e := unpackAny(obj)
	if e.typ == expectedPtrTyp {
		return e.ptr, e.ptr != nil
	}
	if expectedStructTyp != nil && e.typ == expectedStructTyp {
		return e.ptr, e.ptr != nil
	}
	if no, ok := obj.(*nativeObj); ok && no.valType == t {
		return no.structPtr, no.structPtr != nil
	}
	return nil, false
}

func unwrapStruct(obj any) reflect.Value {
	if no, ok := obj.(*nativeObj); ok {
		return no.refValue
	}
	if rv, ok := obj.(ref.Val); ok {
		obj = rv.Value()
	}
	return reflect.ValueOf(obj)
}

func fieldTesterFor[T comparable](t *NativeType, refField reflect.StructField, offset uintptr, expectedPtrTyp, expectedStructTyp unsafe.Pointer) func(obj any) bool {
	var zero T
	return func(obj any) bool {
		if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
			return *(*T)(unsafe.Add(ptr, offset)) != zero
		}
		refVal := unwrapStruct(obj)
		refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
		return refFieldVal.IsValid() && !refFieldVal.IsZero()
	}
}

func intFieldGetter[T ~int | ~int32 | ~int64](t *NativeType, refField reflect.StructField, offset uintptr, expectedPtrTyp, expectedStructTyp unsafe.Pointer) func(obj any) (any, error) {
	return func(obj any) (any, error) {
		if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
			return Int(*(*T)(unsafe.Add(ptr, offset))), nil
		}
		refVal := unwrapStruct(obj)
		refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
		if !refFieldVal.IsValid() {
			return nil, nil
		}
		return Int(refFieldVal.Int()), nil
	}
}

func uintFieldGetter[T ~uint | ~uint32 | ~uint64](t *NativeType, refField reflect.StructField, offset uintptr, expectedPtrTyp, expectedStructTyp unsafe.Pointer) func(obj any) (any, error) {
	return func(obj any) (any, error) {
		if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
			return Uint(*(*T)(unsafe.Add(ptr, offset))), nil
		}
		refVal := unwrapStruct(obj)
		refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
		if !refFieldVal.IsValid() {
			return nil, nil
		}
		return Uint(refFieldVal.Uint()), nil
	}
}

func floatFieldGetter[T ~float32 | ~float64](t *NativeType, refField reflect.StructField, offset uintptr, expectedPtrTyp, expectedStructTyp unsafe.Pointer) func(obj any) (any, error) {
	return func(obj any) (any, error) {
		if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
			return Double(*(*T)(unsafe.Add(ptr, offset))), nil
		}
		refVal := unwrapStruct(obj)
		refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
		if !refFieldVal.IsValid() {
			return nil, nil
		}
		return Double(refFieldVal.Float()), nil
	}
}

func (t *NativeType) adapterFrom(obj any) Adapter {
	if no, ok := obj.(*nativeObj); ok && no.adapter != nil {
		return no.adapter
	}
	if t != nil && t.adapter != nil {
		return t.adapter
	}
	return DefaultTypeAdapter
}

func sliceFieldGetter[T any](t *NativeType, refField reflect.StructField, offset uintptr, expectedPtrTyp, expectedStructTyp unsafe.Pointer) func(obj any) (any, error) {
	return func(obj any) (any, error) {
		adapter := t.adapterFrom(obj)
		if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
			return NewList(adapter, *(*[]T)(unsafe.Add(ptr, offset))), nil
		}
		refVal := unwrapStruct(obj)
		refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
		if !refFieldVal.IsValid() {
			return nil, nil
		}
		return NewList(adapter, refFieldVal.Interface().([]T)), nil
	}
}

func mapFieldGetter[K comparable, V any](t *NativeType, refField reflect.StructField, offset uintptr, expectedPtrTyp, expectedStructTyp unsafe.Pointer) func(obj any) (any, error) {
	return func(obj any) (any, error) {
		adapter := t.adapterFrom(obj)
		if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
			return NewMap(adapter, *(*map[K]V)(unsafe.Add(ptr, offset))), nil
		}
		refVal := unwrapStruct(obj)
		refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
		if !refFieldVal.IsValid() {
			return nil, nil
		}
		return NewMap(adapter, refFieldVal.Interface().(map[K]V)), nil
	}
}

func (t *NativeType) makeFieldTester(refField reflect.StructField) func(obj any) bool {
	if offset, ok := structFieldOffset(t.refType, refField.Index); ok {
		expectedPtrTyp, expectedStructTyp := t.expectedTypePtrs()
		switch refField.Type.Kind() {
		case reflect.Bool:
			return fieldTesterFor[bool](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Int:
			return fieldTesterFor[int](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Int32:
			return fieldTesterFor[int32](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Int64:
			return fieldTesterFor[int64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Uint:
			return fieldTesterFor[uint](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Uint32, reflect.Float32:
			return fieldTesterFor[uint32](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Uint64, reflect.Float64:
			return fieldTesterFor[uint64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.String:
			return fieldTesterFor[string](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func, reflect.UnsafePointer, reflect.Interface:
			return fieldTesterFor[unsafe.Pointer](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Struct:
			if refField.Type == timestampType {
				return func(obj any) bool {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						return !(*time.Time)(unsafe.Add(ptr, offset)).IsZero()
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					return refFieldVal.IsValid() && !refFieldVal.IsZero()
				}
			}
			return func(obj any) bool {
				adapter := t.adapterFrom(obj)
				if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
					return !isNativeValueZero(adapter, reflect.NewAt(refField.Type, unsafe.Add(ptr, offset)).Elem(), false)
				}
				refVal := unwrapStruct(obj)
				refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
				return refFieldVal.IsValid() && !isNativeValueZero(adapter, refFieldVal, false)
			}
		}
	}
	return func(obj any) bool {
		refVal := unwrapStruct(obj)
		refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
		return refFieldVal.IsValid() && !isNativeValueZero(t.adapterFrom(obj), refFieldVal, false)
	}
}

func (t *NativeType) makeFieldGetter(refField reflect.StructField) func(obj any) (any, error) {
	if offset, ok := structFieldOffset(t.refType, refField.Index); ok {
		expectedPtrTyp, expectedStructTyp := t.expectedTypePtrs()
		switch refField.Type.Kind() {
		case reflect.Bool:
			return func(obj any) (any, error) {
				if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
					if *(*bool)(unsafe.Add(ptr, offset)) {
						return True, nil
					}
					return False, nil
				}
				refVal := unwrapStruct(obj)
				refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
				if !refFieldVal.IsValid() {
					return nil, nil
				}
				if refFieldVal.Bool() {
					return True, nil
				}
				return False, nil
			}
		case reflect.Int, reflect.Int32, reflect.Int64:
			if refField.Type == durationType {
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						return Duration{Duration: *(*time.Duration)(unsafe.Add(ptr, offset))}, nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					if !refFieldVal.IsValid() {
						return nil, nil
					}
					return Duration{Duration: time.Duration(refFieldVal.Int())}, nil
				}
			}
			switch refField.Type.Kind() {
			case reflect.Int:
				return intFieldGetter[int](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.Int32:
				return intFieldGetter[int32](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.Int64:
				return intFieldGetter[int64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			}
		case reflect.Uint, reflect.Uint32, reflect.Uint64:
			switch refField.Type.Kind() {
			case reflect.Uint:
				return uintFieldGetter[uint](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.Uint32:
				return uintFieldGetter[uint32](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.Uint64:
				return uintFieldGetter[uint64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			}
		case reflect.Float32:
			return floatFieldGetter[float32](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.Float64:
			return floatFieldGetter[float64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
		case reflect.String:
			return func(obj any) (any, error) {
				if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
					return String(*(*string)(unsafe.Add(ptr, offset))), nil
				}
				refVal := unwrapStruct(obj)
				refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
				if !refFieldVal.IsValid() {
					return nil, nil
				}
				return String(refFieldVal.String()), nil
			}
		case reflect.Slice:
			if refField.Type.Elem() == reflect.TypeFor[byte]() {
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						return Bytes(*(*[]byte)(unsafe.Add(ptr, offset))), nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					if !refFieldVal.IsValid() {
						return nil, nil
					}
					return Bytes(refFieldVal.Bytes()), nil
				}
			}
			switch refField.Type {
			case reflect.TypeFor[[]string]():
				return sliceFieldGetter[string](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]ref.Val]():
				return sliceFieldGetter[ref.Val](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]int]():
				return sliceFieldGetter[int](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]int64]():
				return sliceFieldGetter[int64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]float64]():
				return sliceFieldGetter[float64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]bool]():
				return sliceFieldGetter[bool](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]int32]():
				return sliceFieldGetter[int32](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]uint]():
				return sliceFieldGetter[uint](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]uint64]():
				return sliceFieldGetter[uint64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]uint32]():
				return sliceFieldGetter[uint32](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]float32]():
				return sliceFieldGetter[float32](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]time.Time]():
				return sliceFieldGetter[time.Time](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]time.Duration]():
				return sliceFieldGetter[time.Duration](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[[]any]():
				return sliceFieldGetter[any](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			default:
				if meta := getDynamicSliceMeta(refField.Type); meta.supported {
					elemType := meta.sliceType.Elem()
					if meta.isPtrElem {
						return func(obj any) (any, error) {
							adapter := t.adapterFrom(obj)
							if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
								elems := *(*[]unsafe.Pointer)(unsafe.Add(ptr, offset))
								return &sliceList[unsafe.Pointer]{
									Adapter:       adapter,
									elems:         elems,
									elemTypePtr:   meta.elemTypePtr,
									meta:          meta,
									qualifyRawVal: canQualifyRawVal(adapter, elemType, meta.qualifyRawVal),
									isNilSlice:    elems == nil,
								}, nil
							}
							refVal := unwrapStruct(obj)
							refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
							if !refFieldVal.IsValid() {
								return nil, nil
							}
							return NewDynamicList(adapter, refFieldVal.Interface()), nil
						}
					}
					return func(obj any) (any, error) {
						adapter := t.adapterFrom(obj)
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							hdr := *(*unsafeSlice)(unsafe.Add(ptr, offset))
							var bytes []byte
							if hdr.Data != nil && hdr.Len > 0 {
								bytes = unsafe.Slice((*byte)(hdr.Data), uintptr(hdr.Len)*meta.elemStride)
							}
							return &sliceList[byte]{
								Adapter:       adapter,
								elems:         bytes,
								elemTypePtr:   meta.elemTypePtr,
								meta:          meta,
								qualifyRawVal: canQualifyRawVal(adapter, elemType, meta.qualifyRawVal),
								isNilSlice:    hdr.Data == nil,
							}, nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						if !refFieldVal.IsValid() {
							return nil, nil
						}
						return NewDynamicList(adapter, refFieldVal.Interface()), nil
					}
				}
			}
		case reflect.Map:
			switch refField.Type {
			case reflect.TypeFor[map[string]string]():
				return mapFieldGetter[string, string](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[map[string]any]():
				return mapFieldGetter[string, any](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[map[ref.Val]ref.Val]():
				return mapFieldGetter[ref.Val, ref.Val](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[map[int64]bool]():
				return mapFieldGetter[int64, bool](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[map[string]int64]():
				return mapFieldGetter[string, int64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[map[string]int]():
				return mapFieldGetter[string, int](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[map[string]bool]():
				return mapFieldGetter[string, bool](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			case reflect.TypeFor[map[string]float64]():
				return mapFieldGetter[string, float64](t, refField, offset, expectedPtrTyp, expectedStructTyp)
			}
		case reflect.Struct:
			if refField.Type == timestampType {
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						tm := *(*time.Time)(unsafe.Add(ptr, offset))
						if tm.IsZero() {
							return Timestamp{Time: time.Unix(0, 0)}, nil
						}
						return Timestamp{Time: tm}, nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
				}
			}
			if !refField.Type.Implements(refValType) && !refField.Type.Implements(pbMsgInterfaceType) {
				expectedFieldPtrTyp := runtimeTypePtr(reflect.PointerTo(refField.Type))
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						return packAny(expectedFieldPtrTyp, unsafe.Add(ptr, offset)), nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
				}
			}
		case reflect.Pointer:
			elemType := refField.Type.Elem()
			switch elemType.Kind() {
			case reflect.Bool:
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
						if elemPtr == nil || !*(*bool)(elemPtr) {
							return False, nil
						}
						return True, nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
				}
			case reflect.Int, reflect.Int32, reflect.Int64:
				if elemType == durationType {
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return Duration{Duration: 0}, nil
							}
							return Duration{Duration: *(*time.Duration)(elemPtr)}, nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				}
				switch elemType.Kind() {
				case reflect.Int:
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return IntZero, nil
							}
							return Int(*(*int)(elemPtr)), nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				case reflect.Int32:
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return IntZero, nil
							}
							return Int(*(*int32)(elemPtr)), nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				case reflect.Int64:
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return IntZero, nil
							}
							return Int(*(*int64)(elemPtr)), nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				}
			case reflect.Uint, reflect.Uint32, reflect.Uint64:
				switch elemType.Kind() {
				case reflect.Uint:
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return Uint(0), nil
							}
							return Uint(*(*uint)(elemPtr)), nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				case reflect.Uint32:
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return Uint(0), nil
							}
							return Uint(*(*uint32)(elemPtr)), nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				case reflect.Uint64:
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return Uint(0), nil
							}
							return Uint(*(*uint64)(elemPtr)), nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				}
			case reflect.Float32, reflect.Float64:
				if elemType.Kind() == reflect.Float32 {
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return Double(0), nil
							}
							return Double(*(*float32)(elemPtr)), nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				}
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
						if elemPtr == nil {
							return Double(0), nil
						}
						return Double(*(*float64)(elemPtr)), nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
				}
			case reflect.String:
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
						if elemPtr == nil {
							return String(""), nil
						}
						return String(*(*string)(elemPtr)), nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
				}
			case reflect.Struct:
				if elemType == timestampType {
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return Timestamp{Time: time.Unix(0, 0)}, nil
							}
							tm := *(*time.Time)(elemPtr)
							if tm.IsZero() {
								return Timestamp{Time: time.Unix(0, 0)}, nil
							}
							return Timestamp{Time: tm}, nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				}
				if !refField.Type.Implements(refValType) {
					expectedFieldPtrTyp := runtimeTypePtr(refField.Type)
					var zeroFieldPtr any
					if isNullZeroPointerType(refField.Type) {
						zeroFieldPtr = NullValue
					} else {
						zeroFieldPtr = reflect.New(elemType).Interface()
					}
					return func(obj any) (any, error) {
						if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
							elemPtr := *(*unsafe.Pointer)(unsafe.Add(ptr, offset))
							if elemPtr == nil {
								return zeroFieldPtr, nil
							}
							return packAny(expectedFieldPtrTyp, elemPtr), nil
						}
						refVal := unwrapStruct(obj)
						refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
						return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
					}
				}
			}
		case reflect.Interface:
			if refField.Type == reflect.TypeFor[any]() {
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						val := *(*any)(unsafe.Add(ptr, offset))
						return t.adapterFrom(obj).NativeToValue(val), nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
				}
			}
			if refField.Type.Implements(refValType) {
				return func(obj any) (any, error) {
					if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
						val := *(*ref.Val)(unsafe.Add(ptr, offset))
						if val == nil {
							return NullValue, nil
						}
						return val, nil
					}
					refVal := unwrapStruct(obj)
					refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
					return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
				}
			}
			return func(obj any) (any, error) {
				if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
					val := reflect.NewAt(refField.Type, unsafe.Add(ptr, offset)).Elem().Interface()
					return t.adapterFrom(obj).NativeToValue(val), nil
				}
				refVal := unwrapStruct(obj)
				refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
				return getFieldValue(t.adapterFrom(obj), refFieldVal), nil
			}
		}
		return func(obj any) (any, error) {
			adapter := t.adapterFrom(obj)
			if ptr, ok := t.structPtrFrom(obj, expectedPtrTyp, expectedStructTyp); ok {
				return getFieldValue(adapter, reflect.NewAt(refField.Type, unsafe.Add(ptr, offset)).Elem()), nil
			}
			refVal := unwrapStruct(obj)
			refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
			return getFieldValue(adapter, refFieldVal), nil
		}
	}
	return func(obj any) (any, error) {
		adapter := t.adapterFrom(obj)
		refVal := unwrapStruct(obj)
		refFieldVal := safeGetFieldByIndex(refVal, refField.Index)
		return getFieldValue(adapter, refFieldVal), nil
	}
}

func isNullZeroPointerType(t reflect.Type) bool {
	switch t {
	case boolWrapperType, byteWrapperType, doubleWrapperType, floatWrapperType,
		int32WrapperType, int64WrapperType, stringWrapperType, uint32WrapperType,
		uint64WrapperType, jsonValueType, anyValueType:
		return true
	default:
		return false
	}
}

func getFieldValue(adapter Adapter, refField reflect.Value) any {
	if adapter == nil {
		adapter = DefaultTypeAdapter
	}
	if !refField.IsValid() {
		return nil
	}
	switch refField.Kind() {
	case reflect.Bool:
		if refField.Bool() {
			return True
		}
		return False
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if refField.Type() == durationType {
			return Duration{Duration: time.Duration(refField.Int())}
		}
		return Int(refField.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return Uint(refField.Uint())
	case reflect.Float32, reflect.Float64:
		return Double(refField.Float())
	case reflect.String:
		return String(refField.String())
	case reflect.Slice:
		if refField.Type().Elem() == reflect.TypeFor[byte]() {
			return Bytes(refField.Bytes())
		}
		if refField.Type() == reflect.TypeFor[[]string]() {
			return NewStringList(adapter, refField.Interface().([]string))
		}
		if refField.Type() == reflect.TypeFor[[]ref.Val]() {
			return NewRefValList(adapter, refField.Interface().([]ref.Val))
		}
	case reflect.Map:
		if refField.Type() == reflect.TypeFor[map[string]string]() {
			return NewStringStringMap(adapter, refField.Interface().(map[string]string))
		}
		if refField.Type() == reflect.TypeFor[map[string]any]() {
			return NewStringInterfaceMap(adapter, refField.Interface().(map[string]any))
		}
		if refField.Type() == reflect.TypeFor[map[ref.Val]ref.Val]() {
			return NewRefValMap(adapter, refField.Interface().(map[ref.Val]ref.Val))
		}
	case reflect.Struct:
		if refField.Type() == timestampType {
			if refField.IsZero() {
				return Timestamp{Time: time.Unix(0, 0)}
			}
			return Timestamp{Time: refField.Interface().(time.Time)}
		}
	case reflect.Pointer:
		if refField.IsZero() {
			if isNullZeroPointerType(refField.Type()) {
				return NullValue
			}
			elemType := refField.Type().Elem()
			switch elemType.Kind() {
			case reflect.Bool:
				return False
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				if elemType == durationType {
					return Duration{Duration: 0}
				}
				return IntZero
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				return Uint(0)
			case reflect.Float32, reflect.Float64:
				return Double(0)
			case reflect.String:
				return String("")
			case reflect.Struct:
				if elemType == timestampType {
					return Timestamp{Time: time.Unix(0, 0)}
				}
			}
			return reflect.New(elemType).Interface()
		}
		elemType := refField.Type().Elem()
		switch elemType.Kind() {
		case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
			reflect.Float32, reflect.Float64, reflect.String:
			return getFieldValue(adapter, refField.Elem())
		case reflect.Struct:
			if elemType == timestampType {
				return getFieldValue(adapter, refField.Elem())
			}
		}
	case reflect.Interface:
		if refField.IsNil() {
			return NullValue
		}
		return adapter.NativeToValue(refField.Interface())
	}
	return refField.Interface()
}

func simplePkgAlias(pkgPath string) string {
	paths := strings.Split(pkgPath, "/")
	return paths[len(paths)-1]
}

func isValidObjectType(refType reflect.Type) bool {
	return refType.Kind() == reflect.Struct
}

func isSupportedType(refType reflect.Type) bool {
	switch refType.Kind() {
	case reflect.Chan, reflect.Complex64, reflect.Complex128, reflect.Func, reflect.UnsafePointer, reflect.Uintptr:
		return false
	case reflect.Array, reflect.Slice:
		return isSupportedType(refType.Elem())
	case reflect.Map:
		return isSupportedType(refType.Key()) && isSupportedType(refType.Elem())
	}
	return true
}

func convertToCelType(reg *Registry, refType reflect.Type) (*Type, bool) {
	switch refType.Kind() {
	case reflect.Bool:
		return BoolType, true
	case reflect.Float32, reflect.Float64:
		return DoubleType, true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if refType == durationType {
			return DurationType, true
		}
		return IntType, true
	case reflect.String:
		return StringType, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return UintType, true
	case reflect.Array, reflect.Slice:
		refElem := refType.Elem()
		if refElem.Kind() == reflect.Uint8 {
			return BytesType, true
		}
		elemType, ok := convertToCelType(reg, refElem)
		if !ok {
			return nil, false
		}
		return NewListType(elemType), true
	case reflect.Map:
		keyType, ok := convertToCelType(reg, refType.Key())
		if !ok {
			return nil, false
		}
		elemType, ok := convertToCelType(reg, refType.Elem())
		if !ok {
			return nil, false
		}
		return NewMapType(keyType, elemType), true
	case reflect.Struct:
		if refType == timestampType {
			return TimestampType, true
		}
		if refType.Implements(refValType) {
			emptyCelVal := reflect.New(refType).Elem().Interface().(ref.Val)
			return maybeForeignType(emptyCelVal.Type()), true
		}
		if reg != nil {
			if st, found := reg.findProvidedStructDescriptor(refType); found {
				if rt, ok := st.(ref.Type); ok {
					return NewObjectType(rt.TypeName()), true
				}
			}
		}
		return NewObjectType(getNativeTypeName(refType, "")), true
	case reflect.Pointer:
		if refType.Implements(refValType) {
			emptyCelVal := reflect.New(refType.Elem()).Interface().(ref.Val)
			return maybeForeignType(emptyCelVal.Type()), true
		}
		if refType.Implements(pbMsgInterfaceType) {
			pbMsg := reflect.New(refType.Elem()).Interface().(protoreflect.ProtoMessage)
			return NewObjectType(string(pbMsg.ProtoReflect().Descriptor().FullName())), true
		}
		return convertToCelType(reg, refType.Elem())
	case reflect.Interface:
		return DynType, true
	}
	return nil, false
}
