package evaluator

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/lexer"
	"github.com/LucasAVAsco/actqemu/internal/expression/parser"
)

// Eval parses and evaluates a single GitHub Actions expression (without ${{ }} wrapper).
func Eval(expr string, ctx *exprctx.EvalContext) (any, error) {
	ast, err := parser.Parse(expr)
	if err != nil {
		return nil, err
	}
	return evalNode(ast, ctx)
}

// Interpolate evaluates all ${{ ... }} expressions embedded inside template and substitutes their string values.
func Interpolate(template string, ctx *exprctx.EvalContext) (string, error) {
	if !strings.Contains(template, "${{") {
		return template, nil
	}

	var sb strings.Builder
	i := 0
	n := len(template)

	for i < n {
		start := strings.Index(template[i:], "${{")
		if start == -1 {
			sb.WriteString(template[i:])
			break
		}
		sb.WriteString(template[i : i+start])
		exprStart := i + start + 3

		end := findClosingBraces(template, exprStart)
		if end == -1 {
			return "", fmt.Errorf("unclosed expression '${{' starting at offset %d", i+start)
		}

		exprText := strings.TrimSpace(template[exprStart:end])
		val, err := Eval(exprText, ctx)
		if err != nil {
			return "", fmt.Errorf("evaluating expression %q: %w", exprText, err)
		}
		sb.WriteString(ToString(val))
		i = end + 2
	}

	return sb.String(), nil
}

// EvalCondition evaluates a GitHub Actions `if:` condition string.
// Per GitHub Actions semantics:
//   - Empty condition defaults to success().
//   - Surrounding ${{ ... }} is optional and stripped when present.
//   - If the condition does not explicitly reference success(), failure(), always(), or cancelled(),
//     it is implicitly evaluated as success() && (<condition>).
func EvalCondition(cond string, ctx *exprctx.EvalContext) (bool, error) {
	trimmed := strings.TrimSpace(cond)
	if trimmed == "" {
		return !ctx.Cancelled && ctx.JobStatus == "success", nil
	}

	if strings.HasPrefix(trimmed, "${{") && strings.HasSuffix(trimmed, "}}") {
		trimmed = strings.TrimSpace(trimmed[3 : len(trimmed)-2])
	}

	ast, err := parser.Parse(trimmed)
	if err != nil {
		return false, fmt.Errorf("parsing condition %q: %w", cond, err)
	}

	if !parser.ContainsStatusFunction(ast) {
		if ctx.Cancelled || ctx.JobStatus != "success" {
			return false, nil
		}
	}

	val, err := evalNode(ast, ctx)
	if err != nil {
		return false, fmt.Errorf("evaluating condition %q: %w", cond, err)
	}
	return ToBool(val), nil
}

// findClosingBraces locates the matching `}}` outside of single-quoted string literals.
func findClosingBraces(s string, start int) int {
	inString := false
	for i := start; i < len(s); i++ {
		if inString {
			if s[i] == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inString = false
			}
			continue
		}
		if s[i] == '\'' {
			inString = true
			continue
		}
		if s[i] == '}' && i+1 < len(s) && s[i+1] == '}' {
			return i
		}
	}
	return -1
}

func evalNode(node parser.Expr, ctx *exprctx.EvalContext) (any, error) {
	switch n := node.(type) {
	case *parser.LiteralExpr:
		return n.Value, nil

	case *parser.IdentExpr:
		val, ok := ctx.Lookup(n.Name)
		if !ok {
			return nil, nil
		}
		return val, nil

	case *parser.MemberExpr:
		obj, err := evalNode(n.Object, ctx)
		if err != nil {
			return nil, err
		}
		return accessProperty(obj, n.Property), nil

	case *parser.IndexExpr:
		obj, err := evalNode(n.Object, ctx)
		if err != nil {
			return nil, err
		}
		idx, err := evalNode(n.Index, ctx)
		if err != nil {
			return nil, err
		}
		return accessIndex(obj, idx), nil

	case *parser.DereferenceExpr:
		obj, err := evalNode(n.Object, ctx)
		if err != nil {
			return nil, err
		}
		return dereference(obj), nil

	case *parser.UnaryExpr:
		val, err := evalNode(n.Operand, ctx)
		if err != nil {
			return nil, err
		}
		if n.Op == lexer.TokenBang {
			return !ToBool(val), nil
		}
		return nil, fmt.Errorf("unsupported unary operator %v", n.Op)

	case *parser.BinaryExpr:
		return evalBinary(n, ctx)

	case *parser.CallExpr:
		return evalCall(n, ctx)

	default:
		return nil, fmt.Errorf("unsupported AST node %T", node)
	}
}

func evalBinary(n *parser.BinaryExpr, ctx *exprctx.EvalContext) (any, error) {
	// Short-circuiting logical operators return the deciding operand value (matching GHA spec).
	if n.Op == lexer.TokenAnd {
		left, err := evalNode(n.Left, ctx)
		if err != nil {
			return nil, err
		}
		if !ToBool(left) {
			return left, nil
		}
		return evalNode(n.Right, ctx)
	}
	if n.Op == lexer.TokenOr {
		left, err := evalNode(n.Left, ctx)
		if err != nil {
			return nil, err
		}
		if ToBool(left) {
			return left, nil
		}
		return evalNode(n.Right, ctx)
	}

	left, err := evalNode(n.Left, ctx)
	if err != nil {
		return nil, err
	}
	right, err := evalNode(n.Right, ctx)
	if err != nil {
		return nil, err
	}

	switch n.Op {
	case lexer.TokenEQ:
		return equals(left, right), nil
	case lexer.TokenNEQ:
		return !equals(left, right), nil
	case lexer.TokenLT:
		return compare(left, right) < 0, nil
	case lexer.TokenLTE:
		return compare(left, right) <= 0, nil
	case lexer.TokenGT:
		return compare(left, right) > 0, nil
	case lexer.TokenGTE:
		return compare(left, right) >= 0, nil
	default:
		return nil, fmt.Errorf("unsupported binary operator %v", n.Op)
	}
}

func accessProperty(obj any, prop string) any {
	switch v := obj.(type) {
	case map[string]any:
		if val, ok := v[prop]; ok {
			return val
		}
		lower := strings.ToLower(prop)
		for k, val := range v {
			if strings.ToLower(k) == lower {
				return val
			}
		}
		return nil
	case map[string]string:
		if val, ok := v[prop]; ok {
			return val
		}
		lower := strings.ToLower(prop)
		for k, val := range v {
			if strings.ToLower(k) == lower {
				return val
			}
		}
		return nil
	case []any:
		// Property access on a filtered array projects across elements (e.g., arr.*.name).
		var out []any
		for _, elem := range v {
			if pv := accessProperty(elem, prop); pv != nil {
				out = append(out, pv)
			}
		}
		return out
	default:
		return nil
	}
}

func accessIndex(obj any, idx any) any {
	switch v := obj.(type) {
	case map[string]any, map[string]string:
		return accessProperty(v, ToString(idx))
	case []any:
		num, ok := ToNumber(idx)
		if !ok || math.IsNaN(num) {
			return nil
		}
		i := int(num)
		if i < 0 || i >= len(v) {
			return nil
		}
		return v[i]
	default:
		return nil
	}
}

func dereference(obj any) []any {
	switch v := obj.(type) {
	case []any:
		return v
	case map[string]any:
		out := make([]any, 0, len(v))
		for _, val := range v {
			out = append(out, val)
		}
		return out
	default:
		return nil
	}
}

// ToBool converts any value to a boolean following GitHub Actions truthiness rules.
func ToBool(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case int:
		return x != 0
	case int64:
		return x != 0
	case string:
		return x != ""
	default:
		return true
	}
}

// ToNumber converts a value to float64 following GitHub Actions coercion rules.
func ToNumber(v any) (float64, bool) {
	if v == nil {
		return 0, true
	}
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f, true
		}
		return math.NaN(), false
	default:
		return math.NaN(), false
	}
}

// ToString converts a value to string following GitHub Actions string formatting rules.
func ToString(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		if math.IsNaN(x) {
			return "NaN"
		}
		if math.IsInf(x, 1) {
			return "Infinity"
		}
		if math.IsInf(x, -1) {
			return "-Infinity"
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case []any:
		return "Array"
	case map[string]any:
		return "Object"
	default:
		return fmt.Sprintf("%v", v)
	}
}

// equals implements GitHub Actions equality (case-insensitive string comparison and numeric coercion).
func equals(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	// Same primitive types
	if sa, ok := a.(string); ok {
		if sb, ok := b.(string); ok {
			return strings.EqualFold(sa, sb)
		}
	}
	if ba, ok := a.(bool); ok {
		if bb, ok := b.(bool); ok {
			return ba == bb
		}
	}
	// Coerce to number when comparing differing primitive types.
	na, okA := ToNumber(a)
	nb, okB := ToNumber(b)
	if okA && okB && !math.IsNaN(na) && !math.IsNaN(nb) {
		return na == nb
	}
	return false
}

func compare(a, b any) int {
	if sa, ok := a.(string); ok {
		if sb, ok := b.(string); ok {
			la, lb := strings.ToLower(sa), strings.ToLower(sb)
			if la < lb {
				return -1
			}
			if la > lb {
				return 1
			}
			return 0
		}
	}
	na, okA := ToNumber(a)
	nb, okB := ToNumber(b)
	if !okA || !okB || math.IsNaN(na) || math.IsNaN(nb) {
		return 0
	}
	if na < nb {
		return -1
	}
	if na > nb {
		return 1
	}
	return 0
}
