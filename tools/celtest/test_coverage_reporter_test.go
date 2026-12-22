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

import (
	"slices"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/tools/compiler"
)

func exprIDs(exprs []ast.Expr) []int64 {
	ids := make([]int64, len(exprs))
	for i, e := range exprs {
		ids[i] = e.ID()
	}
	return ids
}

func TestCoverageStats(t *testing.T) {
	testCases := []struct {
		name                   string
		configPath             string
		testSuitePath          string
		celExpr                string
		compilerOpts           []any
		totalASTNodes          int
		totalBranches          int
		coveredBranches        int
		uncoveredNodes         []int64
		uncoveredTrueBranches  []int64
		uncoveredFalseBranches []int64
	}{
		{
			name:                   "restricted destinations policy coverage",
			configPath:             "../../policy/testdata/restricted_destinations/config.yaml",
			testSuitePath:          "../../policy/testdata/restricted_destinations/tests.yaml",
			celExpr:                "../../policy/testdata/restricted_destinations/policy.yaml",
			compilerOpts:           []any{locationCodeEnvOption()},
			totalASTNodes:          44,
			totalBranches:          42,
			coveredBranches:        39,
			uncoveredNodes:         []int64{},
			uncoveredTrueBranches:  []int64{},
			uncoveredFalseBranches: []int64{3, 13, 41},
		},
		{
			name:                   "k8s policy coverage",
			configPath:             "../../policy/testdata/k8s/config.yaml",
			testSuitePath:          "../../policy/testdata/k8s/tests.yaml",
			celExpr:                "../../policy/testdata/k8s/policy.yaml",
			compilerOpts:           []any{k8sParserOpts()},
			totalASTNodes:          38,
			totalBranches:          22,
			coveredBranches:        11,
			uncoveredNodes:         []int64{5, 6, 7, 11, 12, 38},
			uncoveredTrueBranches:  []int64{8, 17, 18, 19, 24, 26, 31},
			uncoveredFalseBranches: []int64{16, 22, 23, 25},
		},
		{
			name:                   "policy with custom policy metadata coverage",
			testSuitePath:          "../../tools/celtest/testdata/custom_policy_tests.yaml",
			celExpr:                "../../tools/celtest/testdata/custom_policy.celpolicy",
			compilerOpts:           []any{customPolicyParserOption(), compiler.PolicyMetadataEnvOption(ParsePolicyVariables)},
			totalASTNodes:          10,
			totalBranches:          8,
			coveredBranches:        8,
			uncoveredNodes:         []int64{},
			uncoveredTrueBranches:  []int64{},
			uncoveredFalseBranches: []int64{},
		},
		{
			name:                   "raw expression file with unknowns test coverage",
			configPath:             "../../tools/celtest/testdata/config.yaml",
			testSuitePath:          "../../tools/celtest/testdata/raw_expr_tests.yaml",
			celExpr:                "../../tools/celtest/testdata/raw_expr.cel",
			compilerOpts:           []any{fnEnvOption()},
			totalASTNodes:          8,
			totalBranches:          6,
			coveredBranches:        6,
			uncoveredNodes:         []int64{},
			uncoveredTrueBranches:  []int64{},
			uncoveredFalseBranches: []int64{},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.compilerOpts = append(tc.compilerOpts, cel.EnableMacroCallTracking())
			if tc.configPath != "" {
				envOpt := compiler.EnvironmentFile(tc.configPath)
				tc.compilerOpts = append(tc.compilerOpts, envOpt)
			}
			compilerOpt := TestCompiler(tc.compilerOpts...)
			testSuiteOpt := TestSuite(tc.testSuitePath)
			testExprOpt := TestExpression(tc.celExpr)
			tr, err := NewTestRunner(compilerOpt, testSuiteOpt, testExprOpt, EnableCoverage(), PartialEvalProgramOption())
			if err != nil {
				t.Fatalf("compiler.NewCompiler() failed: %v", err)
			}
			programs, err := tr.Programs(t, tr.testProgramOptions...)
			if err != nil {
				t.Fatalf("error creating programs: %v", err)
			}
			tests, err := tr.Tests(t)
			if err != nil {
				t.Fatalf("error creating tests: %v", err)
			}
			for _, test := range tests {
				err := tr.ExecuteTest(t, programs, test)
				if err != nil {
					t.Fatalf("error executing test: %v", err)
				}
			}
			p := programs[0]
			if p.Coverage == nil {
				t.Fatalf("expected non-nil Coverage tracker")
			}
			report := p.Coverage.GenerateReport()
			if report.TotalNodes != tc.totalASTNodes {
				t.Errorf("TotalNodes = %d, want %d", report.TotalNodes, tc.totalASTNodes)
			}
			if report.TotalBranches != tc.totalBranches {
				t.Errorf("TotalBranches = %d, want %d", report.TotalBranches, tc.totalBranches)
			}
			if report.CoveredBranches != tc.coveredBranches {
				t.Errorf("CoveredBranches = %d, want %d", report.CoveredBranches, tc.coveredBranches)
			}
			gotUncovered := exprIDs(report.UncoveredNodes)
			slices.Sort(gotUncovered)
			if !slices.Equal(gotUncovered, tc.uncoveredNodes) {
				t.Errorf("UncoveredNodes = %v, want %v", gotUncovered, tc.uncoveredNodes)
			}
			gotTrue := exprIDs(report.UncoveredTrueBranches)
			slices.Sort(gotTrue)
			if !slices.Equal(gotTrue, tc.uncoveredTrueBranches) {
				t.Errorf("UncoveredTrueBranches = %v, want %v", gotTrue, tc.uncoveredTrueBranches)
			}
			gotFalse := exprIDs(report.UncoveredFalseBranches)
			slices.Sort(gotFalse)
			if !slices.Equal(gotFalse, tc.uncoveredFalseBranches) {
				t.Errorf("UncoveredFalseBranches = %v, want %v", gotFalse, tc.uncoveredFalseBranches)
			}
		})
	}
}
