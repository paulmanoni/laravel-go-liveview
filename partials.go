package live

import (
	"html/template"
	"strings"
	"text/template/parse"
)

// Partials. A template that needs the render (one that uses a
// component, a slot or a context function, or calls a template that
// does) finds it through $, which html/template sets to the data of a
// {{template "name" data}} call. So each call of such a template passes
// a *partialCall, registered with the caller's render, and the
// template's own . and $ are rewritten to $lvd, the call's data, as Go
// would have them:
//
//	{{template "row" .}}  →  {{template "row" (lvPartial $ .)}}
//	{{define "row"}}…{{.Name}}…{{$.Title}}…  →  {{$lvd := lvArg $}}…{{$lvd.Name}}…{{$lvd.Title}}…
//
// Slot contents get the same $ (they run with the caller's $).

// partialCall is a {{template}} call's data, with the caller's render.
type partialCall struct{ dot any }

// rootFuncs are the functions that find the render through $.
var rootFuncs = map[string]bool{
	"xnew": true, "slotDot": true, "liveScope": true, "liveScopeAttr": true,
	"lvBase": true, "lvC": true, "lvCtx": true, "lvDefer": true, "lvPartial": true, "lvArg": true,
}

const partialVar = "$lvd"

// lvPartial is a {{template}} call's data: arg, findable in the
// caller's render. Outside a render it is arg itself.
func lvPartial(root, arg any) any {
	f, err := frameOf(root)
	if err != nil {
		return arg
	}
	pc := &partialCall{dot: arg}
	f.r.enterAs(pc, &frame{r: f.r, path: f.path, cid: f.cid, owner: f.owner, key: f.key})
	return pc
}

// lvArg is a template's data as Go has it: a call's arg, or the root
// for a template the engine runs.
func lvArg(root any) any {
	if pc, ok := root.(*partialCall); ok {
		return pc.dot
	}
	return root
}

var partialFuncs = template.FuncMap{"lvPartial": lvPartial, "lvArg": lvArg}

// passRender rewrites the templates that need the render, and the
// calls of them.
func passRender(t *template.Template) {
	trees := map[string]*parse.Tree{}
	for _, tt := range t.Templates() {
		if tt.Tree != nil && tt.Tree.Root != nil && tt.Name() != dispatch {
			trees[tt.Name()] = tt.Tree
		}
	}
	// The templates that need it, to a fixed point.
	needs := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for name, tr := range trees {
			if !needs[name] && needsRender(tr.Root, needs) {
				needs[name], changed = true, true
			}
		}
	}
	for name, tr := range trees {
		wrapCalls(tr.Root, needs)
		switch {
		case strings.HasPrefix(name, "slot:"):
			renameRoot(tr.Root, false)
			tr.Root.Nodes = append(declArg(), tr.Root.Nodes...)
		case needs[name] && !strings.HasPrefix(name, "x-"):
			renameRoot(tr.Root, true)
			tr.Root.Nodes = append(declArg(), tr.Root.Nodes...)
		}
	}
}

func declArg() []parse.Node {
	trees, err := parse.Parse("lv", `{{`+partialVar+` := lvArg $}}`, "{{", "}}", map[string]any{"lvArg": lvArg})
	if err != nil {
		panic(err) // a fixed template
	}
	return trees["lv"].Root.Nodes
}

// walk calls fn on n and the nodes under it, with whether . there is
// still the template's own.
func walk(n parse.Node, top bool, fn func(parse.Node, bool)) {
	if n == nil {
		return
	}
	fn(n, top)
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, c := range n.Nodes {
			walk(c, top, fn)
		}
	case *parse.ActionNode:
		walk(n.Pipe, top, fn)
	case *parse.IfNode:
		walk(n.Pipe, top, fn)
		walk(n.List, top, fn)
		walk(n.ElseList, top, fn)
	case *parse.RangeNode:
		walk(n.Pipe, top, fn)
		walk(n.List, false, fn)
		walk(n.ElseList, top, fn)
	case *parse.WithNode:
		walk(n.Pipe, top, fn)
		walk(n.List, false, fn)
		walk(n.ElseList, top, fn)
	case *parse.TemplateNode:
		walk(n.Pipe, top, fn)
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, c := range n.Cmds {
			walk(c, top, fn)
		}
	case *parse.CommandNode:
		for _, a := range n.Args {
			walk(a, top, fn)
		}
	case *parse.ChainNode:
		walk(n.Node, top, fn)
	}
}

func needsRender(root *parse.ListNode, needs map[string]bool) bool {
	found := false
	walk(root, true, func(n parse.Node, _ bool) {
		switch n := n.(type) {
		case *parse.IdentifierNode:
			if rootFuncs[n.Ident] && n.Ident != "lvPartial" && n.Ident != "lvArg" {
				found = true
			}
		case *parse.TemplateNode:
			if needs[n.Name] || strings.HasPrefix(n.Name, "x-") || strings.HasPrefix(n.Name, "slot:") {
				found = true
			}
		}
	})
	return found
}

// wrapCalls makes each call of a template that needs the render pass
// lvPartial $ data.
func wrapCalls(root *parse.ListNode, needs map[string]bool) {
	walk(root, true, func(n parse.Node, _ bool) {
		tn, ok := n.(*parse.TemplateNode)
		if !ok || !needs[tn.Name] || strings.HasPrefix(tn.Name, "x-") {
			return
		}
		args := []parse.Node{
			&parse.IdentifierNode{NodeType: parse.NodeIdentifier, Pos: tn.Pos, Ident: "lvPartial"},
			&parse.VariableNode{NodeType: parse.NodeVariable, Pos: tn.Pos, Ident: []string{"$"}},
		}
		if tn.Pipe != nil {
			args = append(args, tn.Pipe)
		} else {
			args = append(args, &parse.NilNode{NodeType: parse.NodeNil, Pos: tn.Pos})
		}
		tn.Pipe = &parse.PipeNode{NodeType: parse.NodePipe, Pos: tn.Pos,
			Cmds: []*parse.CommandNode{{NodeType: parse.NodeCommand, Pos: tn.Pos, Args: args}}}
	})
}

// renameRoot points the template's $ (and, with dot, its own .) at
// $lvd, leaving the $ that render functions take.
func renameRoot(root *parse.ListNode, dot bool) {
	walk(root, true, func(n parse.Node, top bool) {
		cmd, ok := n.(*parse.CommandNode)
		if !ok {
			return
		}
		keep := false
		if id, ok := cmd.Args[0].(*parse.IdentifierNode); ok && rootFuncs[id.Ident] {
			keep = true // its first argument is the render's $
		}
		for i, a := range cmd.Args {
			if keep && i == 1 {
				continue
			}
			cmd.Args[i] = renamed(a, dot && top)
		}
	})
}

func renamed(a parse.Node, dot bool) parse.Node {
	switch a := a.(type) {
	case *parse.VariableNode:
		if a.Ident[0] == "$" {
			a.Ident = append([]string{partialVar}, a.Ident[1:]...)
		}
	case *parse.DotNode:
		if dot {
			return &parse.VariableNode{NodeType: parse.NodeVariable, Pos: a.Pos, Ident: []string{partialVar}}
		}
	case *parse.FieldNode:
		if dot {
			return &parse.VariableNode{NodeType: parse.NodeVariable, Pos: a.Pos, Ident: append([]string{partialVar}, a.Ident...)}
		}
	case *parse.ChainNode:
		a.Node = renamed(a.Node, dot)
	}
	return a
}
