// Copyright 2022 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package repl

import (
	"fmt"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/env"
	"cel.dev/cel-go/common/types"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
)

// UnparseExprType pretty-prints a type (proto representation) for the REPL.
func UnparseExprType(t *exprpb.Type) string {
	ty, err := cel.ExprTypeToType(t)
	if err != nil {
		return "*unknown type kind*"
	}
	return UnparseType(ty)
}

// UnparseType pretty-prints a type for the REPL.
func UnparseType(t *types.Type) string {
	return env.SerializeTypeDesc(t).SpecifierFormat()
}

func checkWellKnown(name string) *env.TypeDesc {
	switch name {
	case "google.protobuf.Timestamp", ".google.protobuf.Timestamp", "timestamp":
		return env.NewTypeDesc("timestamp")
	case "google.protobuf.Duration", ".google.protobuf.Duration", "duration":
		return env.NewTypeDesc("duration")
	case "google.protobuf.Any", ".google.protobuf.Any", "any":
		return env.NewTypeDesc("any")
	case "google.protobuf.Int64Value", ".google.protobuf.Int64Value", "google.protobuf.Int32Value", ".google.protobuf.Int32Value":
		return env.NewTypeDesc("int_wrapper")
	case "google.protobuf.Uint64Value", ".google.protobuf.Uint64Value", "google.protobuf.Uint32Value", ".google.protobuf.Uint32Value":
		return env.NewTypeDesc("uint_wrapper")
	case "google.protobuf.DoubleValue", ".google.protobuf.DoubleValue", "google.protobuf.FloatValue", ".google.protobuf.FloatValue":
		return env.NewTypeDesc("double_wrapper")
	case "google.protobuf.StringValue", ".google.protobuf.StringValue":
		return env.NewTypeDesc("string_wrapper")
	case "google.protobuf.BytesValue", ".google.protobuf.BytesValue":
		return env.NewTypeDesc("bytes_wrapper")
	case "google.protobuf.BoolValue", ".google.protobuf.BoolValue":
		return env.NewTypeDesc("bool_wrapper")
	}
	return nil
}

func convertType(t *typeSpec) (*env.TypeDesc, error) {
	if t == nil {
		return nil, fmt.Errorf("missing type")
	}
	if t.isParam {
		if t.name == "" {
			return nil, fmt.Errorf("unexpected type param")
		}
		return env.NewTypeParam(t.name), nil
	}

	var params []*env.TypeDesc
	if t.params != nil {
		params = make([]*env.TypeDesc, 0, len(t.params))
		for _, p := range t.params {
			pd, err := convertType(p)
			if err != nil {
				return nil, err
			}
			params = append(params, pd)
		}
	}

	typeID := t.name
	switch typeID {
	case "int", "uint", "double", "bytes", "string", "bool", "dyn":
		if params != nil {
			return nil, fmt.Errorf("unexpected type params for %s", typeID)
		}
	case "null", "null_type":
		if params != nil {
			return nil, fmt.Errorf("unexpected type params for %s", typeID)
		}
		typeID = "null"
	case "list":
		if len(params) != 1 {
			return nil, fmt.Errorf("expected exactly one parameter for list")
		}
	case "map":
		if len(params) != 2 {
			return nil, fmt.Errorf("expected exactly two parameters for map")
		}
	case "type":
		if len(params) > 1 {
			return nil, fmt.Errorf("expected 0 or 1 parameter for type")
		}
	case "optional_type":
		if len(params) == 0 {
			params = []*env.TypeDesc{env.NewTypeDesc("dyn")}
		}
		if len(params) != 1 {
			return nil, fmt.Errorf("expected exactly one parameter for optional_type")
		}
	default:
		wkt := checkWellKnown(typeID)
		if wkt != nil {
			if params != nil {
				return nil, fmt.Errorf("unexpected type params for %s", typeID)
			}
			return wkt, nil
		}
	}
	return env.NewTypeDesc(typeID, params...), nil
}

// ParseType parses a human readable type string into the protobuf representation.
func ParseType(t string) (*env.TypeDesc, error) {
	pt, err := parseTypeSyntax(t)
	if err != nil {
		return nil, fmt.Errorf("errors parsing type:\ntype parse error: %s", err)
	}
	desc, err := convertType(pt)
	if err != nil {
		return nil, fmt.Errorf("errors parsing type:\n%s", err)
	}
	return desc, nil
}
