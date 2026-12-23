// Copyright 2026 Google LLC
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

package typedef

import (
	"bytes"
	"errors"
	"math"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"

	celpb "cel.dev/expr"
)

func TestConstantProtoRoundTrip(t *testing.T) {
	tests := []struct {
		name      string
		textproto string
		want      ref.Val
	}{
		{name: "empty", textproto: ``, want: nil},
		{name: "null", textproto: `null_value: NULL_VALUE`, want: types.NullValue},
		{name: "bool", textproto: `bool_value: true`, want: types.True},
		{name: "int64", textproto: `int64_value: -123`, want: types.Int(-123)},
		{name: "uint64", textproto: `uint64_value: 456`, want: types.Uint(456)},
		{name: "double", textproto: `double_value: 3.25`, want: types.Double(3.25)},
		{name: "string", textproto: `string_value: "hello"`, want: types.String("hello")},
		{name: "bytes", textproto: `bytes_value: "\001\002\003"`, want: types.Bytes{1, 2, 3}},
		{name: "duration_positive", textproto: `duration_value { seconds: 10 nanos: 5 }`, want: types.Duration{Duration: 10*time.Second + 5}},
		{name: "duration_negative", textproto: `duration_value { seconds: -10 nanos: -5 }`, want: types.Duration{Duration: -10*time.Second - 5}},
		{name: "duration_max", textproto: `duration_value { seconds: 9223372036 nanos: 854775807 }`, want: types.Duration{Duration: time.Duration(math.MaxInt64)}},
		{name: "duration_min", textproto: `duration_value { seconds: -9223372036 nanos: -854775808 }`, want: types.Duration{Duration: time.Duration(math.MinInt64)}},
		{name: "timestamp", textproto: `timestamp_value { seconds: 1791158400 nanos: 7 }`, want: types.Timestamp{Time: time.Unix(1791158400, 7).UTC()}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := &celpb.Constant{}
			if err := prototext.Unmarshal([]byte(tc.textproto), input); err != nil {
				t.Fatalf("prototext.Unmarshal(%q) failed: %v", tc.textproto, err)
			}
			got, err := constantFromProto(input)
			if err != nil {
				t.Fatalf("constantFromProto(%q) failed: %v", tc.textproto, err)
			}
			if tc.want == nil {
				if got != nil {
					t.Fatalf("constantFromProto(%q) = %v, want nil", tc.textproto, got)
				}
			} else if got == nil || got.Equal(tc.want) != types.True {
				t.Fatalf("constantFromProto(%q) = %v, want %v", tc.textproto, got, tc.want)
			}
			roundTrip, err := constantToProto(got)
			if err != nil {
				t.Fatalf("constantToProto(%q) failed: %v", tc.textproto, err)
			}
			if !proto.Equal(roundTrip, input) {
				t.Errorf("constantToProto(constantFromProto(%q)) = %v, want %v", tc.textproto, roundTrip, input)
			}
		})
	}
}

func TestConstantFromProtoDurationUnknownFields(t *testing.T) {
	d := &durationpb.Duration{Seconds: 5, Nanos: 10}
	// Field number 99, wire type 0 (varint), value 1.
	d.ProtoReflect().SetUnknown([]byte{0x98, 0x06, 0x01})
	got, err := constantFromProto(&celpb.Constant{
		ConstantKind: &celpb.Constant_DurationValue{DurationValue: d},
	})
	if err != nil {
		t.Fatalf("constantFromProto() with unknown duration field failed: %v", err)
	}
	want := types.Duration{Duration: 5*time.Second + 10}
	if got.Equal(want) != types.True {
		t.Errorf("constantFromProto() = %v, want %v", got, want)
	}
}

func TestConstantProtoBytesCloned(t *testing.T) {
	raw := []byte{1, 2, 3}
	inPB := &celpb.Constant{ConstantKind: &celpb.Constant_BytesValue{BytesValue: raw}}
	gotVal, err := constantFromProto(inPB)
	if err != nil {
		t.Fatalf("constantFromProto() failed: %v", err)
	}
	raw[0] = 9
	gotBytes := gotVal.(types.Bytes)
	if !bytes.Equal(gotBytes, []byte{1, 2, 3}) {
		t.Errorf("constantFromProto() aliased input bytes: got %v, want [1 2 3]", gotBytes)
	}

	outPB, err := constantToProto(gotBytes)
	if err != nil {
		t.Fatalf("constantToProto() failed: %v", err)
	}
	gotBytes[0] = 8
	if !bytes.Equal(outPB.GetBytesValue(), []byte{1, 2, 3}) {
		t.Errorf("constantToProto() aliased input bytes: got %v, want [1 2 3]", outPB.GetBytesValue())
	}
}

func TestConstantFromProtoErrors(t *testing.T) {
	tests := []struct {
		name string
		in   *celpb.Constant
	}{
		{
			name: "invalid_duration",
			in:   &celpb.Constant{ConstantKind: &celpb.Constant_DurationValue{DurationValue: &durationpb.Duration{Seconds: 1, Nanos: -1}}},
		},
		{
			name: "duration_overflow",
			in:   &celpb.Constant{ConstantKind: &celpb.Constant_DurationValue{DurationValue: &durationpb.Duration{Seconds: 315576000000}}},
		},
		{
			name: "negative_duration_overflow",
			in:   &celpb.Constant{ConstantKind: &celpb.Constant_DurationValue{DurationValue: &durationpb.Duration{Seconds: -9223372037}}},
		},
		{
			name: "duration_max_plus_one_ns",
			in:   &celpb.Constant{ConstantKind: &celpb.Constant_DurationValue{DurationValue: &durationpb.Duration{Seconds: 9223372036, Nanos: 854775808}}},
		},
		{
			name: "duration_min_minus_one_ns",
			in:   &celpb.Constant{ConstantKind: &celpb.Constant_DurationValue{DurationValue: &durationpb.Duration{Seconds: -9223372036, Nanos: -854775809}}},
		},
		{
			name: "invalid_timestamp",
			in:   &celpb.Constant{ConstantKind: &celpb.Constant_TimestampValue{TimestampValue: &timestamppb.Timestamp{Seconds: 253402300800}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := constantFromProto(tc.in); !errors.Is(err, types.ErrBadTypeDef) {
				t.Errorf("constantFromProto(%v) got error %v, want types.ErrBadTypeDef", tc.in, err)
			}
		})
	}
}

func TestConstantToProtoErrors(t *testing.T) {
	tests := []struct {
		name string
		in   ref.Val
	}{
		{name: "invalid_timestamp", in: types.Timestamp{Time: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}},
		{name: "unsupported_value", in: types.NewErr("unsupported")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := constantToProto(tc.in); !errors.Is(err, types.ErrBadTypeDef) {
				t.Errorf("constantToProto(%v) got error %v, want types.ErrBadTypeDef", tc.in, err)
			}
		})
	}
}
