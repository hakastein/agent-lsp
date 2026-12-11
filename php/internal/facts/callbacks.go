package facts

import (
	"regexp"
	"slices"
	"strings"

	"github.com/VKCOM/php-parser/pkg/ast"
	"github.com/VKCOM/php-parser/pkg/position"
)

// Callable form flags for Param.Callable and Candidate.Form.
const (
	CallableNone   = 0
	CallableString = 1
	CallableArray  = 2
	CallableBoth   = CallableString | CallableArray
)

// Param is a parameter of a function or method with flags that matter at query time.
type Param struct {
	Pos            int
	Name           string
	Callable       int    // bitmask of CallableString / CallableArray
	CallableIfDecl string // class key: when non-empty, CallableString also holds if this class-like is declared
	ByRef          bool
	Variadic       bool
	ClosureThis    string // "|"-joined class keys, Static or Self from @param-closure-this
}

// Callee is the function or method a call invokes: either Func (with optional Fallback for an unqualified call in a
// namespace), or Method on Receiver (Static is true for `::` calls and constructors, false for `->`/`?->`).
type Callee struct {
	Func     string
	Fallback string
	Receiver Receiver
	Method   string // lower case
	Static   bool
}

// String encodes c for storage in the index; ParseCallee decodes it.
func (c Callee) String() string {
	if c.Method == "" {
		if c.Func == "" {
			return ""
		}
		return Receiver{Func: c.Func, Fallback: c.Fallback}.String()
	}
	if c.Receiver.Empty() {
		return ""
	}
	r := c.Receiver
	r.Steps = append(slices.Clone(r.Steps), Step{Kind: MemberMethod, Name: c.Method, Static: c.Static})
	return r.String()
}

// ParseCallee decodes a Callee written by Callee.String.
func ParseCallee(s string) Callee {
	r := ParseReceiver(s)
	if r.Empty() {
		return Callee{}
	}
	if len(r.Steps) == 0 {
		return Callee{Func: r.Func, Fallback: r.Fallback}
	}
	last := r.Steps[len(r.Steps)-1]
	r.Steps = r.Steps[:len(r.Steps)-1]
	return Callee{Receiver: r, Method: last.Name, Static: last.Static}
}

// The forms of a callback candidate.
const (
	CandFunc        = "f" // 'func' or 'Ns\func'
	CandClassMethod = "c" // 'Foo::m' or ['Foo', 'm']
	CandRecvMethod  = "m" // [Foo::class, 'm'] or [$obj, 'm']
)

// Candidate is a call argument that becomes a use of a function, a class or a method when the callee resolves to a
// declaration whose matching parameter accepts a callable of its Form.
type Candidate struct {
	Callee     Callee
	ArgPos     int      // 0-based for positional arguments, -1 for named arguments
	ArgName    string   // non-empty for named arguments
	Form       int      // CallableString or CallableArray
	Kind       string   // CandFunc, CandClassMethod or CandRecvMethod
	Target     string   // CandFunc: function key; CandClassMethod: class key; CandRecvMethod: ""
	Name       string   // bare function name (CandFunc) or method name (CandClassMethod, CandRecvMethod)
	Receiver   Receiver // receiver of the method (CandClassMethod, CandRecvMethod)
	Range      Range    // name range inside quotes
	Edit       Range    // last segment range inside quotes for Range
	ClassRange Range    // class name range inside quotes (CandClassMethod only)
	ClassEdit  Range    // last segment range inside quotes for ClassRange
}

type rawCallee struct {
	fn       string
	fallback string
	r        recv
	method   string
	static   bool
}

type rawCandidate struct {
	callee       rawCallee
	argPos       int
	argName      string
	form         int
	kind         string
	target       string
	name         string
	r            recv
	caller       string
	staticAccess bool
	offset       int
	at           Range
	edit         Range
	classRange   Range
	classEdit    Range
}

var (
	identifier     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	qualifiedIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\\[A-Za-z_][A-Za-z0-9_]*)*$`)
)

func (c *collector) declParams(params []ast.Vertex, pd *parsedDoc, at int) []Param {
	var out []Param
	for i, p := range params {
		param, ok := p.(*ast.Parameter)
		if !ok {
			continue
		}
		name := variable(param.Var)
		var paramDoc string
		if name != "" {
			paramDoc = pd.docType("param", name)
		}
		callable, condKey := c.paramCallableMask(param.Type, paramDoc, at)
		closureThis := strings.Join(compactStrings(c.docTypes(pd.docClosureThis(name), at)), "|")
		byRef := param.AmpersandTkn != nil
		if callable != 0 || condKey != "" || byRef || closureThis != "" {
			out = append(out, Param{
				Pos:            i,
				Name:           name,
				Callable:       callable,
				CallableIfDecl: condKey,
				ByRef:          byRef,
				Variadic:       param.VariadicTkn != nil,
				ClosureThis:    closureThis,
			})
		}
	}
	return out
}

// paramCallableMask returns the callback forms (CallableString / CallableArray) that a parameter guarantees to treat
// as callable: a candidate form is accepted only when the type does not accept string (or array) outside callable.
// When PHPDoc mentions unqualified `scalar` in a namespace without `use`, CallableString is conditional on `<ns>\Scalar`
// being declared and returned as condKey instead of in mask.
func (c *collector) paramCallableMask(native ast.Vertex, doc string, at int) (mask int, condKey string) {
	hasCall, plainStr, plainArr, untyped := nativeCallableInfo(native)
	nativeMask := CallableNone
	if hasCall {
		if !plainStr {
			nativeMask |= CallableString
		}
		if !plainArr {
			nativeMask |= CallableArray
		}
	}
	nativeAllowed := CallableNone
	if untyped || hasCall || plainStr {
		nativeAllowed |= CallableString
	}
	if untyped || hasCall || plainArr {
		nativeAllowed |= CallableArray
	}
	docCall, docCallStr, docPlainStr, docCondStr, docPlainArr := c.docCallableInfo(doc)
	if docCall || docCallStr {
		docMask := CallableNone
		if !docPlainStr && !docCondStr {
			docMask |= CallableString
		}
		if docCall && !docPlainArr {
			docMask |= CallableArray
		}
		if !docPlainStr && docCondStr && nativeAllowed&CallableString != 0 {
			condKey = c.classKeyOf(docNameVertex("scalar"), &position.Position{StartPos: at})
		}
		return docMask & nativeAllowed, condKey
	}
	return nativeMask, ""
}

func nativeCallableInfo(v ast.Vertex) (hasCallable, plainStr, plainArr, untyped bool) {
	if v == nil {
		return false, false, false, true
	}
	var walk func(ast.Vertex)
	walk = func(node ast.Vertex) {
		switch n := node.(type) {
		case *ast.Nullable:
			walk(n.Expr)
		case *ast.Union:
			for _, t := range n.Types {
				walk(t)
			}
		case *ast.Intersection:
			for _, t := range n.Types {
				walk(t)
			}
		case *ast.Identifier:
			switch Fold(string(n.Value)) {
			case "callable":
				hasCallable = true
			case "string":
				plainStr = true
			case "array", "iterable":
				plainArr = true
			case "mixed":
				plainStr, plainArr = true, true
			}
		case *ast.Name:
			if len(n.Parts) == 1 {
				if part, ok := n.Parts[0].(*ast.NamePart); ok {
					switch Fold(string(part.Value)) {
					case "callable":
						hasCallable = true
					case "string":
						plainStr = true
					case "array", "iterable":
						plainArr = true
					case "mixed":
						plainStr, plainArr = true, true
					}
				}
			}
		}
	}
	walk(v)
	return hasCallable, plainStr, plainArr, false
}

func (c *collector) docCallableInfo(text string) (hasCallable, hasCallableStr, plainStr, condStr, plainArr bool) {
	if text == "" {
		return false, false, false, false, false
	}
	for _, t := range splitDocTopTerms(text) {
		t = strings.TrimPrefix(t, "?")
		if strings.HasSuffix(t, "[]") {
			plainArr = true
			continue
		}
		lower := Fold(t)
		if lower == "callable" || strings.HasPrefix(lower, "callable(") {
			hasCallable = true
			continue
		}
		if lower == "callable-string" {
			hasCallableStr = true
			continue
		}
		base := lower
		if i := strings.IndexAny(base, "<{"); i >= 0 {
			base = base[:i]
		}
		switch {
		case base == "mixed":
			plainStr, plainArr = true, true
		case base == "string" ||
			(strings.HasSuffix(base, "-string") && base != "callable-string") ||
			strings.HasPrefix(base, "'") || strings.HasPrefix(base, `"`):
			plainStr = true
		case base == "scalar":
			kw, cond := c.docKeyword(base)
			if kw {
				plainStr = true
			} else if cond {
				condStr = true
			}
		case base == "array" || base == "list" || base == "non-empty-array" || base == "non-empty-list" || base == "iterable":
			plainArr = true
		}
	}
	return hasCallable, hasCallableStr, plainStr, condStr, plainArr
}

// recordNamedArgs records every named argument `name: expr` in args for a known callee.
func (c *collector) recordNamedArgs(callee rawCallee, caller string, args []ast.Vertex) {
	for _, a := range args {
		arg, ok := a.(*ast.Argument)
		if !ok || arg.Name == nil {
			continue
		}
		name := identName(arg.Name)
		p := arg.Name.GetPosition()
		if name == "" || p == nil {
			continue
		}
		c.namedArgs = append(c.namedArgs, rawNamedArg{
			callee: callee,
			caller: caller,
			name:   name,
			offset: p.StartPos,
			at:     c.lines.span(p),
		})
	}
}

// stringNameCalls maps PHP built-in function names whose string-literal arguments name symbols (classes, functions,
// constants, or members) to the collector handlers that record them.
var stringNameCalls = map[string]func(*collector, []ast.Vertex){
	"method_exists":     func(c *collector, args []ast.Vertex) { c.memberExists(MemberMethod, args) },
	"property_exists":   func(c *collector, args []ast.Vertex) { c.memberExists(MemberProperty, args) },
	"defined":           func(c *collector, args []ast.Vertex) { c.constStringArg(args, "constant_name") },
	"constant":          func(c *collector, args []ast.Vertex) { c.constStringArg(args, "name") },
	"class_exists":      func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "class") },
	"interface_exists":  func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "interface") },
	"trait_exists":      func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "trait") },
	"enum_exists":       func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "enum") },
	"function_exists":   func(c *collector, args []ast.Vertex) { c.funcStringArg(args, 0, "function") },
	"is_a":              func(c *collector, args []ast.Vertex) { c.isAClassArgs(args, false) },
	"is_subclass_of":    func(c *collector, args []ast.Vertex) { c.isAClassArgs(args, true) },
	"class_alias":       func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "class") },
	"get_parent_class":  func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "object_or_class") },
	"get_class_methods": func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "object_or_class") },
	"get_class_vars":    func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "class") },
	"class_implements":  func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "object_or_class") },
	"class_parents":     func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "object_or_class") },
	"class_uses":        func(c *collector, args []ast.Vertex) { c.classStringArg(args, 0, "object_or_class") },
}

func (c *collector) stringLastSegment(from, end int, raw string) Range {
	segOff := strings.LastIndex(raw, `\`) + 1
	return Range{Start: c.lines.at(from + segOff), End: c.lines.at(end)}
}

// stringArg extracts the string literal at positional index pos or named parameter param.
func (c *collector) stringArg(args []ast.Vertex, pos int, param string) (raw string, from, end int, s *ast.ScalarString, ok bool) {
	arg := callArg(args, pos, param)
	if arg == nil {
		return "", 0, 0, nil, false
	}
	s, ok = unbracket(arg.Expr).(*ast.ScalarString)
	if !ok || s.Position == nil {
		return "", 0, 0, nil, false
	}
	raw, from, end, ok = c.stringLiteral(s)
	return raw, from, end, s, ok
}

// constStringArg records a constant link or class-constant site from defined('X') / constant('Foo::X').
func (c *collector) constStringArg(args []ast.Vertex, param string) {
	raw, from, end, s, ok := c.stringArg(args, 0, param)
	if !ok {
		return
	}
	if classRaw, constRaw, hasSep := strings.Cut(raw, "::"); hasSep {
		if !identifier.MatchString(constRaw) || Fold(constRaw) == "class" {
			return
		}
		cls, selfRel := c.stringClassKey(classRaw, s.Position)
		if cls == "" && selfRel == "" {
			return
		}
		caller := c.classKeyAt(from)
		constRange := Range{Start: c.lines.at(from + len(classRaw) + 2), End: c.lines.at(end)}
		if cls != "" {
			classEnd := from + len(classRaw)
			c.links = append(c.links, Link{
				Key:  cls,
				Name: Range{Start: c.lines.at(from), End: c.lines.at(classEnd)},
				Edit: c.stringLastSegment(from, classEnd, classRaw),
				NS:   c.nsID,
			})
			c.sites = append(c.sites, site{
				kind: MemberConst, name: constRaw,
				r: recv{classes: []string{cls}, caller: caller}, caller: caller, staticAccess: true, indirect: true, offset: from, at: constRange,
			})
			return
		}
		c.sites = append(c.sites, site{
			kind: MemberConst, name: constRaw,
			r:      recv{classes: []string{selfRel}, caller: caller, parent: Fold(unescapeClassString(classRaw)) == "parent"},
			caller: caller, staticAccess: true, indirect: true, offset: from, at: constRange,
		})
		return
	}
	clean := unescapeClassString(raw)
	if !qualifiedIdent.MatchString(clean) {
		return
	}
	if !strings.Contains(clean, `\`) && reserved[constRef][Fold(clean)] {
		return
	}
	c.links = append(c.links, Link{
		Key:  constKey(clean),
		Name: Range{Start: c.lines.at(from), End: c.lines.at(end)},
		Edit: c.stringLastSegment(from, end, raw),
		NS:   c.nsID,
	})
}

// classStringArg records a class link from a string literal argument of known reflection/existence functions.
func (c *collector) classStringArg(args []ast.Vertex, pos int, param string) {
	raw, from, end, s, ok := c.stringArg(args, pos, param)
	if !ok {
		return
	}
	cls, _ := c.stringClassKey(raw, s.Position)
	if cls == "" {
		return
	}
	c.links = append(c.links, Link{
		Key:  cls,
		Name: Range{Start: c.lines.at(from), End: c.lines.at(end)},
		Edit: c.stringLastSegment(from, end, raw),
		NS:   c.nsID,
	})
}

// funcStringArg records a function link (no fallback) from function_exists('Ns\f').
func (c *collector) funcStringArg(args []ast.Vertex, pos int, param string) {
	raw, from, end, _, ok := c.stringArg(args, pos, param)
	if !ok {
		return
	}
	clean := unescapeClassString(raw)
	if !qualifiedIdent.MatchString(clean) {
		return
	}
	c.links = append(c.links, Link{
		Key:  functionKey(clean),
		Name: Range{Start: c.lines.at(from), End: c.lines.at(end)},
		Edit: c.stringLastSegment(from, end, raw),
		NS:   c.nsID,
	})
}

// isAClassArgs records class links for is_a (defaultAllow=false) and is_subclass_of (defaultAllow=true).
func (c *collector) isAClassArgs(args []ast.Vertex, defaultAllow bool) {
	c.classStringArg(args, 1, "class")
	arg2 := callArg(args, 2, "allow_string")
	allow := false
	if arg2 != nil {
		val, ok := boolLiteral(arg2.Expr)
		allow = ok && val
	} else if defaultAllow && !spreads(args) {
		allow = true
	}
	if allow {
		c.classStringArg(args, 0, "object_or_class")
	}
}

func boolLiteral(e ast.Vertex) (val, ok bool) {
	cf, ok := unbracket(e).(*ast.ExprConstFetch)
	if !ok {
		return false, false
	}
	var parts []ast.Vertex
	switch nm := cf.Const.(type) {
	case *ast.Name:
		parts = nm.Parts
	case *ast.NameFullyQualified:
		parts = nm.Parts
	default:
		return false, false
	}
	if len(parts) != 1 {
		return false, false
	}
	part, ok := parts[0].(*ast.NamePart)
	if !ok {
		return false, false
	}
	switch Fold(string(part.Value)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

func isClassNameExpr(e ast.Vertex) bool {
	switch n := unbracket(e).(type) {
	case *ast.ScalarString:
		return true
	case *ast.ExprClassConstFetch:
		return Fold(identName(n.Const)) == "class"
	}
	return false
}

// memberExists records a class link when the first argument is a class string literal, and a member access for
// method_exists(X, 'm') or property_exists(X, 'p'). For method_exists on an object expression, PHP checks the full
// method table including inherited private methods (ScopeAny); class-name forms never match inherited private members
// (ScopeClass). property_exists on an object expression also checks the object's properties from the calling scope,
// so it is recorded as an object access: an ancestor's private property is found from inside that ancestor.
func (c *collector) memberExists(kind string, args []ast.Vertex) {
	c.classStringArg(args, 0, "object_or_class")
	arg0 := callArg(args, 0, "object_or_class")
	param1 := "method"
	if kind == MemberProperty {
		param1 = "property"
	}
	raw, from, end, _, ok := c.stringArg(args, 1, param1)
	if arg0 == nil || !ok || !identifier.MatchString(raw) {
		return
	}
	ms := ScopeClass
	className := isClassNameExpr(arg0.Expr)
	if kind == MemberMethod && !className {
		ms = ScopeAny
	}
	c.sites = append(c.sites, site{
		kind:         kind,
		name:         raw,
		r:            c.classOrRecv(arg0.Expr),
		caller:       c.classKeyAt(from),
		staticAccess: kind == MemberMethod || className,
		indirect:     true,
		memberScope:  ms,
		offset:       from,
		at:           Range{Start: c.lines.at(from), End: c.lines.at(end)},
	})
}

// callArg returns the argument matching 0-based position pos or parameter name; nil when absent or after a spread.
func callArg(args []ast.Vertex, pos int, name string) *ast.Argument {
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
			if identName(arg.Name) == name {
				return arg
			}
			continue
		}
		if !spread && i == pos {
			return arg
		}
	}
	return nil
}

func (c *collector) callCandidates(callee rawCallee, args []ast.Vertex) {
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
		argPos, argName := -1, ""
		if arg.Name != nil {
			argName = identName(arg.Name)
			if argName == "" {
				continue
			}
		} else {
			if spread {
				continue
			}
			argPos = i
		}
		c.candidate(callee, argPos, argName, arg.Expr)
	}
}

func (c *collector) candidate(callee rawCallee, argPos int, argName string, expr ast.Vertex) {
	switch n := unbracket(expr).(type) {
	case *ast.ScalarString:
		raw, from, end, ok := c.stringLiteral(n)
		if !ok {
			return
		}
		caller := c.classKeyAt(from)
		if classRaw, methodRaw, hasSep := strings.Cut(raw, "::"); hasSep {
			if !identifier.MatchString(methodRaw) {
				return
			}
			cls, selfRel := c.stringClassKey(classRaw, n.Position)
			if cls == "" && selfRel == "" {
				return
			}
			methodRange := Range{Start: c.lines.at(from + len(classRaw) + 2), End: c.lines.at(end)}
			if cls != "" {
				classEnd := from + len(classRaw)
				classRange := Range{Start: c.lines.at(from), End: c.lines.at(classEnd)}
				classEdit := c.stringLastSegment(from, classEnd, classRaw)
				c.cands = append(c.cands, rawCandidate{
					callee: callee, argPos: argPos, argName: argName, form: CallableString,
					kind: CandClassMethod, target: cls, name: methodRaw,
					r: recv{classes: []string{cls}, caller: caller}, caller: caller, staticAccess: true, offset: from,
					at: methodRange, edit: methodRange, classRange: classRange, classEdit: classEdit,
				})
				return
			}
			c.cands = append(c.cands, rawCandidate{
				callee: callee, argPos: argPos, argName: argName, form: CallableString,
				kind: CandRecvMethod, name: methodRaw,
				r: recv{classes: []string{selfRel}, caller: caller}, caller: caller, staticAccess: true, offset: from, at: methodRange, edit: methodRange,
			})
			return
		}
		clean := unescapeClassString(raw)
		if !qualifiedIdent.MatchString(clean) {
			return
		}
		c.cands = append(c.cands, rawCandidate{
			callee: callee, argPos: argPos, argName: argName, form: CallableString,
			kind: CandFunc, target: functionKey(clean), name: clean[strings.LastIndex(clean, `\`)+1:],
			caller: caller, offset: from, at: Range{Start: c.lines.at(from), End: c.lines.at(end)}, edit: c.stringLastSegment(from, end, raw),
		})
	case *ast.ExprArray:
		if len(n.Items) != 2 {
			return
		}
		it0, ok0 := n.Items[0].(*ast.ExprArrayItem)
		it1, ok1 := n.Items[1].(*ast.ExprArrayItem)
		if !ok0 || !ok1 || it0.Key != nil || it1.Key != nil || it0.EllipsisTkn != nil || it1.EllipsisTkn != nil {
			return
		}
		methodRaw, mFrom, mEnd, ok := c.stringLiteral(unbracket(it1.Val))
		if !ok || !identifier.MatchString(methodRaw) {
			return
		}
		caller := c.classKeyAt(mFrom)
		methodRange := Range{Start: c.lines.at(mFrom), End: c.lines.at(mEnd)}
		first := unbracket(it0.Val)
		if s, ok := first.(*ast.ScalarString); ok {
			classRaw, cFrom, cEnd, ok := c.stringLiteral(s)
			if !ok {
				return
			}
			cls, selfRel := c.stringClassKey(classRaw, s.Position)
			if cls == "" && selfRel == "" {
				return
			}
			if cls != "" {
				classRange := Range{Start: c.lines.at(cFrom), End: c.lines.at(cEnd)}
				classEdit := c.stringLastSegment(cFrom, cEnd, classRaw)
				c.cands = append(c.cands, rawCandidate{
					callee: callee, argPos: argPos, argName: argName, form: CallableArray,
					kind: CandClassMethod, target: cls, name: methodRaw,
					r: recv{classes: []string{cls}, caller: caller}, caller: caller, staticAccess: true, offset: mFrom,
					at: methodRange, edit: methodRange, classRange: classRange, classEdit: classEdit,
				})
				return
			}
			c.cands = append(c.cands, rawCandidate{
				callee: callee, argPos: argPos, argName: argName, form: CallableArray,
				kind: CandRecvMethod, name: methodRaw,
				r: recv{classes: []string{selfRel}, caller: caller}, caller: caller, staticAccess: true, offset: mFrom, at: methodRange, edit: methodRange,
			})
			return
		}
		r := c.classOrRecv(first)
		if !r.known() {
			return
		}
		isClassConst := false
		if cc, ok := first.(*ast.ExprClassConstFetch); ok && Fold(identName(cc.Const)) == "class" {
			isClassConst = true
		}
		c.cands = append(c.cands, rawCandidate{
			callee: callee, argPos: argPos, argName: argName, form: CallableArray,
			kind: CandRecvMethod, name: methodRaw,
			r: r, caller: caller, staticAccess: isClassConst, offset: mFrom, at: methodRange, edit: methodRange,
		})
	}
}

// stringLiteral returns the raw text inside the quotes of a ScalarString and its byte range [from, end).
func (c *collector) stringLiteral(v ast.Vertex) (raw string, from, end int, ok bool) {
	s, ok := v.(*ast.ScalarString)
	if !ok || s.Position == nil {
		return "", 0, 0, false
	}
	text := string(c.lines.src[s.Position.StartPos:s.Position.EndPos])
	open := strings.IndexAny(text, `'"`)
	if open < 0 || len(text)-open < 3 {
		return "", 0, 0, false
	}
	return text[open+1 : len(text)-1], s.Position.StartPos + open + 1, s.Position.EndPos - 1, true
}

func unescapeClassString(raw string) string {
	return strings.TrimPrefix(strings.ReplaceAll(raw, `\\`, `\`), `\`)
}

// stringClassKey interprets a string literal as a fully qualified class name (ignoring namespace and use). It
// returns cls for an ordinary class name, or selfRel for self/static/parent (which is a receiver, not a class link).
func (c *collector) stringClassKey(raw string, p *position.Position) (cls, selfRel string) {
	clean := unescapeClassString(raw)
	if !qualifiedIdent.MatchString(clean) {
		return "", ""
	}
	if !strings.Contains(clean, `\`) {
		switch lower := Fold(clean); {
		case lower == "self" || lower == "static":
			if p != nil {
				return "", c.classKeyAt(p.StartPos)
			}
			return "", ""
		case lower == "parent":
			if p != nil {
				if k := c.classDeclAt(p.StartPos); k != nil {
					return "", k.parent
				}
			}
			return "", ""
		case reserved[classRef][lower]:
			return "", ""
		}
	}
	return classKey(clean), ""
}
