package lexer

import (
	"fmt"
	"strings"
	"unicode"
)

// TokenType identifies the lexical category of a token.
type TokenType int

const (
	TokenEOF TokenType = iota
	TokenIdent
	TokenNumber
	TokenString
	TokenBool
	TokenNull
	TokenLParen   // (
	TokenRParen   // )
	TokenLBracket // [
	TokenRBracket // ]
	TokenDot      // .
	TokenComma    // ,
	TokenStar     // *
	TokenBang     // !
	TokenEQ       // ==
	TokenNEQ      // !=
	TokenLT       // <
	TokenLTE      // <=
	TokenGT       // >
	TokenGTE      // >=
	TokenAnd      // &&
	TokenOr       // ||
)

// Token represents a single lexical token and its starting offset.
type Token struct {
	Type    TokenType
	Literal string
	Pos     int
}

// Lex tokenizes a GitHub Actions expression string into a slice of tokens ending with TokenEOF.
func Lex(input string) ([]Token, error) {
	var tokens []Token
	i := 0
	n := len(input)

	for i < n {
		c := input[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}

		start := i
		switch c {
		case '(':
			tokens = append(tokens, Token{Type: TokenLParen, Literal: "(", Pos: start})
			i++
		case ')':
			tokens = append(tokens, Token{Type: TokenRParen, Literal: ")", Pos: start})
			i++
		case '[':
			tokens = append(tokens, Token{Type: TokenLBracket, Literal: "[", Pos: start})
			i++
		case ']':
			tokens = append(tokens, Token{Type: TokenRBracket, Literal: "]", Pos: start})
			i++
		case '.':
			tokens = append(tokens, Token{Type: TokenDot, Literal: ".", Pos: start})
			i++
		case ',':
			tokens = append(tokens, Token{Type: TokenComma, Literal: ",", Pos: start})
			i++
		case '*':
			tokens = append(tokens, Token{Type: TokenStar, Literal: "*", Pos: start})
			i++
		case '!':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, Token{Type: TokenNEQ, Literal: "!=", Pos: start})
				i += 2
			} else {
				tokens = append(tokens, Token{Type: TokenBang, Literal: "!", Pos: start})
				i++
			}
		case '=':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, Token{Type: TokenEQ, Literal: "==", Pos: start})
				i += 2
			} else {
				return nil, fmt.Errorf("unexpected '=' at position %d (use '==' for equality)", start)
			}
		case '<':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, Token{Type: TokenLTE, Literal: "<=", Pos: start})
				i += 2
			} else {
				tokens = append(tokens, Token{Type: TokenLT, Literal: "<", Pos: start})
				i++
			}
		case '>':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, Token{Type: TokenGTE, Literal: ">=", Pos: start})
				i += 2
			} else {
				tokens = append(tokens, Token{Type: TokenGT, Literal: ">", Pos: start})
				i++
			}
		case '&':
			if i+1 < n && input[i+1] == '&' {
				tokens = append(tokens, Token{Type: TokenAnd, Literal: "&&", Pos: start})
				i += 2
			} else {
				return nil, fmt.Errorf("unexpected '&' at position %d (use '&&' for logical AND)", start)
			}
		case '|':
			if i+1 < n && input[i+1] == '|' {
				tokens = append(tokens, Token{Type: TokenOr, Literal: "||", Pos: start})
				i += 2
			} else {
				return nil, fmt.Errorf("unexpected '|' at position %d (use '||' for logical OR)", start)
			}
		case '\'':
			str, nextIdx, err := lexString(input, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, Token{Type: TokenString, Literal: str, Pos: start})
			i = nextIdx
		default:
			if isDigit(c) || (c == '-' && i+1 < n && isDigit(input[i+1])) {
				num, nextIdx := lexNumber(input, i)
				tokens = append(tokens, Token{Type: TokenNumber, Literal: num, Pos: start})
				i = nextIdx
			} else if isIdentStart(c) {
				ident, nextIdx := lexIdent(input, i)
				lower := strings.ToLower(ident)
				switch lower {
				case "true", "false":
					tokens = append(tokens, Token{Type: TokenBool, Literal: lower, Pos: start})
				case "null":
					tokens = append(tokens, Token{Type: TokenNull, Literal: "null", Pos: start})
				default:
					tokens = append(tokens, Token{Type: TokenIdent, Literal: ident, Pos: start})
				}
				i = nextIdx
			} else {
				return nil, fmt.Errorf("unexpected character %q at position %d", c, start)
			}
		}
	}

	tokens = append(tokens, Token{Type: TokenEOF, Pos: n})
	return tokens, nil
}

func lexString(input string, start int) (string, int, error) {
	var sb strings.Builder
	i := start + 1
	n := len(input)
	for i < n {
		if input[i] == '\'' {
			if i+1 < n && input[i+1] == '\'' {
				// Escaped single quote inside string literal.
				sb.WriteByte('\'')
				i += 2
				continue
			}
			return sb.String(), i + 1, nil
		}
		sb.WriteByte(input[i])
		i++
	}
	return "", i, fmt.Errorf("unterminated string literal starting at position %d", start)
}

func lexNumber(input string, start int) (string, int) {
	i := start
	n := len(input)
	if i < n && input[i] == '-' {
		i++
	}
	// Hexadecimal literal (0x...)
	if i+1 < n && input[i] == '0' && (input[i+1] == 'x' || input[i+1] == 'X') {
		i += 2
		for i < n && isHexDigit(input[i]) {
			i++
		}
		return input[start:i], i
	}
	for i < n && isDigit(input[i]) {
		i++
	}
	if i < n && input[i] == '.' && i+1 < n && isDigit(input[i+1]) {
		i++
		for i < n && isDigit(input[i]) {
			i++
		}
	}
	if i < n && (input[i] == 'e' || input[i] == 'E') {
		j := i + 1
		if j < n && (input[j] == '+' || input[j] == '-') {
			j++
		}
		if j < n && isDigit(input[j]) {
			i = j
			for i < n && isDigit(input[i]) {
				i++
			}
		}
	}
	return input[start:i], i
}

func lexIdent(input string, start int) (string, int) {
	i := start
	n := len(input)
	for i < n && isIdentPart(input[i]) {
		i++
	}
	return input[start:i], i
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isIdentStart(c byte) bool {
	return unicode.IsLetter(rune(c)) || c == '_'
}

func isIdentPart(c byte) bool {
	return unicode.IsLetter(rune(c)) || unicode.IsDigit(rune(c)) || c == '_' || c == '-'
}
