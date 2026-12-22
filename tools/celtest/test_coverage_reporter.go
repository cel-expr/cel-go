// Copyright 2025 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//    https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package celtest provides functions for testing CEL policies and expressions.
package celtest

import "testing"

// reportCoverage logs the coverage report for each provided program.
func reportCoverage(t *testing.T, programs []Program) {
	t.Helper()
	for _, p := range programs {
		if p.Coverage == nil {
			continue
		}
		report := p.Coverage.GenerateReport()
		t.Logf("--- Start Coverage Report ---\n%s\n--- End Coverage Report ---\n", report)
	}
}
