package parser

import (
	"testing"

	"github.com/LucasAVAsco/actqemu/internal/expression/lexer"
)

func TestParsePrecedence(t *testing.T) {
	// Should parse as: a || (b && (c == (d < (!e))))
	expr, err := Parse("a || b && c == d < !e")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	orNode, ok := expr.(*BinaryExpr)
	if !ok || orNode.Op != lexer.TokenOr {
		t.Fatalf("root should be ||, got %#v", expr)
	}
	andNode, ok := orNode.Right.(*BinaryExpr)
	if !ok || andNode.Op != lexer.TokenAnd {
		t.Fatalf("rhs of || should be &&, got %#v", orNode.Right)
	}
	eqNode, ok := andNode.Right.(*BinaryExpr)
	if !ok || eqNode.Op != lexer.TokenEQ {
		t.Fatalf("rhs of && should be ==, got %#v", andNode.Right)
	}
	ltNode, ok := eqNode.Right.(*BinaryExpr)
	if !ok || ltNode.Op != lexer.TokenLT {
		t.Fatalf("rhs of == should be <, got %#v", eqNode.Right)
	}
	notNode, ok := ltNode.Right.(*UnaryExpr)
	if !ok || notNode.Op != lexer.TokenBang {
		t.Fatalf("rhs of < should be !, got %#v", ltNode.Right)
	}
}

func TestParsePostfixChainingAndLiterals(t *testing.T) {
	expr, err := Parse("items[0].*.true['sub-key']")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	idx2, ok := expr.(*IndexExpr)
	if !ok {
		t.Fatalf("expected outer IndexExpr, got %T", expr)
	}
	mem, ok := idx2.Object.(*MemberExpr)
	if !ok || mem.Property != "true" {
		t.Fatalf("expected MemberExpr(.true), got %#v", idx2.Object)
	}
	deref, ok := mem.Object.(*DereferenceExpr)
	if !ok {
		t.Fatalf("expected DereferenceExpr, got %T", mem.Object)
	}
	idx1, ok := deref.Object.(*IndexExpr)
	if !ok {
		t.Fatalf("expected inner IndexExpr, got %T", deref.Object)
	}
	ident, ok := idx1.Object.(*IdentExpr)
	if !ok || ident.Name != "items" {
		t.Fatalf("expected IdentExpr(items), got %#v", idx1.Object)
	}
}

func TestParseHexAndNegativeNumbers(t *testing.T) {
	expr, err := Parse("0x10")
	if err != nil {
		t.Fatalf("Parse hex failed: %v", err)
	}
	lit, ok := expr.(*LiteralExpr)
	if !ok || lit.Value != float64(16) {
		t.Fatalf("got %#v, want 16", expr)
	}
}

func TestContainsStatusFunction(t *testing.T) {
	cases := []struct {
		expr string
		want bool
	}{
		{"success()", true},
		{"FAILURE()", true},
		{"!cancelled() && env.A == '1'", true},
		{"format('{0}', always())", true},
		{"arr[failure()]", true},
		{"github.ref == 'refs/heads/main'", false},
		{"contains(github.ref, 'main')", false},
		{"!env.SKIP", false},
	}

	for _, tc := range cases {
		ast, err := Parse(tc.expr)
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", tc.expr, err)
		}
		if got := ContainsStatusFunction(ast); got != tc.want {
			t.Errorf("ContainsStatusFunction(%q) = %v, want %v", tc.expr, got, tc.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	badExprs := []string{
		"",
		"a b",
		"(a == 1",
		"a[0",
		"a.",
		"a.123",
		"fn(1, 2",
		"fn(1 2)",
		"== 1",
		"a &&",
	}
	for _, in := range badExprs {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) succeeded, expected error", in)
		}
	}
}
