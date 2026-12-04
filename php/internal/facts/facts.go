// Package facts reads one PHP file into the facts the index stores: its declarations (classes, interfaces, traits,
// enums, functions, constants, methods, properties and class constants) with the relations of class-likes, types of
// functions and members, and callable parameters; its links (names of classes, functions and constants resolved by
// the namespace and the use statements); its member accesses (with what the file says of the receiver); and its
// callback candidates (string or two-element array arguments of calls). The facts depend on the content of the file
// only. The rules are those of docs/adr/0001-workspace-index-on-disk.md.
package facts

import (
	"slices"
	"strings"

	"github.com/VKCOM/php-parser/pkg/ast"
	"github.com/VKCOM/php-parser/pkg/conf"
	phperrors "github.com/VKCOM/php-parser/pkg/errors"
	"github.com/VKCOM/php-parser/pkg/parser"
	"github.com/VKCOM/php-parser/pkg/position"
	"github.com/VKCOM/php-parser/pkg/version"
	"github.com/VKCOM/php-parser/pkg/visitor"
	"github.com/VKCOM/php-parser/pkg/visitor/nsresolver"
	"github.com/VKCOM/php-parser/pkg/visitor/traverser"

	agentlsp "github.com/hakastein/agent-lsp"
)

// Decl is a declaration of the file. Container is the class of a member without its namespace, "" for the others.
// Signature is the text up to the body of a class-like or a function, the whole text of a method without a body,
// the first line of the others. Doc is the doc comment that ends right before Range, "" for none.
type Decl struct {
	Key       string // the key of the declared name
	Kind      agentlsp.Kind
	Name      string
	Container string
	NameRange Range
	Range     Range
	Signature string
	Doc       string
	Relations []Relation
	Callables []CallableParam
}

// Link is a place that names a declaration by its key: a name of a class, a function or a constant. An unqualified
// name of a function or a constant in a namespace has a Fallback: the global name PHP takes when the namespace does
// not declare Key. A link whose Key and Fallback are declared nowhere names nothing.
type Link struct {
	Key      string
	Fallback string
	Name     Range
}

// Facts is what one file contributes to the index.
type Facts struct {
	Decls      []Decl
	Links      []Link
	Members    []Member
	Candidates []Candidate
}

// Parse reads src. A file with syntax errors yields the facts of the tree the parser recovered; the errors are
// returned beside them.
func Parse(src []byte) (Facts, []string) {
	var syntax []string
	root, err := parser.Parse(src, conf.Config{
		Version:          &version.Version{Major: 8, Minor: 1},
		ErrorHandlerFunc: func(e *phperrors.Error) { syntax = append(syntax, e.String()) },
	})
	if err != nil {
		return Facts{}, append(syntax, err.Error())
	}
	if root == nil {
		return Facts{}, syntax
	}

	c := &collector{
		lines:    newLines(src),
		ns:       nsresolver.NewNamespace(""),
		skip:     map[ast.Vertex]bool{},
		kinds:    map[ast.Vertex]string{},
		paramDoc: map[ast.Vertex]string{},
		skipPass: map[ast.Vertex]bool{},
	}
	traverser.NewTraverser(c).Traverse(root)
	return c.facts(), syntax
}

// collector gathers what the traversal meets, each thing with its byte offset in the file. Afterwards every event
// goes to the innermost scope whose byte range contains it and every member to the innermost class-like, so nesting
// is the nesting of the source.
type collector struct {
	visitor.Null
	lines    lines
	ns       *nsresolver.Namespace // the namespace and the use statements in effect where the traversal is
	skip     map[ast.Vertex]bool   // names that name no declaration: namespace names, names of use statements
	kinds    map[ast.Vertex]string // names of functions and constants; any other name is of a class
	paramDoc map[ast.Vertex]string // doc comment of the enclosing function/method for each Parameter node
	skipPass map[ast.Vertex]bool   // Argument nodes of built-ins known not to take the argument by reference

	classes    []classDecl
	decls      []Decl
	members    []member
	links      []Link
	scopes     []*scope
	events     []event
	sites      []site
	cands      []rawCandidate
	noPosition bool // a scope or an event has no position: no variable is known
}

type classDecl struct {
	start, end int
	name       string // "" for an anonymous class
	parent     string // the key of the class it extends
	decl       int    // its index in decls, -1 for none
}

// member is a method, a property or a class constant at a byte offset: its class is the innermost class-like there.
type member struct {
	at   int
	decl Decl
}

// event is something at a byte offset that changes what the enclosing scope knows of its variables.
type event struct {
	kind  eventKind
	at    int
	end   int    // write: the end of the write
	name  string // the variable
	r     recv   // write: what the variable gets
	param bool   // write: the declared type of a parameter
}

type eventKind int

const (
	write   eventKind = iota // the variable gets a known receiver
	spoil                    // the variable gets something else or may be rebound
	pass                     // the variable is passed as an argument: by reference, it may be rebound
	dynamic                  // any variable of the scope may be rebound
)

func (c *collector) facts() Facts {
	f := Facts{Decls: c.decls, Links: c.links}
	for _, m := range c.members {
		k := c.classDeclAt(m.at)
		if k == nil || k.name == "" {
			continue
		}
		d := m.decl
		d.Container = k.name[strings.LastIndex(k.name, `\`)+1:]
		d.Key = MemberKey(memberKinds[d.Kind], classKey(k.name), d.Name)
		f.Decls = append(f.Decls, d)
	}
	fl := c.flow()
	for _, s := range c.sites {
		rec := fl.final(s.r)
		if rec.Empty() {
			continue
		}
		f.Members = append(f.Members, Member{Kind: s.kind, Name: s.name, Receiver: rec, Range: s.at})
	}
	for _, rc := range c.cands {
		callee, ok := fl.callee(rc.callee)
		if !ok {
			continue
		}
		var rec Receiver
		if rc.kind != CandFunc {
			rec = fl.final(rc.r)
			if rec.Empty() {
				continue
			}
		}
		f.Candidates = append(f.Candidates, Candidate{
			Callee: callee, ArgPos: rc.argPos, ArgName: rc.argName,
			Kind: rc.kind, Target: rc.target, Name: rc.name,
			Receiver: rec, Range: rc.at, ClassRange: rc.classRange,
		})
	}
	return f
}

var memberKinds = map[agentlsp.Kind]string{
	agentlsp.KindMethod:     MemberMethod,
	agentlsp.KindProperty:   MemberProperty,
	agentlsp.KindClassConst: MemberConst,
}

// flow places the events in their scopes.
func (c *collector) flow() *flow {
	if c.noPosition {
		return &flow{}
	}
	top := &scope{start: 0, end: len(c.lines.src) + 1, opaque: true, vars: map[string]*binding{}}
	scopes := append([]*scope{top}, c.scopes...)
	slices.SortStableFunc(scopes, func(a, b *scope) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return b.end - a.end
	})
	for i, s := range scopes[1:] {
		s.parent = innermost(scopes[:i+1], s.start)
		for _, u := range s.uses {
			if u.byRef {
				s.parent.spoil(u.name)
				s.spoil(u.name)
			} else {
				s.imports[u.name] = true
			}
		}
	}
	for _, e := range c.events {
		s := innermost(scopes, e.at)
		switch e.kind {
		case write:
			s.assign(e.name, assignment{r: e.r, param: e.param}, e.at, e.end)
		case spoil:
			s.spoil(e.name)
		case pass:
			s.pass(e.name)
		case dynamic:
			s.dynamic = true
		}
	}
	return &flow{scopes: scopes, busy: map[*binding]bool{}}
}

// flow resolves receivers whose base is a variable by the scopes; with no scopes, no variable is known.
type flow struct {
	scopes []*scope
	busy   map[*binding]bool // bindings being resolved: a write that reads its own variable gives nothing
}

// final is the receiver r with its variable resolved; empty when it is not known.
func (f *flow) final(r recv) Receiver {
	if r.v == "" {
		if len(r.classes) == 0 && r.fn == "" {
			return Receiver{}
		}
		return Receiver{Classes: r.classes, Func: r.fn, Fallback: r.fallback, Steps: r.steps}
	}
	if f.scopes == nil {
		return Receiver{}
	}
	b := innermost(f.scopes, r.at).typeOf(f, r.v, r.at)
	if b.Empty() {
		return Receiver{}
	}
	if len(r.steps) == 0 {
		return b
	}
	return Receiver{
		Classes:  b.Classes,
		Func:     b.Func,
		Fallback: b.Fallback,
		Steps:    append(slices.Clone(b.Steps), r.steps...),
	}
}

func (f *flow) callee(rc rawCallee) (Callee, bool) {
	if rc.method == "" {
		if rc.fn == "" {
			return Callee{}, false
		}
		return Callee{Func: rc.fn, Fallback: rc.fallback}, true
	}
	rec := f.final(rc.r)
	if rec.Empty() {
		return Callee{}, false
	}
	return Callee{Receiver: rec, Method: rc.method}, true
}

// innermost is the scope of scopes, sorted by start, that most closely contains offset at; scopes[0] contains
// every offset.
func innermost(scopes []*scope, at int) *scope {
	for i := len(scopes) - 1; i > 0; i-- {
		if s := scopes[i]; s.start <= at && at < s.end {
			return s
		}
	}
	return scopes[0]
}

// classDeclAt is the innermost class-like that contains offset at, nil outside one.
func (c *collector) classDeclAt(at int) *classDecl {
	best := -1
	for i, k := range c.classes {
		if k.start <= at && at < k.end && (best < 0 || k.start >= c.classes[best].start) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	return &c.classes[best]
}

// event records e at the start of n; a write ends where n ends.
func (c *collector) event(n ast.Vertex, e event) {
	p := n.GetPosition()
	if p == nil {
		c.noPosition = true
		return
	}
	e.at, e.end = p.StartPos, p.EndPos
	c.events = append(c.events, e)
}

// The traversal visits a node before its children: a namespace statement before the code it covers.
func (c *collector) StmtNamespace(n *ast.StmtNamespace) {
	name := ""
	if nm, ok := n.Name.(*ast.Name); ok {
		name = joinParts(nm.Parts)
		c.skip[nm] = true
	}
	c.ns = nsresolver.NewNamespace(name)
}

func (c *collector) StmtClass(n *ast.StmtClass) {
	var extends []ast.Vertex
	if n.Extends != nil {
		extends = []ast.Vertex{n.Extends}
	}
	c.class(n, n.Name, agentlsp.KindClass, startOf(n.OpenCurlyBracketTkn),
		append(c.relations(RelExtends, extends, n.Position), c.relations(RelImplements, n.Implements, n.Position)...))
}

func (c *collector) StmtInterface(n *ast.StmtInterface) {
	c.class(n, n.Name, agentlsp.KindInterface, startOf(n.OpenCurlyBracketTkn),
		c.relations(RelExtends, n.Extends, n.Position))
}

func (c *collector) StmtTrait(n *ast.StmtTrait) {
	c.class(n, n.Name, agentlsp.KindTrait, startOf(n.OpenCurlyBracketTkn), nil)
}

func (c *collector) StmtEnum(n *ast.StmtEnum) {
	c.class(n, n.Name, agentlsp.KindEnum, startOf(n.OpenCurlyBracketTkn),
		c.relations(RelImplements, n.Implements, n.Position))
}

// class records a class-like with the classes and interfaces it extends and implements; the traits it uses come
// with its use statements.
func (c *collector) class(n ast.Vertex, name ast.Vertex, kind agentlsp.Kind, body int, rels []Relation) {
	p := n.GetPosition()
	if p == nil {
		c.noPosition = true
		return
	}
	decl := classDecl{start: p.StartPos, end: p.EndPos, decl: -1}
	if kind == agentlsp.KindClass && len(rels) > 0 && rels[0].Kind == RelExtends {
		decl.parent = rels[0].Target
	}
	if d, ok := c.declaration(kind, name, n, body); ok {
		decl.name = c.qualify(d.Name)
		d.Key = classKey(decl.name)
		d.Relations = rels
		decl.decl = len(c.decls)
		c.decls = append(c.decls, d)
	}
	c.classes = append(c.classes, decl)
	if body >= 0 {
		// Isolate the class body from an enclosing function or method; `new class($x)` arguments precede `{`.
		c.scopes = append(c.scopes, &scope{start: body, end: p.EndPos, opaque: true, vars: map[string]*binding{}})
	}
}

func (c *collector) relations(kind string, names []ast.Vertex, p *position.Position) []Relation {
	var out []Relation
	for _, n := range names {
		if k := c.classKeyOf(n, p); k != "" {
			out = append(out, Relation{Kind: kind, Target: k})
		}
	}
	return out
}

func (c *collector) setParamDoc(params []ast.Vertex, doc string) {
	if doc == "" {
		return
	}
	for _, p := range params {
		c.paramDoc[p] = doc
	}
}

func (c *collector) StmtClassMethod(n *ast.StmtClassMethod) {
	body := -1 // a method without a body: its signature is its whole text
	if n.Position != nil {
		body = n.Position.EndPos
	}
	if list, ok := n.Stmt.(*ast.StmtStmtList); ok {
		body = startOf(list.OpenCurlyBracketTkn)
	}
	if d := c.member(agentlsp.KindMethod, n.Name, n, body); d != nil {
		d.Relations = c.types(n.ReturnType, docType(d.Doc, "return", ""), n.Position.StartPos)
		d.Callables = callableParams(n.Params, d.Doc)
		c.setParamDoc(n.Params, d.Doc)
	}
	c.scope(n, &scope{})
}

func (c *collector) StmtFunction(n *ast.StmtFunction) {
	if d, ok := c.declaration(agentlsp.KindFunc, n.Name, n, startOf(n.OpenCurlyBracketTkn)); ok {
		d.Key = functionKey(c.qualify(d.Name))
		d.Relations = c.types(n.ReturnType, docType(d.Doc, "return", ""), n.Position.StartPos)
		d.Callables = callableParams(n.Params, d.Doc)
		c.decls = append(c.decls, d)
		c.setParamDoc(n.Params, d.Doc)
	}
	c.scope(n, &scope{})
}

func (c *collector) ExprArrowFunction(n *ast.ExprArrowFunction) { c.scope(n, &scope{arrow: true}) }

func (c *collector) ExprClosure(n *ast.ExprClosure) {
	s := &scope{imports: map[string]bool{}}
	for _, u := range n.Uses {
		if use, ok := u.(*ast.ExprClosureUse); ok {
			s.uses = append(s.uses, closureUse{name: variable(use.Var), byRef: use.AmpersandTkn != nil})
		}
	}
	c.scope(n, s)
}

func (c *collector) scope(n ast.Vertex, s *scope) {
	p := n.GetPosition()
	if p == nil {
		c.noPosition = true
		return
	}
	s.start, s.end, s.vars = p.StartPos, p.EndPos, map[string]*binding{}
	c.scopes = append(c.scopes, s)
}

func (c *collector) ExprAssign(n *ast.ExprAssign) {
	name := variable(n.Var)
	if name == "" || n.Position == nil {
		c.spoilTarget(n.Var)
		return
	}
	r := c.recv(n.Expr)
	// `/** @var T $x */` right before the assignment states what it gives.
	if cs := classesOf(c.types(nil, docType(c.doc(n.Position.StartPos), "var", name), n.Position.StartPos)); len(cs) > 0 {
		r = recv{classes: cs}
	}
	if r.known() {
		c.event(n, event{kind: write, name: name, r: r})
	} else {
		c.event(n, event{kind: spoil, name: name})
	}
}

// `$a = &$b` binds both names to one value.
func (c *collector) ExprAssignReference(n *ast.ExprAssignReference) {
	c.spoilTarget(n.Var)
	c.spoilTarget(n.Expr)
}

func (c *collector) ExprAssignBitwiseAnd(n *ast.ExprAssignBitwiseAnd) { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignBitwiseOr(n *ast.ExprAssignBitwiseOr)   { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignBitwiseXor(n *ast.ExprAssignBitwiseXor) { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignCoalesce(n *ast.ExprAssignCoalesce)     { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignConcat(n *ast.ExprAssignConcat)         { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignDiv(n *ast.ExprAssignDiv)               { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignMinus(n *ast.ExprAssignMinus)           { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignMod(n *ast.ExprAssignMod)               { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignMul(n *ast.ExprAssignMul)               { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignPlus(n *ast.ExprAssignPlus)             { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignPow(n *ast.ExprAssignPow)               { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignShiftLeft(n *ast.ExprAssignShiftLeft)   { c.spoilTarget(n.Var) }
func (c *collector) ExprAssignShiftRight(n *ast.ExprAssignShiftRight) { c.spoilTarget(n.Var) }
func (c *collector) ExprPreInc(n *ast.ExprPreInc)                     { c.spoilTarget(n.Var) }
func (c *collector) ExprPreDec(n *ast.ExprPreDec)                     { c.spoilTarget(n.Var) }
func (c *collector) ExprPostInc(n *ast.ExprPostInc)                   { c.spoilTarget(n.Var) }
func (c *collector) ExprPostDec(n *ast.ExprPostDec)                   { c.spoilTarget(n.Var) }
func (c *collector) StmtStaticVar(n *ast.StmtStaticVar)               { c.spoilTarget(n.Var) }

func (c *collector) StmtCatch(n *ast.StmtCatch) {
	if n.Var == nil {
		return
	}
	name := variable(n.Var)
	if name == "" || n.Position == nil {
		c.spoilTarget(n.Var)
		return
	}
	var classes []string
	for _, t := range n.Types {
		if k := c.classKeyOf(t, n.Position); k != "" {
			classes = append(classes, k)
		}
	}
	if len(classes) == 0 {
		c.spoilTarget(n.Var)
		return
	}
	// Record the write on n.Var so its end offset precedes the catch body `{ ... }`.
	c.event(n.Var, event{kind: write, name: name, r: recv{classes: classes}})
}

// A variable passed directly as an argument may be passed by reference: without the callee's signature it may be
// rebound. Array literals pass elements by value unless prefixed with `&`, which ExprArrayItem handles.
func (c *collector) Argument(n *ast.Argument) {
	if c.skipPass[n] {
		return
	}
	e := unbracket(n.Expr)
	if n.AmpersandTkn != nil {
		c.spoilTarget(e)
		return
	}
	if v := variable(e); v != "" {
		c.event(e, event{kind: pass, name: v})
	}
}

func (c *collector) ExprArrayItem(n *ast.ExprArrayItem) {
	if n.AmpersandTkn != nil {
		c.spoilTarget(n.Val)
	}
}

func (c *collector) StmtForeach(n *ast.StmtForeach) {
	c.spoilTarget(n.Key)
	c.spoilTarget(n.Var)
}

func (c *collector) StmtGlobal(n *ast.StmtGlobal) {
	for _, v := range n.Vars {
		c.spoilTarget(v)
	}
}

func (c *collector) StmtUnset(n *ast.StmtUnset) {
	for _, v := range n.Vars {
		c.spoilTarget(v)
	}
}

// A variable variable `$$n` may name any variable of its scope.
func (c *collector) ExprVariable(n *ast.ExprVariable) {
	if _, ok := n.Name.(*ast.Identifier); !ok {
		c.event(n, event{kind: dynamic})
	}
}

// eval and include run code in the current scope: it may write any of its variables.
func (c *collector) ExprEval(n *ast.ExprEval)               { c.event(n, event{kind: dynamic}) }
func (c *collector) ExprInclude(n *ast.ExprInclude)         { c.event(n, event{kind: dynamic}) }
func (c *collector) ExprIncludeOnce(n *ast.ExprIncludeOnce) { c.event(n, event{kind: dynamic}) }
func (c *collector) ExprRequire(n *ast.ExprRequire)         { c.event(n, event{kind: dynamic}) }
func (c *collector) ExprRequireOnce(n *ast.ExprRequireOnce) { c.event(n, event{kind: dynamic}) }

// extract, and parse_str or mb_parse_str with one argument, write variables of the current scope by names taken
// from data. define declares a constant. method_exists and property_exists name a member of their first argument.
func (c *collector) ExprFunctionCall(n *ast.ExprFunctionCall) {
	c.kinds[n.Function] = functionRef
	var parts []ast.Vertex
	var unqualOrGlobal bool
	switch f := n.Function.(type) {
	case *ast.Name:
		parts = f.Parts
		unqualOrGlobal = len(parts) == 1
	case *ast.NameFullyQualified:
		parts = f.Parts
		unqualOrGlobal = len(parts) == 1
	case *ast.NameRelative:
		parts = f.Parts
	default:
		return // PHP refuses to call these functions dynamically
	}
	if len(parts) == 0 {
		return
	}
	if part, ok := parts[len(parts)-1].(*ast.NamePart); ok {
		switch strings.ToLower(string(part.Value)) {
		case "extract":
			c.event(n, event{kind: dynamic})
		case "parse_str", "mb_parse_str":
			if len(n.Args) < 2 || spreads(n.Args) {
				c.event(n, event{kind: dynamic})
			}
		case "define":
			if len(parts) == 1 {
				c.define(n)
				return
			}
		case "method_exists":
			if unqualOrGlobal {
				c.memberExists(MemberMethod, n.Args)
				return
			}
		case "property_exists":
			if unqualOrGlobal {
				c.memberExists(MemberProperty, n.Args)
				return
			}
		}
	}
	if len(n.Args) == 0 {
		return
	}
	if key, fallback := c.functionRef(n.Function); key != "" {
		c.callCandidates(rawCallee{fn: key, fallback: fallback}, n.Args)
	}
}

func (c *collector) ExprNew(n *ast.ExprNew) {
	if len(n.Args) == 0 {
		return
	}
	if cls := c.classKeyOf(n.Class, n.Position); cls != "" {
		c.callCandidates(rawCallee{r: recv{classes: []string{cls}}, method: "__construct"}, n.Args)
	}
}

func (c *collector) ExprConstFetch(n *ast.ExprConstFetch) { c.kinds[n.Const] = constRef }

// superglobals are visible in every scope of the program without `global`: any function may write them, so their
// class is never known. PHP spells variable names case-sensitively; `$_session` is an ordinary variable.
var superglobals = map[string]bool{
	"GLOBALS": true, "_SERVER": true, "_GET": true, "_POST": true, "_FILES": true, "_COOKIE": true,
	"_SESSION": true, "_REQUEST": true, "_ENV": true,
}

// spoilTarget makes every variable written by target unknown: a variable, every variable of the scope for a
// variable variable, each variable inside a list or array destructuring.
func (c *collector) spoilTarget(target ast.Vertex) {
	switch t := target.(type) {
	case *ast.ExprVariable:
		if _, ok := t.Name.(*ast.Identifier); !ok {
			c.event(t, event{kind: dynamic})
		} else if name := variable(t); name != "" {
			c.event(t, event{kind: spoil, name: name})
		}
	case *ast.ExprList:
		c.spoilItems(t.Items)
	case *ast.ExprArray:
		c.spoilItems(t.Items)
	}
}

func (c *collector) spoilItems(items []ast.Vertex) {
	for _, item := range items {
		if it, ok := item.(*ast.ExprArrayItem); ok {
			c.spoilTarget(it.Val)
		}
	}
}

func unbracket(e ast.Vertex) ast.Vertex {
	for {
		b, ok := e.(*ast.ExprBrackets)
		if !ok {
			return e
		}
		e = b.Expr
	}
}

func spreads(args []ast.Vertex) bool {
	for _, a := range args {
		if arg, ok := a.(*ast.Argument); ok && arg.VariadicTkn != nil {
			return true
		}
	}
	return false
}

func joinParts(parts []ast.Vertex) string {
	names := make([]string, 0, len(parts))
	for _, p := range parts {
		if part, ok := p.(*ast.NamePart); ok {
			names = append(names, string(part.Value))
		}
	}
	return strings.Join(names, `\`)
}

// variable is the name of a plain variable `$x` without the dollar; "" for `$this`, `$$x` and anything else.
func variable(e ast.Vertex) string {
	v, ok := e.(*ast.ExprVariable)
	if !ok {
		return ""
	}
	id, ok := v.Name.(*ast.Identifier)
	if !ok {
		return ""
	}
	name := strings.TrimPrefix(string(id.Value), "$")
	if name == "this" {
		return ""
	}
	return name
}

// scope is the variables of a function body, a method body, a closure, an arrow function, a class-like body or a
// file's top level.
type scope struct {
	start, end int // the byte range of the scope's node
	parent     *scope
	opaque     bool            // no variable is known: the file's top level, a class-like body or promoted property hooks
	arrow      bool            // an arrow function sees every variable of its parent it does not write
	uses       []closureUse    // a closure's `use` list
	imports    map[string]bool // a closure sees the variables of its parent it imports by value with `use`
	dynamic    bool            // something in the scope may write any of its variables
	vars       map[string]*binding
}

type closureUse struct {
	name  string
	byRef bool
}

// binding is what the scope's writes say about a variable.
type binding struct {
	writes []assignment
	first  int  // the start of the first write
	after  int  // the variable holds what its writes give only after this byte offset: the end of the first write
	bad    bool // some write gives an unknown receiver, or the variable may be rebound
	passed bool // the variable is passed as an argument
}

// assignment is what a write gives a variable; a parameter's declared type is not unbound by passing the variable.
type assignment struct {
	r     recv
	param bool
}

func (s *scope) assign(name string, w assignment, at, end int) {
	b, ok := s.vars[name]
	if !ok {
		b = &binding{first: at, after: end}
		s.vars[name] = b
	}
	b.writes = append(b.writes, w)
	if at < b.first {
		b.first, b.after = at, end
	}
}

func (s *scope) spoil(name string) {
	if name == "" {
		return
	}
	s.binding(name).bad = true
}

func (s *scope) pass(name string) { s.binding(name).passed = true }

func (s *scope) binding(name string) *binding {
	b, ok := s.vars[name]
	if !ok {
		b = &binding{}
		s.vars[name] = b
	}
	return b
}

// typeOf is the receiver of variable name at byte offset at, resolved by f; empty when it is not known. An opaque
// scope (the file's top level, a class-like body or promoted property hooks) never knows a variable.
func (s *scope) typeOf(f *flow, name string, at int) Receiver {
	if s.opaque || s.dynamic {
		return Receiver{}
	}
	b, ok := s.vars[name]
	if !ok {
		if s.parent != nil && (s.arrow || s.imports[name]) {
			return s.parent.typeOf(f, name, at)
		}
		return Receiver{}
	}
	declared := len(b.writes) == 1 && b.writes[0].param
	if b.bad || at < b.after || b.passed && !declared || f.busy[b] {
		return Receiver{}
	}
	f.busy[b] = true
	defer delete(f.busy, b)
	var out Receiver
	var encoded string
	for i, w := range b.writes {
		r := f.final(w.r)
		enc := r.String()
		if enc == "" || i > 0 && enc != encoded {
			return Receiver{}
		}
		out, encoded = r, enc
	}
	return out
}
