package render

import (
	"text/template"
	"text/template/parse"
)

// InputFields conservatively identifies the top-level input members an emit
// reads. A nil map means it may inspect whole inputs, so callers must keep
// them intact. When needsInputs is false, the template cannot observe inputs.
func InputFields(text string) (fields map[string]bool, needsInputs bool) {
	t, err := template.New("emit").Funcs(funcMap()).Parse(text)
	if err != nil || len(t.Templates()) != 1 {
		return nil, true
	}
	a := &inputFields{fields: map[string]bool{}, safe: true}
	a.list(t.Tree.Root, inputRoot, map[string]bool{})
	if !a.safe {
		return nil, true
	}
	return a.fields, a.needs
}

type inputDot int

const (
	inputRoot inputDot = iota
	inputRecord
	inputOther
)

type inputFields struct {
	fields map[string]bool
	safe   bool
	needs  bool
}

func (a *inputFields) list(n *parse.ListNode, dot inputDot, vars map[string]bool) {
	if n == nil {
		return
	}
	for _, child := range n.Nodes {
		a.node(child, dot, vars)
	}
}

// pipe checks variable declarations as well as expressions. A declaration
// that shadows an input variable would require tracking its new value.
func (a *inputFields) pipe(p *parse.PipeNode, dot inputDot, vars map[string]bool) {
	if p == nil {
		return
	}
	for _, decl := range p.Decl {
		if decl.Ident[0] == "$" || vars[decl.Ident[0]] {
			a.safe = false
		}
	}
	for _, cmd := range p.Cmds {
		a.node(cmd, dot, vars)
	}
}

func (a *inputFields) field(dot inputDot, path []string) {
	if len(path) == 0 {
		a.safe = false
		return
	}
	switch dot {
	case inputRoot:
		switch path[0] {
		case "input":
			a.needs = true
			if len(path) < 2 {
				a.safe = false
			} else {
				a.fields[path[1]] = true
			}
		case "inputs":
			// Only a direct range over inputs is analysed below.
			a.safe = false
		}
	case inputRecord:
		a.fields[path[0]] = true
	}
}

// inputRange recognises only a direct range over the complete input slice.
func inputRange(p *parse.PipeNode, dot inputDot) bool {
	if p == nil || p.IsAssign || len(p.Cmds) != 1 || len(p.Cmds[0].Args) != 1 {
		return false
	}
	switch n := p.Cmds[0].Args[0].(type) {
	case *parse.FieldNode:
		return dot == inputRoot && len(n.Ident) == 1 && n.Ident[0] == "inputs"
	case *parse.VariableNode:
		return len(n.Ident) == 2 && n.Ident[0] == "$" && n.Ident[1] == "inputs"
	}
	return false
}

func (a *inputFields) node(node parse.Node, dot inputDot, vars map[string]bool) {
	if !a.safe || node == nil {
		return
	}
	switch n := node.(type) {
	case *parse.ListNode:
		a.list(n, dot, vars)
	case *parse.ActionNode:
		a.pipe(n.Pipe, dot, vars)
	case *parse.IfNode:
		a.pipe(n.Pipe, dot, vars)
		a.list(n.List, dot, vars)
		a.list(n.ElseList, dot, vars)
	case *parse.WithNode:
		a.pipe(n.Pipe, dot, vars)
		a.list(n.List, inputOther, vars)
		a.list(n.ElseList, dot, vars)
	case *parse.RangeNode:
		if inputRange(n.Pipe, dot) {
			a.needs = true
			inner := make(map[string]bool, len(vars)+1)
			for name, value := range vars {
				inner[name] = value
			}
			for _, decl := range n.Pipe.Decl {
				if decl.Ident[0] == "$" {
					a.safe = false
				}
				delete(inner, decl.Ident[0])
			}
			if len(n.Pipe.Decl) > 0 {
				inner[n.Pipe.Decl[len(n.Pipe.Decl)-1].Ident[0]] = true
			}
			a.list(n.List, inputRecord, inner)
		} else {
			a.pipe(n.Pipe, dot, vars)
			a.list(n.List, inputOther, vars)
		}
		a.list(n.ElseList, dot, vars)
	case *parse.PipeNode:
		a.pipe(n, dot, vars)
	case *parse.CommandNode:
		// The seeded emit uses printf "%T" to distinguish a record from
		// a bare value. This observes only the type, not the map's contents.
		if len(n.Args) == 3 {
			fn, okFn := n.Args[0].(*parse.IdentifierNode)
			format, okFormat := n.Args[1].(*parse.StringNode)
			v, okVar := n.Args[2].(*parse.VariableNode)
			if okFn && fn.Ident == "printf" && okFormat && format.Text == "%T" &&
				okVar && len(v.Ident) == 1 && vars[v.Ident[0]] {
				return
			}
		}
		for _, arg := range n.Args {
			a.node(arg, dot, vars)
		}
	case *parse.FieldNode:
		a.field(dot, n.Ident)
	case *parse.VariableNode:
		if n.Ident[0] == "$" {
			a.field(inputRoot, n.Ident[1:])
		} else if vars[n.Ident[0]] {
			a.field(inputRecord, n.Ident[1:])
		}
	case *parse.DotNode:
		if dot != inputOther {
			a.safe = false
		}
	case *parse.TextNode, *parse.IdentifierNode, *parse.StringNode,
		*parse.NumberNode, *parse.BoolNode, *parse.NilNode, *parse.BreakNode, *parse.ContinueNode:
		// These do not inspect an input.
	default:
		// Template calls, chains and any unfamiliar syntax keep whole inputs.
		a.safe = false
	}
}
