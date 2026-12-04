package facts

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/VKCOM/php-parser/pkg/ast"
	"github.com/VKCOM/php-parser/pkg/position"

	agentlsp "github.com/hakastein/agent-lsp"
)

// Relation ties a declaration to a class-like or records trait adaptation / modifiers: a class-like to the traits it
// uses, the classes or interfaces it extends, the interfaces it implements, and its trait insteadof/as rules; a
// function or method to the classes it returns (RelType for native or unconstrained PHPDoc, RelDocType for PHPDoc
// narrowing a native type, RelAbstract when abstract or bodyless, RelPrivate when private); a property or class
// constant to the classes of its type (and RelPrivate when private). Target is the key of the class-like, Static (the
// class of the receiver), Self (the class-like that uses the trait), a member key (RelTraitExclude), or a TraitAlias
// value (RelTraitAlias).
type Relation struct {
	Kind   string // RelTrait, RelExtends, RelImplements, RelType, RelDocType, RelAbstract, RelPrivate, RelTraitExclude or RelTraitAlias
	Target string
}

// The kinds of relations.
const (
	RelTrait        = "t"
	RelExtends      = "e"
	RelImplements   = "i"
	RelType         = "r"
	RelDocType      = "d"
	RelAbstract     = "b"
	RelPrivate      = "v"
	RelTraitExclude = "x"
	RelTraitAlias   = "a"
)

// Special type targets alongside class-like keys (`c:...`):
//   - Static: `static` or `$this` in PHPDoc (the class of the receiver, or enclosing class for `parent::`)
//   - Self: `self` in a trait (the class-like that uses the trait)
//   - Iterable / Callable: native compatibility constraints (accept Traversable / Closure or __invoke in PHPDoc)
const (
	Static   = "static"
	Self     = "self"
	Iterable = "iterable"
	Callable = "callable"
)

// TraitAlias encodes a RelTraitAlias target: alias name (lower case) mapped to an optional trait key and original
// method name (lower case). ParseTraitAlias decodes it.
func TraitAlias(alias, trait, orig string) string {
	alias, orig = strings.ToLower(alias), strings.ToLower(orig)
	if trait == "" {
		return alias + "=" + orig
	}
	return alias + "=" + MemberKey(MemberMethod, trait, orig)
}

// ParseTraitAlias decodes a RelTraitAlias target written by TraitAlias.
func ParseTraitAlias(target string) (alias, trait, orig string) {
	alias, rhs, ok := strings.Cut(target, "=")
	if !ok {
		return "", "", ""
	}
	if IsMemberKey(rhs) {
		_, trait, orig = SplitMemberKey(rhs)
		return alias, trait, orig
	}
	return alias, "", rhs
}

// Step is one member access in a receiver chain: a method call (its return type), a property fetch (its type), or a
// class constant / enum case fetch (its type). Static is true for `::` accesses and false for `->`/`?->`.
type Step struct {
	Kind   string // MemberMethod, MemberProperty or MemberConst
	Name   string // lower case for MemberMethod
	Static bool
}

// Guard is a condition on a variable receiver: the variable was passed as argument ArgPos (or named ArgName) to
// Callee, so the receiver holds only when Callee resolves and that parameter is not by-reference.
type Guard struct {
	Callee  Callee
	ArgPos  int    // 0-based for positional arguments, -1 for named arguments
	ArgName string // non-empty for named arguments
}

func (g Guard) String() string {
	cs := g.Callee.String()
	if cs == "" {
		return ""
	}
	if g.ArgName != "" {
		return cs + "@" + g.ArgName
	}
	return cs + "#" + strconv.Itoa(g.ArgPos)
}

func parseGuard(s string) (Guard, bool) {
	closeIdx := strings.LastIndexAny(s, "]}>")
	sep := strings.LastIndexAny(s, "#@")
	if sep <= closeIdx || sep <= 0 || sep+1 >= len(s) {
		return Guard{}, false
	}
	callee := ParseCallee(s[:sep])
	if callee.Func == "" && callee.Method == "" {
		return Guard{}, false
	}
	if s[sep] == '@' {
		return Guard{Callee: callee, ArgPos: -1, ArgName: s[sep+1:]}, true
	}
	pos, err := strconv.Atoi(s[sep+1:])
	if err != nil || pos < 0 {
		return Guard{}, false
	}
	return Guard{Callee: callee, ArgPos: pos}, true
}

// Receiver is what a file knows of the value a member is accessed on: the keys of class-likes (Classes, with optional
// DocClasses from PHPDoc checked against Classes at query time), a function whose return type gives them (Func, with
// optional Fallback for an unqualified call in a namespace), or a closure `$this` call chain (This, with optional
// enclosing-class fallback in Classes), followed by member steps along a chain, visibility/LSB context (Caller and
// Parent for `parent::`), and any pass-by-reference guards on variables along the way.
type Receiver struct {
	Classes      []string
	DocClasses   []string
	Func         string
	Fallback     string
	This         []Guard
	Caller       string
	Parent       bool
	StaticAccess bool // true when the final access uses `::` syntax (not `->`/`?->`)
	Steps        []Step
	Guards       []Guard
}

// Empty reports whether r names no base class, function or closure `$this`.
func (r Receiver) Empty() bool { return len(r.Classes) == 0 && r.Func == "" && len(r.This) == 0 }

// String encodes r for storage in the index; ParseReceiver decodes it.
func (r Receiver) String() string {
	if r.Empty() {
		return ""
	}
	var b strings.Builder
	switch {
	case r.Func != "":
		b.WriteString(r.Func)
		if r.Fallback != "" {
			b.WriteByte('|')
			b.WriteString(r.Fallback)
		}
	case len(r.This) > 0:
		b.WriteByte('{')
		for i, g := range r.This {
			if i > 0 {
				b.WriteByte(';')
			}
			b.WriteString(g.String())
		}
		b.WriteByte('}')
		if len(r.Classes) > 0 {
			b.WriteByte('|')
			b.WriteString(strings.Join(r.Classes, "|"))
		}
	default:
		b.WriteString(strings.Join(r.Classes, "|"))
		if len(r.DocClasses) > 0 {
			b.WriteByte('?')
			b.WriteString(strings.Join(r.DocClasses, "|"))
		}
	}
	for _, s := range r.Steps {
		b.WriteByte(' ')
		if s.Static {
			b.WriteString(strings.ToUpper(s.Kind))
		} else {
			b.WriteString(s.Kind)
		}
		b.WriteByte(':')
		b.WriteString(s.Name)
	}
	if r.Caller != "" || r.Parent || r.StaticAccess {
		b.WriteByte('<')
		if r.Parent {
			b.WriteByte('^')
		}
		if r.StaticAccess {
			b.WriteByte('!')
		}
		if r.Caller != "" {
			if len(r.Classes) == 1 && r.Classes[0] == r.Caller && len(r.This) == 0 && r.Func == "" {
				b.WriteByte('=')
			} else {
				b.WriteString(r.Caller)
			}
		}
		b.WriteByte('>')
	}
	if len(r.Guards) > 0 {
		b.WriteByte('[')
		for i, g := range r.Guards {
			if i > 0 {
				b.WriteByte(';')
			}
			b.WriteString(g.String())
		}
		b.WriteByte(']')
	}
	return b.String()
}

// ParseReceiver decodes a Receiver written by Receiver.String.
func ParseReceiver(s string) Receiver {
	if s == "" {
		return Receiver{}
	}
	var r Receiver
	guardBody := ""
	if strings.HasSuffix(s, "]") {
		if open := matchBracketBack(s, '[', ']'); open >= 0 {
			s, guardBody = s[:open], s[open+1:len(s)-1]
		}
	}
	if strings.HasSuffix(s, ">") {
		if open := matchBracketBack(s, '<', '>'); open >= 0 {
			meta := s[open+1 : len(s)-1]
			s = s[:open]
			if strings.HasPrefix(meta, "^") {
				r.Parent = true
				meta = meta[1:]
			}
			if strings.HasPrefix(meta, "!") {
				r.StaticAccess = true
				meta = meta[1:]
			}
			r.Caller = meta
		}
	}
	baseStr, stepsStr := splitBaseSteps(s)
	switch {
	case strings.HasPrefix(baseStr, "{"):
		if close := matchBracketFwd(baseStr, '{', '}'); close > 0 {
			for _, part := range splitGuards(baseStr[1:close]) {
				if g, ok := parseGuard(part); ok {
					r.This = append(r.This, g)
				}
			}
			if rest := baseStr[close+1:]; strings.HasPrefix(rest, "|") && len(rest) > 1 {
				r.Classes = strings.Split(rest[1:], "|")
			}
		}
	case strings.HasPrefix(baseStr, "f:"):
		r.Func, r.Fallback, _ = strings.Cut(baseStr, "|")
	default:
		clsStr, docStr, hasDoc := strings.Cut(baseStr, "?")
		if clsStr != "" {
			r.Classes = strings.Split(clsStr, "|")
		}
		if hasDoc && docStr != "" {
			r.DocClasses = strings.Split(docStr, "|")
		}
	}
	if r.Caller == "=" && len(r.Classes) > 0 {
		r.Caller = r.Classes[0]
	}
	if stepsStr != "" {
		for _, st := range strings.Split(stepsStr, " ") {
			if kind, name, ok := strings.Cut(st, ":"); ok {
				static := kind == "M" || kind == "P" || kind == "Q"
				if static {
					kind = strings.ToLower(kind)
				}
				r.Steps = append(r.Steps, Step{Kind: kind, Name: name, Static: static})
			}
		}
	}
	if guardBody != "" {
		for _, part := range splitGuards(guardBody) {
			if g, ok := parseGuard(part); ok {
				r.Guards = append(r.Guards, g)
			}
		}
	}
	return r
}

func matchBracketBack(s string, open, close byte) int {
	depth := 0
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case ']', '}', '>':
			depth++
		case '[', '{', '<':
			depth--
			if depth == 0 && s[i] == open {
				return i
			}
		}
	}
	return -1
}

func matchBracketFwd(s string, open, close byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[', '{', '<':
			depth++
		case ']', '}', '>':
			depth--
			if depth == 0 && s[i] == close {
				return i
			}
		}
	}
	return -1
}

func splitBaseSteps(s string) (base, steps string) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[', '{', '<':
			depth++
		case ']', '}', '>':
			if depth > 0 {
				depth--
			}
		case ' ':
			if depth == 0 {
				return s[:i], s[i+1:]
			}
		}
	}
	return s, ""
}

func splitGuards(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[', '{', '<':
			depth++
		case ']', '}', '>':
			if depth > 0 {
				depth--
			}
		case ';':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

// Member is a place that names a member of a class-like: a method, a property or a class constant after `->`, `?->`
// or `::`, or the name argument of `method_exists`/`property_exists`, with its receiver.
type Member struct {
	Kind     string // MemberMethod, MemberProperty or MemberConst
	Name     string
	Receiver Receiver
	Range    Range
}

// The kinds of members; the key of a member starts with its kind.
const (
	MemberMethod   = "m"
	MemberProperty = "p"
	MemberConst    = "q"
)

// MemberKey is the key of the member of the kind with the name in the class-like with the key class. PHP compares
// names of methods case-insensitively, names of properties and constants case-sensitively.
func MemberKey(kind, class, name string) string {
	if kind == MemberMethod {
		name = strings.ToLower(name)
	}
	return kind + ":" + class[2:] + "::" + name
}

// SplitMemberKey splits a member key into its kind, class-like key and member name.
func SplitMemberKey(key string) (kind, class, name string) {
	i := strings.LastIndex(key, "::")
	if i < 2 {
		return "", "", ""
	}
	return key[:1], "c:" + key[2:i], key[i+2:]
}

// IsMemberKey reports whether key is the key of a class-like member.
func IsMemberKey(key string) bool {
	if len(key) < 2 || key[1] != ':' {
		return false
	}
	switch key[:1] {
	case MemberMethod, MemberProperty, MemberConst:
		return true
	}
	return false
}

// recv is the receiver of a member access before the variables of the scopes are known: class-likes (with optional
// PHPDoc narrowing), a function call result, or a variable (or "$this") at byte offset at, followed by steps.
type recv struct {
	classes    []string
	docClasses []string
	fn         string
	fallback   string
	v          string
	at         int
	caller     string
	parent     bool
	steps      []Step
}

func (r recv) known() bool { return len(r.classes) > 0 || r.fn != "" || r.v != "" }

// step is r followed by the member of the kind with name; unknown when name is "".
func (r recv) step(kind, name string, static bool) recv {
	if !r.known() || name == "" {
		return recv{}
	}
	if kind == MemberMethod {
		name = strings.ToLower(name)
	}
	r.steps = append(slices.Clone(r.steps), Step{Kind: kind, Name: name, Static: static})
	return r
}

// site is a member access with its receiver before the variables of the scopes are known.
type site struct {
	kind, name   string
	r            recv
	caller       string
	staticAccess bool
	at           Range
}

func identName(v ast.Vertex) string {
	if id, ok := v.(*ast.Identifier); ok {
		return string(id.Value)
	}
	return ""
}

func staticPropName(v ast.Vertex) string {
	ev, ok := v.(*ast.ExprVariable)
	if !ok {
		return ""
	}
	if id, ok := ev.Name.(*ast.Identifier); ok {
		return strings.TrimPrefix(string(id.Value), "$")
	}
	return ""
}

func (c *collector) memberSite(kind string, id ast.Vertex, r recv, staticAccess bool) {
	name := identName(id)
	if name == "" || kind == MemberConst && strings.EqualFold(name, "class") {
		return
	}
	p := id.GetPosition()
	if p == nil {
		return
	}
	c.sites = append(c.sites, site{kind: kind, name: name, r: r, caller: c.classKeyAt(p.StartPos), staticAccess: staticAccess, at: c.lines.span(p)})
}

func (c *collector) ExprMethodCall(n *ast.ExprMethodCall) {
	r := c.recv(n.Var)
	c.memberSite(MemberMethod, n.Method, r, false)
	if len(n.Args) == 0 {
		return
	}
	if name := identName(n.Method); name != "" && r.known() {
		callee := rawCallee{r: r, method: strings.ToLower(name)}
		c.callGuards(callee, true, n.Args)
		c.callCandidates(callee, n.Args)
		return
	}
	c.callGuards(rawCallee{}, false, n.Args)
}

func (c *collector) ExprNullsafeMethodCall(n *ast.ExprNullsafeMethodCall) {
	r := c.recv(n.Var)
	c.memberSite(MemberMethod, n.Method, r, false)
	if len(n.Args) == 0 {
		return
	}
	if name := identName(n.Method); name != "" && r.known() {
		callee := rawCallee{r: r, method: strings.ToLower(name)}
		c.callGuards(callee, true, n.Args)
		c.callCandidates(callee, n.Args)
		return
	}
	c.callGuards(rawCallee{}, false, n.Args)
}

func (c *collector) ExprPropertyFetch(n *ast.ExprPropertyFetch) {
	c.memberSite(MemberProperty, n.Prop, c.recv(n.Var), false)
}

func (c *collector) ExprNullsafePropertyFetch(n *ast.ExprNullsafePropertyFetch) {
	c.memberSite(MemberProperty, n.Prop, c.recv(n.Var), false)
}

func (c *collector) ExprStaticCall(n *ast.ExprStaticCall) {
	r := c.staticRecv(n.Class, n.Position)
	c.memberSite(MemberMethod, n.Call, r, true)
	if len(n.Args) == 0 {
		return
	}
	if name := identName(n.Call); name != "" && r.known() {
		callee := rawCallee{r: r, method: strings.ToLower(name), static: true}
		c.callGuards(callee, true, n.Args)
		c.callCandidates(callee, n.Args)
		return
	}
	c.callGuards(rawCallee{}, false, n.Args)
}

func (c *collector) ExprStaticPropertyFetch(n *ast.ExprStaticPropertyFetch) {
	name := staticPropName(n.Prop)
	if name == "" {
		return
	}
	p := n.Prop.GetPosition()
	if p == nil {
		return
	}
	at := c.lines.span(p)
	at.Start = c.lines.at(p.StartPos + 1)
	c.sites = append(c.sites, site{kind: MemberProperty, name: name, r: c.staticRecv(n.Class, n.Position), caller: c.classKeyAt(p.StartPos), staticAccess: true, at: at})
}

func (c *collector) ExprClassConstFetch(n *ast.ExprClassConstFetch) {
	c.memberSite(MemberConst, n.Const, c.staticRecv(n.Class, n.Position), true)
}

func classList(key string) []string {
	if key == "" {
		return nil
	}
	return []string{key}
}

// recv is the receiver an expression gives when a member of it is accessed.
func (c *collector) recv(e ast.Vertex) recv {
	switch n := unbracket(e).(type) {
	case *ast.ExprNew:
		caller := ""
		if n.Position != nil {
			caller = c.classKeyAt(n.Position.StartPos)
		}
		return recv{classes: classList(c.classKeyOf(n.Class, n.Position)), caller: caller}
	case *ast.ExprClone:
		return c.recv(n.Expr)
	case *ast.ExprVariable:
		if n.Position == nil {
			return recv{}
		}
		if id, ok := n.Name.(*ast.Identifier); ok && string(id.Value) == "$this" {
			return recv{v: "$this", at: n.Position.StartPos, caller: c.classKeyAt(n.Position.StartPos)}
		}
		if v := variable(n); v != "" && !superglobals[v] {
			return recv{v: v, at: n.Position.StartPos, caller: c.classKeyAt(n.Position.StartPos)}
		}
	case *ast.ExprFunctionCall:
		if key, fallback := c.resolveName(n.Function, functionRef); key != "" {
			caller := ""
			if n.Position != nil {
				caller = c.classKeyAt(n.Position.StartPos)
			}
			return recv{fn: key, fallback: fallback, caller: caller}
		}
	case *ast.ExprMethodCall:
		return c.recv(n.Var).step(MemberMethod, identName(n.Method), false)
	case *ast.ExprNullsafeMethodCall:
		return c.recv(n.Var).step(MemberMethod, identName(n.Method), false)
	case *ast.ExprPropertyFetch:
		return c.recv(n.Var).step(MemberProperty, identName(n.Prop), false)
	case *ast.ExprNullsafePropertyFetch:
		return c.recv(n.Var).step(MemberProperty, identName(n.Prop), false)
	case *ast.ExprStaticCall:
		return c.staticRecv(n.Class, n.Position).step(MemberMethod, identName(n.Call), true)
	case *ast.ExprStaticPropertyFetch:
		return c.staticRecv(n.Class, n.Position).step(MemberProperty, staticPropName(n.Prop), true)
	case *ast.ExprClassConstFetch:
		name := identName(n.Const)
		if name != "" && !strings.EqualFold(name, "class") {
			return c.staticRecv(n.Class, n.Position).step(MemberConst, name, true)
		}
	}
	return recv{}
}

// staticRecv is the receiver of `class::member`: a named class, self, static or parent, or an expression.
func (c *collector) staticRecv(class ast.Vertex, p *position.Position) recv {
	switch class.(type) {
	case *ast.Name, *ast.NameFullyQualified, *ast.NameRelative, *ast.Identifier:
		caller := ""
		if p != nil {
			caller = c.classKeyAt(p.StartPos)
		}
		return recv{classes: classList(c.classKeyOf(class, p)), caller: caller, parent: isParentName(class)}
	}
	return c.recv(class)
}

func isParentName(v ast.Vertex) bool {
	nm, ok := v.(*ast.Name)
	if !ok || len(nm.Parts) != 1 {
		return false
	}
	part, ok := nm.Parts[0].(*ast.NamePart)
	return ok && strings.EqualFold(string(part.Value), "parent")
}

// classOrRecv is the receiver of a class name string, `Foo::class`, or an object expression.
func (c *collector) classOrRecv(e ast.Vertex) recv {
	switch n := unbracket(e).(type) {
	case *ast.ExprClassConstFetch:
		if strings.EqualFold(identName(n.Const), "class") {
			return c.staticRecv(n.Class, n.Position)
		}
	case *ast.ScalarString:
		raw, _, _, ok := c.stringLiteral(n)
		if !ok {
			return recv{}
		}
		if cls, selfRel := c.stringClassKey(raw, n.Position); cls != "" || selfRel != "" {
			if cls != "" {
				return recv{classes: []string{cls}}
			}
			return recv{classes: []string{selfRel}}
		}
		return recv{}
	}
	return c.recv(e)
}

// classKeyOf is the key of the class-like a name in the code at p names: self and static name the class-like
// around p, parent its parent. "" for a type that is not a class-like, a name outside a class-like that needs one,
// and anything but a name.
func (c *collector) classKeyOf(name ast.Vertex, p *position.Position) string {
	if p == nil {
		return ""
	}
	var parts []ast.Vertex
	switch n := name.(type) {
	case *ast.Name:
		parts = n.Parts
	case *ast.NameFullyQualified, *ast.NameRelative:
	case *ast.Identifier: // `static` in `static::` and `new static`
		if strings.EqualFold(string(n.Value), "static") {
			return c.classKeyAt(p.StartPos)
		}
		return ""
	default:
		return ""
	}
	if len(parts) == 1 {
		part, _ := parts[0].(*ast.NamePart)
		if part == nil {
			return ""
		}
		switch single := strings.ToLower(string(part.Value)); {
		case single == "self" || single == "static":
			return c.classKeyAt(p.StartPos)
		case single == "parent":
			if k := c.classDeclAt(p.StartPos); k != nil {
				return k.parent
			}
			return ""
		case reserved[classRef][single]:
			return ""
		}
	}
	fqn, err := c.ns.ResolveName(name, classRef)
	if err != nil {
		return ""
	}
	return classKey(fqn)
}

// classKeyAt is the key of the named class-like around the byte offset at; "" outside one and in an anonymous class.
func (c *collector) classKeyAt(at int) string {
	if k := c.classDeclAt(at); k != nil && k.name != "" {
		return classKey(k.name)
	}
	return ""
}

func (c *collector) inTrait(at int) bool {
	k := c.classDeclAt(at)
	return k != nil && k.kind == agentlsp.KindTrait
}

// types is the type a declaration states for a value at the byte offset at. When native is absent, `mixed` or
// `object`, PHPDoc class-likes go directly into RelType. When native names class-likes (or `iterable`/`callable`) and
// PHPDoc also names class-likes, native goes into RelType and PHPDoc into RelDocType so hierarchy compatibility is
// checked at query time. When native is any other non-class type (e.g. `int`, `string`), PHPDoc class-likes are
// incompatible.
func (c *collector) types(native ast.Vertex, doc string, at int) []Relation {
	docKeys := compactStrings(c.docTypes(doc, at))
	if nativeAllowsAnyClass(native) {
		keys := docKeys
		if len(keys) == 0 {
			keys = concreteTypes(c.nativeTypes(native, at))
		}
		return typeRels(RelType, keys)
	}
	nativeKeys := compactStrings(c.nativeTypes(native, at))
	if len(docKeys) == 0 {
		return typeRels(RelType, concreteTypes(nativeKeys))
	}
	if len(nativeKeys) == 0 {
		return nil
	}
	out := typeRels(RelType, nativeKeys)
	if !slices.Equal(docKeys, nativeKeys) {
		out = append(out, typeRels(RelDocType, docKeys)...)
	}
	return out
}

func concreteTypes(in []string) []string {
	var out []string
	for _, s := range in {
		if s == "" || s == Iterable || s == Callable || slices.Contains(out, s) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func nativeAllowsAnyClass(v ast.Vertex) bool {
	if v == nil {
		return true
	}
	switch n := v.(type) {
	case *ast.Nullable:
		return nativeAllowsAnyClass(n.Expr)
	case *ast.Union:
		for _, t := range n.Types {
			if nativeAllowsAnyClass(t) {
				return true
			}
		}
	case *ast.Identifier:
		s := strings.ToLower(string(n.Value))
		return s == "mixed" || s == "object"
	case *ast.Name:
		if len(n.Parts) == 1 {
			if part, ok := n.Parts[0].(*ast.NamePart); ok {
				s := strings.ToLower(string(part.Value))
				return s == "mixed" || s == "object"
			}
		}
	}
	return false
}

func compactStrings(in []string) []string {
	var out []string
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func typeRels(kind string, keys []string) []Relation {
	var out []Relation
	for _, k := range keys {
		out = append(out, Relation{Kind: kind, Target: k})
	}
	return out
}

// classesOf is the class-like keys of types of the given relation kind, mapping Static and Self to selfClass when
// selfClass is non-empty.
func classesOf(types []Relation, selfClass string) []string {
	return classesOfKind(types, RelType, selfClass)
}

func classesOfKind(types []Relation, kind, selfClass string) []string {
	var keys []string
	for _, t := range types {
		if t.Kind != kind {
			continue
		}
		target := t.Target
		if selfClass != "" && (target == Static || target == Self) {
			target = selfClass
		}
		if target != "" && !slices.Contains(keys, target) {
			keys = append(keys, target)
		}
	}
	return keys
}

func (c *collector) nativeTypes(v ast.Vertex, at int) []string {
	switch n := v.(type) {
	case *ast.Nullable:
		return c.nativeTypes(n.Expr, at)
	case *ast.Union:
		var out []string
		for _, t := range n.Types {
			out = append(out, c.nativeTypes(t, at)...)
		}
		return out
	case *ast.Intersection:
		var parts []string
		for _, t := range n.Types {
			parts = append(parts, c.nativeTypes(t, at)...)
		}
		parts = compactStrings(parts)
		if len(parts) == 0 {
			return nil
		}
		slices.Sort(parts)
		return []string{strings.Join(parts, "&")}
	case *ast.Identifier: // `static`, `self`, `iterable`, `callable`
		switch strings.ToLower(string(n.Value)) {
		case "static":
			return []string{Static}
		case "self":
			if c.inTrait(at) {
				return []string{Self}
			}
		case "iterable":
			return []string{Iterable}
		case "callable":
			return []string{Callable}
		}
	case *ast.Name:
		if len(n.Parts) == 1 {
			if part, ok := n.Parts[0].(*ast.NamePart); ok {
				switch strings.ToLower(string(part.Value)) {
				case "static":
					return []string{Static}
				case "self":
					if c.inTrait(at) {
						return []string{Self}
					}
				case "iterable":
					return []string{Iterable}
				case "callable":
					return []string{Callable}
				}
			}
		}
	}
	if k := c.classKeyOf(v, &position.Position{StartPos: at}); k != "" {
		return []string{k}
	}
	return nil
}

type docVarTag struct {
	typ, name string
}

// docVarTags returns every `@var T $name` tag in doc that names a variable.
func docVarTags(doc string) []docVarTag {
	var out []docVarTag
	forEachDocTag(doc, "var", func(typ, name string) bool {
		if name != "" {
			out = append(out, docVarTag{typ: typ, name: name})
		}
		return true
	})
	return out
}

// docType returns the type text of the first tag of doc (return, var or param) for the variable name: a tag without
// a variable fits any name, and any tag fits the name "".
func docType(doc, tag, name string) string {
	found := ""
	forEachDocTag(doc, tag, func(typ, v string) bool {
		if v == "" || name == "" || v == name {
			found = typ
			return false
		}
		return true
	})
	return found
}

func forEachDocTag(doc, tag string, fn func(typ, name string) bool) {
	for i := 0; i < len(doc); i++ {
		if doc[i] != '@' || (i > 0 && isIdentChar(doc[i-1])) {
			continue
		}
		rest := doc[i+1:]
		if !strings.HasPrefix(rest, tag) || len(rest) <= len(tag) || (rest[len(tag)] != ' ' && rest[len(tag)] != '\t') {
			continue
		}
		j := i + 1 + len(tag)
		for j < len(doc) && (doc[j] == ' ' || doc[j] == '\t') {
			j++
		}
		typ, end := scanDocType(doc, j)
		if typ == "" {
			continue
		}
		if !fn(typ, scanDocVar(doc, end)) {
			return
		}
	}
}

// scanDocType scans one PHPDoc type expression starting at start, keeping balanced brackets and callable return
// types (`callable(int, string): bool`) intact.
func scanDocType(doc string, start int) (string, int) {
	i, depth := start, 0
	afterReturnColon := false
	for i < len(doc) {
		ch := doc[i]
		if ch == '\n' || ch == '\r' || (ch == '*' && i+1 < len(doc) && doc[i+1] == '/') {
			break
		}
		switch ch {
		case '(', '<', '{':
			depth++
			afterReturnColon = false
			i++
		case ')', '>', '}':
			if depth > 0 {
				depth--
			}
			i++
		case ':':
			if depth == 0 && i > start && doc[i-1] == ')' {
				afterReturnColon = true
			}
			i++
		case ' ', '\t':
			if depth > 0 {
				i++
				continue
			}
			k := i
			for k < len(doc) && (doc[k] == ' ' || doc[k] == '\t') {
				k++
			}
			if afterReturnColon && k < len(doc) && doc[k] != '$' && doc[k] != '&' && doc[k] != '\n' && doc[k] != '\r' {
				afterReturnColon = false
				i = k
				continue
			}
			if i > start && doc[i-1] == ')' && k < len(doc) && doc[k] == ':' {
				afterReturnColon = true
				i = k + 1
				continue
			}
			return strings.TrimRight(doc[start:i], " \t"), i
		default:
			afterReturnColon = false
			i++
		}
	}
	return strings.TrimRight(doc[start:i], " \t"), i
}

// scanDocVar scans an optional parameter/variable name (`&$x`, `...$x`, `$x`) after a PHPDoc type on the same line.
func scanDocVar(doc string, i int) string {
	for i < len(doc) && (doc[i] == ' ' || doc[i] == '\t') {
		i++
	}
	if i < len(doc) && doc[i] == '&' {
		i++
	}
	if strings.HasPrefix(doc[i:], "...") {
		i += 3
	}
	if i >= len(doc) || doc[i] != '$' {
		return ""
	}
	i++
	start := i
	for i < len(doc) && isIdentChar(doc[i]) {
		i++
	}
	return doc[start:i]
}

func isIdentChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

// splitDocUnion splits a PHPDoc type expression on top-level `|` and `&` and unwraps balanced outer parentheses.
func splitDocUnion(text string) []string { return splitDoc(text, "|&") }

// splitDoc splits text on any top-level separator in seps and unwraps balanced outer parentheses.
func splitDoc(text, seps string) []string {
	var out []string
	depth, start := 0, 0
	flush := func(part string) {
		part = strings.TrimSpace(part)
		if part == "" {
			return
		}
		if len(part) >= 2 && part[0] == '(' && part[len(part)-1] == ')' && balancedWrap(part) {
			out = append(out, splitDoc(part[1:len(part)-1], seps)...)
			return
		}
		out = append(out, part)
	}
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '(', '<', '{':
			depth++
		case ')', '>', '}':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && strings.IndexByte(seps, text[i]) >= 0 {
				flush(text[start:i])
				start = i + 1
			}
		}
	}
	flush(text[start:])
	return out
}

func balancedWrap(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '<', '{':
			depth++
		case ')', '>', '}':
			depth--
			if depth == 0 {
				return i == len(s)-1
			}
		}
	}
	return false
}

// docClass is a class name in PHPDoc, also qualified.
var docClass = regexp.MustCompile(`^\\?[A-Za-z_][A-Za-z0-9_]*(\\[A-Za-z_][A-Za-z0-9_]*)*$`)

// docScalars are the PHPDoc types that are not classes beside those PHP reserves.
var docScalars = map[string]bool{"resource": true, "scalar": true, "numeric": true, "integer": true, "boolean": true,
	"double": true, "list": true, "number": true}

// docTypes is the class-likes of a PHPDoc type at the byte offset at: each union branch as a class key or an
// `&`-joined intersection, a generic class without its parameters, Static for `static` and `$this`, Self for `self`
// in a trait. Arrays, scalars and names that are not names of classes are none.
func (c *collector) docTypes(text string, at int) []string {
	if text == "" {
		return nil
	}
	var out []string
	for _, branch := range splitDoc(text, "|") {
		var parts []string
		for _, t := range splitDoc(branch, "&") {
			if k := c.docSingleType(t, at); k != "" {
				parts = append(parts, k)
			}
		}
		parts = compactStrings(parts)
		if len(parts) == 0 {
			continue
		}
		if len(parts) > 1 {
			slices.Sort(parts)
		}
		out = append(out, strings.Join(parts, "&"))
	}
	return out
}

func (c *collector) docSingleType(t string, at int) string {
	t = strings.TrimPrefix(t, "?")
	if i := strings.IndexAny(t, "<{"); i >= 0 {
		t = t[:i]
	}
	lower := strings.ToLower(t)
	if lower == "$this" || lower == "static" {
		return Static
	}
	if lower == "self" && c.inTrait(at) {
		return Self
	}
	if !docClass.MatchString(t) || docScalars[lower] {
		return ""
	}
	parts := []ast.Vertex{}
	for _, p := range strings.Split(strings.TrimPrefix(t, `\`), `\`) {
		parts = append(parts, &ast.NamePart{Value: []byte(p)})
	}
	var name ast.Vertex = &ast.Name{Parts: parts}
	if strings.HasPrefix(t, `\`) {
		name = &ast.NameFullyQualified{Parts: parts}
	}
	return c.classKeyOf(name, &position.Position{StartPos: at})
}

func (c *collector) StmtPropertyList(n *ast.StmtPropertyList) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	types := c.types(n.Type, docType(c.doc(p.StartPos), "var", ""), p.StartPos)
	if hasModifier(n.Modifiers, "private") {
		types = append(types, Relation{Kind: RelPrivate})
	}
	for _, prop := range n.Props {
		if prop, ok := prop.(*ast.StmtProperty); ok {
			c.property(prop.Var, n, types)
		}
	}
}

// property records the property the variable v names, declared by node, with its types.
func (c *collector) property(v, node ast.Vertex, types []Relation) {
	ev, ok := v.(*ast.ExprVariable)
	if !ok {
		return
	}
	id, ok := ev.Name.(*ast.Identifier)
	if !ok || id.Position == nil {
		return
	}
	if d := c.member(agentlsp.KindProperty, id, node, -1); d != nil {
		d.Name = strings.TrimPrefix(d.Name, "$")
		d.NameRange.Start = c.lines.at(id.Position.StartPos + 1)
		d.Relations = types
	}
}

// Parameter gives its variable the declared type, from the parameter or the `@param` of its function; an untyped
// parameter makes it unknown. A promoted constructor parameter also declares a property, and any bytes after its
// variable or default value (promoted property hooks) are isolated in an opaque scope.
func (c *collector) Parameter(n *ast.Parameter) {
	p := n.GetPosition()
	tail := n.Var
	if n.DefaultValue != nil {
		tail = n.DefaultValue
	}
	if p != nil && tail != nil {
		// Bytes after the variable or default value hold promoted property hooks; isolate them from the constructor.
		if tp := tail.GetPosition(); tp != nil && p.EndPos > tp.EndPos {
			c.scopes = append(c.scopes, &scope{start: tp.EndPos, end: p.EndPos, opaque: true, vars: map[string]*binding{}})
		}
	}
	name := variable(n.Var)
	if p == nil || name == "" {
		c.spoilTarget(n.Var)
		return
	}
	types := c.types(n.Type, docType(c.paramDoc[n], "param", name), p.StartPos)
	if len(n.Modifiers) > 0 {
		propTypes := types
		if hasModifier(n.Modifiers, "private") {
			propTypes = append(slices.Clone(types), Relation{Kind: RelPrivate})
		}
		c.property(n.Var, n, propTypes)
	}
	if n.AmpersandTkn != nil {
		c.refTarget(n.Var)
		return
	}
	selfClass := c.classKeyAt(p.StartPos)
	nativeCS := classesOfKind(types, RelType, selfClass)
	docCS := classesOfKind(types, RelDocType, "")
	if len(nativeCS) > 0 {
		c.event(n, event{kind: write, name: name, r: recv{classes: nativeCS, docClasses: docCS, caller: selfClass}})
	} else {
		c.spoilTarget(n.Var)
	}
}

func (c *collector) StmtTraitUse(n *ast.StmtTraitUse) {
	if n.Position == nil {
		return
	}
	k := c.classDeclAt(n.Position.StartPos)
	if k == nil || k.decl < 0 {
		return
	}
	rels := &c.decls[k.decl].Relations
	for _, t := range n.Traits {
		if key := c.classKeyOf(t, n.Position); key != "" {
			*rels = append(*rels, Relation{Kind: RelTrait, Target: key})
		}
	}
	for _, a := range n.Adaptations {
		switch ad := a.(type) {
		case *ast.StmtTraitUsePrecedence:
			method := identName(ad.Method)
			if method == "" {
				continue
			}
			for _, ex := range ad.Insteadof {
				if exKey := c.classKeyOf(ex, ad.Position); exKey != "" {
					*rels = append(*rels, Relation{Kind: RelTraitExclude, Target: MemberKey(MemberMethod, exKey, method)})
				}
			}
		case *ast.StmtTraitUseAlias:
			alias, orig := identName(ad.Alias), identName(ad.Method)
			if alias == "" || orig == "" {
				continue
			}
			traitKey := ""
			if ad.Trait != nil {
				traitKey = c.classKeyOf(ad.Trait, ad.Position)
				if traitKey == "" {
					continue
				}
			}
			*rels = append(*rels, Relation{Kind: RelTraitAlias, Target: TraitAlias(alias, traitKey, orig)})
		}
	}
}
