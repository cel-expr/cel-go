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
// See the License for the specific language governing permissions and
// limitations under the License.

package interpreter

import (
	"regexp"

	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
)

// MatchesRegexOptimization optimizes the 'matches' standard library function by compiling the regex pattern and
// reporting any compilation errors at program creation time, and using the compiled regex pattern for all function
// call invocations.
var MatchesRegexOptimization = &RegexOptimization{
	Function:   "matches",
	RegexIndex: 1,
	Factory: func(call InterpretableCall, regexPattern string) (InterpretableCall, error) {
		compiledRegex, err := regexp.Compile(regexPattern)
		if err != nil {
			return nil, err
		}
		args := call.Args()
		if len(args) != 2 {
			// Preserve the evaluation-time error for non-binary calls.
			return NewCall(call.ID(), call.Function(), call.OverloadID(), args, func(...ref.Val) ref.Val {
				return types.NoSuchOverloadErr()
			}), nil
		}
		// Avoid building a variadic argument slice and boxing the input
		// string through Value() on every match.
		return &evalBinary{
			id:       call.ID(),
			function: call.Function(),
			overload: call.OverloadID(),
			lhs:      args[0],
			rhs:      args[1],
			impl: func(input, _ ref.Val) ref.Val {
				if s, ok := input.(types.String); ok {
					return types.Bool(compiledRegex.MatchString(string(s)))
				}
				s, ok := input.Value().(string)
				if !ok {
					return types.NoSuchOverloadErr()
				}
				return types.Bool(compiledRegex.MatchString(s))
			},
		}, nil
	},
}
