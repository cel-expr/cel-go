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
	"errors"
	"fmt"
	"strings"

	"cel.dev/cel-go/common/env"
)

var (
	compileUsage = `Compile emits a textproto representation of the compiled expression.
%compile <expr>`

	parseUsage = `Parse emits a textproto representation of the parsed expression.
%parse <expr>`

	declareUsage = `Declare introduces a variable or function for type checking, but
doesn't define a value for it:
%declare <identifier> : <type>
%declare <identifier> (<param_identifier> : <param_type>, ...) : <result-type>`

	deleteUsage = `Delete removes a variable or function declaration from the evaluation context.
%delete <identifier>`

	letUsage = `Let introduces a variable or function defined by a sub-CEL expression.
%let <identifier> (: <type>)? = <expr>
%let <identifier> (<param_identifier> : <param_type>, ...) : <result-type> -> <expr>`

	optionUsage = `Option enables a CEL environment option which enables configuration and
optional language features.
%option --container 'google.protobuf'
%option --extension 'all'`

	loadDescriptorsUsage = `LoadDescriptors loads a protobuf descriptor file (google.protobuf.FileDescriptorSet)
from disk or from a predefined package. Supported packages are "cel-spec-test-types"
(TestAllTypes) and "google-rpc" (AttributeContext).
%load_descriptors 'path/to/descriptor_set.binarypb'
%load_descriptors --pkg 'cel-spec-test-types'`

	exitUsage = `Exit terminates the REPL.
%exit`

	helpUsage = `Help prints usage information for the commands supported by the REPL.
%help`

	statusUsage = `Status prints the current state of the REPL session
%status
%status --yaml`

	configUsage = `Config loads a canned REPL state from a config file
%configure """%let foo : int = 42"""
%configure --yaml --file 'path/to/env.yaml'`
)

type letVarCmd struct {
	identifier string
	typeHint   *env.TypeDesc
	src        string
}

type letFnCmd struct {
	identifier string
	resultType *env.TypeDesc
	params     []letFunctionParam
	src        string
}

type delCmd struct {
	identifier string
}

type simpleCmd struct {
	cmd  string
	args []string
}

type compileCmd struct {
	expr string
}

type parseCmd struct {
	expr string
}

type evalCmd struct {
	parseOnly bool
	expr      string
}

// Cmder interface provides normalized command name from a repl command.
// Command specifics are available via checked type casting to the specific
// command type.
type Cmder interface {
	// Cmd returns the normalized name for the command.
	Cmd() string
}

func (c *letVarCmd) Cmd() string {
	if c.src == "" {
		return "declare"
	}
	return "let"
}

func (c *letFnCmd) Cmd() string {
	if c.src == "" {
		return "declare"
	}
	return "let"
}

func (c *delCmd) Cmd() string {
	return "delete"
}

func (c *simpleCmd) Cmd() string {
	return c.cmd
}

func (c *compileCmd) Cmd() string {
	return "compile"
}

func (c *parseCmd) Cmd() string {
	return "parse"
}

func (c *evalCmd) Cmd() string {
	return "eval"
}

var errDeclareTypeRequired = errors.New("result type required for declare")

type invalidCmdError struct {
	msg  string
	errs []error
}

func (e *invalidCmdError) Error() string {
	return e.msg
}

func (e *invalidCmdError) Unwrap() []error {
	return e.errs
}

func formatInvalidCmdError(usage string, errs []error) error {
	errFmt := make([]string, len(errs))
	for i, err := range errs {
		errFmt[i] = err.Error()
	}
	if usage != "" {
		errFmt = append(errFmt, "", "Usage:", usage)
	}
	return &invalidCmdError{
		msg:  fmt.Sprintf("invalid command: %s", strings.Join(errFmt, "\n")),
		errs: errs,
	}
}

// Parse parses a repl command line into a command object. This provides
// the normalized command name plus any parsed parameters (e.g. variable names
// in let statements).
//
// An error is returned if the statement isn't well formed.
func Parse(line string) (Cmder, error) {
	line = strings.TrimSpace(line)
	parsed, usage, err := parseCommandSyntax(line)
	if err != nil {
		return nil, formatInvalidCmdError(usage, []error{err})
	}

	var errs []error
	var cmd Cmder

	switch parsed.kind {
	case cmdEmpty:
		cmd = &simpleCmd{cmd: "null"}
	case cmdHelp:
		return nil, errors.New(strings.Join([]string{
			compileUsage,
			parseUsage,
			declareUsage,
			deleteUsage,
			letUsage,
			statusUsage,
			configUsage,
			optionUsage,
			loadDescriptorsUsage,
			helpUsage,
			exitUsage,
		}, "\n\n"))
	case cmdSimple:
		args := make([]string, 0, len(parsed.args))
		for _, a := range parsed.args {
			if strings.HasPrefix(a, "-") {
				a = "--" + strings.ToLower(strings.TrimLeft(a, "-"))
			} else {
				a = strings.Trim(a, "\"'")
			}
			args = append(args, a)
		}
		cmd = &simpleCmd{cmd: parsed.cmd, args: args}
	case cmdCompile:
		cmd = &compileCmd{expr: parsed.expr}
	case cmdParse:
		cmd = &parseCmd{expr: parsed.expr}
	case cmdEval:
		ec := &evalCmd{expr: parsed.expr}
		for _, f := range parsed.flags {
			ft := strings.TrimPrefix(strings.TrimPrefix(f, "--"), "-")
			switch ft {
			case "parse-only":
				ec.parseOnly = true
			default:
				errs = append(errs, fmt.Errorf("unknown or unsupported flag: %q", ft))
			}
		}
		cmd = ec
	case cmdLetVar:
		lc := &letVarCmd{identifier: parsed.id, src: parsed.expr}
		if parsed.typeSpec != nil {
			ty, err := convertType(parsed.typeSpec)
			if err != nil {
				errs = append(errs, err)
			}
			lc.typeHint = ty
		}
		cmd = lc
	case cmdLetFn:
		lc, fnErrs := buildLetFnCmd(parsed.id, parsed.params, parsed.typeSpec, parsed.expr)
		errs = append(errs, fnErrs...)
		cmd = lc
	case cmdDeclareVar:
		lc := &letVarCmd{identifier: parsed.id}
		if parsed.typeSpec == nil {
			errs = append(errs, errDeclareTypeRequired)
		} else if ty, err := convertType(parsed.typeSpec); err != nil {
			errs = append(errs, err)
		} else {
			lc.typeHint = ty
		}
		cmd = lc
	case cmdDeclareFn:
		if parsed.typeSpec == nil {
			errs = append(errs, errDeclareTypeRequired)
			break
		}
		lc, fnErrs := buildLetFnCmd(parsed.id, parsed.params, parsed.typeSpec, "")
		errs = append(errs, fnErrs...)
		cmd = lc
	case cmdDelete:
		cmd = &delCmd{identifier: parsed.id}
	default:
		errs = append(errs, fmt.Errorf("unexpected command kind %v", parsed.kind))
	}

	if len(errs) > 0 {
		return nil, formatInvalidCmdError(usage, errs)
	}
	return cmd, nil
}

func buildLetFnCmd(id string, params []parsedParam, rType *typeSpec, expr string) (*letFnCmd, []error) {
	var errs []error
	cmd := &letFnCmd{
		identifier: id,
		src:        expr,
	}
	rt, err := convertType(rType)
	if err != nil {
		errs = append(errs, err)
	}
	cmd.resultType = rt
	for _, p := range params {
		ty, err := convertType(p.typeSpec)
		if err != nil {
			errs = append(errs, err)
		}
		cmd.params = append(cmd.params, letFunctionParam{
			identifier: p.id,
			typeHint:   ty,
		})
	}
	return cmd, errs
}
