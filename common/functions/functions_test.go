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

package functions

import "testing"

func TestResolvedOverload(t *testing.T) {
	r := NewResolvedOverload("_+_", "add_list")
	if got := r.Function(); got != "_+_" {
		t.Errorf("Function() = %q, wanted %q", got, "_+_")
	}
	if got := r.OverloadID(); got != "add_list" {
		t.Errorf("OverloadID() = %q, wanted %q", got, "add_list")
	}
	if NewResolvedOverload("_+_", "add_list") == r {
		t.Error("NewResolvedOverload() returned a shared value, wanted a new one per call")
	}
}
