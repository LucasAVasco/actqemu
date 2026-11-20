package lexer

import (
	"testing"
)

func TestLexAllTokenTypes(t *testing.T) {
	input := `github.ref_name == 'refs/heads/it''s-main' && (matrix.go-version >= 1.24 || !false) && arr[0].* != null && nums(42, -7, 0x1A, 1.5e-2, 2e+3) < 100 <= 200 > 5`

	tokens, err := Lex(input)
	if err != nil {
		t.Fatalf("Lex failed: %v", err)
	}

	want := []struct {
		typ TokenType
		lit string
	}{
		{TokenIdent, "github"},
		{TokenDot, "."},
		{TokenIdent, "ref_name"},
		{TokenEQ, "=="},
		{TokenString, "refs/heads/it's-main"},
		{TokenAnd, "&&"},
		{TokenLParen, "("},
		{TokenIdent, "matrix"},
		{TokenDot, "."},
		{TokenIdent, "go-version"},
		{TokenGTE, ">="},
		{TokenNumber, "1.24"},
		{TokenOr, "||"},
		{TokenBang, "!"},
		{TokenBool, "false"},
		{TokenRParen, ")"},
		{TokenAnd, "&&"},
		{TokenIdent, "arr"},
		{TokenLBracket, "["},
		{TokenNumber, "0"},
		{TokenRBracket, "]"},
		{TokenDot, "."},
		{TokenStar, "*"},
		{TokenNEQ, "!="},
		{TokenNull, "null"},
		{TokenAnd, "&&"},
		{TokenIdent, "nums"},
		{TokenLParen, "("},
		{TokenNumber, "42"},
		{TokenComma, ","},
		{TokenNumber, "-7"},
		{TokenComma, ","},
		{TokenNumber, "0x1A"},
		{TokenComma, ","},
		{TokenNumber, "1.5e-2"},
		{TokenComma, ","},
		{TokenNumber, "2e+3"},
		{TokenRParen, ")"},
		{TokenLT, "<"},
		{TokenNumber, "100"},
		{TokenLTE, "<="},
		{TokenNumber, "200"},
		{TokenGT, ">"},
		{TokenNumber, "5"},
		{TokenEOF, ""},
	}

	if len(tokens) != len(want) {
		t.Fatalf("got %d tokens, want %d\ntokens: %+v", len(tokens), len(want), tokens)
	}
	for i, w := range want {
		if tokens[i].Type != w.typ || tokens[i].Literal != w.lit {
			t.Errorf("token[%d] = (%v, %q), want (%v, %q)", i, tokens[i].Type, tokens[i].Literal, w.typ, w.lit)
		}
	}
}

func TestLexKeywordsCaseInsensitive(t *testing.T) {
	tokens, err := Lex("TRUE False NULL")
	if err != nil {
		t.Fatalf("Lex failed: %v", err)
	}
	wantTypes := []TokenType{TokenBool, TokenBool, TokenNull, TokenEOF}
	for i, wt := range wantTypes {
		if tokens[i].Type != wt {
			t.Errorf("token[%d].Type = %v, want %v", i, tokens[i].Type, wt)
		}
	}
}

func TestLexErrors(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"single equals", "a = b"},
		{"single ampersand", "a & b"},
		{"single pipe", "a | b"},
		{"unterminated string", "'hello"},
		{"unterminated escaped quote", "'hello''"},
		{"double quote string", `"hello"`},
		{"unexpected symbol", "a @ b"},
		{"unexpected dollar", "$foo"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Lex(tc.input); err == nil {
				t.Errorf("Lex(%q) succeeded, expected error", tc.input)
			}
		})
	}
}
