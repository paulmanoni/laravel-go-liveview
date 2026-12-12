package live

import (
	"context"
	"fmt"
	"html/template"
	"reflect"
	"strconv"
	"text/template/parse"
)

// funcOptions are the engine's own template functions.
type funcOptions struct {
	funcs, pure template.FuncMap
	context     func(context.Context) template.FuncMap
	dev         bool // Config.Dev: field typos stop the load
	// pkgs are the co-located packages, mounted in the templates at
	// their import paths; with any, every component sits beside its
	// struct.
	pkgs []*pkgFiles
	// deferNames are the pages' deferred methods, beside the
	// registered components'.
	deferNames map[string]bool
	// islandAssets is Config.IslandAssets.
	islandAssets func(name string) []string
}

// names are the pure functions and the context ones, leaving out what
// Funcs overrides.
func (fo funcOptions) names() (pure, ctx map[string]bool) {
	pure, ctx = map[string]bool{}, map[string]bool{}
	for n := range fo.pure {
		pure[n] = true
	}
	if fo.context != nil {
		for n := range fo.context(context.Background()) {
			ctx[n] = true
			delete(pure, n)
		}
	}
	for n := range fo.funcs {
		delete(pure, n)
		delete(ctx, n)
	}
	return pure, ctx
}

// passContext rewrites each call of a context function f into
// lvCtx $ "f" …, which finds the render's context through $.
func passContext(t *template.Template, names map[string]bool) {
	if len(names) == 0 {
		return
	}
	for _, tt := range t.Templates() {
		if tt.Tree != nil {
			rewriteCalls(tt.Tree.Root, names)
		}
	}
}

func rewriteCalls(n parse.Node, names map[string]bool) {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, c := range n.Nodes {
			rewriteCalls(c, names)
		}
	case *parse.ActionNode:
		rewriteCalls(n.Pipe, names)
	case *parse.IfNode:
		rewriteBranch(&n.BranchNode, names)
	case *parse.RangeNode:
		rewriteBranch(&n.BranchNode, names)
	case *parse.WithNode:
		rewriteBranch(&n.BranchNode, names)
	case *parse.TemplateNode:
		rewriteCalls(n.Pipe, names)
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, c := range n.Cmds {
			rewriteCalls(c, names)
		}
	case *parse.ChainNode:
		// {{user.Email}}: the function is called, then its field read.
		if id, ok := n.Node.(*parse.IdentifierNode); ok && names[id.Ident] {
			n.Node = &parse.PipeNode{NodeType: parse.NodePipe, Pos: id.Pos,
				Cmds: []*parse.CommandNode{{NodeType: parse.NodeCommand, Pos: id.Pos, Args: ctxCall(id)}}}
			return
		}
		rewriteCalls(n.Node, names)
	case *parse.CommandNode:
		for i, a := range n.Args {
			id, ok := a.(*parse.IdentifierNode)
			if !ok || !names[id.Ident] {
				rewriteCalls(a, names)
				continue
			}
			call := ctxCall(id)
			if i == 0 {
				n.Args = append(call, n.Args[1:]...)
				continue
			}
			// A function as an argument is called without arguments.
			n.Args[i] = &parse.PipeNode{NodeType: parse.NodePipe, Pos: id.Pos,
				Cmds: []*parse.CommandNode{{NodeType: parse.NodeCommand, Pos: id.Pos, Args: call}}}
		}
	}
}

func rewriteBranch(b *parse.BranchNode, names map[string]bool) {
	rewriteCalls(b.Pipe, names)
	rewriteCalls(b.List, names)
	rewriteCalls(b.ElseList, names)
}

func ctxCall(id *parse.IdentifierNode) []parse.Node {
	return []parse.Node{
		(&parse.IdentifierNode{NodeType: parse.NodeIdentifier, Pos: id.Pos, Ident: "lvCtx"}),
		&parse.VariableNode{NodeType: parse.NodeVariable, Pos: id.Pos, Ident: []string{"$"}},
		&parse.StringNode{NodeType: parse.NodeString, Pos: id.Pos, Quoted: strconv.Quote(id.Ident), Text: id.Ident},
	}
}

// ctxFunc is the context function name for the render root belongs to.
func (s *templateSet) ctxFunc(root any, name string) (any, error) {
	var fns template.FuncMap
	if f, err := frameOf(root); err == nil {
		if f.r.ctxFns == nil {
			ctx := f.r.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			f.r.ctxFns = s.ctxFuncs(ctx)
		}
		fns = f.r.ctxFns
	} else {
		s.bgOnce.Do(func() { s.bg = s.ctxFuncs(context.Background()) })
		fns = s.bg
	}
	fn, ok := fns[name]
	if !ok {
		return nil, fmt.Errorf("live: ContextFuncs returned no %s for this render", name)
	}
	return fn, nil
}

// callFunc calls fn with args as a template would.
func callFunc(name string, fn any, args []any) (any, error) {
	fv := reflect.ValueOf(fn)
	ft := fv.Type()
	if ft.Kind() != reflect.Func {
		return nil, fmt.Errorf("%s is not a function", name)
	}
	n := ft.NumIn()
	if ft.IsVariadic() {
		if len(args) < n-1 {
			return nil, fmt.Errorf("wrong number of args for %s: want at least %d got %d", name, n-1, len(args))
		}
	} else if len(args) != n {
		return nil, fmt.Errorf("wrong number of args for %s: want %d got %d", name, n, len(args))
	}
	in := make([]reflect.Value, len(args))
	for i, a := range args {
		var t reflect.Type
		if ft.IsVariadic() && i >= n-1 {
			t = ft.In(n - 1).Elem()
		} else {
			t = ft.In(i)
		}
		v, err := argValue(a, t)
		if err != nil {
			return nil, fmt.Errorf("%s: arg %d: %w", name, i, err)
		}
		in[i] = v
	}
	out := fv.Call(in)
	if len(out) == 2 && !out[1].IsNil() {
		return nil, out[1].Interface().(error)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out[0].Interface(), nil
}

func argValue(a any, t reflect.Type) (reflect.Value, error) {
	if a == nil {
		switch t.Kind() {
		case reflect.Interface, reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
			return reflect.Zero(t), nil
		}
		return reflect.Value{}, fmt.Errorf("nil for %s", t)
	}
	v := reflect.ValueOf(a)
	if v.Type().AssignableTo(t) {
		return v, nil
	}
	if v.Kind() == reflect.Pointer && v.Elem().Type().AssignableTo(t) && !v.IsNil() {
		return v.Elem(), nil
	}
	if isNumber(v.Kind()) && isNumber(t.Kind()) {
		return v.Convert(t), nil
	}
	return reflect.Value{}, fmt.Errorf("wrong type: %s for %s", v.Type(), t)
}

func isNumber(k reflect.Kind) bool {
	return reflect.Int <= k && k <= reflect.Float64
}
