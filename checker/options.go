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

package checker

import (
	"fmt"

	"cel.dev/cel-go/common/env"
)

// CatalogSupplier returns a Catalog of symbols.
type CatalogSupplier func() *env.Catalog

type options struct {
	homogeneousAggregateLiterals bool
	validatedDeclarations        *Scopes
	jsonFieldNames               bool
	catalogSupplier              CatalogSupplier
	resolutionCandidates         bool
	inferredTypeComplexityLimit  int
}

// Option is a functional option for configuring the type-checker
type Option func(*options) error

// Catalog configures the checker with a symbol catalog supplier used for error suggestions and refinement.
func Catalog(cat CatalogSupplier) Option {
	return func(opts *options) error {
		opts.catalogSupplier = cat
		return nil
	}
}

// ResolutionCandidates enables listing the fully-qualified names attempted during identifier and
// type name resolution in undeclared reference errors.
//
// Disabled by default.
func ResolutionCandidates(enabled bool) Option {
	return func(opts *options) error {
		opts.resolutionCandidates = enabled
		return nil
	}
}

// ValidatedDeclarations provides a reference to validated declarations which will be inherited
// as a parent scope without copying.
func ValidatedDeclarations(env *Env) Option {
	return func(opts *options) error {
		opts.validatedDeclarations = env.validatedDeclarations()
		return nil
	}
}

// InferredTypeComplexityLimit sets the maximum complexity of any type the checker infers for a
// subexpression. The complexity score is roughly aligned with the number of nodes in the type
// tree: map(string, list(int)) has 4.
//
// If the limit is exceeded, the checker reports an error at the subexpression and stops: the rest
// of the expression is not checked.
//
// Defaults to 256. A value of -1 disables the limit. A value of 0 restores the default.
func InferredTypeComplexityLimit(limit int) Option {
	return func(opts *options) error {
		if limit < -1 {
			return fmt.Errorf("inferred type complexity limit must be greater than or equal to -1: %d", limit)
		}
		opts.inferredTypeComplexityLimit = limit
		return nil
	}
}

// JSONFieldNames enables the use of json names instead of the standard protobuf snake_case field names
func JSONFieldNames(enabled bool) Option {
	return func(opts *options) error {
		opts.jsonFieldNames = enabled
		return nil
	}
}
