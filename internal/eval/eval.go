// Package eval walks the AST, resolving variables/expressions to values and
// flattening nested rulesets into a CSS rule tree.
package eval

import (
	"fmt"
	"strings"

	"github.com/rohanthewiz/go-styl/internal/ast"
	"github.com/rohanthewiz/go-styl/internal/builtin"
	"github.com/rohanthewiz/go-styl/internal/css"
	"github.com/rohanthewiz/go-styl/internal/token"
	"github.com/rohanthewiz/go-styl/internal/value"
)

// Options controls evaluation/rendering.
type Options struct {
	Pretty          bool
	MergeDuplicates bool
}

type evaluator struct {
	opts  Options
	rules []*css.Rule // output rules in encounter order
}

// Evaluate evaluates a stylesheet and returns the rendered CSS.
func Evaluate(sheet *ast.Stylesheet, opts Options) (string, error) {
	ev := &evaluator{opts: opts}
	scope := NewScope()

	for _, stmt := range sheet.Statements {
		switch s := stmt.(type) {
		case *ast.Assignment:
			if err := ev.evalAssignment(s, scope); err != nil {
				return "", err
			}
		case *ast.RuleSet:
			if err := ev.evalRuleSet(s, scope, nil); err != nil {
				return "", err
			}
		case *ast.Declaration:
			return "", fmt.Errorf("property %q must appear inside a selector", s.Property)
		default:
			return "", fmt.Errorf("unsupported top-level statement %T", stmt)
		}
	}

	rules := ev.rules
	if opts.MergeDuplicates {
		rules = css.MergeDuplicates(rules)
	}

	sheetOut := &css.Stylesheet{Nodes: make([]css.Node, 0, len(rules))}
	for _, r := range rules {
		sheetOut.Nodes = append(sheetOut.Nodes, r)
	}
	return sheetOut.Render(opts.Pretty), nil
}

func (ev *evaluator) evalAssignment(a *ast.Assignment, scope *Scope) error {
	if a.Op == token.ASSIGNQ && scope.Has(a.Name) {
		return nil // ?= only defines when absent
	}
	v, err := ev.evalExpr(a.Value, scope)
	if err != nil {
		return err
	}
	scope.Set(a.Name, v)
	return nil
}

// evalRuleSet resolves a ruleset's selectors against its parents, emits a rule
// for its own declarations, and recurses into nested rulesets.
func (ev *evaluator) evalRuleSet(rs *ast.RuleSet, scope *Scope, parents []string) error {
	combined := combineSelectors(parents, rs.Selectors, ev.opts.Pretty)

	rule := &css.Rule{Selector: joinSelectors(combined, ev.opts.Pretty)}
	ev.rules = append(ev.rules, rule)

	child := scope.Child()
	for _, stmt := range rs.Body {
		switch s := stmt.(type) {
		case *ast.Assignment:
			if err := ev.evalAssignment(s, child); err != nil {
				return err
			}
		case *ast.Declaration:
			v, err := ev.evalExpr(s.Value, child)
			if err != nil {
				return err
			}
			rule.Statements = append(rule.Statements, &css.Statement{
				Property: s.Property,
				Value:    v.CSS(ev.opts.Pretty),
			})
		case *ast.RuleSet:
			if err := ev.evalRuleSet(s, child, combined); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported statement %T in rule %q", stmt, rule.Selector)
		}
	}
	return nil
}

// --- expression evaluation ---

func (ev *evaluator) evalExpr(e ast.Expr, scope *Scope) (value.Value, error) {
	switch x := e.(type) {
	case *ast.NumberLit:
		return value.ParseNumber(x.Text)
	case *ast.ColorLit:
		return value.ParseColor(x.Text)
	case *ast.StringLit:
		return &value.Str{Val: x.Value, Quote: x.Quote}, nil
	case *ast.Ident:
		// Variable reference inlines its value; otherwise it's a bare keyword.
		if v, ok := scope.Get(x.Name); ok {
			return v, nil
		}
		return &value.Ident{Name: x.Name}, nil
	case *ast.Unary:
		return ev.evalUnary(x, scope)
	case *ast.Binary:
		return ev.evalBinary(x, scope)
	case *ast.List:
		items := make([]value.Value, len(x.Items))
		for i, it := range x.Items {
			v, err := ev.evalExpr(it, scope)
			if err != nil {
				return nil, err
			}
			items[i] = v
		}
		return &value.List{Items: items, Comma: x.Comma}, nil
	case *ast.Call:
		return ev.evalCall(x, scope)
	default:
		return nil, fmt.Errorf("cannot evaluate expression %T", e)
	}
}

func (ev *evaluator) evalUnary(u *ast.Unary, scope *Scope) (value.Value, error) {
	v, err := ev.evalExpr(u.X, scope)
	if err != nil {
		return nil, err
	}
	switch u.Op {
	case token.MINUS:
		n, ok := v.(*value.Number)
		if !ok {
			return nil, fmt.Errorf("cannot negate %s", v.TypeName())
		}
		return &value.Number{Num: -n.Num, Unit: n.Unit}, nil
	case token.PLUS:
		return v, nil
	case token.NOT:
		return &value.Bool{Val: !value.Truthy(v)}, nil
	default:
		return nil, fmt.Errorf("unknown unary operator")
	}
}

func (ev *evaluator) evalBinary(b *ast.Binary, scope *Scope) (value.Value, error) {
	l, err := ev.evalExpr(b.L, scope)
	if err != nil {
		return nil, err
	}
	r, err := ev.evalExpr(b.R, scope)
	if err != nil {
		return nil, err
	}

	switch b.Op {
	case token.PLUS, token.MINUS, token.STAR, token.SLASH, token.PERCENT:
		ln, lok := l.(*value.Number)
		rn, rok := r.(*value.Number)
		if lok && rok {
			return value.Arith(opText(b.Op), ln, rn)
		}
		return nil, fmt.Errorf("cannot apply %q to %s and %s", opText(b.Op), l.TypeName(), r.TypeName())
	case token.EQ:
		return &value.Bool{Val: l.CSS(true) == r.CSS(true)}, nil
	case token.NEQ:
		return &value.Bool{Val: l.CSS(true) != r.CSS(true)}, nil
	case token.LT, token.GT, token.LE, token.GE:
		return ev.compareNumbers(b.Op, l, r)
	case token.AND:
		return &value.Bool{Val: value.Truthy(l) && value.Truthy(r)}, nil
	case token.OR:
		if value.Truthy(l) {
			return l, nil
		}
		return r, nil
	default:
		return nil, fmt.Errorf("unknown binary operator")
	}
}

func (ev *evaluator) compareNumbers(op token.Kind, l, r value.Value) (value.Value, error) {
	ln, lok := l.(*value.Number)
	rn, rok := r.(*value.Number)
	if !lok || !rok {
		return nil, fmt.Errorf("cannot compare %s and %s", l.TypeName(), r.TypeName())
	}
	var res bool
	switch op {
	case token.LT:
		res = ln.Num < rn.Num
	case token.GT:
		res = ln.Num > rn.Num
	case token.LE:
		res = ln.Num <= rn.Num
	case token.GE:
		res = ln.Num >= rn.Num
	}
	return &value.Bool{Val: res}, nil
}

func (ev *evaluator) evalCall(c *ast.Call, scope *Scope) (value.Value, error) {
	args := make([]value.Value, len(c.Args))
	for i, a := range c.Args {
		v, err := ev.evalExpr(a, scope)
		if err != nil {
			return nil, err
		}
		args[i] = v
	}

	if fn, ok := builtin.Lookup(c.Name); ok {
		return fn(args)
	}

	// Unknown function: pass through as a literal CSS function call,
	// e.g. translateX(10px) or url(...).
	sep := ","
	if ev.opts.Pretty {
		sep = ", "
	}
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = a.CSS(ev.opts.Pretty)
	}
	return &value.Ident{Name: c.Name + "(" + strings.Join(parts, sep) + ")"}, nil
}

func opText(k token.Kind) string {
	switch k {
	case token.PLUS:
		return "+"
	case token.MINUS:
		return "-"
	case token.STAR:
		return "*"
	case token.SLASH:
		return "/"
	case token.PERCENT:
		return "%"
	}
	return "?"
}
