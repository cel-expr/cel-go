// Copyright 2020 Google LLC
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

package ext

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/cost"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"go.yaml.in/yaml/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	anypb "google.golang.org/protobuf/types/known/anypb"
	durationpb "google.golang.org/protobuf/types/known/durationpb"
	emptypb "google.golang.org/protobuf/types/known/emptypb"
	structpb "google.golang.org/protobuf/types/known/structpb"
	timestamppb "google.golang.org/protobuf/types/known/timestamppb"
	wrapperspb "google.golang.org/protobuf/types/known/wrapperspb"
)

const (
	maxParseSize = 10 * 1024 * 1024 // 10MB default maximum allowed parse input size
	maxJSONSize  = maxParseSize     // 10MB maximum allowed JSON string size
	maxYAMLSize  = maxParseSize     // 10MB maximum allowed YAML string size
)

// Encoders returns a cel.EnvOption to configure extended functions for string, byte, and object
// encodings.
//
// Note: all functions use the 'base64', 'json', and 'yaml' namespaces.
//
// Version 2 of this library depends on the CEL optional type. Please ensure that the
// cel.OptionalTypes() is enabled when using encoder extensions at version 2 or greater.
//
// # Base64.Decode
//
// Decodes base64-encoded string to bytes.
//
// This function will return an error if the string input is not base64-encoded.
//
//	base64.decode(<string>) -> <bytes>
//
// Examples:
//
//	base64.decode('aGVsbG8=')  // return b'hello'
//	base64.decode('aGVsbG8')   // return b'hello'
//
// # Base64.DecodeUrl
//
// Introduced at version: 2
//
// Decodes a base64url-encoded string to bytes.
//
// This function will return an error if the string input is not base64url-encoded.
//
//	base64.decodeUrl(<string>) -> <bytes>
//
// Examples:
//
//	base64.decodeUrl('aGVsbG8=')  // return b'hello'
//	base64.decodeUrl('aGVsbG8')   // return b'hello'
//	base64.decodeUrl('____')      // return b'\xff\xff\xff'
//
// # Base64.Encode
//
// Encodes bytes to a base64-encoded string.
//
//	base64.encode(<bytes>)  -> <string>
//
// Examples:
//
//	base64.encode(b'hello') // return b'aGVsbG8='
//
// # Base64.EncodeUrl
//
// Introduced at version: 2
//
// Encodes bytes to a base64url-encoded string.
//
//	base64.encodeUrl(<bytes>)  -> <string>
//
// Examples:
//
//	base64.encodeUrl(b'hello')        // return 'aGVsbG8='
//	base64.encodeUrl(b'\xff\xff\xff') // return '____'
//
// # JSON.Encode
//
// Introduced at version: 1
//
// Encodes a CEL value to a JSON string.
//
//	json.encode(<dyn>) -> <string>
//
// Examples:
//
//	json.encode({'hello': 'world'}) // return '{"hello":"world"}'
//
// # JSON.Parse
//
// Introduced at version: 2 (`<bytes>` overloads introduced at version: 3)
//
// Parses a JSON string or bytes value to a CEL value or a specific type.
//
//	json.parse(<string>) -> <optional_type(dyn)>
//	json.parse(<string>, <type(T)>) -> <optional_type(T)>
//	json.parse(<bytes>) -> <optional_type(dyn)>
//	json.parse(<bytes>, <type(T)>) -> <optional_type(T)>
//
// Examples:
//
//	json.parse('{"hello":"world"}') // return optional.of({'hello': 'world'})
//	json.parse('123', int) // return optional.of(123)
//	json.parse(b'{"hello":"world"}') // return optional.of({'hello': 'world'})
//
// # JSON.ParseStrict
//
// Introduced at version: 3
//
// Parses a JSON string or bytes value in strict RFC 8259 mode. In addition to standard JSON
// syntax, strict mode requires valid UTF-8, rejects duplicate object member names at every
// nesting level, rejects unknown struct fields, and requires case-sensitive struct field
// matching.
//
//	json.parseStrict(<string>) -> <optional_type(dyn)>
//	json.parseStrict(<string>, <type(T)>) -> <optional_type(T)>
//	json.parseStrict(<bytes>) -> <optional_type(dyn)>
//	json.parseStrict(<bytes>, <type(T)>) -> <optional_type(T)>
//
// Examples:
//
//	json.parseStrict('{"a": 1, "b": 2}') // return optional.of({'a': 1, 'b': 2})
//	json.parseStrict('{"a": 1, "a": 2}') // return optional.none()
//
// # YAML.Encode
//
// Introduced at version: 2
//
// Encodes a CEL value to a YAML string.
//
//	yaml.encode(<dyn>) -> <string>
//
// Examples:
//
//	yaml.encode({'hello': 'world'}) // return 'hello: world\n'
//
// # YAML.Parse
//
// Introduced at version: 2 (`<bytes>` overloads introduced at version: 3)
//
// Parses a YAML string or bytes value to a CEL value or a specific type.
//
//	yaml.parse(<string>) -> <optional_type(dyn)>
//	yaml.parse(<string>, <type(T)>) -> <optional_type(T)>
//	yaml.parse(<bytes>) -> <optional_type(dyn)>
//	yaml.parse(<bytes>, <type(T)>) -> <optional_type(T)>
//
// Examples:
//
//	yaml.parse('hello: world') // return optional.of({'hello': 'world'})
//	yaml.parse('123', int) // return optional.of(123)
//	yaml.parse(b'hello: world') // return optional.of({'hello': 'world'})
func Encoders(options ...EncodersOption) cel.EnvOption {
	l := &encoderLib{version: math.MaxUint32}
	for _, o := range options {
		l = o(l)
	}
	return cel.Lib(l)
}

// EncodersOption declares a functional operator for configuring encoder extensions.
type EncodersOption func(*encoderLib) *encoderLib

// EncodersVersion sets the library version for encoder extensions.
func EncodersVersion(version uint32) EncodersOption {
	return func(lib *encoderLib) *encoderLib {
		lib.version = version
		return lib
	}
}

type encoderLib struct {
	version uint32
}

func (*encoderLib) LibraryName() string {
	return "cel.lib.ext.encoders"
}

func (lib *encoderLib) CompileOptions() []cel.EnvOption {
	adapt := func() types.Adapter {
		return types.DefaultTypeAdapter
	}
	prov := func() types.Provider {
		return nil
	}
	opts := []cel.EnvOption{
		cel.Function("base64.decode",
			cel.Overload("base64_decode_string", []*cel.Type{cel.StringType}, cel.BytesType,
				cel.UnaryBinding(func(str ref.Val) ref.Val {
					s := str.(types.String)
					return bytesOrError(base64DecodeString(string(s)))
				}))),
		cel.Function("base64.encode",
			cel.Overload("base64_encode_bytes", []*cel.Type{cel.BytesType}, cel.StringType,
				cel.UnaryBinding(func(bytes ref.Val) ref.Val {
					b := bytes.(types.Bytes)
					return stringOrError(base64EncodeBytes([]byte(b)))
				}))),
	}
	if lib.version >= 1 {
		opts = append(opts,
			cel.CostModel(
				base64DecodeCostModel("base64_decode_string"),
				base64EncodeCostModel("base64_encode_bytes"),
				unboundedCostModel("json_encode_dyn"),
			),
			cel.Function("json.encode",
				cel.Overload("json_encode_dyn", []*cel.Type{cel.DynType}, cel.StringType,
					cel.UnaryBinding(func(val ref.Val) ref.Val {
						return stringOrError(jsonEncodeValue(val))
					}))),
		)
	}
	if lib.version >= 2 {
		opts = append(opts,
			cel.CostModel(
				base64DecodeCostModel("base64_decode_url_string"),
				base64EncodeCostModel("base64_encode_url_bytes"),
				unboundedCostModel("json_parse_string"),
				unboundedCostModel("json_parse_string_type"),
				unboundedCostModel("yaml_encode_dyn"),
				unboundedCostModel("yaml_parse_string"),
				unboundedCostModel("yaml_parse_string_type"),
			),
			func(e *cel.Env) (*cel.Env, error) {
				adapt = e.CELTypeAdapter
				prov = e.CELTypeProvider
				return e, nil
			},
			cel.Function("base64.decodeUrl",
				cel.Overload("base64_decode_url_string", []*cel.Type{cel.StringType}, cel.BytesType,
					cel.UnaryBinding(func(str ref.Val) ref.Val {
						s := str.(types.String)
						return bytesOrError(base64DecodeURLString(string(s)))
					}))),
			cel.Function("base64.encodeUrl",
				cel.Overload("base64_encode_url_bytes", []*cel.Type{cel.BytesType}, cel.StringType,
					cel.UnaryBinding(func(bytes ref.Val) ref.Val {
						b := bytes.(types.Bytes)
						return stringOrError(base64EncodeURLBytes([]byte(b)))
					}))),
			cel.Function("json.parse",
				cel.Overload("json_parse_string",
					[]*cel.Type{cel.StringType},
					cel.OptionalType(cel.DynType),
					cel.UnaryBinding(func(val ref.Val) ref.Val {
						str := val.(types.String)
						return jsonParseString(adapt(), string(str))
					}),
				),
				cel.Overload("json_parse_string_type",
					[]*cel.Type{cel.StringType, types.NewTypeTypeWithParam(cel.TypeParamType("T"))},
					cel.OptionalType(cel.TypeParamType("T")),
					cel.BinaryBinding(func(strVal, typeVal ref.Val) ref.Val {
						str := strVal.(types.String)
						targetType := typeVal.(ref.Type)
						return jsonParseWithType(adapt(), prov(), string(str), targetType)
					}),
				),
			),
			cel.Function("yaml.encode",
				cel.Overload("yaml_encode_dyn", []*cel.Type{cel.DynType}, cel.StringType,
					cel.UnaryBinding(func(val ref.Val) ref.Val {
						return stringOrError(yamlEncodeValue(val))
					}))),
			cel.Function("yaml.parse",
				cel.Overload("yaml_parse_string",
					[]*cel.Type{cel.StringType},
					cel.OptionalType(cel.DynType),
					cel.UnaryBinding(func(val ref.Val) ref.Val {
						str := val.(types.String)
						return yamlParseString(adapt(), string(str))
					}),
				),
				cel.Overload("yaml_parse_string_type",
					[]*cel.Type{cel.StringType, types.NewTypeTypeWithParam(cel.TypeParamType("T"))},
					cel.OptionalType(cel.TypeParamType("T")),
					cel.BinaryBinding(func(strVal, typeVal ref.Val) ref.Val {
						str := strVal.(types.String)
						targetType := typeVal.(ref.Type)
						return yamlParseWithType(adapt(), prov(), string(str), targetType)
					}),
				),
			),
		)
	}
	if lib.version >= 3 {
		opts = append(opts,
			cel.CostModel(
				unboundedCostModel("json_parse_bytes"),
				unboundedCostModel("json_parse_bytes_type"),
				unboundedCostModel("json_parse_strict_string"),
				unboundedCostModel("json_parse_strict_string_type"),
				unboundedCostModel("json_parse_strict_bytes"),
				unboundedCostModel("json_parse_strict_bytes_type"),
				unboundedCostModel("yaml_parse_bytes"),
				unboundedCostModel("yaml_parse_bytes_type"),
			),
			cel.Function("json.parse",
				cel.Overload("json_parse_bytes",
					[]*cel.Type{cel.BytesType},
					cel.OptionalType(cel.DynType),
					cel.UnaryBinding(func(val ref.Val) ref.Val {
						strVal := val.ConvertToType(types.StringType)
						if types.IsError(strVal) {
							return types.OptionalNone
						}
						return jsonParseString(adapt(), string(strVal.(types.String)))
					}),
				),
				cel.Overload("json_parse_bytes_type",
					[]*cel.Type{cel.BytesType, types.NewTypeTypeWithParam(cel.TypeParamType("T"))},
					cel.OptionalType(cel.TypeParamType("T")),
					cel.BinaryBinding(func(bytesVal, typeVal ref.Val) ref.Val {
						strVal := bytesVal.ConvertToType(types.StringType)
						if types.IsError(strVal) {
							return types.OptionalNone
						}
						targetType := typeVal.(ref.Type)
						return jsonParseWithType(adapt(), prov(), string(strVal.(types.String)), targetType)
					}),
				),
			),
			cel.Function("json.parseStrict",
				cel.Overload("json_parse_strict_string",
					[]*cel.Type{cel.StringType},
					cel.OptionalType(cel.DynType),
					cel.UnaryBinding(func(val ref.Val) ref.Val {
						str := val.(types.String)
						return jsonParseStrictString(adapt(), string(str))
					}),
				),
				cel.Overload("json_parse_strict_string_type",
					[]*cel.Type{cel.StringType, types.NewTypeTypeWithParam(cel.TypeParamType("T"))},
					cel.OptionalType(cel.TypeParamType("T")),
					cel.BinaryBinding(func(strVal, typeVal ref.Val) ref.Val {
						str := strVal.(types.String)
						targetType := typeVal.(ref.Type)
						return jsonParseStrictWithType(adapt(), prov(), string(str), targetType)
					}),
				),
				cel.Overload("json_parse_strict_bytes",
					[]*cel.Type{cel.BytesType},
					cel.OptionalType(cel.DynType),
					cel.UnaryBinding(func(val ref.Val) ref.Val {
						b := []byte(val.(types.Bytes))
						if len(b) > maxJSONSize {
							return types.NewErr("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
						}
						strVal := val.ConvertToType(types.StringType)
						if types.IsError(strVal) {
							return types.OptionalNone
						}
						return jsonParseStrictString(adapt(), string(strVal.(types.String)))
					}),
				),
				cel.Overload("json_parse_strict_bytes_type",
					[]*cel.Type{cel.BytesType, types.NewTypeTypeWithParam(cel.TypeParamType("T"))},
					cel.OptionalType(cel.TypeParamType("T")),
					cel.BinaryBinding(func(bytesVal, typeVal ref.Val) ref.Val {
						b := []byte(bytesVal.(types.Bytes))
						if len(b) > maxJSONSize {
							return types.NewErr("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
						}
						strVal := bytesVal.ConvertToType(types.StringType)
						if types.IsError(strVal) {
							return types.OptionalNone
						}
						targetType := typeVal.(ref.Type)
						return jsonParseStrictWithType(adapt(), prov(), string(strVal.(types.String)), targetType)
					}),
				),
			),
			cel.Function("yaml.parse",
				cel.Overload("yaml_parse_bytes",
					[]*cel.Type{cel.BytesType},
					cel.OptionalType(cel.DynType),
					cel.UnaryBinding(func(val ref.Val) ref.Val {
						strVal := val.ConvertToType(types.StringType)
						if types.IsError(strVal) {
							return types.OptionalNone
						}
						return yamlParseString(adapt(), string(strVal.(types.String)))
					}),
				),
				cel.Overload("yaml_parse_bytes_type",
					[]*cel.Type{cel.BytesType, types.NewTypeTypeWithParam(cel.TypeParamType("T"))},
					cel.OptionalType(cel.TypeParamType("T")),
					cel.BinaryBinding(func(bytesVal, typeVal ref.Val) ref.Val {
						strVal := bytesVal.ConvertToType(types.StringType)
						if types.IsError(strVal) {
							return types.OptionalNone
						}
						targetType := typeVal.(ref.Type)
						return yamlParseWithType(adapt(), prov(), string(strVal.(types.String)), targetType)
					}),
				),
			),
		)
	}
	return opts
}

func (*encoderLib) ProgramOptions() []cel.ProgramOption {
	return []cel.ProgramOption{}
}

// YAMLEncode encodes a CEL ref.Val to its YAML string representation.
func YAMLEncode(val ref.Val) (string, error) {
	return yamlEncodeValue(val)
}

// YAMLParse parses a YAML string into a dynamic CEL ref.Val using the given type adapter.
// If adapter is nil, types.DefaultTypeAdapter is used.
func YAMLParse(adapter types.Adapter, str string) (ref.Val, error) {
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	if len(str) > maxYAMLSize {
		return nil, fmt.Errorf("yaml parse error: string size exceeds maximum allowed limit of %d bytes", maxYAMLSize)
	}
	jsonStr, ok := yamlToJSON(str)
	if !ok {
		return nil, fmt.Errorf("yaml parse error: invalid YAML input")
	}
	return JSONParse(adapter, jsonStr)
}

// YAMLParseWithType parses a YAML string into a typed CEL ref.Val conforming to targetType.
// If adapter is nil, types.DefaultTypeAdapter is used. If provider implements types.Adapter, it will be used as the adapter.
func YAMLParseWithType(adapter types.Adapter, provider types.Provider, str string, targetType ref.Type) (ref.Val, error) {
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	if provAdapter, ok := provider.(types.Adapter); ok && provAdapter != nil {
		adapter = provAdapter
	}
	if len(str) > maxYAMLSize {
		return nil, fmt.Errorf("yaml parse error: string size exceeds maximum allowed limit of %d bytes", maxYAMLSize)
	}
	jsonStr, ok := yamlToJSON(str)
	if !ok {
		return nil, fmt.Errorf("yaml parse error: failed to parse YAML to type %v", targetType)
	}
	val, err := JSONParseWithType(adapter, provider, jsonStr, targetType)
	if err != nil {
		return nil, fmt.Errorf("yaml parse error: failed to parse YAML to type %v", targetType)
	}
	return val, nil
}

// JSONEncode encodes a CEL ref.Val to its JSON string representation.
func JSONEncode(val ref.Val) (string, error) {
	return jsonEncodeValue(val)
}

// JSONParse parses a JSON string into a dynamic CEL ref.Val using the given type adapter.
// If adapter is nil, types.DefaultTypeAdapter is used.
func JSONParse(adapter types.Adapter, str string) (ref.Val, error) {
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	if len(str) > maxJSONSize {
		return nil, fmt.Errorf("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
	}
	obj, ok := jsonParseDynamic(str)
	if !ok {
		return nil, fmt.Errorf("json parse error: invalid JSON input")
	}
	return adapter.NativeToValue(obj), nil
}

// JSONParseWithType parses a JSON string into a typed CEL ref.Val conforming to targetType.
// If adapter is nil, types.DefaultTypeAdapter is used. If provider implements types.Adapter, it will be used as the adapter.
func JSONParseWithType(adapter types.Adapter, provider types.Provider, str string, targetType ref.Type) (ref.Val, error) {
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	if provAdapter, ok := provider.(types.Adapter); ok && provAdapter != nil {
		adapter = provAdapter
	}
	if len(str) > maxJSONSize {
		return nil, fmt.Errorf("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
	}
	val, ok := jsonParseValue(adapter, provider, str, targetType)
	if !ok {
		return nil, fmt.Errorf("json parse error: failed to parse JSON to type %v", targetType)
	}
	celVal := adapter.NativeToValue(val)
	if types.IsError(celVal) {
		return nil, fmt.Errorf("json parse error: failed to parse JSON to type %v: %v", targetType, celVal)
	}
	return celVal, nil
}

// JSONParseStrict parses a JSON string in strict RFC 8259 mode into a dynamic CEL ref.Val.
// Strict mode requires valid UTF-8 and rejects duplicate object member names at every nesting level.
func JSONParseStrict(adapter types.Adapter, str string) (ref.Val, error) {
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	if len(str) > maxJSONSize {
		return nil, fmt.Errorf("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
	}
	if !jsonValidateStrictRFC8259(str) {
		return nil, fmt.Errorf("json parse error: invalid strict RFC 8259 JSON input")
	}
	return JSONParse(adapter, str)
}

// JSONParseStrictWithType parses a JSON string in strict RFC 8259 mode into a typed CEL ref.Val
// conforming to targetType. In addition to valid UTF-8 and unique object member names, struct
// unmarshaling rejects unknown fields and requires exact case-sensitive field names.
func JSONParseStrictWithType(adapter types.Adapter, provider types.Provider, str string, targetType ref.Type) (ref.Val, error) {
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	if provAdapter, ok := provider.(types.Adapter); ok && provAdapter != nil {
		adapter = provAdapter
	}
	if len(str) > maxJSONSize {
		return nil, fmt.Errorf("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
	}
	if !jsonValidateStrictRFC8259(str) {
		return nil, fmt.Errorf("json parse error: failed to parse strict RFC 8259 JSON to type %v", targetType)
	}
	val, ok := jsonParseValueMode(adapter, provider, str, targetType, true)
	if !ok {
		return nil, fmt.Errorf("json parse error: failed to parse strict RFC 8259 JSON to type %v", targetType)
	}
	celVal := adapter.NativeToValue(val)
	if types.IsError(celVal) {
		return nil, fmt.Errorf("json parse error: failed to parse strict RFC 8259 JSON to type %v: %v", targetType, celVal)
	}
	return celVal, nil
}

// Base64Encode encodes a byte slice into a standard base64 string.
func Base64Encode(bytes []byte) string {
	return base64.StdEncoding.EncodeToString(bytes)
}

// Base64Decode decodes a base64 encoded string into a byte slice.
func Base64Decode(str string) ([]byte, error) {
	return base64DecodeString(str)
}

func base64DecodeString(str string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(str)
	if err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(str)
}

func base64DecodeURLString(str string) ([]byte, error) {
	b, err := base64.URLEncoding.DecodeString(str)
	if err == nil {
		return b, nil
	}
	if _, tryAltEncoding := err.(base64.CorruptInputError); tryAltEncoding {
		return base64.RawURLEncoding.DecodeString(str)
	}
	return nil, err
}

func base64EncodeBytes(bytes []byte) (string, error) {
	return base64.StdEncoding.EncodeToString(bytes), nil
}

func base64EncodeURLBytes(bytes []byte) (string, error) {
	return base64.URLEncoding.EncodeToString(bytes), nil
}

func estimateEncode(estimator cost.Estimator, target *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
	if len(args) != 1 {
		return nil
	}
	sz := cost.EstimateSize(estimator, args[0])
	estimate := sz.MultiplyByCostFactor(cost.StringCostFactor).Add(cost.CallCostEstimate)
	resSize := estimateEncodeSize(sz)
	return &cost.CallEstimate{CostEstimate: estimate, ResultSize: &resSize}
}

func estimateDecode(estimator cost.Estimator, target *cost.AstNode, args []cost.AstNode) *cost.CallEstimate {
	if len(args) != 1 {
		return nil
	}
	sz := cost.EstimateSize(estimator, args[0])
	estimate := sz.MultiplyByCostFactor(cost.StringCostFactor).Add(cost.CallCostEstimate)
	resSize := estimateDecodeSize(sz)
	return &cost.CallEstimate{CostEstimate: estimate, ResultSize: &resSize}
}

func estimateEncodeSize(sz cost.SizeEstimate) cost.SizeEstimate {
	minVal := (sz.Min*4 + 2) / 3
	maxVal := (sz.Max*4 + 2) / 3
	if sz.Max > math.MaxUint64/4 {
		maxVal = math.MaxUint64
	}
	return cost.SizeEstimate{Min: minVal, Max: maxVal}
}

func estimateDecodeSize(sz cost.SizeEstimate) cost.SizeEstimate {
	minVal := sz.Min * 3 / 4
	maxVal := sz.Max * 3 / 4
	return cost.SizeEstimate{Min: minVal, Max: maxVal}
}

func jsonEncodeValue(val ref.Val) (string, error) {
	switch v := val.(type) {
	case types.Bool:
		if v {
			return "true", nil
		}
		return "false", nil
	case types.Null:
		return "null", nil
	case types.Int:
		if v >= -9007199254740991 && v <= 9007199254740991 {
			return strconv.FormatInt(int64(v), 10), nil
		}
		return strconv.Quote(strconv.FormatInt(int64(v), 10)), nil
	case types.Uint:
		if v <= 9007199254740991 {
			return strconv.FormatUint(uint64(v), 10), nil
		}
		return strconv.Quote(strconv.FormatUint(uint64(v), 10)), nil
	case types.Double:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			// JSON numbers cannot represent NaN or Inf, so use the proto3 JSON mapping for doubles,
			// which encodes them as the strings "NaN", "Infinity", and "-Infinity".
			b, err := protojson.Marshal(wrapperspb.Double(f))
			if err != nil {
				return "", err
			}
			return string(b), nil
		}
		b, _ := json.Marshal(f)
		return string(b), nil
	case types.String:
		str := string(v)
		// Match protojson, which rejects invalid UTF-8 rather than replacing it with U+FFFD.
		if !utf8.ValidString(str) {
			return "", fmt.Errorf("json encode error: string contains invalid UTF-8")
		}
		b, _ := json.Marshal(str)
		return string(b), nil
	case types.Bytes:
		return strconv.Quote(base64.StdEncoding.EncodeToString([]byte(v))), nil
	// Durations and timestamps use the proto3 JSON mapping, as they would inside a proto message.
	// CEL's string conversion of a duration goes through float64 seconds, which loses nanosecond
	// precision for long durations.
	case types.Duration:
		return jsonMarshalProto(durationpb.New(v.Duration))
	case types.Timestamp:
		return jsonMarshalProto(timestamppb.New(v.Time))
	case *types.Optional:
		if !v.HasValue() {
			return "null", nil
		}
		return jsonEncodeValue(v.GetValue())
	}
	if msg, ok := getProtoMessage(val); ok {
		return jsonMarshalProto(msg)
	}
	if obj, ok := val.(jsonFieldsObject); ok {
		// Native Go structs use CEL's JSON field mapping rather than encoding/json so that each
		// field is encoded as a CEL value: nested protos use protojson, and ints, doubles,
		// timestamps, and durations follow the same rules as top-level values.
		return jsonEncodeObjectFields(obj)
	}
	if lister, ok := val.(traits.Lister); ok {
		return jsonEncodeList(lister)
	}
	if mapper, ok := val.(traits.Mapper); ok {
		return jsonEncodeMap(mapper)
	}
	native, err := val.ConvertToNative(types.JSONValueType)
	if err != nil {
		return "", err
	}
	jsonValue, ok := native.(*structpb.Value)
	if !ok {
		return "", fmt.Errorf("cannot convert %T to JSON value", native)
	}
	return jsonMarshalProto(jsonValue)
}

// jsonMarshalProto encodes a proto message, including a google.protobuf.Value, with protojson.
// protojson deliberately varies its whitespace between builds, so the output is compacted to keep
// json.encode deterministic.
func jsonMarshalProto(msg proto.Message) (string, error) {
	jsonBytes, err := protojson.Marshal(msg)
	if err != nil {
		return "", err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, jsonBytes); err != nil {
		return "", err
	}
	return compact.String(), nil
}

// jsonFieldsObject is implemented by CEL objects whose fields map to the members of a JSON object,
// such as native Go structs registered with NativeTypes. The JSON member names are the names the
// fields are serialized under: the `json` struct tag name when present, otherwise the CEL field
// name.
//
// Encoding reads the members of a value with JSONFields. Parsing uses an empty value of the type
// as a prototype: JSONFieldType gives the type each member is parsed as, and WithJSONFields builds
// a new value from the parsed members.
type jsonFieldsObject interface {
	// JSONFields returns the members of the object's JSON form as pairs of member name and CEL
	// field value, in struct field order. Fields skipped by a `json:"-"` tag or by the configured
	// CEL field name handler (e.g. `cel:"-"`) are not returned, nor are fields with zero values
	// which have no `json` tag, are tagged `omitempty`, or are pointers, slices, maps, or
	// interfaces. Iteration stops early if the loop body breaks.
	JSONFields() iter.Seq2[string, ref.Val]

	// JSONFieldType returns the CEL type of the field serialized as the JSON member with the given
	// name, for example int for an int32 field, duration for a time.Duration field, or the message
	// type for a proto message field. Names are matched exactly; the result is false when no
	// field is serialized under the name.
	JSONFieldType(name string) (*types.Type, bool)

	// WithJSONFields returns a new value of the object's type with each field set from the value
	// of the JSON member it is serialized as. The receiver's own field values are not used. Each
	// value is converted to the Go type of its field, and fields without a value are left unset.
	// The result is an error value if a name has no field or a value cannot be converted to the
	// field's type, for example an int which overflows an int32 field.
	WithJSONFields(fields map[string]ref.Val) ref.Val
}

// jsonEncodeTypedValue encodes val as JSON, using targetType when available to preserve
// google.protobuf.Any wrappers that NativeToValue unpacks when reading native struct fields.
func jsonEncodeTypedValue(val ref.Val, targetType *types.Type) (string, error) {
	if targetType != nil {
		if targetType.TypeName() == "google.protobuf.Any" {
			anyVal, err := val.ConvertToNative(anyValueType)
			if err != nil {
				return "", err
			}
			return jsonMarshalProto(anyVal.(proto.Message))
		}
		if targetType.Kind() == types.ListKind && len(targetType.Parameters()) > 0 {
			if lister, ok := val.(traits.Lister); ok {
				return jsonEncodeTypedList(lister, targetType.Parameters()[0])
			}
		}
		if targetType.Kind() == types.MapKind && len(targetType.Parameters()) >= 2 {
			if mapper, ok := val.(traits.Mapper); ok {
				return jsonEncodeTypedMap(mapper, targetType.Parameters()[1])
			}
		}
	}
	return jsonEncodeValue(val)
}

// jsonEncodeObjectFields writes an object's JSON members in the order reported by the object.
func jsonEncodeObjectFields(obj jsonFieldsObject) (string, error) {
	var sb strings.Builder
	sb.WriteByte('{')
	first := true
	for name, fieldVal := range obj.JSONFields() {
		fieldType, _ := obj.JSONFieldType(name)
		vStr, err := jsonEncodeTypedValue(fieldVal, fieldType)
		if err != nil {
			return "", err
		}
		kQuoted, err := jsonEncodeValue(types.String(name))
		if err != nil {
			return "", err
		}
		if !first {
			sb.WriteByte(',')
		}
		first = false
		sb.WriteString(kQuoted)
		sb.WriteByte(':')
		sb.WriteString(vStr)
	}
	sb.WriteByte('}')
	return sb.String(), nil
}

func getProtoMessage(val ref.Val) (proto.Message, bool) {
	if msg, ok := val.(proto.Message); ok && msg != nil {
		return msg, true
	}
	if msg, ok := val.Value().(proto.Message); ok && msg != nil {
		return msg, true
	}
	return nil, false
}

func jsonEncodeList(lister traits.Lister) (string, error) {
	return jsonEncodeTypedList(lister, nil)
}

func jsonEncodeTypedList(lister traits.Lister, elemType *types.Type) (string, error) {
	szVal := lister.Size()
	szInt, ok := szVal.(types.Int)
	if !ok {
		return "", fmt.Errorf("invalid list size: %v", szVal)
	}
	sz := int(szInt)
	if sz == 0 {
		return "[]", nil
	}
	var sb strings.Builder
	sb.WriteByte('[')
	for i := range sz {
		if i > 0 {
			sb.WriteByte(',')
		}
		elem := lister.Get(types.Int(i))
		elemStr, err := jsonEncodeTypedValue(elem, elemType)
		if err != nil {
			return "", err
		}
		sb.WriteString(elemStr)
	}
	sb.WriteByte(']')
	return sb.String(), nil
}

func jsonEncodeMap(mapper traits.Mapper) (string, error) {
	return jsonEncodeTypedMap(mapper, nil)
}

func jsonEncodeTypedMap(mapper traits.Mapper, valType *types.Type) (string, error) {
	szVal := mapper.Size()
	szInt, ok := szVal.(types.Int)
	if !ok {
		return "", fmt.Errorf("invalid map size: %v", szVal)
	}
	sz := int(szInt)
	if sz == 0 {
		return "{}", nil
	}
	var sb strings.Builder
	sb.WriteByte('{')
	first := true
	seen := make(map[string]struct{}, sz)
	it := mapper.Iterator()
	for it.HasNext() == types.True {
		k := it.Next()
		// JSON object member names are strings, so convert CEL int, uint, and bool keys to their CEL
		// string form. Unlike JSON value encoding, large integer keys are not quoted twice.
		var name types.String
		switch k := k.(type) {
		case types.String:
			name = k
		case types.Int, types.Uint, types.Bool:
			name = k.ConvertToType(types.StringType).(types.String)
		default:
			return "", fmt.Errorf("json encode error: unsupported map key type: %v", k.Type())
		}
		// Reject any keys that serialize to the same JSON object member name, whether a string
		// collides with a scalar (e.g. {1: 'a', '1': 'b'}) or two scalars collide (e.g. 1 and 1u).
		if _, dup := seen[string(name)]; dup {
			return "", fmt.Errorf("json encode error: duplicate object member name: %q", string(name))
		}
		seen[string(name)] = struct{}{}
		kQuoted, err := jsonEncodeValue(name)
		if err != nil {
			return "", err
		}
		vStr, err := jsonEncodeTypedValue(mapper.Get(k), valType)
		if err != nil {
			return "", err
		}
		if !first {
			sb.WriteByte(',')
		}
		first = false
		sb.WriteString(kQuoted)
		sb.WriteByte(':')
		sb.WriteString(vStr)
	}
	sb.WriteByte('}')
	return sb.String(), nil
}

func jsonUnmarshalExact(str string, out any) error {
	dec := json.NewDecoder(strings.NewReader(str))
	// Decode numbers held in interface values as json.Number rather than float64 so that integers
	// outside the float64 exact range keep their precision. Typed targets are unaffected.
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("unexpected trailing data")
	}
	return nil
}

// jsonTrimSpace removes leading and trailing JSON whitespace, which RFC 8259 defines as space,
// horizontal tab, line feed, and carriage return. Unlike strings.TrimSpace, other Unicode
// whitespace such as form feed or U+00A0 is kept so that the JSON decoder rejects it.
func jsonTrimSpace(str string) string {
	return strings.Trim(str, " \t\n\r")
}

// jsonUnmarshalString decodes str as a single JSON string value. A string literal is required
// because json.Unmarshal treats null as a no-op for a string target.
func jsonUnmarshalString(str string) (string, bool) {
	if trimmed := jsonTrimSpace(str); len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal([]byte(str), &s); err != nil {
		return "", false
	}
	return s, true
}

// jsonUnmarshalWrapper decodes str into a protobuf wrapper message using the proto3 JSON mapping.
// protojson accepts null for a wrapper message, so null is rejected to match the other scalar types.
func jsonUnmarshalWrapper(str string, w proto.Message) bool {
	if jsonTrimSpace(str) == "null" {
		return false
	}
	return protojson.Unmarshal([]byte(str), w) == nil
}

// jsonUnmarshalNumber decodes str as a single unquoted JSON number value, returning its literal
// text. The input must not be quoted because json.Unmarshal into a json.Number also accepts a
// quoted number such as "123".
func jsonUnmarshalNumber(str string) (json.Number, bool) {
	trimmed := jsonTrimSpace(str)
	if len(trimmed) == 0 || trimmed[0] == '"' {
		return "", false
	}
	var n json.Number
	if err := json.Unmarshal([]byte(trimmed), &n); err != nil {
		return "", false
	}
	return n, true
}

// jsonParseDynamic decodes str as a single JSON value. Numbers are kept as json.Number so that
// integers outside the float64 exact range keep their precision.
//
// Top-level scalars are decoded with json.Unmarshal into a typed target, which avoids the cost of
// creating a json.Decoder. Objects and arrays use the decoder for its UseNumber option.
func jsonParseDynamic(str string) (any, bool) {
	trimmed := jsonTrimSpace(str)
	if len(trimmed) == 0 {
		return nil, false
	}
	switch c := trimmed[0]; {
	case c == '"':
		return jsonUnmarshalString(trimmed)
	case c == '-' || (c >= '0' && c <= '9'):
		return jsonUnmarshalNumber(trimmed)
	case trimmed == "true":
		return true, true
	case trimmed == "false":
		return false, true
	case trimmed == "null":
		return types.NullValue, true
	}
	var obj any
	if jsonUnmarshalExact(str, &obj) != nil {
		return nil, false
	}
	return obj, true
}

func jsonParseString(adapter types.Adapter, str string) ref.Val {
	if len(str) > maxJSONSize {
		return types.NewErr("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
	}
	obj, ok := jsonParseDynamic(str)
	if !ok {
		return types.OptionalNone
	}
	return types.OptionalOf(adapter.NativeToValue(obj))
}

func jsonParseStrictString(adapter types.Adapter, str string) ref.Val {
	if len(str) > maxJSONSize {
		return types.NewErr("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
	}
	if !jsonValidateStrictRFC8259(str) {
		return types.OptionalNone
	}
	obj, ok := jsonParseDynamic(str)
	if !ok {
		return types.OptionalNone
	}
	return types.OptionalOf(adapter.NativeToValue(obj))
}

func jsonParseWithType(adapter types.Adapter, provider types.Provider, str string, targetType ref.Type) ref.Val {
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	if provAdapter, ok := provider.(types.Adapter); ok && provAdapter != nil {
		adapter = provAdapter
	}
	if len(str) > maxJSONSize {
		return types.NewErr("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
	}
	val, ok := jsonParseValue(adapter, provider, str, targetType)
	if !ok {
		return types.OptionalNone
	}
	celVal := adapter.NativeToValue(val)
	if types.IsError(celVal) {
		return types.OptionalNone
	}
	return types.OptionalOf(celVal)
}

func jsonParseStrictWithType(adapter types.Adapter, provider types.Provider, str string, targetType ref.Type) ref.Val {
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	if provAdapter, ok := provider.(types.Adapter); ok && provAdapter != nil {
		adapter = provAdapter
	}
	if len(str) > maxJSONSize {
		return types.NewErr("json parse error: string size exceeds maximum allowed limit of %d bytes", maxJSONSize)
	}
	if !jsonValidateStrictRFC8259(str) {
		return types.OptionalNone
	}
	val, ok := jsonParseValueMode(adapter, provider, str, targetType, true)
	if !ok {
		return types.OptionalNone
	}
	celVal := adapter.NativeToValue(val)
	if types.IsError(celVal) {
		return types.OptionalNone
	}
	return types.OptionalOf(celVal)
}

// jsonValidateStrictRFC8259 validates that str is a single RFC 8259 JSON value encoded in valid
// UTF-8 with no unpaired UTF-16 surrogates (\uD800..\uDFFF) and no duplicate object member names
// at any nesting level.
func jsonValidateStrictRFC8259(str string) bool {
	if !utf8.ValidString(str) || !json.Valid([]byte(str)) || hasUnpairedJSONSurrogate(str) {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(str))
	dec.UseNumber()
	if !jsonCheckUniqueKeysValue(dec) {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

// hasUnpairedJSONSurrogate scans JSON string literals for \uD800..\uDFFF escape sequences that
// are not a valid high+low surrogate pair (\uD800..\uDBFF followed immediately by \uDC00..\uDFFF).
func hasUnpairedJSONSurrogate(str string) bool {
	inString := false
	for i := 0; i < len(str); i++ {
		c := str[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			continue
		}
		if c == '"' {
			inString = false
			continue
		}
		if c != '\\' {
			continue
		}
		i++
		if i >= len(str) {
			return true
		}
		if str[i] != 'u' {
			continue
		}
		if i+4 >= len(str) {
			return true
		}
		u1, err := strconv.ParseUint(str[i+1:i+5], 16, 16)
		if err != nil {
			return true
		}
		i += 4
		if u1 >= 0xDC00 && u1 <= 0xDFFF {
			return true
		}
		if u1 >= 0xD800 && u1 <= 0xDBFF {
			if i+6 >= len(str) || str[i+1] != '\\' || str[i+2] != 'u' {
				return true
			}
			u2, err := strconv.ParseUint(str[i+3:i+7], 16, 16)
			if err != nil || u2 < 0xDC00 || u2 > 0xDFFF {
				return true
			}
			i += 6
		}
	}
	return false
}

func jsonCheckUniqueKeysValue(dec *json.Decoder) bool {
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	d, isDelim := tok.(json.Delim)
	if !isDelim {
		return true
	}
	switch d {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			kTok, err := dec.Token()
			if err != nil {
				return false
			}
			key, ok := kTok.(string)
			if !ok {
				return false
			}
			if _, dup := seen[key]; dup {
				return false
			}
			seen[key] = struct{}{}
			if !jsonCheckUniqueKeysValue(dec) {
				return false
			}
		}
		endTok, err := dec.Token()
		return err == nil && endTok == json.Delim('}')
	case '[':
		for dec.More() {
			if !jsonCheckUniqueKeysValue(dec) {
				return false
			}
		}
		endTok, err := dec.Token()
		return err == nil && endTok == json.Delim(']')
	default:
		return false
	}
}

func jsonParseValue(adapter types.Adapter, provider types.Provider, str string, targetType ref.Type) (any, bool) {
	return jsonParseValueMode(adapter, provider, str, targetType, false)
}

func jsonParseValueMode(adapter types.Adapter, provider types.Provider, str string, targetType ref.Type, strict bool) (any, bool) {
	switch t := targetType.(type) {
	case *types.Type:
		switch t.Kind() {
		case types.DynKind:
			return jsonParseDynamic(str)
		case types.AnyKind:
			return jsonParseStructNativeMode(adapter, provider, str, "google.protobuf.Any", strict)
		case types.StringKind:
			return jsonUnmarshalString(str)
		case types.BoolKind:
			trimmed := jsonTrimSpace(str)
			if trimmed == "true" {
				return true, true
			}
			if trimmed == "false" {
				return false, true
			}
			return false, false
		// Numeric types follow the proto3 JSON mapping, which is also how json.encode writes them:
		// 64-bit integers may be numbers or decimal strings, and doubles may be numbers, numeric
		// strings, or "NaN", "Infinity", and "-Infinity".
		case types.IntKind:
			var w wrapperspb.Int64Value
			if !jsonUnmarshalWrapper(str, &w) {
				return false, false
			}
			return w.GetValue(), true
		case types.UintKind:
			var w wrapperspb.UInt64Value
			if !jsonUnmarshalWrapper(str, &w) {
				return false, false
			}
			return w.GetValue(), true
		case types.DoubleKind:
			var w wrapperspb.DoubleValue
			if !jsonUnmarshalWrapper(str, &w) {
				return false, false
			}
			return w.GetValue(), true
		case types.BytesKind:
			s, ok := jsonUnmarshalString(str)
			if !ok {
				return nil, false
			}
			b, err := base64DecodeString(s)
			return b, err == nil
		case types.NullTypeKind:
			trimmed := jsonTrimSpace(str)
			if trimmed == "null" {
				return types.NullValue, true
			}
			return false, false
		case types.OpaqueKind:
			if t.TypeName() != types.OptionalType.TypeName() {
				return nil, false
			}
			// json.encode writes optional.none() as null and optional.of(x) as x.
			if jsonTrimSpace(str) == "null" {
				return types.OptionalNone, true
			}
			elemType := types.DynType
			if len(t.Parameters()) > 0 {
				elemType = t.Parameters()[0]
			}
			elem, ok := jsonParseValueMode(adapter, provider, str, elemType, strict)
			if !ok {
				return nil, false
			}
			if adapter == nil {
				adapter = types.DefaultTypeAdapter
			}
			celVal := adapter.NativeToValue(elem)
			if types.IsError(celVal) {
				return nil, false
			}
			return types.OptionalOf(celVal), true
		case types.TimestampKind:
			s, ok := jsonUnmarshalString(str)
			if !ok {
				return nil, false
			}
			ts, err := types.ParseTimestamp(s)
			return ts, err == nil
		case types.DurationKind:
			s, ok := jsonUnmarshalString(str)
			if !ok {
				return nil, false
			}
			dur, err := time.ParseDuration(s)
			return dur, err == nil
		case types.ListKind:
			elemType := types.DynType
			if len(t.Parameters()) > 0 {
				elemType = t.Parameters()[0]
			}
			return jsonParseTypedListMode(adapter, provider, str, elemType, strict)
		case types.MapKind:
			keyType := types.StringType
			valType := types.DynType
			if len(t.Parameters()) >= 2 {
				keyType = t.Parameters()[0]
				valType = t.Parameters()[1]
			}
			return jsonParseTypedMapMode(adapter, provider, str, keyType, valType, strict)
		case types.StructKind:
			return jsonParseStructNativeMode(adapter, provider, str, t.TypeName(), strict)
		}
	default:
		if st, ok := targetType.(types.StructTypeDescriptor); ok {
			if nt, isNative := st.(*types.NativeType); isNative {
				if obj, ok := nt.NewValue(adapter, map[string]ref.Val{}).(jsonFieldsObject); ok {
					return jsonParseObjectFields(adapter, provider, str, obj, strict)
				}
			}
			if rt := st.ReflectType(); rt != nil {
				return jsonUnmarshalNativeMode(str, rt, strict)
			}
		}
		return jsonParseStructNativeMode(adapter, provider, str, targetType.TypeName(), strict)
	}
	return nil, false
}

// jsonParseTypedListMode parses a JSON array whose elements conform to elemType. Elements are
// parsed with the same rules as a top-level value of elemType, and scalar element types produce a
// typed Go slice such as []int64.
func jsonParseTypedListMode(adapter types.Adapter, provider types.Provider, str string, elemType *types.Type, strict bool) (any, bool) {
	switch elemType.Kind() {
	case types.StringKind:
		return jsonParseListOf[string](adapter, provider, str, elemType, strict)
	case types.IntKind:
		return jsonParseListOf[int64](adapter, provider, str, elemType, strict)
	case types.UintKind:
		return jsonParseListOf[uint64](adapter, provider, str, elemType, strict)
	case types.DoubleKind:
		return jsonParseListOf[float64](adapter, provider, str, elemType, strict)
	case types.BoolKind:
		return jsonParseListOf[bool](adapter, provider, str, elemType, strict)
	case types.DynKind:
		// Decode dynamic elements in one pass rather than one element at a time.
		if trimmed := jsonTrimSpace(str); len(trimmed) == 0 || trimmed[0] != '[' {
			return nil, false
		}
		var l []any
		if jsonUnmarshalExact(str, &l) == nil && l != nil {
			return l, true
		}
		return nil, false
	}
	return jsonParseListOf[any](adapter, provider, str, elemType, strict)
}

// jsonParseListOf parses a JSON array whose elements are parsed with the same rules as a
// top-level value of elemType, returning a typed Go slice.
func jsonParseListOf[T any](adapter types.Adapter, provider types.Provider, str string, elemType *types.Type, strict bool) (any, bool) {
	if trimmed := jsonTrimSpace(str); len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var rawList []json.RawMessage
	if jsonUnmarshalExact(str, &rawList) != nil || rawList == nil {
		return nil, false
	}
	l := make([]T, len(rawList))
	for i, rawElem := range rawList {
		elem, ok := jsonParseValueMode(adapter, provider, string(rawElem), elemType, strict)
		if !ok {
			return nil, false
		}
		if l[i], ok = elem.(T); !ok {
			return nil, false
		}
	}
	return l, true
}

// jsonParseMapOf parses a JSON object whose keys are decoded with parseKey and whose values are
// parsed with the same rules as a top-level value of valType, returning a typed Go map.
func jsonParseMapOf[K comparable, V any](adapter types.Adapter, provider types.Provider, str string, valType *types.Type, strict bool, parseKey func(string) (K, bool)) (any, bool) {
	if trimmed := jsonTrimSpace(str); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var rawMap map[string]json.RawMessage
	if jsonUnmarshalExact(str, &rawMap) != nil || rawMap == nil {
		return nil, false
	}
	m := make(map[K]V, len(rawMap))
	for k, rawVal := range rawMap {
		key, ok := parseKey(k)
		if !ok {
			return nil, false
		}
		if _, dup := m[key]; dup {
			return nil, false
		}
		val, ok := jsonParseValueMode(adapter, provider, string(rawVal), valType, strict)
		if !ok {
			return nil, false
		}
		if m[key], ok = val.(V); !ok {
			return nil, false
		}
	}
	return m, true
}

func jsonParseMapWithKey[K comparable](adapter types.Adapter, provider types.Provider, str string, valType *types.Type, strict bool, parseKey func(string) (K, bool)) (any, bool) {
	switch valType.Kind() {
	case types.StringKind:
		return jsonParseMapOf[K, string](adapter, provider, str, valType, strict, parseKey)
	case types.IntKind:
		return jsonParseMapOf[K, int64](adapter, provider, str, valType, strict, parseKey)
	case types.UintKind:
		return jsonParseMapOf[K, uint64](adapter, provider, str, valType, strict, parseKey)
	case types.DoubleKind:
		return jsonParseMapOf[K, float64](adapter, provider, str, valType, strict, parseKey)
	case types.BoolKind:
		return jsonParseMapOf[K, bool](adapter, provider, str, valType, strict, parseKey)
	}
	return jsonParseMapOf[K, any](adapter, provider, str, valType, strict, parseKey)
}

func parseIntMapKey(k string) (int64, bool) {
	v, err := strconv.ParseInt(k, 10, 64)
	return v, err == nil
}

func parseUintMapKey(k string) (uint64, bool) {
	v, err := strconv.ParseUint(k, 10, 64)
	return v, err == nil
}

func parseBoolMapKey(k string) (bool, bool) {
	switch k {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

// jsonParseTypedMapMode parses a JSON object whose keys conform to keyType and whose values
// conform to valType. Values are parsed with the same rules as a top-level value of valType, and
// scalar key and value types produce a typed Go map such as map[string]int64 or map[int64]string.
func jsonParseTypedMapMode(adapter types.Adapter, provider types.Provider, str string, keyType, valType *types.Type, strict bool) (any, bool) {
	switch keyType.Kind() {
	case types.StringKind, types.DynKind:
		if valType.Kind() == types.DynKind {
			// Decode dynamic values in one pass rather than one value at a time.
			if trimmed := jsonTrimSpace(str); len(trimmed) == 0 || trimmed[0] != '{' {
				return nil, false
			}
			var m map[string]any
			if jsonUnmarshalExact(str, &m) == nil && m != nil {
				return m, true
			}
			return nil, false
		}
		return jsonParseMapWithKey(adapter, provider, str, valType, strict, func(k string) (string, bool) {
			return k, true
		})
	case types.IntKind:
		return jsonParseMapWithKey(adapter, provider, str, valType, strict, parseIntMapKey)
	case types.UintKind:
		return jsonParseMapWithKey(adapter, provider, str, valType, strict, parseUintMapKey)
	case types.BoolKind:
		return jsonParseMapWithKey(adapter, provider, str, valType, strict, parseBoolMapKey)
	default:
		return nil, false
	}
}

func jsonUnmarshalNativeMode(str string, rt reflect.Type, strict bool) (any, bool) {
	if rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if rt.Kind() == reflect.Struct {
		if trimmed := jsonTrimSpace(str); len(trimmed) == 0 || trimmed[0] != '{' {
			return nil, false
		}
		if strict && !jsonVerifyStrictStructKeys(str, rt) {
			return nil, false
		}
		ptr := reflect.New(rt)
		dec := json.NewDecoder(strings.NewReader(str))
		if strict {
			dec.DisallowUnknownFields()
		}
		if err := dec.Decode(ptr.Interface()); err != nil {
			return nil, false
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, false
		}
		return ptr.Interface(), true
	}
	return nil, false
}

// jsonVerifyStrictStructKeys verifies that every JSON object member name in str matches an
// exported field of rt (or its nested struct fields) using exact case-sensitive matching.
func jsonVerifyStrictStructKeys(str string, rt reflect.Type) bool {
	if rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if rt.Kind() != reflect.Struct {
		return true
	}
	if trimmed := jsonTrimSpace(str); len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var raw map[string]json.RawMessage
	if jsonUnmarshalExact(str, &raw) != nil || raw == nil {
		return false
	}
	allowed := strictStructFields(rt)
	for k, v := range raw {
		ft, ok := allowed[k]
		if !ok {
			return false
		}
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct {
			trimmed := jsonTrimSpace(string(v))
			if trimmed != "null" && !jsonVerifyStrictStructKeys(trimmed, ft) {
				return false
			}
		}
	}
	return true
}

func strictStructFields(rt reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, rt.NumField())
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "" {
			name = f.Name
		}
		fields[name] = f.Type
	}
	return fields
}

func jsonUnmarshalProto(str string, template proto.Message) (proto.Message, bool) {
	newMsg := template.ProtoReflect().New().Interface()
	if err := protojson.Unmarshal([]byte(str), newMsg); err != nil {
		return nil, false
	}
	return newMsg, true
}

// jsonUnmarshalProtoNonNull decodes str into a new instance of template using protojson, rejecting
// top-level null because protojson accepts null for well-known types such as wrappers and Struct.
func jsonUnmarshalProtoNonNull(str string, template proto.Message) (proto.Message, bool) {
	if jsonTrimSpace(str) == "null" {
		return nil, false
	}
	return jsonUnmarshalProto(str, template)
}

var (
	// anyValueType is the reflected Go type of google.protobuf.Any.
	anyValueType = reflect.TypeFor[*anypb.Any]()

	// structPrototypeCache holds a template message for each proto type name parsed by json.parse.
	structPrototypeCache sync.Map // map[string]proto.Message
)

func jsonParseStructNativeMode(adapter types.Adapter, provider types.Provider, str string, typeName string, strict bool) (any, bool) {
	switch typeName {
	case "google.protobuf.Value":
		return jsonUnmarshalProto(str, &structpb.Value{})
	case "google.protobuf.Struct":
		return jsonUnmarshalProtoNonNull(str, &structpb.Struct{})
	case "google.protobuf.ListValue":
		return jsonUnmarshalProtoNonNull(str, &structpb.ListValue{})
	case "google.protobuf.Duration":
		return jsonUnmarshalProtoNonNull(str, &durationpb.Duration{})
	case "google.protobuf.Timestamp":
		return jsonUnmarshalProtoNonNull(str, &timestamppb.Timestamp{})
	case "google.protobuf.Empty":
		return jsonUnmarshalProtoNonNull(str, &emptypb.Empty{})
	case "google.protobuf.Any":
		msg, ok := jsonUnmarshalProtoNonNull(str, &anypb.Any{})
		if !ok || msg.(*anypb.Any).GetTypeUrl() == "" {
			return nil, false
		}
		return msg, true
	case "google.protobuf.BoolValue":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.BoolValue{})
	case "google.protobuf.BytesValue":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.BytesValue{})
	case "google.protobuf.DoubleValue":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.DoubleValue{})
	case "google.protobuf.FloatValue":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.FloatValue{})
	case "google.protobuf.Int32Value":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.Int32Value{})
	case "google.protobuf.Int64Value":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.Int64Value{})
	case "google.protobuf.StringValue":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.StringValue{})
	case "google.protobuf.UInt32Value":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.UInt32Value{})
	case "google.protobuf.UInt64Value":
		return jsonUnmarshalProtoNonNull(str, &wrapperspb.UInt64Value{})
	}
	if msg, ok := structPrototypeCache.Load(typeName); ok {
		return jsonUnmarshalProtoNonNull(str, msg.(proto.Message))
	}
	if provider == nil {
		return nil, false
	}
	zeroVal := provider.NewValue(typeName, map[string]ref.Val{})
	if types.IsError(zeroVal) {
		return nil, false
	}
	if obj, ok := zeroVal.(jsonFieldsObject); ok {
		return jsonParseObjectFields(adapter, provider, str, obj, strict)
	}
	nativeVal := zeroVal.Value()
	if nativeVal == nil {
		return nil, false
	}
	if msg, ok := nativeVal.(proto.Message); ok {
		structPrototypeCache.Store(typeName, msg)
		return jsonUnmarshalProtoNonNull(str, msg)
	}
	return jsonUnmarshalNativeMode(str, reflect.TypeOf(nativeVal), strict)
}

// jsonParseObjectFields parses a JSON object into a native struct value. Each member is parsed
// with the CEL type of the field it is serialized from, using the same rules as a top-level value
// of that type, so that values written by json.encode round trip: nested protos use protojson,
// and 64-bit integers, non-finite doubles, timestamps, and durations follow the proto3 JSON
// mapping.
//
// As with encoding/json, unknown members are ignored and null members leave the field unset,
// except in strict mode where unknown members are an error. Member names are case-sensitive.
func jsonParseObjectFields(adapter types.Adapter, provider types.Provider, str string, obj jsonFieldsObject, strict bool) (any, bool) {
	if trimmed := jsonTrimSpace(str); len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var members map[string]json.RawMessage
	if jsonUnmarshalExact(str, &members) != nil || members == nil {
		return nil, false
	}
	if adapter == nil {
		adapter = types.DefaultTypeAdapter
	}
	fields := make(map[string]ref.Val, len(members))
	for name, raw := range members {
		fieldType, found := obj.JSONFieldType(name)
		if !found {
			if strict {
				return nil, false
			}
			continue
		}
		if jsonTrimSpace(string(raw)) == "null" {
			continue
		}
		val, ok := jsonParseValueMode(adapter, provider, string(raw), fieldType, strict)
		if !ok {
			return nil, false
		}
		celVal := adapter.NativeToValue(val)
		if types.IsError(celVal) {
			return nil, false
		}
		fields[name] = celVal
	}
	out := obj.WithJSONFields(fields)
	if types.IsError(out) {
		return nil, false
	}
	return out, true
}

func yamlEncodeValue(val ref.Val) (string, error) {
	jsonStr, err := jsonEncodeValue(val)
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(strings.NewReader(jsonStr))
	dec.UseNumber()
	var obj any
	if err := dec.Decode(&obj); err != nil {
		return "", err
	}
	cleaned := normalizeJSONNumber(obj)
	yamlBytes, err := yaml.Marshal(cleaned)
	if err != nil {
		return "", err
	}
	return string(yamlBytes), nil
}

func yamlToJSON(str string) (string, bool) {
	trimmed := strings.TrimSpace(str)
	if len(trimmed) == 0 {
		return "", false
	}
	dec := yaml.NewDecoder(strings.NewReader(str))
	var node yaml.Node
	if err := dec.Decode(&node); err != nil {
		return "", false
	}
	if len(node.Content) == 0 {
		return "", false
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return "", false
	}
	var obj any
	if err := node.Decode(&obj); err != nil {
		return "", false
	}
	cleaned := cleanYAMLObj(obj)
	jsonBytes, err := json.Marshal(cleaned)
	if err != nil {
		return "", false
	}
	return string(jsonBytes), true
}

func yamlParseString(adapter types.Adapter, str string) ref.Val {
	if len(str) > maxYAMLSize {
		return types.NewErr("yaml parse error: string size exceeds maximum allowed limit of %d bytes", maxYAMLSize)
	}
	jsonStr, ok := yamlToJSON(str)
	if !ok {
		return types.OptionalNone
	}
	return jsonParseString(adapter, jsonStr)
}

func yamlParseWithType(adapter types.Adapter, provider types.Provider, str string, targetType ref.Type) ref.Val {
	if len(str) > maxYAMLSize {
		return types.NewErr("yaml parse error: string size exceeds maximum allowed limit of %d bytes", maxYAMLSize)
	}
	jsonStr, ok := yamlToJSON(str)
	if !ok {
		return types.OptionalNone
	}
	return jsonParseWithType(adapter, provider, jsonStr, targetType)
}

func cleanYAMLObj(val any) any {
	switch v := val.(type) {
	case map[string]any:
		m := make(map[string]any, len(v))
		for k, elem := range v {
			m[k] = cleanYAMLObj(elem)
		}
		return m
	case map[any]any:
		m := make(map[string]any, len(v))
		for k, elem := range v {
			m[fmt.Sprint(k)] = cleanYAMLObj(elem)
		}
		return m
	case []any:
		l := make([]any, len(v))
		for i, elem := range v {
			l[i] = cleanYAMLObj(elem)
		}
		return l
	case time.Time:
		return v.Format(time.RFC3339Nano)
	default:
		return val
	}
}

func normalizeJSONNumber(val any) any {
	switch v := val.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		if u, err := strconv.ParseUint(string(v), 10, 64); err == nil {
			return u
		}
		if f, err := v.Float64(); err == nil {
			return f
		}
		return string(v)
	case map[string]any:
		m := make(map[string]any, len(v))
		for k, elem := range v {
			m[k] = normalizeJSONNumber(elem)
		}
		return m
	case []any:
		l := make([]any, len(v))
		for i, elem := range v {
			l[i] = normalizeJSONNumber(elem)
		}
		return l
	default:
		return val
	}
}

func base64EncodeCostModel(id string) cost.OverloadModel {
	scaled := cost.Scale(cost.Length(cost.Arg(0)), 4.0/3)
	return cost.Overload(id,
		cost.EvalCost(cost.Sum(cost.Const(cost.CallCost), cost.StringScan(cost.Length(cost.Arg(0))))),
		// base64 of n bytes is 4 * ceil(n / 3) characters, between 4n/3 and 4n/3 + 3.
		cost.ResultSize(cost.Ranged(scaled, cost.Sum(scaled, cost.Const(3)))),
		cost.BeforeVersion(1, cost.ManualEstimator(estimateEncode)),
	)
}

func base64DecodeCostModel(id string) cost.OverloadModel {
	return cost.Overload(id,
		cost.EvalCost(cost.Sum(cost.Const(cost.CallCost), cost.StringScan(cost.Length(cost.Arg(0))))),
		// Decoding n characters yields at most 3n/4 bytes. It yields fewer for padding and for the
		// carriage returns and newlines the decoder skips, so there is no lower bound. A bytes value
		// has size at least 1 under the aggregate strategy.
		cost.ResultSize(cost.AtMost(cost.AtLeastOneQuantity(cost.Scale(cost.Length(cost.Arg(0)), 0.75)))),
		cost.BeforeVersion(1, cost.ManualEstimator(estimateDecode)),
	)
}

// unboundedCostModel charges the maximum cost and reports an unbounded result size for JSON and
// YAML functions: encoding traverses an arbitrary container tree without inspecting it through the
// cost tracker, and parsing/decoding (especially with YAML anchors and aliases) can construct an
// arbitrarily deeply nested or large value graph not bounded by the input length.
func unboundedCostModel(id string) cost.OverloadModel {
	unbounded := cost.AtMost(cost.Const(math.MaxUint64))
	return cost.Overload(id, cost.EvalCost(unbounded), cost.ResultSize(unbounded))
}
