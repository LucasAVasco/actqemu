package parser

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/LucasAVAsco/actqemu/internal/expression/lexer"
)

// Parse lexes and parses a GitHub Actions expression into an AST.
func Parse(input string) (Expr, error) {
	tokens, err := lexer.Lex(input)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	expr, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().Type != lexer.TokenEOF {
		return nil, fmt.Errorf("unexpected token %q at position %d", p.peek().Literal, p.peek().Pos)
	}
	return expr, nil
}

// ContainsStatusFunction reports whether the AST invokes any job status check function
// (success, failure, always, cancelled).
func ContainsStatusFunction(node Expr) bool {
	if node == nil {
		return false
	}
	switch n := node.(type) {
	case *CallExpr:
		switch strings.ToLower(n.Name) {
		case "success", "failure", "always", "cancelled":
			return true
		}
		for _, arg := range n.Args {
			if ContainsStatusFunction(arg) {
				return true
			}
		}
	case *UnaryExpr:
		return ContainsStatusFunction(n.Operand)
	case *BinaryExpr:
		return ContainsStatusFunction(n.Left) || ContainsStatusFunction(n.Right)
	case *MemberExpr:
		return ContainsStatusFunction(n.Object)
	case *IndexExpr:
		return ContainsStatusFunction(n.Object) || ContainsStatusFunction(n.Index)
	case *DereferenceExpr:
		return ContainsStatusFunction(n.Object)
	}
	return false
}

type parser struct {
	tokens []lexer.Token
	pos    int
}

func (p *parser) peek() lexer.Token {
	if p.pos >= len(p.tokens) {
		return lexer.Token{Type: lexer.TokenEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) advance() lexer.Token {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *parser) parseOr() (Expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().Type == lexer.TokenOr {
		op := p.advance().Type
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (Expr, error) {
	left, err := p.parseEquality()
	if err != nil {
		return nil, err
	}
	for p.peek().Type == lexer.TokenAnd {
		op := p.advance().Type
		right, err := p.parseEquality()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseEquality() (Expr, error) {
	left, err := p.parseRelational()
	if err != nil {
		return nil, err
	}
	for p.peek().Type == lexer.TokenEQ || p.peek().Type == lexer.TokenNEQ {
		op := p.advance().Type
		right, err := p.parseRelational()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseRelational() (Expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		tt := p.peek().Type
		if tt != lexer.TokenLT && tt != lexer.TokenLTE && tt != lexer.TokenGT && tt != lexer.TokenGTE {
			break
		}
		op := p.advance().Type
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseUnary() (Expr, error) {
	if p.peek().Type == lexer.TokenBang {
		op := p.advance().Type
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: op, Operand: operand}, nil
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() (Expr, error) {
	expr, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}

	for {
		switch p.peek().Type {
		case lexer.TokenDot:
			p.advance()
			tok := p.peek()
			switch tok.Type {
			case lexer.TokenStar:
				p.advance()
				expr = &DereferenceExpr{Object: expr}
			case lexer.TokenIdent, lexer.TokenBool, lexer.TokenNull:
				p.advance()
				expr = &MemberExpr{Object: expr, Property: tok.Literal}
			default:
				return nil, fmt.Errorf("expected property name or '*' after '.' at position %d", tok.Pos)
			}
		case lexer.TokenLBracket:
			p.advance()
			idxExpr, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if p.peek().Type != lexer.TokenRBracket {
				return nil, fmt.Errorf("expected ']' at position %d", p.peek().Pos)
			}
			p.advance()
			expr = &IndexExpr{Object: expr, Index: idxExpr}
		default:
			return expr, nil
		}
	}
}

func (p *parser) parsePrimary() (Expr, error) {
	tok := p.peek()
	switch tok.Type {
	case lexer.TokenNull:
		p.advance()
		return &LiteralExpr{Value: nil}, nil
	case lexer.TokenBool:
		p.advance()
		return &LiteralExpr{Value: tok.Literal == "true"}, nil
	case lexer.TokenString:
		p.advance()
		return &LiteralExpr{Value: tok.Literal}, nil
	case lexer.TokenNumber:
		p.advance()
		num, err := parseNumberLiteral(tok.Literal)
		if err != nil {
			return nil, fmt.Errorf("invalid number %q at position %d: %w", tok.Literal, tok.Pos, err)
		}
		return &LiteralExpr{Value: num}, nil
	case lexer.TokenIdent:
		p.advance()
		if p.peek().Type == lexer.TokenLParen {
			return p.parseCall(tok.Literal)
		}
		return &IdentExpr{Name: tok.Literal}, nil
	case lexer.TokenLParen:
		p.advance()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().Type != lexer.TokenRParen {
			return nil, fmt.Errorf("expected ')' at position %d", p.peek().Pos)
		}
		p.advance()
		return inner, nil
	default:
		return nil, fmt.Errorf("unexpected token %q at position %d", tok.Literal, tok.Pos)
	}
}

func (p *parser) parseCall(name string) (Expr, error) {
	p.advance() // consume '('
	var args []Expr
	if p.peek().Type != lexer.TokenRParen {
		for {
			arg, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			args = append(args, arg)
			if p.peek().Type == lexer.TokenComma {
				p.advance()
				continue
			}
			break
		}
	}
	if p.peek().Type != lexer.TokenRParen {
		return nil, fmt.Errorf("expected ')' in call to %s at position %d", name, p.peek().Pos)
	}
	p.advance()
	return &CallExpr{Name: name, Args: args}, nil
}

func parseNumberLiteral(raw string) (float64, error) {
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "0x") || strings.HasPrefix(lower, "-0x") {
		v, err := strconv.ParseInt(raw, 0, 64)
		if err != nil {
			return 0, err
		}
		return float64(v), nil
	}
	return strconv.ParseFloat(raw, 64)
}
