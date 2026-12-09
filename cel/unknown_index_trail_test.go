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

package cel

import (
	"strings"
	"testing"

	"cel.dev/cel-go/common/types"
)

// TestPartialEvalUnknownIndexTrail covers an unknown index key recorded on an
// attribute trail. The key's unknown must not be stringified into the trail;
// a non-constant qualifier is recorded as a wildcard.
func TestPartialEvalUnknownIndexTrail(t *testing.T) {
	env, err := NewEnv(
		Variable("lx", DynType),
		Variable("x2", DynType),
	)
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := env.Compile("lx[x2]")
	if iss.Err() != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast, EvalOptions(OptPartialEval))
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	vars, err := PartialVars(
		map[string]any{},
		AttributePattern("x2"),
		AttributePattern("lx").Wildcard(),
	)
	if err != nil {
		t.Fatalf("PartialVars() failed: %v", err)
	}
	out, _, err := prg.Eval(vars)
	if err != nil {
		t.Fatalf("Eval() failed: %v", err)
	}
	unk, ok := out.(*types.Unknown)
	if !ok {
		t.Fatalf("Eval() got %v (%T), wanted unknown", out, out)
	}

	var trails []string
	for _, id := range unk.IDs() {
		attrs, found := unk.GetAttributeTrails(id)
		if !found {
			continue
		}
		for _, attr := range attrs {
			trails = append(trails, attr.String())
		}
	}
	joined := strings.Join(trails, ", ")
	if strings.Contains(joined, "x2 (") {
		t.Fatalf("attribute trails %q contain the unknown key's printed form", joined)
	}
	foundWildcard := false
	for _, trail := range trails {
		if trail == `lx["*"]` {
			foundWildcard = true
			break
		}
	}
	if !foundWildcard {
		t.Fatalf("attribute trails %q, wanted wildcard trail %q", joined, `lx["*"]`)
	}
}
