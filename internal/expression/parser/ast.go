package parser

import "github.com/LucasAVAsco/actqemu/internal/expression/lexer"

// Expr is the interface implemented by all expression AST nodes.
type Expr interface {
	exprNode()
}

// LiteralExpr represents a null, bool, number, or string literal.
type LiteralExpr struct {
	Value any
}

func (*LiteralExpr) exprNode() {}

// IdentExpr represents a top-level context identifier (e.g. github, env, matrix).
type IdentExpr struct {
	Name string
}

func (*IdentExpr) exprNode() {}

// MemberExpr represents property access (object.property).
type MemberExpr struct {
	Object   Expr
	Property string
}

func (*MemberExpr) exprNode() {}

// IndexExpr represents indexed access (object[index]).
type IndexExpr struct {
	Object Expr
	Index  Expr
}

func (*IndexExpr) exprNode() {}

// DereferenceExpr represents wildcard array/object projection (object.*).
type DereferenceExpr struct {
	Object Expr
}

func (*DereferenceExpr) exprNode() {}

// UnaryExpr represents a prefix unary operator (!expr).
type UnaryExpr struct {
	Op      lexer.TokenType
	Operand Expr
}

func (*UnaryExpr) exprNode() {}

// BinaryExpr represents a binary operator (==, !=, <, <=, >, >=, &&, ||).
type BinaryExpr struct {
	Op    lexer.TokenType
	Left  Expr
	Right Expr
}

func (*BinaryExpr) exprNode() {}

// CallExpr represents a built-in function invocation (fn(arg1, arg2)).
type CallExpr struct {
	Name string
	Args []Expr
}

func (*CallExpr) exprNode() {}
