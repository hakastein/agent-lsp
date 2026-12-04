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
	Pos         int
	Name        string
	Callable    int // bitmask of CallableString / CallableArray
	ByRef       bool
	Variadic    bool
	ClosureThis string // "|"-joined class keys, Static or Self from @param-closure-this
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
	ClassRange Range    // class name range inside quotes (CandClassMethod only)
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
	at           Range
	classRange   Range
}

var (
	identifier     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	qualifiedIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\\[A-Za-z_][A-Za-z0-9_]*)*$`)
)

func (c *collector) declParams(params []ast.Vertex, doc string, at int) []Param {
	var out []Param
	for i, p := range params {
		param, ok := p.(*ast.Parameter)
		if !ok {
			continue
		}
		name := variable(param.Var)
		var paramDoc string
		if name != "" {
			paramDoc = docType(doc, "param", name)
		}
		callable := paramCallableMask(param.Type, paramDoc)
		closureThis := strings.Join(compactStrings(c.docTypes(docClosureThis(doc, name), at)), "|")
		byRef := param.AmpersandTkn != nil
		if callable != 0 || byRef || closureThis != "" {
			out = append(out, Param{
				Pos:         i,
				Name:        name,
				Callable:    callable,
				ByRef:       byRef,
				Variadic:    param.VariadicTkn != nil,
				ClosureThis: closureThis,
			})
		}
	}
	return out
}

func docClosureThis(doc, name string) string {
	if doc == "" || name == "" {
		return ""
	}
	for _, tag := range []string{"phpstan-param-closure-this", "psalm-param-closure-this", "param-closure-this"} {
		found := ""
		forEachDocTag(doc, tag, func(typ, v string) bool {
			if v == name {
				found = typ
				return false
			}
			return true
		})
		if found != "" {
			return found
		}
	}
	return ""
}

// paramCallableMask returns the callback forms (CallableString / CallableArray) that a parameter guarantees to treat
// as callable: a candidate form is accepted only when the type does not accept string (or array) outside callable.
func paramCallableMask(native ast.Vertex, doc string) int {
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
	docCall, docCallStr, docPlainStr, docPlainArr := docCallableInfo(doc)
	if docCall || docCallStr {
		docMask := CallableNone
		if !docPlainStr {
			docMask |= CallableString
		}
		if docCall && !docPlainArr {
			docMask |= CallableArray
		}
		return docMask & nativeAllowed
	}
	return nativeMask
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
			switch strings.ToLower(string(n.Value)) {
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
					switch strings.ToLower(string(part.Value)) {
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

func docCallableInfo(text string) (hasCallable, hasCallableStr, plainStr, plainArr bool) {
	if text == "" {
		return false, false, false, false
	}
	for _, t := range splitDocUnion(text) {
		t = strings.TrimPrefix(t, "?")
		if strings.HasSuffix(t, "[]") {
			plainArr = true
			continue
		}
		lower := strings.ToLower(t)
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
		case base == "string" || base == "scalar" ||
			(strings.HasSuffix(base, "-string") && base != "callable-string") ||
			strings.HasPrefix(base, "'") || strings.HasPrefix(base, `"`):
			plainStr = true
		case base == "array" || base == "list" || base == "non-empty-array" || base == "non-empty-list" || base == "iterable":
			plainArr = true
		}
	}
	return hasCallable, hasCallableStr, plainStr, plainArr
}

// memberExists records a member access for method_exists(X, 'm') or property_exists(X, 'p').
func (c *collector) memberExists(kind string, args []ast.Vertex) {
	arg0 := callArg(args, 0, "object_or_class")
	param1 := "method"
	if kind == MemberProperty {
		param1 = "property"
	}
	arg1 := callArg(args, 1, param1)
	if arg0 == nil || arg1 == nil {
		return
	}
	raw, from, end, ok := c.stringLiteral(unbracket(arg1.Expr))
	if !ok || !identifier.MatchString(raw) {
		return
	}
	c.sites = append(c.sites, site{
		kind:         kind,
		name:         raw,
		r:            c.classOrRecv(arg0.Expr),
		caller:       c.classKeyAt(from),
		staticAccess: true,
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
				classRange := Range{Start: c.lines.at(from), End: c.lines.at(from + len(classRaw))}
				c.cands = append(c.cands, rawCandidate{
					callee: callee, argPos: argPos, argName: argName, form: CallableString,
					kind: CandClassMethod, target: cls, name: methodRaw,
					r: recv{classes: []string{cls}, caller: caller}, caller: caller, staticAccess: true, at: methodRange, classRange: classRange,
				})
				return
			}
			c.cands = append(c.cands, rawCandidate{
				callee: callee, argPos: argPos, argName: argName, form: CallableString,
				kind: CandRecvMethod, name: methodRaw,
				r: recv{classes: []string{selfRel}, caller: caller}, caller: caller, staticAccess: true, at: methodRange,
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
			caller: caller, at: Range{Start: c.lines.at(from), End: c.lines.at(end)},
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
				c.cands = append(c.cands, rawCandidate{
					callee: callee, argPos: argPos, argName: argName, form: CallableArray,
					kind: CandClassMethod, target: cls, name: methodRaw,
					r: recv{classes: []string{cls}, caller: caller}, caller: caller, staticAccess: true, at: methodRange, classRange: classRange,
				})
				return
			}
			c.cands = append(c.cands, rawCandidate{
				callee: callee, argPos: argPos, argName: argName, form: CallableArray,
				kind: CandRecvMethod, name: methodRaw,
				r: recv{classes: []string{selfRel}, caller: caller}, caller: caller, staticAccess: true, at: methodRange,
			})
			return
		}
		r := c.classOrRecv(first)
		if !r.known() {
			return
		}
		isClassConst := false
		if cc, ok := first.(*ast.ExprClassConstFetch); ok && strings.EqualFold(identName(cc.Const), "class") {
			isClassConst = true
		}
		c.cands = append(c.cands, rawCandidate{
			callee: callee, argPos: argPos, argName: argName, form: CallableArray,
			kind: CandRecvMethod, name: methodRaw,
			r: r, caller: caller, staticAccess: isClassConst, at: methodRange,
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
		switch lower := strings.ToLower(clean); {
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
