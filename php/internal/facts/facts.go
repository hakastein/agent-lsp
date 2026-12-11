// Package facts reads one PHP file into the facts the index stores: its declarations (classes, interfaces, traits,
// enums, functions, constants, methods, properties and class constants) with the relations of class-likes, types of
// functions and members, and callable parameters; its links (names of classes, functions and constants resolved by
// the namespace and the use statements); its member accesses (with what the file says of the receiver); and its
// callback candidates (string or two-element array arguments of calls). The facts depend on the content of the file
// only. The rules are those of docs/adr/0001-workspace-index-on-disk.md.
package facts

import (
	"crypto/sha256"
	"encoding/hex"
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
	NS        int
	NameRange Range
	EditRange Range // last segment range to replace on Rename (equals NameRange except namespaced define)
	Range     Range
	Signature string
	Doc       string
	Relations []Relation
	Params    []Param
}

// Link is a place that names a declaration by its key: a name of a class, a function or a constant. An unqualified
// name of a function or a constant in a namespace has a Fallback: the global name PHP takes when the namespace does
// not declare Key. Edit is the range of the last segment to replace on Rename, or zero when the link goes through an
// explicit `use ... as` alias and must not be edited. Unqual is true when renaming this link binds or references the
// unqualified name in namespace block NS (a bare non-aliased name or an implicit `use` without `as`).
type Link struct {
	Key      string
	Fallback string
	Name     Range
	Edit     Range
	Unqual   bool
	NS       int
}

// Import is one entry of a `use` statement in namespace block NS.
type Import struct {
	NS       int
	Kind     string // "", "function" or "const"
	Alias    string // lower case for class and function, exact case for const
	Target   string // key of imported name
	Explicit bool   // true when written with `as Alias`
	Range    Range
}

// TraitAliasDecl is the alias name in a trait adaptation (`foo as bar` or `T::foo as bar`).
type TraitAliasDecl struct {
	Class  string   // class-like key containing the trait use
	Alias  string   // alias name as written
	Traits []string // explicit trait key, or all traits of the `use` statement
	Orig   string   // original method name as written
	Range  Range
}

// NamedArg is a named call argument `name: expr` whose callee is statically known.
type NamedArg struct {
	Callee Callee
	Name   string
	Range  Range
}

// Prefix is a qualified name whose leading segment resolves through a class `use` import in the current
// namespace block. Target is the class key of that import.
type Prefix struct {
	Target string
	Name   Range
}

// NSName is the original-case namespace name of a named namespace block within a file (matching Decl.NS).
type NSName struct {
	NS   int
	Name string
}

// Facts is what one file contributes to the index.
type Facts struct {
	Decls        []Decl
	Links        []Link
	Members      []Member
	Candidates   []Candidate
	Imports      []Import
	Namespaces   []Range
	NSNames      []NSName
	TraitAliases []TraitAliasDecl
	NamedArgs    []NamedArg
	Prefixes     []Prefix
}

// parsePHP parses PHP source with the parser configuration shared across fact extraction and Rename.
func parsePHP(src []byte, onErr func(*phperrors.Error)) (ast.Vertex, error) {
	return parser.Parse(src, conf.Config{
		Version:          &version.Version{Major: 8, Minor: 1},
		ErrorHandlerFunc: onErr,
	})
}

// Parse reads src. A file with syntax errors yields the facts of the tree the parser recovered; the errors are
// returned beside them.
func Parse(src []byte) (Facts, []string) {
	var syntax []string
	root, err := parsePHP(src, func(e *phperrors.Error) { syntax = append(syntax, e.String()) })
	if err != nil {
		return Facts{}, append(syntax, err.Error())
	}
	if root == nil {
		return Facts{}, syntax
	}

	sum := sha256.Sum256(src)
	c := &collector{
		lines:           newLines(src),
		fileTag:         hex.EncodeToString(sum[:8]),
		ns:              nsresolver.NewNamespace(""),
		explicitAliases: map[string]map[string]bool{},
		skip:            map[ast.Vertex]bool{},
		kinds:           map[ast.Vertex]string{},
		paramDoc:        map[ast.Vertex]*parsedDoc{},
		closureCall:     map[ast.Vertex]rawGuard{},
		closureBind:     map[ast.Vertex]rawBind{},
		closureScopes:   map[ast.Vertex]*scope{},
		ignoreVarRead:   map[ast.Vertex]bool{},
		docs:            map[int]*parsedDoc{},
	}
	traverser.NewTraverser(c).Traverse(root)
	return c.facts(), syntax
}

// collector gathers what the traversal meets, each thing with its byte offset in the file. Afterwards every event
// goes to the innermost scope whose byte range contains it and every member to the innermost class-like, so nesting
// is the nesting of the source.
type collector struct {
	visitor.Null
	lines           lines
	fileTag         string                     // stable content prefix for synthetic anonymous-class keys
	ns              *nsresolver.Namespace      // the namespace and the use statements in effect where the traversal is
	nsID            int                        // namespace block index within the file
	explicitAliases map[string]map[string]bool // explicit `use ... as Alias` aliases in the current namespace block
	skip            map[ast.Vertex]bool        // names that name no declaration: namespace names, names of use statements
	kinds           map[ast.Vertex]string      // names of functions and constants; any other name is of a class
	paramDoc        map[ast.Vertex]*parsedDoc  // parsed doc comment of the enclosing function/method for each Parameter node
	closureCall     map[ast.Vertex]rawGuard    // call and argument position receiving a closure or arrow function
	closureBind     map[ast.Vertex]rawBind     // visible direct rebinding on a closure or arrow-function literal
	closureScopes   map[ast.Vertex]*scope      // scope created for each closure or arrow-function literal
	ignoreVarRead   map[ast.Vertex]bool        // ExprVariable nodes that are write targets or rebind targets, not other reads
	docs            map[int]*parsedDoc         // parsed docblocks keyed by the byte offset of `/**`

	classes        []classDecl
	funcs          []funcDecl
	templateScopes []templateScope
	decls          []Decl
	members        []member
	links          []Link
	prefixes       []Prefix
	imports        []Import
	namespaces     []Range
	nsNames        []NSName
	traitAliases   []TraitAliasDecl
	namedArgs      []rawNamedArg
	scopes         []*scope
	events         []event
	sites          []site
	cands          []rawCandidate
	noPosition     bool // a scope or an event has no position: no variable is known
}

type rawNamedArg struct {
	callee rawCallee
	caller string
	name   string
	offset int
	at     Range
}

type classDecl struct {
	start, end int
	kind       agentlsp.Kind
	name       string // "" for an anonymous class
	key        string // classKey(name) for named class-likes, anonClassKey for anonymous classes
	parent     string // the key of the class it extends
	decl       int    // its index in decls, -1 for none
}

type funcDecl struct {
	start, end int
}

// member is a method, a property or a class constant at a byte offset: its class is the innermost class-like there.
type member struct {
	at   int
	decl Decl
}

// event is something at a byte offset that changes what the enclosing scope knows of its variables.
type event struct {
	kind    eventKind
	at      int
	end     int        // write: end of the write; catchBind/varHint: end of the enclosing block
	after   int        // catchBind/varHint: start of the range where the binding applies
	name    string     // the variable
	r       recv       // write/catchBind/varHint: what the variable gets
	guard   rawGuard   // pass: the call and argument through which the variable was passed
	bind    rawBind    // closureRebind: visible rebinding applied to the variable
	closure ast.Vertex // closureWrite/closureDerived: closure or arrow-function literal
	srcVar  string     // closureDerived: variable from which name was copied or rebound
}

type rawGuard struct {
	callee  rawCallee
	argPos  int
	argName string
	at      int
}

type eventKind int

const (
	write          eventKind = iota // the variable gets a known receiver
	spoil                           // the variable gets something else or may be rebound
	refSpoil                        // the variable is bound by reference (&, global, static, use (&...))
	pass                            // the variable was passed as a call argument: valid unless parameter is by-reference
	dynamic                         // any variable of the scope may be rebound
	catchBind                       // catch (T $e) { ... }: scoped to the catch block
	varHint                         // inline /** @var T $z */ before a statement: scoped to the block
	closureWrite                    // the variable is assigned a closure or arrow-function literal
	closureRebind                   // the variable is visibly rebound via Closure::bind / ->bindTo / ->call
	closureDerived                  // the variable is assigned a copy or rebind result of a closure literal or variable
	varRead                         // any other read of the variable in its scope
)

func (c *collector) facts() Facts {
	f := Facts{
		Decls:        c.decls,
		Links:        c.links,
		Prefixes:     c.prefixes,
		Imports:      c.imports,
		Namespaces:   c.namespaces,
		NSNames:      c.nsNames,
		TraitAliases: c.traitAliases,
	}
	for _, m := range c.members {
		k := c.classDeclAt(m.at)
		if k == nil || k.key == "" {
			continue
		}
		d := m.decl
		if k.name != "" {
			d.Container = k.name[strings.LastIndex(k.name, `\`)+1:]
		}
		d.Key = MemberKey(memberKinds[d.Kind], k.key, d.Name)
		f.Decls = append(f.Decls, d)
	}
	fl := c.flow()
	for _, s := range c.sites {
		rec := fl.final(s.r)
		if rec.Empty() && s.indirect {
			continue
		}
		if rec.Caller == "" {
			rec.Caller = s.caller
		}
		rec.StaticAccess = s.staticAccess
		rec.Indirect = s.indirect
		rec.MemberScope = s.memberScope
		rec.Levels = fl.levelsAt(s.offset)
		f.Members = append(f.Members, Member{Kind: s.kind, Name: s.name, Receiver: rec, Range: s.at})
	}
	for _, rc := range c.cands {
		callee, ok := fl.callee(rc.callee)
		if !ok {
			continue
		}
		levels := fl.levelsAt(rc.offset)
		if callee.Method != "" {
			if callee.Receiver.Caller == "" {
				callee.Receiver.Caller = rc.caller
			}
			callee.Receiver.Levels = levels
		}
		var rec Receiver
		if rc.kind != CandFunc {
			rec = fl.final(rc.r)
			if rec.Empty() {
				continue
			}
			if rec.Caller == "" {
				rec.Caller = rc.caller
			}
			rec.StaticAccess = rc.staticAccess
			rec.Levels = levels
		}
		f.Candidates = append(f.Candidates, Candidate{
			Callee: callee, ArgPos: rc.argPos, ArgName: rc.argName, Form: rc.form,
			Kind: rc.kind, Target: rc.target, Name: rc.name,
			Receiver: rec, Range: rc.at, Edit: rc.edit, ClassRange: rc.classRange, ClassEdit: rc.classEdit,
		})
	}
	for _, na := range c.namedArgs {
		callee, ok := fl.callee(na.callee)
		if !ok {
			continue
		}
		if callee.Method != "" {
			if callee.Receiver.Caller == "" {
				callee.Receiver.Caller = na.caller
			}
			callee.Receiver.Levels = fl.levelsAt(na.offset)
		}
		f.NamedArgs = append(f.NamedArgs, NamedArg{Callee: callee, Name: na.name, Range: na.at})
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
				s.parent.spoilRef(u.name, s.start)
				s.spoilRef(u.name, s.start)
				s.refImports[u.name] = true
			} else {
				s.imports[u.name] = true
				s.parent.markRead(u.name)
			}
		}
	}
	for _, e := range c.events {
		s := innermost(scopes, e.at)
		switch e.kind {
		case write:
			s.assign(e.name, e.r, e.at, e.end)
		case spoil:
			s.spoil(e.name, e.at)
		case refSpoil:
			s.spoilRef(e.name, e.at)
		case pass:
			g := e.guard
			g.at = e.at
			s.guard(e.name, g)
		case dynamic:
			s.dynamic = true
		case catchBind:
			s.catches = append(s.catches, scopedBind{name: e.name, r: e.r, after: e.after, end: e.end})
		case varHint:
			s.hints = append(s.hints, scopedBind{name: e.name, r: e.r, after: e.after, end: e.end})
		case closureWrite:
			if cs := c.closureScopes[e.closure]; cs != nil {
				s.closureWrite(e.name, cs)
			}
		case closureRebind:
			s.closureRebind(e.name, e.bind)
		case closureDerived:
			if e.closure != nil {
				if cs := c.closureScopes[e.closure]; cs != nil {
					s.closureDerivedLiteral(e.name, cs)
				}
			} else if e.srcVar != "" {
				s.closureDerivedVar(e.name, e.srcVar)
			}
		case varRead:
			s.markRead(e.name)
		}
	}
	// Walk innermost to outermost: propagate derived-variable rebinds within each scope, and propagate reads and
	// rebindings of captured variables from closures and arrow functions up to their enclosing scope.
	for i := len(scopes) - 1; i >= 0; i-- {
		s := scopes[i]
		s.propagateDerivedRebinds()
		if !s.closure || s.parent == nil {
			continue
		}
		for name, b := range s.vars {
			captured := (s.arrow && len(b.writePos) == 0 && !b.ref) || s.imports[name] || s.refImports[name]
			if !captured {
				continue
			}
			if b.hasOtherRead {
				s.parent.markRead(name)
			}
			if len(b.rebinds) > 0 {
				s.parent.closureRebind(name, rawBind{unknown: true})
				s.parent.markRead(name)
			}
		}
	}
	for _, s := range scopes {
		if s.dynamic {
			hasRebind := false
			for _, b := range s.vars {
				if len(b.rebinds) > 0 {
					hasRebind = true
					break
				}
			}
			if hasRebind {
				for _, b := range s.vars {
					for _, cs := range b.closureWrites {
						cs.unknown = true
					}
				}
			}
		}
		for _, b := range s.vars {
			if len(b.rebinds) == 0 || len(b.closureWrites) == 0 {
				continue
			}
			if s.opaque || s.dynamic || b.ref || len(b.writePos) != 1 || len(b.closureWrites) != 1 {
				for _, cs := range b.closureWrites {
					cs.unknown = true
				}
				continue
			}
			cs := b.closureWrites[0]
			for _, rb := range b.rebinds {
				if rb.unknown {
					cs.unknown = true
				} else {
					cs.rawBinds = append(cs.rawBinds, rb)
				}
			}
			if len(b.guards) > 0 {
				cs.bindGuards = append(cs.bindGuards, b.guards...)
			}
			if b.hasOtherRead {
				cs.lexical = true
			}
		}
	}
	return &flow{
		scopes:     scopes,
		busy:       map[*binding]bool{},
		busyGuard:  map[*binding]bool{},
		busyLevel:  map[*scope]bool{},
		classKeyAt: c.classKeyAt,
	}
}

// flow resolves receivers whose base is a variable or a closure-dependent base by the scopes; with no scopes, no
// variable is known.
type flow struct {
	scopes     []*scope
	busy       map[*binding]bool // bindings being resolved: a write that reads its own variable gives nothing
	busyGuard  map[*binding]bool // bindings whose guards are being resolved: break self-reference like `$x->m($x)`
	busyLevel  map[*scope]bool   // closure scopes whose bindings are being resolved: break self-reference
	classKeyAt func(int) string
}

// levelsAt returns the chain of enclosing closures at byte offset at, from innermost to outermost, skipping closures
// that neither change `$this` nor rebind class scope.
func (f *flow) levelsAt(at int) []Level {
	if f.scopes == nil {
		return nil
	}
	var chain []Level
	for s := innermost(f.scopes, at); s != nil; s = s.parent {
		if s.opaque || !s.closure {
			break
		}
		if f.busyLevel[s] {
			chain = append(chain, Level{Static: s.staticClosure, Unknown: true})
			continue
		}
		f.busyLevel[s] = true
		lv := Level{Static: s.staticClosure, Lexical: s.lexical, Unknown: s.unknown}
		if !lv.Unknown {
			if len(s.rawBinds) > 0 {
				for _, rb := range s.rawBinds {
					if rb.unknown {
						lv.Unknown = true
						lv.Binds = nil
						break
					}
					b := Bind{NoThis: rb.noThis, Keep: rb.keep, NoScope: rb.noScope, FromThis: rb.fromThis}
					if !rb.noThis {
						b.This = f.final(rb.thisR)
					}
					if !rb.keep && !rb.noScope && !rb.fromThis {
						b.Scope = f.final(rb.scopeR)
					}
					lv.Binds = append(lv.Binds, b)
				}
				if !lv.Unknown && len(s.bindGuards) > 0 {
					for _, rg := range s.bindGuards {
						callee, ok := f.callee(rg.callee)
						if !ok {
							lv.Unknown = true
							lv.Binds = nil
							lv.Guards = nil
							break
						}
						g := Guard{Callee: callee, ArgPos: rg.argPos, ArgName: rg.argName}
						if !hasGuard(lv.Guards, g) {
							lv.Guards = append(lv.Guards, g)
						}
					}
				}
			} else if s.closureArg != nil {
				if callee, ok := f.callee(s.closureArg.callee); ok {
					g := Guard{Callee: callee, ArgPos: s.closureArg.argPos, ArgName: s.closureArg.argName}
					lv.Arg = &g
				}
			}
		}
		delete(f.busyLevel, s)
		if lv.Static || lv.Unknown || lv.Arg != nil || len(lv.Binds) > 0 {
			chain = append(chain, lv)
		}
	}
	return chain
}

// final is the receiver r with its variable or closure-dependent base resolved; empty when it is not known.
func (f *flow) final(r recv) Receiver {
	if r.base != BaseClasses {
		caller := r.caller
		if caller == "" && f.classKeyAt != nil {
			caller = f.classKeyAt(r.at)
		}
		levels := f.levelsAt(r.at)
		if len(levels) == 0 {
			if r.base == BaseParent {
				if len(r.classes) == 0 {
					return Receiver{}
				}
				return Receiver{Classes: r.classes, Caller: caller, Parent: r.parent, Steps: r.steps}
			}
			if caller == "" {
				return Receiver{}
			}
			return Receiver{Classes: []string{caller}, Caller: caller, Steps: r.steps}
		}
		return Receiver{
			Base:    r.base,
			Classes: r.classes,
			Levels:  levels,
			Caller:  caller,
			Parent:  r.parent,
			Steps:   r.steps,
		}
	}
	if r.v == "" {
		if len(r.classes) == 0 && r.fn == "" {
			return Receiver{}
		}
		return Receiver{
			Classes:    r.classes,
			DocClasses: r.docClasses,
			Func:       r.fn,
			Fallback:   r.fallback,
			Caller:     r.caller,
			Parent:     r.parent,
			Steps:      r.steps,
		}
	}
	if f.scopes == nil {
		return Receiver{}
	}
	b := innermost(f.scopes, r.at).typeOf(f, r.v, r.at)
	if b.Empty() {
		return Receiver{}
	}
	if b.Caller == "" {
		b.Caller = r.caller
	}
	if len(r.steps) == 0 {
		return b
	}
	b.Steps = append(slices.Clone(b.Steps), r.steps...)
	return b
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
	return Callee{Receiver: rec, Method: rc.method, Static: rc.static}, true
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

// classDeclAt is the class-like whose scope the code at offset at runs in: the innermost class-like containing at,
// unless a named function declared inside it contains at, which runs with no class scope; nil then and outside one.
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
	clsStart := c.classes[best].start
	for _, f := range c.funcs {
		if f.start <= at && at < f.end && f.start >= clsStart {
			return nil
		}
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

// blockHints records inline `/** @var T $z */` comments standing right before statements of stmts, scoped to the
// enclosing block.
func (c *collector) blockHints(stmts []ast.Vertex, block *position.Position) {
	if block == nil {
		return
	}
	for _, st := range stmts {
		c.stmtHint(st, block.EndPos)
	}
}

func (c *collector) stmtHint(st ast.Vertex, blockEnd int) {
	if st == nil {
		return
	}
	p := st.GetPosition()
	if p == nil {
		return
	}
	pd := c.collectDoc(st, false)
	if pd == nil {
		return
	}
	selfClass := c.classKeyAt(p.StartPos)
	for _, tag := range pd.varTags() {
		cs := classesOf(c.types(nil, tag.typ, p.StartPos), selfClass)
		if len(cs) == 0 {
			continue
		}
		after := p.StartPos
		if fe, ok := st.(*ast.StmtForeach); ok && fe.AmpersandTkn == nil && variable(fe.Var) == tag.name {
			if vp := fe.Var.GetPosition(); vp != nil {
				after = vp.EndPos
			}
		}
		c.events = append(c.events, event{
			kind:  varHint,
			at:    p.StartPos,
			after: after,
			end:   blockEnd,
			name:  tag.name,
			r:     recv{classes: cs, caller: selfClass},
		})
	}
}

func (c *collector) StmtStmtList(n *ast.StmtStmtList) { c.blockHints(n.Stmts, n.Position) }
func (c *collector) StmtTry(n *ast.StmtTry) {
	c.collectDoc(n, false)
	c.blockHints(n.Stmts, n.Position)
}
func (c *collector) StmtFinally(n *ast.StmtFinally) {
	c.collectDoc(n, false)
	c.blockHints(n.Stmts, n.Position)
}
func (c *collector) StmtCase(n *ast.StmtCase) {
	c.collectDoc(n, false)
	c.blockHints(n.Stmts, n.Position)
}
func (c *collector) StmtDefault(n *ast.StmtDefault) {
	c.collectDoc(n, false)
	c.blockHints(n.Stmts, n.Position)
}
func (c *collector) StmtExpression(n *ast.StmtExpression) { c.collectDoc(n, false) }
func (c *collector) StmtReturn(n *ast.StmtReturn)         { c.collectDoc(n, false) }
func (c *collector) StmtEcho(n *ast.StmtEcho)             { c.collectDoc(n, false) }
func (c *collector) StmtThrow(n *ast.StmtThrow)           { c.collectDoc(n, false) }
func (c *collector) StmtSwitch(n *ast.StmtSwitch)         { c.collectDoc(n, false) }
func (c *collector) StmtStatic(n *ast.StmtStatic)         { c.collectDoc(n, false) }
func (c *collector) StmtBreak(n *ast.StmtBreak)           { c.collectDoc(n, false) }
func (c *collector) StmtContinue(n *ast.StmtContinue)     { c.collectDoc(n, false) }
func (c *collector) StmtGoto(n *ast.StmtGoto)             { c.collectDoc(n, false) }

func (c *collector) StmtIf(n *ast.StmtIf) {
	c.collectDoc(n, false)
	if _, list := n.Stmt.(*ast.StmtStmtList); !list && n.Position != nil {
		c.stmtHint(n.Stmt, n.Position.EndPos)
	}
}
func (c *collector) StmtElse(n *ast.StmtElse) {
	c.collectDoc(n, false)
	if _, list := n.Stmt.(*ast.StmtStmtList); !list && n.Position != nil {
		c.stmtHint(n.Stmt, n.Position.EndPos)
	}
}
func (c *collector) StmtElseIf(n *ast.StmtElseIf) {
	c.collectDoc(n, false)
	if _, list := n.Stmt.(*ast.StmtStmtList); !list && n.Position != nil {
		c.stmtHint(n.Stmt, n.Position.EndPos)
	}
}
func (c *collector) StmtFor(n *ast.StmtFor) {
	c.collectDoc(n, false)
	if _, list := n.Stmt.(*ast.StmtStmtList); !list && n.Position != nil {
		c.stmtHint(n.Stmt, n.Position.EndPos)
	}
}
func (c *collector) StmtWhile(n *ast.StmtWhile) {
	c.collectDoc(n, false)
	if _, list := n.Stmt.(*ast.StmtStmtList); !list && n.Position != nil {
		c.stmtHint(n.Stmt, n.Position.EndPos)
	}
}
func (c *collector) StmtDo(n *ast.StmtDo) {
	c.collectDoc(n, false)
	if _, list := n.Stmt.(*ast.StmtStmtList); !list && n.Position != nil {
		c.stmtHint(n.Stmt, n.Position.EndPos)
	}
}

// The traversal visits a node before its children: a namespace statement before the code it covers.
func (c *collector) StmtNamespace(n *ast.StmtNamespace) {
	name := ""
	if nm, ok := n.Name.(*ast.Name); ok {
		name = joinParts(nm.Parts)
		c.skip[nm] = true
		if nm.Position != nil {
			c.namespaces = append(c.namespaces, c.lines.span(nm.Position))
		}
	}
	c.nsID++
	if name != "" {
		c.nsNames = append(c.nsNames, NSName{NS: c.nsID, Name: name})
	}
	c.ns = nsresolver.NewNamespace(name)
	c.explicitAliases = map[string]map[string]bool{}
}

func (c *collector) StmtClass(n *ast.StmtClass) {
	if len(n.Args) > 0 {
		c.callGuards(rawCallee{}, false, n.Args)
		if n.Name == nil && n.Position != nil {
			cls := anonClassKey(c.fileTag, n.Position.StartPos)
			caller := c.classKeyAt(n.Position.StartPos)
			callee := rawCallee{r: recv{classes: []string{cls}, caller: caller}, method: "__construct", static: true}
			c.recordNamedArgs(callee, caller, n.Args)
		}
	}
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
	rels := c.relations(RelImplements, n.Implements, n.Position)
	if n.Type != nil {
		rels = append(rels, Relation{Kind: RelImplements, Target: classKey("BackedEnum")})
	} else {
		rels = append(rels, Relation{Kind: RelImplements, Target: classKey("UnitEnum")})
	}
	c.class(n, n.Name, agentlsp.KindEnum, startOf(n.OpenCurlyBracketTkn), rels)
}

// class records a class-like with the classes and interfaces it extends and implements; the traits it uses come
// with its use statements.
func (c *collector) class(n ast.Vertex, name ast.Vertex, kind agentlsp.Kind, body int, rels []Relation) {
	p := n.GetPosition()
	if p == nil {
		c.noPosition = true
		return
	}
	decl := classDecl{start: p.StartPos, end: p.EndPos, kind: kind, decl: -1}
	if kind == agentlsp.KindClass && len(rels) > 0 && rels[0].Kind == RelExtends {
		decl.parent = rels[0].Target
	}
	if d, ok := c.declaration(kind, name, n, body); ok {
		decl.name = c.qualify(d.Name)
		decl.key = classKey(decl.name)
		d.Key = decl.key
		d.Relations = rels
		decl.decl = len(c.decls)
		c.decls = append(c.decls, d)
	} else if kind == agentlsp.KindClass && name == nil {
		decl.key = anonClassKey(c.fileTag, p.StartPos)
		r := c.lines.span(p)
		d := Decl{
			Key:       decl.key,
			Kind:      kind,
			NS:        c.nsID,
			NameRange: Range{Start: r.Start, End: r.Start},
			Range:     r,
			Relations: rels,
		}
		decl.decl = len(c.decls)
		c.decls = append(c.decls, d)
	}
	c.classes = append(c.classes, decl)
	c.collectDoc(n, true)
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

func (c *collector) setParamDoc(params []ast.Vertex, pd *parsedDoc) {
	if pd == nil || len(pd.tags) == 0 {
		return
	}
	for _, p := range params {
		c.paramDoc[p] = pd
	}
}

func hasModifier(mods []ast.Vertex, want string) bool {
	for _, m := range mods {
		if Fold(identName(m)) == Fold(want) {
			return true
		}
	}
	return false
}

func (c *collector) StmtClassMethod(n *ast.StmtClassMethod) {
	pd := c.collectDoc(n, true)
	body := -1 // a method without a body: its signature is its whole text
	if n.Position != nil {
		body = n.Position.EndPos
	}
	list, hasBody := n.Stmt.(*ast.StmtStmtList)
	if hasBody {
		body = startOf(list.OpenCurlyBracketTkn)
	}
	if d := c.member(agentlsp.KindMethod, n.Name, n, body); d != nil {
		d.Relations = c.types(n.ReturnType, pd.docType("return", ""), n.Position.StartPos)
		if hasModifier(n.Modifiers, "abstract") || !hasBody {
			d.Relations = append(d.Relations, Relation{Kind: RelAbstract})
		}
		if hasModifier(n.Modifiers, "private") {
			d.Relations = append(d.Relations, Relation{Kind: RelPrivate})
		}
		d.Params = c.declParams(n.Params, pd, n.Position.StartPos)
		c.setParamDoc(n.Params, pd)
	}
	c.scope(n, &scope{})
}

func (c *collector) StmtFunction(n *ast.StmtFunction) {
	if p := n.GetPosition(); p != nil {
		c.funcs = append(c.funcs, funcDecl{start: p.StartPos, end: p.EndPos})
	}
	pd := c.collectDoc(n, true)
	if d, ok := c.declaration(agentlsp.KindFunc, n.Name, n, startOf(n.OpenCurlyBracketTkn)); ok {
		d.Key = functionKey(c.qualify(d.Name))
		d.Relations = c.types(n.ReturnType, pd.docType("return", ""), n.Position.StartPos)
		d.Params = c.declParams(n.Params, pd, n.Position.StartPos)
		c.decls = append(c.decls, d)
		c.setParamDoc(n.Params, pd)
	}
	c.scope(n, &scope{})
	c.blockHints(n.Stmts, n.Position)
}

func (c *collector) ExprArrowFunction(n *ast.ExprArrowFunction) {
	c.collectDoc(n, true)
	s := &scope{arrow: true, closure: true, staticClosure: n.StaticTkn != nil}
	if rb, ok := c.closureBind[n]; ok {
		if rb.unknown {
			s.unknown = true
		} else {
			s.rawBinds = []rawBind{rb}
		}
	} else if g, ok := c.closureCall[n]; ok {
		s.closureArg = &g
	}
	c.closureScopes[n] = s
	c.scope(n, s)
}

func (c *collector) ExprClosure(n *ast.ExprClosure) {
	c.collectDoc(n, true)
	s := &scope{imports: map[string]bool{}, refImports: map[string]bool{}, closure: true, staticClosure: n.StaticTkn != nil}
	if rb, ok := c.closureBind[n]; ok {
		if rb.unknown {
			s.unknown = true
		} else {
			s.rawBinds = []rawBind{rb}
		}
	} else if g, ok := c.closureCall[n]; ok {
		s.closureArg = &g
	}
	for _, u := range n.Uses {
		if use, ok := u.(*ast.ExprClosureUse); ok {
			c.ignoreVarRead[use.Var] = true
			s.uses = append(s.uses, closureUse{name: variable(use.Var), byRef: use.AmpersandTkn != nil})
		}
	}
	c.closureScopes[n] = s
	c.scope(n, s)
	c.blockHints(n.Stmts, n.Position)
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
	pd := c.collectDoc(n, false)
	name := variable(n.Var)
	if name == "" || n.Position == nil {
		c.spoilTarget(n.Var)
		return
	}
	c.ignoreVarRead[n.Var] = true
	switch rhs := unbracket(n.Expr).(type) {
	case *ast.ExprClosure, *ast.ExprArrowFunction:
		c.event(n, event{kind: closureWrite, name: name, closure: rhs})
	default:
		root, chained := c.rebindChainRoot(rhs)
		if chained {
			switch root.(type) {
			case *ast.ExprClosure, *ast.ExprArrowFunction:
				c.event(n, event{kind: closureDerived, name: name, closure: root})
			case *ast.ExprVariable:
				if v := variable(root); v != "" && !superglobals[v] {
					c.event(n, event{kind: closureDerived, name: name, srcVar: v})
				}
			}
		} else if v := variable(rhs); v != "" && !superglobals[v] {
			c.event(n, event{kind: closureDerived, name: name, srcVar: v})
		}
	}
	r := c.recv(n.Expr)
	// `/** @var T $x */` or `/** @var T */` right before the assignment states what it gives.
	selfClass := c.classKeyAt(n.Position.StartPos)
	if cs := classesOf(c.types(nil, pd.docType("var", name), n.Position.StartPos),
		selfClass); len(cs) > 0 {
		r = recv{classes: cs, caller: selfClass}
	}
	if r.known() {
		c.event(n, event{kind: write, name: name, r: r})
	} else {
		c.event(n, event{kind: spoil, name: name})
	}
}

// `$a = &$b` binds both names to one value.
func (c *collector) ExprAssignReference(n *ast.ExprAssignReference) {
	c.refTarget(n.Var)
	c.refTarget(n.Expr)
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
func (c *collector) StmtStaticVar(n *ast.StmtStaticVar)               { c.refTarget(n.Var) }

func (c *collector) StmtCatch(n *ast.StmtCatch) {
	c.collectDoc(n, false)
	c.blockHints(n.Stmts, n.Position)
	if n.Var == nil {
		return
	}
	c.ignoreVarRead[n.Var] = true
	name := variable(n.Var)
	vp := n.Var.GetPosition()
	if name == "" || n.Position == nil || vp == nil {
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
	r := recv{classes: classes, caller: c.classKeyAt(vp.StartPos)}
	c.event(n.Var, event{kind: write, name: name, r: r})
	c.events = append(c.events, event{
		kind:  catchBind,
		at:    vp.StartPos,
		after: vp.EndPos,
		end:   n.Position.EndPos,
		name:  name,
		r:     r,
	})
}

func (c *collector) ExprArrayItem(n *ast.ExprArrayItem) {
	if n.AmpersandTkn != nil {
		c.refTarget(n.Val)
	}
}

func (c *collector) StmtForeach(n *ast.StmtForeach) {
	c.collectDoc(n, false)
	c.spoilTarget(n.Key)
	if n.AmpersandTkn != nil {
		c.refTarget(n.Var)
	} else {
		c.spoilTarget(n.Var)
	}
	if _, list := n.Stmt.(*ast.StmtStmtList); !list && n.Position != nil {
		c.stmtHint(n.Stmt, n.Position.EndPos)
	}
}

func (c *collector) StmtGlobal(n *ast.StmtGlobal) {
	c.collectDoc(n, false)
	for _, v := range n.Vars {
		c.refTarget(v)
	}
}

func (c *collector) StmtUnset(n *ast.StmtUnset) {
	c.collectDoc(n, false)
	for _, v := range n.Vars {
		c.spoilTarget(v)
	}
}

// A variable variable `$$n` may name any variable of its scope; a plain variable read outside write/rebind targets
// marks that the variable is read (so a rebound closure variable also runs lexically).
func (c *collector) ExprVariable(n *ast.ExprVariable) {
	if _, ok := n.Name.(*ast.Identifier); !ok {
		c.event(n, event{kind: dynamic})
		return
	}
	if !c.ignoreVarRead[n] {
		if name := variable(n); name != "" && !superglobals[name] {
			c.event(n, event{kind: varRead, name: name})
		}
	}
}

// eval and include run code in the current scope: it may write any of its variables.
func (c *collector) ExprEval(n *ast.ExprEval)               { c.event(n, event{kind: dynamic}) }
func (c *collector) ExprInclude(n *ast.ExprInclude)         { c.event(n, event{kind: dynamic}) }
func (c *collector) ExprIncludeOnce(n *ast.ExprIncludeOnce) { c.event(n, event{kind: dynamic}) }
func (c *collector) ExprRequire(n *ast.ExprRequire)         { c.event(n, event{kind: dynamic}) }
func (c *collector) ExprRequireOnce(n *ast.ExprRequireOnce) { c.event(n, event{kind: dynamic}) }

// callGuards records a pass guard for each plain variable argument `$x` (not `...$x`, not `$x->p`, not `$x[0]`) and
// associates closure/arrow-function arguments with the call for `@param-closure-this` resolution; when the callee or
// positional index is unknown, plain variable arguments are spoiled.
func (c *collector) callGuards(callee rawCallee, hasCallee bool, args []ast.Vertex) {
	spread := false
	for i, a := range args {
		arg, ok := a.(*ast.Argument)
		if !ok {
			continue
		}
		if arg.VariadicTkn != nil {
			spread = true
			continue
		}
		e := unbracket(arg.Expr)
		switch e.(type) {
		case *ast.ExprClosure, *ast.ExprArrowFunction:
			if hasCallee {
				if arg.Name != nil {
					if argName := identName(arg.Name); argName != "" {
						c.closureCall[e] = rawGuard{callee: callee, argPos: -1, argName: argName}
					}
				} else if !spread {
					c.closureCall[e] = rawGuard{callee: callee, argPos: i}
				}
			}
			continue
		}
		v := variable(e)
		if v == "" {
			continue
		}
		if arg.AmpersandTkn != nil {
			c.event(e, event{kind: refSpoil, name: v})
			continue
		}
		if !hasCallee {
			c.event(e, event{kind: spoil, name: v})
			continue
		}
		if arg.Name != nil {
			argName := identName(arg.Name)
			if argName == "" {
				c.event(e, event{kind: spoil, name: v})
				continue
			}
			c.event(e, event{kind: pass, name: v, guard: rawGuard{callee: callee, argPos: -1, argName: argName}})
			continue
		}
		if spread {
			c.event(e, event{kind: spoil, name: v})
			continue
		}
		c.event(e, event{kind: pass, name: v, guard: rawGuard{callee: callee, argPos: i}})
	}
}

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
		c.callGuards(rawCallee{}, false, n.Args)
		return
	}
	if len(parts) == 0 {
		c.callGuards(rawCallee{}, false, n.Args)
		return
	}
	skipCandidates := false
	if part, ok := parts[len(parts)-1].(*ast.NamePart); ok {
		fnName := Fold(string(part.Value))
		switch fnName {
		case "extract":
			c.event(n, event{kind: dynamic})
		case "parse_str", "mb_parse_str":
			if len(n.Args) < 2 || spreads(n.Args) {
				c.event(n, event{kind: dynamic})
			}
		case "define":
			if len(parts) == 1 {
				c.define(n)
				skipCandidates = true
			}
		default:
			if unqualOrGlobal {
				if handle, ok := stringNameCalls[fnName]; ok {
					handle(c, n.Args)
					skipCandidates = true
				}
			}
		}
	}
	if len(n.Args) == 0 {
		return
	}
	key, fallback := c.resolveName(n.Function, functionRef)
	if key == "" {
		c.callGuards(rawCallee{}, false, n.Args)
		return
	}
	callee := rawCallee{fn: key, fallback: fallback}
	c.callGuards(callee, true, n.Args)
	c.recordNamedArgs(callee, "", n.Args)
	if !skipCandidates {
		c.callCandidates(callee, n.Args)
	}
}

func (c *collector) ExprNew(n *ast.ExprNew) {
	if len(n.Args) == 0 {
		return
	}
	if cls := c.classKeyOf(n.Class, n.Position); cls != "" {
		caller := ""
		if n.Position != nil {
			caller = c.classKeyAt(n.Position.StartPos)
		}
		callee := rawCallee{r: recv{classes: []string{cls}, caller: caller}, method: "__construct", static: true}
		c.callGuards(callee, true, n.Args)
		c.recordNamedArgs(callee, caller, n.Args)
		c.callCandidates(callee, n.Args)
		return
	}
	c.callGuards(rawCallee{}, false, n.Args)
}

func (c *collector) Attribute(n *ast.Attribute) {
	if len(n.Args) == 0 {
		return
	}
	if cls := c.classKeyOf(n.Name, n.Position); cls != "" {
		caller := ""
		if n.Position != nil {
			caller = c.classKeyAt(n.Position.StartPos)
		}
		callee := rawCallee{r: recv{classes: []string{cls}, caller: caller}, method: "__construct", static: true}
		c.recordNamedArgs(callee, caller, n.Args)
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
func (c *collector) spoilTarget(target ast.Vertex) { c.markTarget(target, spoil) }

// refTarget marks every variable in target as bound by reference, disabling catch and inline `@var` bindings too.
func (c *collector) refTarget(target ast.Vertex) { c.markTarget(target, refSpoil) }

func (c *collector) markTarget(target ast.Vertex, kind eventKind) {
	switch t := target.(type) {
	case *ast.ExprVariable:
		c.ignoreVarRead[t] = true
		if _, ok := t.Name.(*ast.Identifier); !ok {
			c.event(t, event{kind: dynamic})
		} else if name := variable(t); name != "" {
			c.event(t, event{kind: kind, name: name})
		}
	case *ast.ExprList:
		c.markItems(t.Items, kind)
	case *ast.ExprArray:
		c.markItems(t.Items, kind)
	}
}

func (c *collector) markItems(items []ast.Vertex, kind eventKind) {
	for _, item := range items {
		if it, ok := item.(*ast.ExprArrayItem); ok {
			c.markTarget(it.Val, kind)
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
	start, end    int // the byte range of the scope's node
	parent        *scope
	opaque        bool            // no variable is known: the file's top level, a class-like body or promoted property hooks
	arrow         bool            // an arrow function sees every variable of its parent it does not write
	closure       bool            // closure or arrow function: `$this` and scope depend on rebinding / `@param-closure-this`
	staticClosure bool            // `static function` / `static fn`: no `$this`
	closureArg    *rawGuard       // non-nil when directly passed as an argument to a known call
	rawBinds      []rawBind       // visible rebindings of this closure literal
	bindGuards    []rawGuard      // pass-by-reference guards on the variable holding this literal when rawBinds is non-empty
	lexical       bool            // with rawBinds: the literal also runs as written (its variable has other uses)
	unknown       bool            // a rebinding is visible but the literal it rebinds is not provable
	uses          []closureUse    // a closure's `use` list
	imports       map[string]bool // a closure sees the variables of its parent it imports by value with `use`
	refImports    map[string]bool // variables imported by reference with `use (&...)`
	dynamic       bool            // something in the scope may write any of its variables
	vars          map[string]*binding
	catches       []scopedBind
	hints         []scopedBind
}

type closureUse struct {
	name  string
	byRef bool
}

// scopedBind is a catch or inline `@var` binding valid for uses of name in [after, end).
type scopedBind struct {
	name       string
	r          recv
	after, end int
}

// binding is what the scope's writes say about a variable.
type binding struct {
	writes          []recv
	writePos        []int      // start offset of every write or spoil in this scope
	guards          []rawGuard // calls that received the variable as an argument
	closureWrites   []*scope   // closure/arrow-function literals assigned to this variable in this scope
	rebinds         []rawBind  // visible rebindings on this variable in this scope
	derivedClosures []*scope   // closure literals whose rebind result was assigned to this variable
	derivedVars     []string   // variables copied or rebound into this variable
	hasOtherRead    bool       // variable is read in this scope outside write targets and rebind targets
	first           int        // the start of the first write
	after           int        // the variable holds what its writes give only after this byte offset: the end of the first write
	bad             bool       // some write gives an unknown receiver, or the variable may be rebound
	ref             bool       // bound by reference (`&`, `global`, `static`, `use (&...)`): disables catch and `@var` hints too
}

func (s *scope) closureWrite(name string, cs *scope) {
	if name == "" {
		return
	}
	b := s.binding(name)
	b.closureWrites = append(b.closureWrites, cs)
}

func (s *scope) closureRebind(name string, rb rawBind) {
	if name == "" {
		return
	}
	b := s.binding(name)
	b.rebinds = append(b.rebinds, rb)
}

func (s *scope) closureDerivedLiteral(name string, cs *scope) {
	if name == "" {
		return
	}
	b := s.binding(name)
	b.derivedClosures = append(b.derivedClosures, cs)
}

func (s *scope) closureDerivedVar(name, src string) {
	if name == "" || src == "" || name == src {
		return
	}
	b := s.binding(name)
	if !slices.Contains(b.derivedVars, src) {
		b.derivedVars = append(b.derivedVars, src)
	}
}

// propagateDerivedRebinds marks any closure literal or source variable whose rebound copy or alias is visibly rebound
// in this scope as having an unknown rebinding.
func (s *scope) propagateDerivedRebinds() {
	var queue []string
	seen := map[string]bool{}
	for name, b := range s.vars {
		if len(b.rebinds) > 0 && (len(b.derivedClosures) > 0 || len(b.derivedVars) > 0) {
			queue = append(queue, name)
			seen[name] = true
		}
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		b := s.vars[name]
		if b == nil {
			continue
		}
		for _, cs := range b.derivedClosures {
			cs.unknown = true
		}
		for _, src := range b.derivedVars {
			s.closureRebind(src, rawBind{unknown: true})
			if !seen[src] {
				seen[src] = true
				queue = append(queue, src)
			}
		}
	}
}

func (s *scope) markRead(name string) {
	if name == "" {
		return
	}
	s.binding(name).hasOtherRead = true
}

func (s *scope) assign(name string, r recv, at, end int) {
	b := s.binding(name)
	if len(b.writes) == 0 {
		b.first, b.after = at, end
	} else if at < b.first {
		b.first, b.after = at, end
	}
	b.writes = append(b.writes, r)
	b.writePos = append(b.writePos, at)
}

func (s *scope) spoil(name string, at int) {
	if name == "" {
		return
	}
	b := s.binding(name)
	b.bad = true
	b.writePos = append(b.writePos, at)
}

func (s *scope) spoilRef(name string, at int) {
	if name == "" {
		return
	}
	b := s.binding(name)
	b.bad = true
	b.ref = true
	b.writePos = append(b.writePos, at)
}

func (s *scope) guard(name string, g rawGuard) {
	if name == "" {
		return
	}
	b := s.binding(name)
	b.guards = append(b.guards, g)
}

func (s *scope) binding(name string) *binding {
	b, ok := s.vars[name]
	if !ok {
		b = &binding{}
		s.vars[name] = b
	}
	return b
}

func (b *binding) hasWriteIn(lo, hi int, strictLo bool) bool {
	if b == nil {
		return false
	}
	for _, pos := range b.writePos {
		if (pos > lo || !strictLo && pos == lo) && pos < hi {
			return true
		}
	}
	return false
}

func innermostBind(binds []scopedBind, name string, at int) *scopedBind {
	var best *scopedBind
	for i := range binds {
		b := &binds[i]
		if b.name == name && b.after <= at && at < b.end && (best == nil || b.after >= best.after) {
			best = b
		}
	}
	return best
}

func hasGuard(guards []Guard, g Guard) bool {
	want := g.String()
	for _, existing := range guards {
		if existing.String() == want {
			return true
		}
	}
	return false
}

// typeOf is the receiver of variable name at byte offset at, resolved by f; empty when it is not known. An opaque
// scope (the file's top level, a class-like body or promoted property hooks) never knows a variable.
func (s *scope) typeOf(f *flow, name string, at int) Receiver {
	if s.opaque || s.dynamic {
		return Receiver{}
	}
	b := s.vars[name]
	if b != nil && b.ref {
		return Receiver{}
	}
	var base Receiver
	var guardList []rawGuard
	switch {
	case innermostBind(s.hints, name, at) != nil && !b.hasWriteIn(innermostBind(s.hints, name, at).after, at, true):
		base = f.final(innermostBind(s.hints, name, at).r)
		if b != nil {
			guardList = b.guards
		}
	case innermostBind(s.catches, name, at) != nil && !b.hasWriteIn(innermostBind(s.catches, name, at).after, innermostBind(s.catches, name, at).end, false):
		cb := innermostBind(s.catches, name, at)
		base = f.final(cb.r)
		if b != nil {
			for _, g := range b.guards {
				if cb.after <= g.at && g.at < cb.end {
					guardList = append(guardList, g)
				}
			}
		}
	case b == nil || len(b.writes) == 0 && !b.bad:
		if s.parent != nil && (s.arrow || s.imports[name]) {
			base = s.parent.typeOf(f, name, at)
			if b != nil {
				guardList = b.guards
			}
		}
	default:
		if b.bad || at < b.after || f.busy[b] {
			return Receiver{}
		}
		f.busy[b] = true
		var encoded string
		for i, w := range b.writes {
			r := f.final(w)
			enc := r.String()
			if enc == "" || i > 0 && enc != encoded {
				delete(f.busy, b)
				return Receiver{}
			}
			base, encoded = r, enc
		}
		delete(f.busy, b)
		guardList = b.guards
	}
	if base.Empty() || len(guardList) == 0 {
		return base
	}
	if b != nil && f.busyGuard[b] {
		return base
	}
	if b != nil {
		f.busyGuard[b] = true
		defer delete(f.busyGuard, b)
	}
	guards := slices.Clone(base.Guards)
	for _, rg := range guardList {
		callee, ok := f.callee(rg.callee)
		if !ok {
			return Receiver{}
		}
		g := Guard{Callee: callee, ArgPos: rg.argPos, ArgName: rg.argName}
		if !hasGuard(guards, g) {
			guards = append(guards, g)
		}
	}
	base.Guards = guards
	return base
}
