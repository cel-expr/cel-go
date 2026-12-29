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

package repl

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"cel.dev/cel-go/common"
	celparser "cel.dev/cel-go/parser"
)

const maxTypeNestingDepth = 64

var errTypeNestingDepth = errors.New("type nesting depth exceeded")

type typeSpec struct {
	name    string
	params  []*typeSpec
	isParam bool
}

type parsedParam struct {
	id       string
	typeSpec *typeSpec
}

type parsedCmdKind int

const (
	cmdEmpty parsedCmdKind = iota
	cmdHelp
	cmdSimple
	cmdCompile
	cmdParse
	cmdEval
	cmdLetVar
	cmdLetFn
	cmdDeclareVar
	cmdDeclareFn
	cmdDelete
)

type parsedCmd struct {
	kind     parsedCmdKind
	cmd      string
	args     []string
	flags    []string
	id       string
	params   []parsedParam
	typeSpec *typeSpec
	expr     string
}

var replExprParser = mustNewREPLExprParser()

func mustNewREPLExprParser() *celparser.Parser {
	p, err := celparser.NewParser(celparser.EnableOptionalSyntax(true))
	if err != nil {
		panic(err)
	}
	return p
}

// parseCommandSyntax parses a REPL command line according to the REPL command
// grammar without performing semantic validation (such as type parameter counts
// or supported eval flags). It also returns the usage string for the command
// being parsed, if applicable, for formatting syntax errors.
func parseCommandSyntax(input string) (*parsedCmd, string, error) {
	p := &commandParser{src: input, l: &commandLexer{src: input}}
	cmd, err := p.parseCommand()
	return cmd, p.usage, err
}

// parseTypeSyntax parses a REPL type expression according to the type grammar.
func parseTypeSyntax(input string) (*typeSpec, error) {
	p := &commandParser{src: input, l: &commandLexer{src: input}}
	ty, err := p.parseType(0)
	if err != nil {
		return nil, err
	}
	if err := p.expectEOF(); err != nil {
		return nil, err
	}
	return ty, nil
}

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokNull
	tokCommand
	tokHelp
	tokFlag
	tokArrow
	tokEqual
	tokParamSpec
	tokString
	tokDot
	tokColon
	tokComma
	tokLParen
	tokRParen
	tokLAngle
	tokRAngle
)

var singleCharTokens = map[byte]tokenKind{
	'.': tokDot,
	':': tokColon,
	',': tokComma,
	'(': tokLParen,
	')': tokRParen,
	'<': tokLAngle,
	'>': tokRAngle,
	'=': tokEqual,
}

type commandToken struct {
	kind  tokenKind
	text  string
	start int
}

type commandLexer struct {
	src string
	pos int
}

func (l *commandLexer) skipWhitespaceAndComments() {
	for l.pos < len(l.src) {
		switch l.src[l.pos] {
		case ' ', '\t', '\r', '\n', '\f':
			l.pos++
		case '/':
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '/' {
				l.pos += 2
				for l.pos < len(l.src) && l.src[l.pos] != '\n' {
					l.pos++
				}
				continue
			}
			return
		default:
			return
		}
	}
}

// hasFlagAhead reports whether the lexer is positioned at a FLAG token:
// '-' ('-' IDENTIFIER)+.
func (l *commandLexer) hasFlagAhead() bool {
	return l.pos+2 < len(l.src) &&
		l.src[l.pos] == '-' &&
		l.src[l.pos+1] == '-' &&
		isIdentStart(l.src[l.pos+2])
}

func (l *commandLexer) next() (commandToken, error) {
	l.skipWhitespaceAndComments()
	if l.pos >= len(l.src) {
		return commandToken{kind: tokEOF, start: l.pos}, nil
	}
	start := l.pos
	ch := l.src[l.pos]

	if kind, ok := singleCharTokens[ch]; ok {
		l.pos++
		return commandToken{kind: kind, text: l.src[start:l.pos], start: start}, nil
	}

	switch ch {
	case '%':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '?' {
			l.pos += 2
			return commandToken{kind: tokHelp, text: "%?", start: start}, nil
		}
		if l.pos+1 < len(l.src) && isIdentStart(l.src[l.pos+1]) {
			l.pos += 2
			for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
				l.pos++
			}
			text := l.src[start:l.pos]
			if text == "%help" {
				return commandToken{kind: tokHelp, text: text, start: start}, nil
			}
			return commandToken{kind: tokCommand, text: text, start: start}, nil
		}
		return commandToken{}, l.lexError(start, "expected command name after '%%'")
	case '-':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '>' {
			l.pos += 2
			return commandToken{kind: tokArrow, text: "->", start: start}, nil
		}
		if l.hasFlagAhead() {
			return l.scanFlag(start), nil
		}
		return commandToken{}, l.lexError(start, "unexpected token '-'")
	case '~':
		if l.pos+1 < len(l.src) && isASCIILetter(l.src[l.pos+1]) {
			l.pos += 2
			return commandToken{kind: tokParamSpec, text: l.src[start:l.pos], start: start}, nil
		}
		return commandToken{}, l.lexError(start, "expected letter after '~'")
	case '"', '\'':
		return l.scanString(start, false)
	}

	if (ch == 'r' || ch == 'R') && l.pos+1 < len(l.src) && (l.src[l.pos+1] == '"' || l.src[l.pos+1] == '\'') {
		l.pos++
		return l.scanString(start, true)
	}

	if isIdentStart(ch) {
		l.pos++
		for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
			l.pos++
		}
		text := l.src[start:l.pos]
		switch text {
		case "null":
			return commandToken{kind: tokNull, text: text, start: start}, nil
		case "in", "true", "false":
			return commandToken{}, l.lexError(start, "unexpected keyword %q", text)
		default:
			return commandToken{kind: tokIdent, text: text, start: start}, nil
		}
	}

	r, _ := utf8.DecodeRuneInString(l.src[l.pos:])
	return commandToken{}, l.lexError(start, "unexpected character %q", r)
}

func (l *commandLexer) scanFlag(start int) commandToken {
	l.pos++ // skip first '-'
	for l.pos < len(l.src) && l.src[l.pos] == '-' && l.pos+1 < len(l.src) && isIdentStart(l.src[l.pos+1]) {
		l.pos += 2
		for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
			l.pos++
		}
	}
	return commandToken{kind: tokFlag, text: l.src[start:l.pos], start: start}
}

func (l *commandLexer) scanString(start int, raw bool) (commandToken, error) {
	quote := l.src[l.pos]
	triple := l.pos+2 < len(l.src) && l.src[l.pos+1] == quote && l.src[l.pos+2] == quote
	if triple {
		l.pos += 3
	} else {
		l.pos++
	}

	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if triple {
			if ch == quote && l.pos+2 < len(l.src) && l.src[l.pos+1] == quote && l.src[l.pos+2] == quote {
				l.pos += 3
				return commandToken{kind: tokString, text: l.src[start:l.pos], start: start}, nil
			}
		} else {
			if ch == quote {
				l.pos++
				return commandToken{kind: tokString, text: l.src[start:l.pos], start: start}, nil
			}
			if ch == '\n' || ch == '\r' {
				return commandToken{}, l.lexError(start, "unterminated string literal")
			}
		}
		if !raw && ch == '\\' {
			l.pos++
			if err := l.scanEscape(); err != nil {
				return commandToken{}, err
			}
			continue
		}
		l.pos++
	}
	return commandToken{}, l.lexError(start, "unterminated string literal")
}

func (l *commandLexer) scanEscape() error {
	start := l.pos - 1
	if l.pos >= len(l.src) {
		return l.lexError(start, "unterminated escape sequence")
	}
	switch l.src[l.pos] {
	case 'a', 'b', 'f', 'n', 'r', 't', 'v', '"', '\'', '\\', '?', '`':
		l.pos++
		return nil
	case 'x', 'X':
		l.pos++
		return l.expectHexDigits(start, 2)
	case 'u':
		l.pos++
		return l.expectHexDigits(start, 4)
	case 'U':
		l.pos++
		return l.expectHexDigits(start, 8)
	case '0', '1', '2', '3':
		if l.pos+2 < len(l.src) && isOctDigit(l.src[l.pos+1]) && isOctDigit(l.src[l.pos+2]) {
			l.pos += 3
			return nil
		}
		return l.lexError(start, "invalid octal escape sequence")
	default:
		r, _ := utf8.DecodeRuneInString(l.src[l.pos:])
		return l.lexError(start, "invalid escape sequence '\\%c'", r)
	}
}

func (l *commandLexer) expectHexDigits(start, n int) error {
	for i := 0; i < n; i++ {
		if l.pos >= len(l.src) || !isHexDigit(l.src[l.pos]) {
			return l.lexError(start, "invalid hex escape sequence")
		}
		l.pos++
	}
	return nil
}

func (l *commandLexer) lexError(offset int, format string, args ...any) error {
	line, col := lineCol(l.src, offset)
	return fmt.Errorf("(%d:%d) %s", line, col, fmt.Sprintf(format, args...))
}

func lineCol(src string, offset int) (int, int) {
	if offset > len(src) {
		offset = len(src)
	}
	line, col := 1, 0
	for _, r := range src[:offset] {
		if r == '\n' {
			line++
			col = 0
		} else {
			col++
		}
	}
	return line, col
}

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }
func isDigit(b byte) bool       { return b >= '0' && b <= '9' }
func isOctDigit(b byte) bool    { return b >= '0' && b <= '7' }
func isHexDigit(b byte) bool {
	return isDigit(b) || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
func isIdentStart(b byte) bool { return isASCIILetter(b) || b == '_' }
func isIdentPart(b byte) bool  { return isIdentStart(b) || isDigit(b) }

type commandParser struct {
	src     string
	l       *commandLexer
	peeked  *commandToken
	peekErr error
	usage   string
}

func (p *commandParser) peek() (commandToken, error) {
	if p.peeked != nil || p.peekErr != nil {
		if p.peekErr != nil {
			return commandToken{}, p.peekErr
		}
		return *p.peeked, nil
	}
	tok, err := p.l.next()
	if err != nil {
		p.peekErr = err
		return commandToken{}, err
	}
	p.peeked = &tok
	return tok, nil
}

func (p *commandParser) nextToken() (commandToken, error) {
	if p.peeked != nil || p.peekErr != nil {
		if p.peekErr != nil {
			err := p.peekErr
			p.peekErr = nil
			return commandToken{}, err
		}
		tok := *p.peeked
		p.peeked = nil
		return tok, nil
	}
	return p.l.next()
}

func (p *commandParser) expect(kind tokenKind, want string) (commandToken, error) {
	tok, err := p.nextToken()
	if err != nil {
		return commandToken{}, err
	}
	if tok.kind != kind {
		return commandToken{}, p.errorf(tok.start, "expected %s, got %q", want, tok.text)
	}
	return tok, nil
}

func (p *commandParser) expectEOF() error {
	tok, err := p.nextToken()
	if err != nil {
		return err
	}
	if tok.kind != tokEOF {
		return p.errorf(tok.start, "unexpected token %q", tok.text)
	}
	return nil
}

func (p *commandParser) errorf(offset int, format string, args ...any) error {
	line, col := lineCol(p.src, offset)
	return fmt.Errorf("(%d:%d) %s", line, col, fmt.Sprintf(format, args...))
}

func (p *commandParser) parseExpr() (string, error) {
	var start int
	if p.peeked != nil {
		start = p.peeked.start
		p.peeked = nil
		p.peekErr = nil
	} else {
		p.l.skipWhitespaceAndComments()
		start = p.l.pos
	}
	expr := strings.TrimSpace(p.src[start:])
	if expr == "" {
		return "", p.errorf(start, "missing expression")
	}
	_, errs := replExprParser.Parse(common.NewStringSource(expr, "<input>"))
	if len(errs.GetErrors()) > 0 {
		return "", errors.New(errs.ToDisplayString())
	}
	return expr, nil
}

func (p *commandParser) parseCommand() (*parsedCmd, error) {
	p.l.skipWhitespaceAndComments()
	if p.l.pos >= len(p.src) {
		return &parsedCmd{kind: cmdEmpty}, nil
	}
	if p.src[p.l.pos] != '%' {
		expr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		return &parsedCmd{kind: cmdEval, expr: expr}, nil
	}

	tok, err := p.nextToken()
	if err != nil {
		return nil, err
	}
	if tok.kind == tokHelp {
		if err := p.expectEOF(); err != nil {
			return nil, err
		}
		return &parsedCmd{kind: cmdHelp}, nil
	}

	switch tok.text {
	case "%let":
		p.usage = letUsage
		return p.parseLet()
	case "%declare":
		p.usage = declareUsage
		return p.parseDeclare()
	case "%delete":
		p.usage = deleteUsage
		return p.parseDelete()
	case "%compile":
		expr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		return &parsedCmd{kind: cmdCompile, expr: expr}, nil
	case "%parse":
		expr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		return &parsedCmd{kind: cmdParse, expr: expr}, nil
	case "%eval":
		return p.parseEval()
	default:
		return p.parseSimple(tok.text[1:])
	}
}

// parseDecl parses either a varDecl (`qualId (':' type)?`) or a fnDecl
// (`qualId '(' params? ')' ':' type`).
func (p *commandParser) parseDecl() (id string, params []parsedParam, ty *typeSpec, isFn bool, err error) {
	id, err = p.parseQualifiedID(false)
	if err != nil {
		return "", nil, nil, false, err
	}
	tok, err := p.peek()
	if err != nil {
		return "", nil, nil, false, err
	}
	if tok.kind == tokLParen {
		params, ty, err = p.parseFnSignature()
		return id, params, ty, true, err
	}
	if tok.kind == tokColon {
		_, _ = p.nextToken()
		ty, err = p.parseType(0)
	}
	return id, nil, ty, false, err
}

func (p *commandParser) parseLet() (*parsedCmd, error) {
	id, params, ty, isFn, err := p.parseDecl()
	if err != nil {
		return nil, err
	}
	if isFn {
		if _, err := p.expect(tokArrow, "'->' in function let"); err != nil {
			return nil, err
		}
	} else {
		if _, err := p.expect(tokEqual, "'=' in let"); err != nil {
			return nil, err
		}
	}
	expr, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	kind := cmdLetVar
	if isFn {
		kind = cmdLetFn
	}
	return &parsedCmd{kind: kind, id: id, params: params, typeSpec: ty, expr: expr}, nil
}

func (p *commandParser) parseDeclare() (*parsedCmd, error) {
	id, params, ty, isFn, err := p.parseDecl()
	if err != nil {
		return nil, err
	}
	if err := p.expectEOF(); err != nil {
		return nil, err
	}
	kind := cmdDeclareVar
	if isFn {
		kind = cmdDeclareFn
	}
	return &parsedCmd{kind: kind, id: id, params: params, typeSpec: ty}, nil
}

func (p *commandParser) parseDelete() (*parsedCmd, error) {
	id, _, _, _, err := p.parseDecl()
	if err != nil {
		return nil, err
	}
	if err := p.expectEOF(); err != nil {
		return nil, err
	}
	return &parsedCmd{kind: cmdDelete, id: id}, nil
}

func (p *commandParser) parseSimple(cmd string) (*parsedCmd, error) {
	var args []string
	for {
		tok, err := p.nextToken()
		if err != nil {
			return nil, err
		}
		if tok.kind == tokEOF {
			return &parsedCmd{kind: cmdSimple, cmd: cmd, args: args}, nil
		}
		if tok.kind != tokFlag && tok.kind != tokString {
			return nil, p.errorf(tok.start, "expected flag or string argument, got %q", tok.text)
		}
		args = append(args, tok.text)
	}
}

func (p *commandParser) parseEval() (*parsedCmd, error) {
	var flags []string
	p.l.skipWhitespaceAndComments()
	if p.l.hasFlagAhead() {
		for {
			p.l.skipWhitespaceAndComments()
			if p.l.hasFlagAhead() {
				t, err := p.nextToken()
				if err != nil {
					return nil, err
				}
				flags = append(flags, t.text)
				continue
			}
			if p.l.pos+1 < len(p.l.src) && p.l.src[p.l.pos] == '-' && p.l.src[p.l.pos+1] == '-' {
				p.l.pos += 2
				break
			}
			return nil, p.errorf(p.l.pos, "expected '--' after eval flags")
		}
	}
	expr, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return &parsedCmd{kind: cmdEval, flags: flags, expr: expr}, nil
}

func (p *commandParser) parseFnSignature() ([]parsedParam, *typeSpec, error) {
	if _, err := p.expect(tokLParen, "'('"); err != nil {
		return nil, nil, err
	}
	var params []parsedParam
	tok, err := p.peek()
	if err != nil {
		return nil, nil, err
	}
	if tok.kind != tokRParen {
		for {
			id, err := p.expect(tokIdent, "parameter identifier")
			if err != nil {
				return nil, nil, err
			}
			if _, err := p.expect(tokColon, "':' after parameter "+id.text); err != nil {
				return nil, nil, err
			}
			ty, err := p.parseType(0)
			if err != nil {
				return nil, nil, err
			}
			params = append(params, parsedParam{id: id.text, typeSpec: ty})
			sep, err := p.peek()
			if err != nil {
				return nil, nil, err
			}
			if sep.kind != tokComma {
				break
			}
			_, _ = p.nextToken()
		}
	}
	if _, err := p.expect(tokRParen, "')'"); err != nil {
		return nil, nil, err
	}
	if _, err := p.expect(tokColon, "':' before return type"); err != nil {
		return nil, nil, err
	}
	rType, err := p.parseType(0)
	if err != nil {
		return nil, nil, err
	}
	return params, rType, nil
}

func (p *commandParser) parseQualifiedID(allowNull bool) (string, error) {
	var sb strings.Builder
	tok, err := p.peek()
	if err != nil {
		return "", err
	}
	if tok.kind == tokDot {
		_, _ = p.nextToken()
		sb.WriteByte('.')
	}
	rid, err := p.nextToken()
	if err != nil {
		return "", err
	}
	if rid.kind != tokIdent && (!allowNull || rid.kind != tokNull) {
		return "", p.errorf(rid.start, "expected identifier, got %q", rid.text)
	}
	sb.WriteString(rid.text)
	for {
		next, err := p.peek()
		if err != nil {
			return "", err
		}
		if next.kind != tokDot {
			break
		}
		_, _ = p.nextToken()
		qual, err := p.expect(tokIdent, "identifier after '.'")
		if err != nil {
			return "", err
		}
		sb.WriteByte('.')
		sb.WriteString(qual.text)
	}
	return sb.String(), nil
}

func (p *commandParser) parseType(depth int) (*typeSpec, error) {
	if depth > maxTypeNestingDepth {
		line, col := lineCol(p.src, p.l.pos)
		return nil, fmt.Errorf("(%d:%d) %w", line, col, errTypeNestingDepth)
	}
	tok, err := p.peek()
	if err != nil {
		return nil, err
	}
	if tok.kind == tokParamSpec {
		_, _ = p.nextToken()
		return &typeSpec{name: tok.text[1:], isParam: true}, nil
	}
	name, err := p.parseQualifiedID(true)
	if err != nil {
		return nil, err
	}
	next, err := p.peek()
	if err != nil {
		return nil, err
	}
	var params []*typeSpec
	if next.kind == tokLAngle {
		params, err = p.parseTypeParamList(depth + 1)
		if err != nil {
			return nil, err
		}
	}
	return &typeSpec{name: name, params: params}, nil
}

func (p *commandParser) parseTypeParamList(depth int) ([]*typeSpec, error) {
	if _, err := p.expect(tokLAngle, "'<'"); err != nil {
		return nil, err
	}
	params := []*typeSpec{}
	tok, err := p.peek()
	if err != nil {
		return nil, err
	}
	if tok.kind != tokRAngle {
		for {
			ty, err := p.parseType(depth)
			if err != nil {
				return nil, err
			}
			params = append(params, ty)
			sep, err := p.peek()
			if err != nil {
				return nil, err
			}
			if sep.kind != tokComma {
				break
			}
			_, _ = p.nextToken()
		}
	}
	if _, err := p.expect(tokRAngle, "'>'"); err != nil {
		return nil, err
	}
	return params, nil
}
