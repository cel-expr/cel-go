// Copyright 2018 Google LLC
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

package checker

import (
	"cel.dev/cel-go/common/types"
)

type mapping struct {
	mapping map[string]*types.Type
	// undo records what each add replaced while an attempt is in progress,
	// so that a failed attempt can be rolled back.
	undo      []undoEntry
	recording bool

	// steps counts the type nodes visited by the type inference operation in progress, and
	// maxSteps is the most it may visit. A maxSteps of zero or less means unlimited.
	steps    int
	maxSteps int
}

// typeComplexityError is the value the checker panics with to abandon type checking when an
// inferred type exceeds the complexity limit. It is recovered by the checker and never leaves the
// package.
type typeComplexityError struct{}

type undoEntry struct {
	key  string
	prev *types.Type
	had  bool
}

func newMapping() *mapping {
	return &mapping{
		mapping: make(map[string]*types.Type),
	}
}

func (m *mapping) add(from, to *types.Type) {
	key := FormatCELType(from)
	if m.recording {
		prev, had := m.mapping[key]
		m.undo = append(m.undo, undoEntry{key, prev, had})
	}
	m.mapping[key] = to
}

// attempt runs f against m in place, rolling back what f added if it reports
// false. Attempts do not nest.
func (m *mapping) attempt(f func() bool) bool {
	m.recording = true
	ok := f()
	m.recording = false
	if !ok {
		for i := len(m.undo) - 1; i >= 0; i-- {
			e := m.undo[i]
			if e.had {
				m.mapping[e.key] = e.prev
			} else {
				delete(m.mapping, e.key)
			}
		}
	}
	m.undo = m.undo[:0]
	return ok
}

// begin starts counting the type nodes visited by a type inference operation, which may visit at
// most maxSteps of them. A maxSteps of zero or less means unlimited.
func (m *mapping) begin(maxSteps int) {
	m.steps = 0
	m.maxSteps = maxSteps
}

// step counts one type node visited by the type inference operation in progress, and panics with
// a typeComplexityError if the operation has visited more than it may.
func (m *mapping) step() {
	m.steps++
	if m.maxSteps > 0 && m.steps > m.maxSteps {
		panic(&typeComplexityError{})
	}
}

func (m *mapping) find(from *types.Type) (*types.Type, bool) {
	// Only type parameters are ever mapped. Returning early for anything else avoids formatting
	// a composite type, whose size is not counted against the complexity limit, as a key.
	if from.Kind() != types.TypeParamKind {
		return nil, false
	}
	if r, found := m.mapping[FormatCELType(from)]; found {
		return r, found
	}
	return nil, false
}
