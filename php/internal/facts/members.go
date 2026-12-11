package facts

import (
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
	RelPromoted     = "p"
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

	conditionalPrefix = "~"
)

// ConditionalKey marks a class key that came from a PHPDoc pseudo-type in a namespace without a `use` import:
// the resolver keeps it only when the class-like is declared, and drops it (as a pseudo-type) otherwise.
func ConditionalKey(key string) string {
	if key == "" {
		return ""
	}
	return conditionalPrefix + key
}

// ParseConditionalKey strips the conditional marker from key and reports whether it was present.
func ParseConditionalKey(key string) (raw string, conditional bool) {
	return strings.CutPrefix(key, conditionalPrefix)
}

// HasConditionalKey reports whether a union branch contains any conditional class key.
func HasConditionalKey(branch string) bool {
	for _, part := range strings.Split(branch, "&") {
		if strings.HasPrefix(part, conditionalPrefix) {
			return true
		}
	}
	return false
}

// TraitAlias encodes a RelTraitAlias target: alias name (lower case) mapped to an optional trait key and original
// method name (lower case). ParseTraitAlias decodes it.
func TraitAlias(alias, trait, orig string) string {
	alias, orig = Fold(alias), Fold(orig)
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
	closeIdx := strings.LastIndexAny(s, "]}>)")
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

// BaseKind identifies what a Receiver's base expression is when it depends on the enclosing closure chain.
type BaseKind int

const (
	BaseClasses BaseKind = iota // Classes/DocClasses or Func
	BaseThis                    // `$this`
	BaseSelf                    // `self`
	BaseStatic                  // `static`
	BaseParent                  // `parent`
)

// Level is one closure or arrow function enclosing a place, innermost first: how it can run.
type Level struct {
	Static  bool    // `static function` / `static fn`: no $this
	Arg     *Guard  // passed as an argument of a call: `@param-closure-this` of the parameter, checked at query time
	Binds   []Bind  // visible rebindings of this literal
	Guards  []Guard // pass-by-reference guards on the variable holding this literal when Binds is non-empty
	Lexical bool    // with Binds: the literal also runs as written (its variable has other uses)
	Unknown bool    // a rebinding is visible but the literal it rebinds is not provable
}

// Bind is a visible rebinding: Closure::bind(lit, …), lit->bindTo(…), lit->call(…), or the same on a variable
// whose only write in the body is lit.
type Bind struct {
	This     Receiver // newThis; empty and NoThis for null
	NoThis   bool
	Scope    Receiver // newScope: X::class, 'X' (classes) or an object (its classes)
	Keep     bool     // newScope omitted or 'static': the scope stays
	NoScope  bool     // newScope null: no class scope
	FromThis bool     // call: the scope is the class of newThis
}

func (b Bind) String() string {
	var sb strings.Builder
	sb.WriteString("b(")
	if b.NoThis {
		sb.WriteByte('-')
	} else {
		sb.WriteString(b.This.String())
	}
	sb.WriteByte(',')
	switch {
	case b.Keep:
		sb.WriteByte('=')
	case b.NoScope:
		sb.WriteByte('-')
	case b.FromThis:
		sb.WriteByte('t')
	default:
		sb.WriteString(b.Scope.String())
	}
	sb.WriteByte(')')
	return sb.String()
}

func parseBind(s string) Bind {
	var b Bind
	parts := splitTop(s, ',')
	if len(parts) != 2 {
		return b
	}
	if parts[0] == "-" {
		b.NoThis = true
	} else if parts[0] != "" {
		b.This = ParseReceiver(parts[0])
	}
	switch parts[1] {
	case "=":
		b.Keep = true
	case "-":
		b.NoScope = true
	case "t":
		b.FromThis = true
	case "":
	default:
		b.Scope = ParseReceiver(parts[1])
	}
	return b
}

func (lv Level) String() string {
	var sb strings.Builder
	if lv.Static {
		sb.WriteByte('s')
	}
	if lv.Lexical {
		sb.WriteByte('l')
	}
	if lv.Unknown {
		sb.WriteByte('u')
	}
	if lv.Arg != nil {
		if gs := lv.Arg.String(); gs != "" {
			sb.WriteString("a(")
			sb.WriteString(gs)
			sb.WriteByte(')')
		}
	}
	for _, b := range lv.Binds {
		sb.WriteString(b.String())
	}
	for _, g := range lv.Guards {
		if gs := g.String(); gs != "" {
			sb.WriteString("g(")
			sb.WriteString(gs)
			sb.WriteByte(')')
		}
	}
	return sb.String()
}

func parseLevel(s string) Level {
	var lv Level
	for i := 0; i < len(s); {
		switch s[i] {
		case 's':
			lv.Static = true
			i++
		case 'l':
			lv.Lexical = true
			i++
		case 'u':
			lv.Unknown = true
			i++
		case 'a':
			if i+1 < len(s) && s[i+1] == '(' {
				if close := matchBracketFwd(s[i+1:], '(', ')'); close > 0 {
					if g, ok := parseGuard(s[i+2 : i+1+close]); ok {
						lv.Arg = &g
					}
					i += close + 2
					continue
				}
			}
			i++
		case 'b':
			if i+1 < len(s) && s[i+1] == '(' {
				if close := matchBracketFwd(s[i+1:], '(', ')'); close > 0 {
					lv.Binds = append(lv.Binds, parseBind(s[i+2:i+1+close]))
					i += close + 2
					continue
				}
			}
			i++
		case 'g':
			if i+1 < len(s) && s[i+1] == '(' {
				if close := matchBracketFwd(s[i+1:], '(', ')'); close > 0 {
					if g, ok := parseGuard(s[i+2 : i+1+close]); ok {
						lv.Guards = append(lv.Guards, g)
					}
					i += close + 2
					continue
				}
			}
			i++
		default:
			i++
		}
	}
	return lv
}

// EncodeLevels encodes a closure level chain to its canonical string representation.
func EncodeLevels(levels []Level) string {
	if len(levels) == 0 {
		return ""
	}
	var sb strings.Builder
	for i, lv := range levels {
		if i > 0 {
			sb.WriteByte(';')
		}
		sb.WriteString(lv.String())
	}
	return sb.String()
}

func parseLevels(s string) []Level {
	if s == "" {
		return nil
	}
	var out []Level
	for _, part := range splitTop(s, ';') {
		if part != "" {
			out = append(out, parseLevel(part))
		}
	}
	return out
}

// MemberScope controls how private visibility is checked when resolving a member access.
type MemberScope int

const (
	// ScopeCaller is an ordinary access: a private member is visible only in its declaring class-like or trait user.
	ScopeCaller MemberScope = iota
	// ScopeClass is method_exists with a class name, property_exists and trait adaptations: own and trait private
	// members are found, inherited private members never.
	ScopeClass
	// ScopeAny is method_exists with an object: any private member, including inherited ones.
	ScopeAny
)

// Receiver is what a file knows of the value a member is accessed on: the keys of class-likes (Classes, with optional
// DocClasses from PHPDoc checked against Classes at query time), a function whose return type gives them (Func, with
// optional Fallback for an unqualified call in a namespace), or a closure-dependent base (Base: $this, self, static,
// parent) resolved through Levels (the enclosing closure chain, innermost first), followed by member steps along a
// chain, visibility/LSB context (Caller, Levels and Parent for `parent::`), and any pass-by-reference guards on
// variables along the way.
type Receiver struct {
	Base         BaseKind
	Classes      []string
	DocClasses   []string
	Func         string
	Fallback     string
	Levels       []Level
	Caller       string
	Parent       bool
	StaticAccess bool        // true when the final access uses `::` syntax (not `->`/`?->`)
	Indirect     bool        // true for non-access sites: string-name calls, PHPDoc, trait adaptations
	MemberScope  MemberScope // private visibility rule for the final lookup
	Steps        []Step
	Guards       []Guard
}

// Empty reports whether r names no base class, function or closure-dependent base.
func (r Receiver) Empty() bool { return r.Base == BaseClasses && len(r.Classes) == 0 && r.Func == "" }

// String encodes r for storage in the index; ParseReceiver decodes it.
func (r Receiver) String() string {
	var b strings.Builder
	if !r.Empty() {
		switch {
		case r.Func != "":
			b.WriteString(r.Func)
			if r.Fallback != "" {
				b.WriteByte('|')
				b.WriteString(r.Fallback)
			}
		case r.Base != BaseClasses:
			switch r.Base {
			case BaseThis:
				b.WriteString("$t")
			case BaseSelf:
				b.WriteString("$s")
			case BaseStatic:
				b.WriteString("$S")
			case BaseParent:
				b.WriteString("$p")
			}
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
	}
	if r.Caller != "" || r.Parent || r.StaticAccess || r.Indirect || r.MemberScope != ScopeCaller || len(r.Levels) > 0 {
		b.WriteByte('<')
		if r.Parent {
			b.WriteByte('^')
		}
		if r.StaticAccess {
			b.WriteByte('!')
		}
		if r.Indirect {
			b.WriteByte('~')
		}
		switch r.MemberScope {
		case ScopeClass:
			b.WriteByte('*')
		case ScopeAny:
			b.WriteByte('+')
		}
		if r.Caller != "" {
			if r.Base == BaseClasses && len(r.Classes) == 1 && r.Classes[0] == r.Caller && r.Func == "" {
				b.WriteByte('=')
			} else {
				b.WriteString(r.Caller)
			}
		}
		if len(r.Levels) > 0 {
			b.WriteByte('{')
			b.WriteString(EncodeLevels(r.Levels))
			b.WriteByte('}')
		}
		b.WriteByte('>')
	}
	if !r.Empty() && len(r.Guards) > 0 {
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
			if strings.HasPrefix(meta, "~") {
				r.Indirect = true
				meta = meta[1:]
			}
			switch {
			case strings.HasPrefix(meta, "*"):
				r.MemberScope = ScopeClass
				meta = meta[1:]
			case strings.HasPrefix(meta, "+"):
				r.MemberScope = ScopeAny
				meta = meta[1:]
			}
			if strings.HasSuffix(meta, "}") {
				if levelsOpen := matchBracketBack(meta, '{', '}'); levelsOpen >= 0 {
					r.Levels = parseLevels(meta[levelsOpen+1 : len(meta)-1])
					meta = meta[:levelsOpen]
				}
			}
			r.Caller = meta
		}
	}
	baseStr, stepsStr := splitBaseSteps(s)
	switch {
	case strings.HasPrefix(baseStr, "$") && len(baseStr) >= 2:
		switch baseStr[1] {
		case 't':
			r.Base = BaseThis
		case 's':
			r.Base = BaseSelf
		case 'S':
			r.Base = BaseStatic
		case 'p':
			r.Base = BaseParent
		}
		if rest := baseStr[2:]; strings.HasPrefix(rest, "|") && len(rest) > 1 {
			r.Classes = strings.Split(rest[1:], "|")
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
					kind = Fold(kind)
				}
				r.Steps = append(r.Steps, Step{Kind: kind, Name: name, Static: static})
			}
		}
	}
	if guardBody != "" {
		for _, part := range splitTop(guardBody, ';') {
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
		case ']', '}', '>', ')':
			depth++
		case '[', '{', '<', '(':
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
		case '[', '{', '<', '(':
			depth++
		case ']', '}', '>', ')':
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
		case '[', '{', '<', '(':
			depth++
		case ']', '}', '>', ')':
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

func splitTop(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[', '{', '<', '(':
			depth++
		case ']', '}', '>', ')':
			if depth > 0 {
				depth--
			}
		default:
			if s[i] == sep && depth == 0 {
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
// names of methods ASCII case-insensitively, names of properties and constants case-sensitively.
func MemberKey(kind, class, name string) string {
	if kind == MemberMethod {
		name = Fold(name)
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
// PHPDoc narrowing), a function call result, a closure-dependent base ($this, self, static, parent), or a variable at
// byte offset at, followed by steps.
type recv struct {
	base       BaseKind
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

func (r recv) known() bool {
	return r.base != BaseClasses || len(r.classes) > 0 || r.fn != "" || r.v != ""
}

// step is r followed by the member of the kind with name; unknown when name is "".
func (r recv) step(kind, name string, static bool) recv {
	if !r.known() || name == "" {
		return recv{}
	}
	if kind == MemberMethod {
		name = Fold(name)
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
	indirect     bool
	memberScope  MemberScope
	offset       int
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

func (c *collector) memberSite(kind string, id ast.Vertex, r recv, staticAccess, indirect bool, ms MemberScope) {
	name := identName(id)
	if name == "" || kind == MemberConst && Fold(name) == "class" {
		return
	}
	p := id.GetPosition()
	if p == nil {
		return
	}
	c.sites = append(c.sites, site{kind: kind, name: name, r: r, caller: c.classKeyAt(p.StartPos), staticAccess: staticAccess, indirect: indirect, memberScope: ms, offset: p.StartPos, at: c.lines.span(p)})
}

type rawBind struct {
	thisR    recv
	noThis   bool
	scopeR   recv
	keep     bool
	noScope  bool
	fromThis bool
	unknown  bool
}

func isNullLiteral(e ast.Vertex) bool {
	cf, ok := unbracket(e).(*ast.ExprConstFetch)
	if !ok {
		return false
	}
	var parts []ast.Vertex
	switch nm := cf.Const.(type) {
	case *ast.Name:
		parts = nm.Parts
	case *ast.NameFullyQualified:
		parts = nm.Parts
	default:
		return false
	}
	if len(parts) != 1 {
		return false
	}
	part, ok := parts[0].(*ast.NamePart)
	return ok && Fold(string(part.Value)) == "null"
}

func (c *collector) isStaticStringLiteral(e ast.Vertex) bool {
	ss, ok := unbracket(e).(*ast.ScalarString)
	if !ok {
		return false
	}
	raw, _, _, ok := c.stringLiteral(ss)
	return ok && Fold(unescapeClassString(raw)) == "static"
}

func (c *collector) parseBindThis(expr ast.Vertex, has bool) (recv, bool, bool) {
	if !has {
		return recv{}, false, true
	}
	if isNullLiteral(expr) {
		return recv{}, true, false
	}
	return c.recv(expr), false, false
}

func (c *collector) parseBindScope(expr ast.Vertex, has bool) (scopeR recv, keep, noScope bool) {
	if !has || c.isStaticStringLiteral(expr) {
		return recv{}, true, false
	}
	if isNullLiteral(expr) {
		return recv{}, false, true
	}
	return c.classOrRecv(expr), false, false
}

func (c *collector) parseMethodBind(method string, args []ast.Vertex) rawBind {
	var newThisExpr, newScopeExpr ast.Vertex
	hasNewThis, hasNewScope, spread := false, false, false
	for i, a := range args {
		arg, ok := a.(*ast.Argument)
		if !ok {
			continue
		}
		if arg.VariadicTkn != nil {
			spread = true
			continue
		}
		if arg.Name != nil {
			switch identName(arg.Name) {
			case "newThis":
				newThisExpr, hasNewThis = arg.Expr, true
			case "newScope":
				newScopeExpr, hasNewScope = arg.Expr, true
			}
			continue
		}
		if spread {
			continue
		}
		switch i {
		case 0:
			newThisExpr, hasNewThis = arg.Expr, true
		case 1:
			newScopeExpr, hasNewScope = arg.Expr, true
		}
	}
	if method == "call" {
		if !hasNewThis {
			return rawBind{unknown: true}
		}
		thisR, noThis, unk := c.parseBindThis(newThisExpr, hasNewThis)
		return rawBind{thisR: thisR, noThis: noThis, fromThis: true, unknown: unk}
	}
	if spread {
		return rawBind{unknown: true}
	}
	thisR, noThis, unk := c.parseBindThis(newThisExpr, hasNewThis)
	if unk {
		return rawBind{unknown: true}
	}
	scopeR, keep, noScope := c.parseBindScope(newScopeExpr, hasNewScope)
	return rawBind{thisR: thisR, noThis: noThis, scopeR: scopeR, keep: keep, noScope: noScope}
}

func bindClosureArg(args []ast.Vertex) ast.Vertex {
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
		if arg.Name != nil {
			if identName(arg.Name) == "closure" {
				return arg.Expr
			}
			continue
		}
		if !spread && i == 0 {
			return arg.Expr
		}
	}
	return nil
}

// rebindChainRoot unwraps nested Closure::bind(...) and ->bindTo(...) calls to find the underlying closure literal or
// variable. chained is true when at least one bind or bindTo call was unwrapped.
func (c *collector) rebindChainRoot(e ast.Vertex) (ast.Vertex, bool) {
	chained := false
	for {
		e = unbracket(e)
		switch n := e.(type) {
		case *ast.ExprMethodCall:
			if Fold(identName(n.Method)) == "bindto" {
				e = n.Var
				chained = true
				continue
			}
		case *ast.ExprNullsafeMethodCall:
			if Fold(identName(n.Method)) == "bindto" {
				e = n.Var
				chained = true
				continue
			}
		case *ast.ExprStaticCall:
			if Fold(identName(n.Call)) == "bind" && c.classKeyOf(n.Class, n.Position) == classKey("Closure") {
				if ce := bindClosureArg(n.Args); ce != nil {
					e = ce
					chained = true
					continue
				}
			}
		}
		return e, chained
	}
}

func (c *collector) recordClosureRebind(call ast.Vertex, target ast.Vertex, rb rawBind) {
	e, chained := c.rebindChainRoot(target)
	if chained {
		rb = rawBind{unknown: true}
	}
	switch e.(type) {
	case *ast.ExprClosure, *ast.ExprArrowFunction:
		if existing, ok := c.closureBind[e]; ok && existing.unknown {
			return
		}
		c.closureBind[e] = rb
	case *ast.ExprVariable:
		if v := variable(e); v != "" && !superglobals[v] {
			if !chained {
				c.ignoreVarRead[e] = true
			}
			c.event(call, event{kind: closureRebind, name: v, bind: rb})
		}
	}
}

// closureMethodRebind records a visible Closure::call or Closure::bindTo rebinding on a closure/arrow-function literal
// or on a plain variable standing as the receiver.
func (c *collector) closureMethodRebind(call, target, method ast.Vertex, args []ast.Vertex) {
	m := Fold(identName(method))
	if m != "call" && m != "bindto" {
		return
	}
	c.recordClosureRebind(call, target, c.parseMethodBind(m, args))
}

// closureStaticRebind records a visible Closure::bind rebinding on a closure/arrow-function literal or plain variable.
func (c *collector) closureStaticRebind(n *ast.ExprStaticCall) {
	if Fold(identName(n.Call)) != "bind" || c.classKeyOf(n.Class, n.Position) != classKey("Closure") {
		return
	}
	var closureExpr, newThisExpr, newScopeExpr ast.Vertex
	hasNewThis, hasNewScope, spread := false, false, false
	for i, a := range n.Args {
		arg, ok := a.(*ast.Argument)
		if !ok {
			continue
		}
		if arg.VariadicTkn != nil {
			spread = true
			continue
		}
		if arg.Name != nil {
			switch identName(arg.Name) {
			case "closure":
				closureExpr = arg.Expr
			case "newThis":
				newThisExpr, hasNewThis = arg.Expr, true
			case "newScope":
				newScopeExpr, hasNewScope = arg.Expr, true
			}
			continue
		}
		if spread {
			continue
		}
		switch i {
		case 0:
			closureExpr = arg.Expr
		case 1:
			newThisExpr, hasNewThis = arg.Expr, true
		case 2:
			newScopeExpr, hasNewScope = arg.Expr, true
		}
	}
	if closureExpr == nil {
		return
	}
	if spread {
		c.recordClosureRebind(n, closureExpr, rawBind{unknown: true})
		return
	}
	thisR, noThis, unk := c.parseBindThis(newThisExpr, hasNewThis)
	if unk {
		c.recordClosureRebind(n, closureExpr, rawBind{unknown: true})
		return
	}
	scopeR, keep, noScope := c.parseBindScope(newScopeExpr, hasNewScope)
	c.recordClosureRebind(n, closureExpr, rawBind{thisR: thisR, noThis: noThis, scopeR: scopeR, keep: keep, noScope: noScope})
}

func (c *collector) ExprMethodCall(n *ast.ExprMethodCall) {
	c.closureMethodRebind(n, n.Var, n.Method, n.Args)
	r := c.recv(n.Var)
	c.memberSite(MemberMethod, n.Method, r, false, false, ScopeCaller)
	if len(n.Args) == 0 {
		return
	}
	if name := identName(n.Method); name != "" && r.known() {
		callee := rawCallee{r: r, method: Fold(name)}
		caller := ""
		if n.Position != nil {
			caller = c.classKeyAt(n.Position.StartPos)
		}
		c.callGuards(callee, true, n.Args)
		c.recordNamedArgs(callee, caller, n.Args)
		c.callCandidates(callee, n.Args)
		return
	}
	c.callGuards(rawCallee{}, false, n.Args)
}

func (c *collector) ExprNullsafeMethodCall(n *ast.ExprNullsafeMethodCall) {
	c.closureMethodRebind(n, n.Var, n.Method, n.Args)
	r := c.recv(n.Var)
	c.memberSite(MemberMethod, n.Method, r, false, false, ScopeCaller)
	if len(n.Args) == 0 {
		return
	}
	if name := identName(n.Method); name != "" && r.known() {
		callee := rawCallee{r: r, method: Fold(name)}
		caller := ""
		if n.Position != nil {
			caller = c.classKeyAt(n.Position.StartPos)
		}
		c.callGuards(callee, true, n.Args)
		c.recordNamedArgs(callee, caller, n.Args)
		c.callCandidates(callee, n.Args)
		return
	}
	c.callGuards(rawCallee{}, false, n.Args)
}

func (c *collector) ExprPropertyFetch(n *ast.ExprPropertyFetch) {
	c.memberSite(MemberProperty, n.Prop, c.recv(n.Var), false, false, ScopeCaller)
}

func (c *collector) ExprNullsafePropertyFetch(n *ast.ExprNullsafePropertyFetch) {
	c.memberSite(MemberProperty, n.Prop, c.recv(n.Var), false, false, ScopeCaller)
}

func (c *collector) ExprStaticCall(n *ast.ExprStaticCall) {
	c.closureStaticRebind(n)
	r := c.staticRecv(n.Class, n.Position)
	c.memberSite(MemberMethod, n.Call, r, true, false, ScopeCaller)
	if len(n.Args) == 0 {
		return
	}
	if name := identName(n.Call); name != "" && r.known() {
		callee := rawCallee{r: r, method: Fold(name), static: true}
		caller := ""
		if n.Position != nil {
			caller = c.classKeyAt(n.Position.StartPos)
		}
		c.callGuards(callee, true, n.Args)
		c.recordNamedArgs(callee, caller, n.Args)
		c.callCandidates(callee, n.Args)
		return
	}
	c.callGuards(rawCallee{}, false, n.Args)
}

func (c *collector) ExprStaticPropertyFetch(n *ast.ExprStaticPropertyFetch) {
	c.ignoreVarRead[n.Prop] = true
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
	c.sites = append(c.sites, site{kind: MemberProperty, name: name, r: c.staticRecv(n.Class, n.Position), caller: c.classKeyAt(p.StartPos), staticAccess: true, offset: p.StartPos, at: at})
}

func (c *collector) ExprClassConstFetch(n *ast.ExprClassConstFetch) {
	c.memberSite(MemberConst, n.Const, c.staticRecv(n.Class, n.Position), true, false, ScopeCaller)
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
		caller, at := "", 0
		if n.Position != nil {
			at = n.Position.StartPos
			caller = c.classKeyAt(at)
		}
		base := relBaseKind(n.Class)
		cls := c.classKeyOf(n.Class, n.Position)
		if cls == "" {
			if sc, ok := n.Class.(*ast.StmtClass); ok && sc.Name == nil && sc.Position != nil {
				cls = anonClassKey(c.fileTag, sc.Position.StartPos)
			}
		}
		return recv{base: base, classes: classList(cls), at: at, caller: caller}
	case *ast.ExprClone:
		return c.recv(n.Expr)
	case *ast.ExprClosure, *ast.ExprArrowFunction:
		caller := ""
		if p := n.GetPosition(); p != nil {
			caller = c.classKeyAt(p.StartPos)
		}
		return recv{classes: []string{classKey("Closure")}, caller: caller}
	case *ast.ExprVariable:
		if n.Position == nil {
			return recv{}
		}
		if id, ok := n.Name.(*ast.Identifier); ok && string(id.Value) == "$this" {
			return recv{base: BaseThis, at: n.Position.StartPos, caller: c.classKeyAt(n.Position.StartPos)}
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
		if name != "" && Fold(name) != "class" {
			return c.staticRecv(n.Class, n.Position).step(MemberConst, name, true)
		}
	}
	return recv{}
}

// staticRecv is the receiver of `class::member`: a named class, self, static or parent, or an expression.
func (c *collector) staticRecv(class ast.Vertex, p *position.Position) recv {
	switch class.(type) {
	case *ast.Name, *ast.NameFullyQualified, *ast.NameRelative, *ast.Identifier:
		caller, at := "", 0
		if p != nil {
			at = p.StartPos
			caller = c.classKeyAt(at)
		}
		base := relBaseKind(class)
		return recv{base: base, classes: classList(c.classKeyOf(class, p)), at: at, caller: caller, parent: base == BaseParent}
	}
	return c.recv(class)
}

func relBaseKind(v ast.Vertex) BaseKind {
	switch n := v.(type) {
	case *ast.Identifier: // `static` in `static::` and `new static`
		if Fold(string(n.Value)) == "static" {
			return BaseStatic
		}
	case *ast.Name:
		if len(n.Parts) == 1 {
			if part, ok := n.Parts[0].(*ast.NamePart); ok {
				switch Fold(string(part.Value)) {
				case "self":
					return BaseSelf
				case "static":
					return BaseStatic
				case "parent":
					return BaseParent
				}
			}
		}
	}
	return BaseClasses
}

// classOrRecv is the receiver of a class name string, `Foo::class`, or an object expression.
func (c *collector) classOrRecv(e ast.Vertex) recv {
	switch n := unbracket(e).(type) {
	case *ast.ExprClassConstFetch:
		if Fold(identName(n.Const)) == "class" {
			r := c.staticRecv(n.Class, n.Position)
			r.parent = false
			return r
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
		if Fold(string(n.Value)) == "static" {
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
		switch single := Fold(string(part.Value)); {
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

// classKeyAt is the key of the class-like around the byte offset at (including synthetic keys of anonymous classes);
// "" outside one.
func (c *collector) classKeyAt(at int) string {
	if k := c.classDeclAt(at); k != nil {
		return k.key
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
		s := Fold(string(n.Value))
		return s == "mixed" || s == "object"
	case *ast.Name:
		if len(n.Parts) == 1 {
			if part, ok := n.Parts[0].(*ast.NamePart); ok {
				s := Fold(string(part.Value))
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
		switch Fold(string(n.Value)) {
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
				switch Fold(string(part.Value)) {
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

func isIdentChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

func (c *collector) StmtPropertyList(n *ast.StmtPropertyList) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	pd := c.collectDoc(n, false)
	types := c.types(n.Type, pd.docType("var", ""), p.StartPos)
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
		d.EditRange = d.NameRange
		d.Relations = types
	}
}

// Parameter gives its variable the declared type, from the parameter or the `@param` of its function; an untyped
// parameter makes it unknown. A promoted constructor parameter also declares a property, and any bytes after its
// variable or default value (promoted property hooks) are isolated in an opaque scope.
func (c *collector) Parameter(n *ast.Parameter) {
	c.ignoreVarRead[n.Var] = true
	p := n.GetPosition()
	c.collectDoc(n, false)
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
	types := c.types(n.Type, c.paramDoc[n].docType("param", name), p.StartPos)
	if len(n.Modifiers) > 0 {
		propTypes := append(slices.Clone(types), Relation{Kind: RelPromoted})
		if hasModifier(n.Modifiers, "private") {
			propTypes = append(propTypes, Relation{Kind: RelPrivate})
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
	c.collectDoc(n, false)
	var traits []string
	for _, t := range n.Traits {
		if key := c.classKeyOf(t, n.Position); key != "" {
			traits = append(traits, key)
		}
	}
	k := c.classDeclAt(n.Position.StartPos)
	ownerClass := ""
	var rels *[]Relation
	if k != nil && k.decl >= 0 {
		ownerClass = k.key
		rels = &c.decls[k.decl].Relations
		for _, key := range traits {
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
			if ad.Trait != nil {
				if trKey := c.classKeyOf(ad.Trait, ad.Position); trKey != "" {
					c.memberSite(MemberMethod, ad.Method, recv{classes: []string{trKey}, caller: ownerClass}, true, true, ScopeClass)
				}
			}
			if rels != nil {
				for _, ex := range ad.Insteadof {
					if exKey := c.classKeyOf(ex, ad.Position); exKey != "" {
						*rels = append(*rels, Relation{Kind: RelTraitExclude, Target: MemberKey(MemberMethod, exKey, method)})
					}
				}
			}
		case *ast.StmtTraitUseAlias:
			orig := identName(ad.Method)
			if orig == "" {
				continue
			}
			traitKey := ""
			var targetTraits []string
			if ad.Trait != nil {
				traitKey = c.classKeyOf(ad.Trait, ad.Position)
				if traitKey == "" {
					continue
				}
				targetTraits = []string{traitKey}
			} else {
				targetTraits = slices.Clone(traits)
			}
			if len(targetTraits) > 0 {
				c.memberSite(MemberMethod, ad.Method, recv{classes: targetTraits, caller: ownerClass}, true, true, ScopeClass)
			}
			alias := identName(ad.Alias)
			if alias == "" || rels == nil {
				continue
			}
			*rels = append(*rels, Relation{Kind: RelTraitAlias, Target: TraitAlias(alias, traitKey, orig)})
			if p := ad.Alias.GetPosition(); p != nil {
				c.traitAliases = append(c.traitAliases, TraitAliasDecl{
					Class:  ownerClass,
					Alias:  alias,
					Traits: targetTraits,
					Orig:   orig,
					Range:  c.lines.span(p),
				})
			}
		}
	}
}
