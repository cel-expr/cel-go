// Copyright 2024 Google LLC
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

package policy

import (
	"fmt"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/ext"
	"github.com/google/go-cmp/cmp"
	"go.yaml.in/yaml/v3"
)

func TestParse(t *testing.T) {
	for _, tst := range policyTests {
		srcFile := readPolicy(t, fmt.Sprintf("testdata/%s/policy.yaml", tst.name))
		parser, err := NewParser(tst.parseOpts...)
		if err != nil {
			t.Fatalf("NewParser() failed: %v", err)
		}
		p, iss := parser.Parse(srcFile)
		if iss.Err() != nil {
			t.Fatalf("parser.Parse() failed: %v", iss.Err())
		}
		if p.Name().Value != tst.name {
			t.Errorf("policy name is %v, wanted %q", p.name, tst.name)
		}
	}
}

func TestParseError(t *testing.T) {
	tests := []struct {
		txt string
		err string
	}{
		{
			txt: `
name:
  illegal: yaml-type`,
			err: `ERROR: <input>:3:3: got yaml node type tag:yaml.org,2002:map, wanted type(s) [tag:yaml.org,2002:str !txt]
 |   illegal: yaml-type
 | ..^`,
		},
		{
			txt: `
rule:
  custom: yaml-type`,
			err: `ERROR: <input>:3:3: unsupported rule tag: custom
 |   custom: yaml-type
 | ..^`,
		},
		{
			txt: `
inputs:
  - name: a
  - name: b`,
			err: `ERROR: <input>:2:1: unsupported policy tag: inputs
 | inputs:
 | ^`,
		},
		{
			txt: `
rule:
  variables:
    - name: "true"
      alt_name: "bool_true"`,
			err: `ERROR: <input>:5:7: unsupported variable tag: alt_name
 |       alt_name: "bool_true"
 | ......^`,
		},
		{
			txt: `
rule:
  match:
    - name: "true"
      alt_name: "bool_true"`,
			err: `ERROR: <input>:4:7: unsupported match tag: name
 |     - name: "true"
 | ......^
ERROR: <input>:4:7: match does not specify a rule or output
 |     - name: "true"
 | ......^
ERROR: <input>:5:7: unsupported match tag: alt_name
 |       alt_name: "bool_true"
 | ......^`,
		},
		{
			txt: `
- rule:
    id: a`,
			err: `ERROR: <input>:2:1: got yaml node type tag:yaml.org,2002:seq, wanted type(s) [tag:yaml.org,2002:map]
 | - rule:
 | ^`,
		},
		{
			txt: `
rule:
  match:
    - condition: "true"
      output: "world"
      rule:
        match:
          - output: "hello"`,
			err: `ERROR: <input>:6:7: only the rule or the output may be set
 |       rule:
 | ......^`,
		},
		{
			txt: `
rule:
  match:
    - condition: "true"
      rule:
        match:
          - output: "hello"
      output: "world"`,
			err: `ERROR: <input>:8:7: only the rule or the output may be set
 |       output: "world"
 | ......^`,
		},
		{
			txt: `
rule:
  match:
    - condition: "true"
      explanation: "hi"
      rule:
        match:
          - output: "hello"`,
			err: `ERROR: <input>:6:7: explanation can only be set on output match cases, not nested rules
 |       rule:
 | ......^`,
		},
		{
			txt: `
rule:
  match:
    - condition: "true"
      output: "'foo'"
  aggregate:
    - condition: "true"
      output: "'bar'"`,
			err: `ERROR: <input>:6:3: Only one of 'match' or 'aggregate' may be set in a rule
 |   aggregate:
 | ..^`,
		},
		{
			txt: `
rule:
  match:
    - condition: "true"
      rule:
        match:
          - output: "hello"
      explanation: "hi"`,
			err: `ERROR: <input>:8:7: explanation can only be set on output match cases, not nested rules
 |       explanation: "hi"
 | ......^`,
		},
		{
			txt: `
imports:
  - first`,
			err: `ERROR: <input>:3:5: got yaml node type tag:yaml.org,2002:str, wanted type(s) [tag:yaml.org,2002:map]
 |   - first
 | ....^`,
		},
		{
			txt: `
imports:
  first: name`,
			err: `ERROR: <input>:3:3: got yaml node type tag:yaml.org,2002:map, wanted type(s) [tag:yaml.org,2002:seq]
 |   first: name
 | ..^`,
		},
		{
			txt: `
rule:
  - variables: name`,
			err: `ERROR: <input>:3:3: got yaml node type tag:yaml.org,2002:seq, wanted type(s) [tag:yaml.org,2002:map]
 |   - variables: name
 | ..^`,
		},
		{
			txt: `
rule:
  variables: name`,
			err: `ERROR: <input>:3:14: got yaml node type tag:yaml.org,2002:str, wanted type(s) [tag:yaml.org,2002:seq]
 |   variables: name
 | .............^`,
		},
		{
			txt: `
rule:
  variables: 
    - name`,
			err: `ERROR: <input>:4:7: got yaml node type tag:yaml.org,2002:str, wanted type(s) [tag:yaml.org,2002:map]
 |     - name
 | ......^`,
		},
		{
			txt: `
rule:
  match: 
    name: value`,
			err: `ERROR: <input>:4:5: got yaml node type tag:yaml.org,2002:map, wanted type(s) [tag:yaml.org,2002:seq]
 |     name: value
 | ....^`,
		},
		{
			txt: `
rule:
  match: 
    - name`,
			err: `ERROR: <input>:4:7: got yaml node type tag:yaml.org,2002:str, wanted type(s) [tag:yaml.org,2002:map]
 |     - name
 | ......^`,
		},
		{
			txt: `
name: test
rule:
  match:
    - output: 'true'
  aggregate:
    - output: 'true'`,
			err: `ERROR: <input>:6:3: Only one of 'match' or 'aggregate' may be set in a rule
 |   aggregate:
 | ..^`,
		},
		{
			txt: `
name: test
rule:
  aggregate:
    - output: 'true'
  match:
    - output: 'true'`,
			err: `ERROR: <input>:6:3: Only one of 'match' or 'aggregate' may be set in a rule
 |   match:
 | ..^`,
		},
	}

	for _, tst := range tests {
		parser, err := NewParser()
		if err != nil {
			t.Fatalf("NewParser() failed: %v", err)
		}
		_, iss := parser.Parse(StringSource(tst.txt, "<input>"))
		if iss.Err() == nil {
			t.Fatalf("parser.Parse(%q) did not error, wanted %s", tst.txt, tst.err)
		}

		if iss.Err().Error() != tst.err {
			t.Errorf("parser.Parse(%q) got error %v, wanted error %s", tst.txt, iss.Err(), tst.err)
		}
	}
}

func TestGetExplanationOutputPolicy(t *testing.T) {
	tst := `
rule:
  match:
    - condition: "false"
      rule:
        match:
          - condition: "1 > 2"
            output: "false"
            explanation: "'bad_inner'"
          - output: "true"
            explanation: "'good_inner'"
    - output: "true"
      explanation: "'good_outer'"
    `

	parser, err := NewParser()
	if err != nil {
		t.Fatalf("NewParser() failed: %v", err)
	}
	policy, iss := parser.Parse(StringSource(tst, "<input>"))
	if iss != nil {
		t.Fatalf("Parse() failed: %v", err)
	}

	explanationPolicy := policy.GetExplanationOutputPolicy()

	want := "'bad_inner'"
	got := explanationPolicy.Rule().Matches()[0].rule.Matches()[0].output.Value
	if got != want {
		t.Errorf("First inner output = %v, wanted %v", got, want)
	}

	want = "1 > 2"
	got = explanationPolicy.Rule().Matches()[0].rule.Matches()[0].condition.Value
	if got != want {
		t.Errorf("First inner condition = %v, wanted %v", got, want)
	}

	want = "'good_inner'"
	got = explanationPolicy.Rule().Matches()[0].rule.Matches()[1].output.Value
	if got != want {
		t.Errorf("Second inner output = %v, wanted %v", got, want)
	}

	want = "'good_outer'"
	got = explanationPolicy.Rule().Matches()[1].output.Value
	if got != want {
		t.Errorf("Second outer output = %v, wanted %v", got, want)
	}
}

func TestCustomTagVisitor(t *testing.T) {
	tst := `name: "test"
description: |-2
   A test description.
version: 1
version: 2
last-modified: 2026-02-09
rule:
  match:
    - condition: "true"
      output: "true"
`

	handler := &testTagHandler{}
	parser, err := NewParser(CustomTagVisitor(handler))
	if err != nil {
		t.Fatalf("NewParser() failed: %v", err)
	}
	policy, iss := parser.Parse(StringSource(tst, "<input>"))
	if iss != nil {
		t.Fatalf("Parse() failed: %v", iss.Err())
	}

	if dx := cmp.Diff(" A test description.", handler.description); dx != "" {
		t.Errorf("handler.description (+got, -want): %s", dx)
	}
	if dx := cmp.Diff(" A test description.", policy.Description().Value); dx != "" {
		t.Errorf("policy.Description() (+got, -want): %s", dx)
	}

	if len(policy.MetadataKeys()) != 3 {
		t.Errorf("policy.MetadataKeys() got %v, wanted 2 keys", policy.MetadataKeys())
	}
	prevVer, found := policy.Metadata("prev.version")
	if !found {
		t.Fatalf("prev.version not found in policy.Metadata")
	}
	if prevVer != "1" {
		t.Errorf("prev.version got %s, wanted 1", prevVer)
	}
}

func TestParseBlockScalarBlankLines(t *testing.T) {
	// The condition value is reconstructed verbatim from the source lines (including indentation)
	// so that offsets within the expression map 1:1 onto the policy file.
	tests := []struct {
		name   string
		policy string
		want   string
	}{
		{
			name: "blank line between clauses",
			policy: `name: blank_lines
rule:
  match:
    - condition: |
        request.auth.verified

        && request.auth.claims.admin
      output: "true"
`,
			want: "        request.auth.verified\n\n        && request.auth.claims.admin",
		},
		{
			name: "whitespace-only line shorter than the indent",
			policy: "name: blank_lines\nrule:\n  match:\n    - condition: |\n" +
				"        request.auth.verified\n" +
				"   \n" +
				"        && request.auth.claims.admin\n" +
				"      output: \"true\"\n",
			want: "        request.auth.verified\n   \n        && request.auth.claims.admin",
		},
		{
			name: "leading blank line",
			policy: `name: blank_lines
rule:
  match:
    - condition: |

        request.auth.verified
      output: "true"
`,
			want: "\n        request.auth.verified",
		},
		{
			name: "trailing blank lines before the next key are dropped",
			policy: `name: blank_lines
rule:
  match:
    - condition: |
        request.auth.verified


      output: "true"
`,
			want: "        request.auth.verified",
		},
		{
			name: "indented tab-only line is preserved as content",
			policy: "name: blank_lines\nrule:\n  match:\n    - condition: |\n" +
				"        request.auth.verified\n" +
				"        \t\n" +
				"      output: \"true\"\n",
			want: "        request.auth.verified\n        \t",
		},
		{
			name: "folded style",
			policy: `name: blank_lines
rule:
  match:
    - condition: >
        request.auth.verified

        || request.auth.claims.admin
      output: "true"
`,
			want: "        request.auth.verified\n\n        || request.auth.claims.admin",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			policy := parsePolicySource(t, "blank_lines.yaml", tc.policy)
			if got := policy.Rule().Matches()[0].Condition().Value; got != tc.want {
				t.Errorf("Condition() got %q, wanted %q", got, tc.want)
			}
		})
	}
}

func TestCompileBlockScalarBlankLines(t *testing.T) {
	envOpts := []cel.EnvOption{
		cel.Variable("verified", cel.BoolType),
		cel.Variable("admin", cel.BoolType),
	}

	t.Run("clauses after a blank line are enforced", func(t *testing.T) {
		env, ast, iss := parseAndCompilePolicy(t, "blank_lines.yaml", `name: blank_lines
rule:
  match:
    - condition: |
        verified

        && admin
      output: "'allow'"
    - output: "'deny'"
`, envOpts, nil)
		if iss.Err() != nil {
			t.Fatalf("Compile() failed: %v", iss.Err())
		}
		prg, err := env.Program(ast)
		if err != nil {
			t.Fatalf("env.Program() failed: %v", err)
		}
		out, _, err := prg.Eval(map[string]any{"verified": true, "admin": false})
		if err != nil {
			t.Fatalf("prg.Eval() failed: %v", err)
		}
		if out.Equal(types.String("deny")) != types.True {
			t.Errorf("prg.Eval(verified=true, admin=false) got %v, wanted 'deny'", out)
		}
	})

	t.Run("errors after a blank line report the source location", func(t *testing.T) {
		_, _, iss := parseAndCompilePolicy(t, "blank_lines.yaml", `name: blank_lines
rule:
  match:
    - condition: |
        verified

        && undeclared
      output: "'allow'"
`, envOpts, nil)
		want := `ERROR: blank_lines.yaml:7:12: undeclared reference to 'undeclared'
 |         && undeclared
 | ...........^`
		if iss.Err() == nil || iss.Err().Error() != want {
			t.Errorf("Compile() got error %v, wanted:\n%s", iss.Err(), want)
		}
	})

	t.Run("errors after a leading blank line report the source location", func(t *testing.T) {
		_, _, iss := parseAndCompilePolicy(t, "blank_lines.yaml", `name: blank_lines
rule:
  match:
    - condition: |

        undeclared
      output: "'allow'"
`, envOpts, nil)
		want := `ERROR: blank_lines.yaml:6:9: undeclared reference to 'undeclared'
 |         undeclared
 | ........^`
		if iss.Err() == nil || iss.Err().Error() != want {
			t.Errorf("Compile() got error %v, wanted:\n%s", iss.Err(), want)
		}
	})

	t.Run("errors after a space-only line report the source location", func(t *testing.T) {
		_, _, iss := parseAndCompilePolicy(t, "blank_lines.yaml", "name: blank_lines\n"+
			"rule:\n"+
			"  match:\n"+
			"    - condition: |\n"+
			"        verified\n"+
			"   \n"+
			"        && undeclared\n"+
			"      output: \"'allow'\"\n", envOpts, nil)
		want := `ERROR: blank_lines.yaml:7:12: undeclared reference to 'undeclared'
 |         && undeclared
 | ...........^`
		if iss.Err() == nil || iss.Err().Error() != want {
			t.Errorf("Compile() got error %v, wanted:\n%s", iss.Err(), want)
		}
	})
}

type syntheticBlockScalarVisitor struct {
	defaultTagVisitor
	col int
	got ValueString
}

func (v *syntheticBlockScalarVisitor) PolicyTag(ctx ParserContext, id int64, tagName string, node *yaml.Node, p *Policy) {
	if tagName != "synthetic" {
		return
	}
	v.got = ctx.NewString(&yaml.Node{
		Kind:   yaml.ScalarNode,
		Style:  yaml.LiteralStyle,
		Tag:    "!!str",
		Line:   2,
		Column: v.col,
	})
}

func TestNewStringBlockScalarNonPositiveColumn(t *testing.T) {
	src := "name: synthetic\nsynthetic: ok\n"
	for _, col := range []int{0, -1} {
		v := &syntheticBlockScalarVisitor{col: col}
		parser, err := NewParser(CustomTagVisitor(v))
		if err != nil {
			t.Fatalf("NewParser() failed: %v", err)
		}
		p, iss := parser.Parse(StringSource(src, "synthetic.yaml"))
		if iss.Err() != nil {
			t.Fatalf("Parse(col=%d) failed: %v", col, iss.Err())
		}
		if v.got.Value != "synthetic: ok" {
			t.Errorf("NewString(col=%d) got %q, wanted %q", col, v.got.Value, "synthetic: ok")
		}
		wantOffset := int32(len("name: synthetic\n"))
		if got := p.SourceInfo().OffsetRanges()[v.got.ID].Start; got != wantOffset {
			t.Errorf("NewString(col=%d) offsetStart = %d, wanted %d", col, got, wantOffset)
		}
	}
}

func TestSimpleVariables(t *testing.T) {
	tst := `name: "test"
rule:
  variables:
    - first: "1.5"
    - second: "2.5"
  match:
    - output: >
        variables.first + variables.second

`

	parser, err := NewParser(SimpleVariables())
	if err != nil {
		t.Fatalf("NewParser() failed: %v", err)
	}
	policy, iss := parser.Parse(StringSource(tst, "<input>"))
	if iss != nil {
		t.Fatalf("Parse() failed: %v", iss.Err())
	}
	env, err := cel.NewEnv(ext.Bindings())
	if err != nil {
		t.Fatalf("NewEnv() failed: %v", err)
	}
	ast, iss := Compile(env, policy)
	if iss != nil {
		t.Fatalf("Compile() failed: %v", iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatalf("Program() failed: %v", err)
	}
	out, _, err := prg.Eval(cel.NoVars())
	if err != nil {
		t.Fatalf("prg.Eval() failed: %v", err)
	}
	if out != types.Double(4.0) {
		t.Errorf("got %v, wanted 4.0", out)
	}
}

type testTagHandler struct {
	defaultTagVisitor

	description string
}

func (t *testTagHandler) PolicyTag(ctx ParserContext, id int64, tagName string, node *yaml.Node, p *Policy) {
	if tagName == "description" {
		t.description = node.Value
		return
	}
	// Store the last value for a repeated tag
	if meta, found := p.Metadata(tagName); found {
		p.SetMetadata("prev."+tagName, meta)
		p.SetMetadata(tagName, node.Value)
	} else {
		p.SetMetadata(tagName, node.Value)
	}
}

func TestPolicyAndRuleSemanticMethods(t *testing.T) {
	p := NewPolicy(nil, nil)
	if p.Semantic() != firstMatch {
		t.Errorf("got %v, wanted firstMatch", p.Semantic())
	}
	p.SetSemantic(aggregate)
	if p.Semantic() != aggregate {
		t.Errorf("got %v, wanted aggregate", p.Semantic())
	}
	// Attempt to set conflicting semantic
	p.SetSemantic(firstMatch)
	if p.Semantic() != aggregate {
		t.Errorf("got %v, wanted aggregate after conflicting SetSemantic", p.Semantic())
	}

	r := NewRule(123)
	if r.SourceID() != 123 {
		t.Errorf("got %v, wanted 123", r.SourceID())
	}
	if r.Semantic() != firstMatch {
		t.Errorf("got %v, wanted firstMatch", r.Semantic())
	}
	r.SetSemantic(aggregate)
	if r.Semantic() != aggregate {
		t.Errorf("got %v, wanted aggregate", r.Semantic())
	}
	// Attempt to set conflicting semantic
	r.SetSemantic(firstMatch)
	if r.Semantic() != aggregate {
		t.Errorf("got %v, wanted aggregate after conflicting SetSemantic", r.Semantic())
	}
}
