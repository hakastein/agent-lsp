package facts

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/VKCOM/php-parser/pkg/ast"
	"github.com/VKCOM/php-parser/pkg/position"
	"github.com/VKCOM/php-parser/pkg/token"

	agentlsp "github.com/hakastein/agent-lsp"
)

// What a name refers to, spelled as the alias types of nsresolver: a class-like, a function or a constant.
const (
	classRef    = ""
	functionRef = "function"
	constRef    = "const"
)

// reserved are the unqualified names that name no declaration: the types and self, static and parent where a class
// is named, true, false and null where a constant is.
var reserved = map[string]map[string]bool{
	classRef: {"self": true, "static": true, "parent": true, "int": true, "float": true, "bool": true,
		"string": true, "void": true, "iterable": true, "object": true, "mixed": true, "never": true, "null": true,
		"false": true, "true": true, "array": true, "callable": true},
	constRef:    {"true": true, "false": true, "null": true},
	functionRef: {},
}

// Fold is s with the bytes A–Z in lower case and every other byte as it is: PHP compares the names of classes,
// functions, methods, namespaces and keywords so (zend_str_tolower), and git the names of config sections and keys.
func Fold(s string) string {
	for i := 0; i < len(s); i++ {
		if b := s[i]; b >= 'A' && b <= 'Z' {
			var out strings.Builder
			out.Grow(len(s))
			out.WriteString(s[:i])
			out.WriteByte(b + ('a' - 'A'))
			for j := i + 1; j < len(s); j++ {
				c := s[j]
				if c >= 'A' && c <= 'Z' {
					c += 'a' - 'A'
				}
				out.WriteByte(c)
			}
			return out.String()
		}
	}
	return s
}

// The keys of declared names. PHP compares names of classes, functions and methods ASCII case-insensitively; a constant
// by its namespace ASCII case-insensitively and by its name case-sensitively. Each key starts with a letter of its kind
// and a colon; Qualified drops them. The keys of members are those of MemberKey.

func classKey(fqn string) string    { return "c:" + Fold(fqn) }
func functionKey(fqn string) string { return "f:" + Fold(fqn) }

// anonClassKey is the synthetic key of an anonymous class at byte offset in a file tagged by fileTag. The leading
// `~` cannot start a PHP identifier and is not a separator in receiver or member encodings.
func anonClassKey(fileTag string, offset int) string {
	return "c:~" + fileTag + "~" + strconv.Itoa(offset)
}

// IsAnonClassKey reports whether key is the synthetic key of an anonymous class.
func IsAnonClassKey(key string) bool { return strings.HasPrefix(key, "c:~") }

// IsAnonKey reports whether key names an anonymous class or a member of one.
func IsAnonKey(key string) bool {
	if IsAnonClassKey(key) {
		return true
	}
	if IsMemberKey(key) {
		_, cls, _ := SplitMemberKey(key)
		return IsAnonClassKey(cls)
	}
	return false
}

func constKey(fqn string) string {
	i := strings.LastIndex(fqn, `\`)
	return "k:" + Fold(fqn[:i+1]) + fqn[i+1:]
}

// Qualified is the qualified name of a key: `Ns\Class`, `Ns\Class::method`, `Ns\func`, `Ns\CONST` or
// `Ns\Class::CONST`, in lower case but for the names of constants and properties.
func Qualified(key string) string { return key[2:] }

// IsClassKey reports whether key is the key of a class-like.
func IsClassKey(key string) bool { return strings.HasPrefix(key, "c:") }

// IsFunctionKey reports whether key is the key of a function.
func IsFunctionKey(key string) bool { return strings.HasPrefix(key, "f:") }

// IsConstKey reports whether key is the key of a top-level constant.
func IsConstKey(key string) bool { return strings.HasPrefix(key, "k:") }

// ReplaceKeyName returns key with its final symbol segment replaced by newName, applying PHP's case rules.
func ReplaceKeyName(key, newName string) string {
	if IsMemberKey(key) {
		kind, class, _ := SplitMemberKey(key)
		return MemberKey(kind, class, newName)
	}
	prefix := key[:2]
	q := key[2:]
	ns := ""
	if i := strings.LastIndex(q, `\`); i >= 0 {
		ns = q[:i+1]
	}
	if prefix == "k:" {
		return prefix + ns + newName
	}
	return prefix + ns + Fold(newName)
}

// KeyNamespace returns the namespace part of a non-member key (without a trailing `\`), or "" for the global namespace.
func KeyNamespace(key string) string {
	q := Qualified(key)
	if i := strings.LastIndex(q, `\`); i >= 0 {
		return q[:i]
	}
	return ""
}

// ImportKindForKey returns the `use` import kind ("", "function", "const") for a non-member key.
func ImportKindForKey(key string) string {
	switch {
	case IsFunctionKey(key):
		return functionRef
	case IsConstKey(key):
		return constRef
	default:
		return classRef
	}
}

// ImportAliasForKey normalizes alias according to PHP's case sensitivity for the key's kind.
func ImportAliasForKey(key, alias string) string {
	if IsConstKey(key) {
		return alias
	}
	return Fold(alias)
}

func aliasNorm(kind, alias string) string {
	if kind == constRef {
		return alias
	}
	return Fold(alias)
}

func keyOf(kind, fqn string) string {
	switch kind {
	case functionRef:
		return functionKey(fqn)
	case constRef:
		return constKey(fqn)
	}
	return classKey(fqn)
}

// qualify is name in the namespace in effect.
func (c *collector) qualify(name string) string {
	if c.ns.Namespace == "" {
		return name
	}
	return c.ns.Namespace + `\` + name
}

// declaration is the Decl of node named by the identifier name, without Key: its signature ends at the byte offset
// body, or is the first line of node when body is -1.
func (c *collector) declaration(kind agentlsp.Kind, name, node ast.Vertex, body int) (Decl, bool) {
	id, ok := name.(*ast.Identifier)
	p := node.GetPosition()
	if !ok || p == nil || id.Position == nil {
		return Decl{}, false
	}
	nr := c.lines.span(id.Position)
	return Decl{Kind: kind, Name: string(id.Value), NS: c.nsID, NameRange: nr, EditRange: nr, Range: c.lines.span(p),
		Signature: c.signature(p.StartPos, p.EndPos, body), Doc: c.doc(node)}, true
}

// startOf is the byte offset of the token t, -1 for none.
func startOf(t *token.Token) int {
	if t == nil || t.Position == nil {
		return -1
	}
	return t.Position.StartPos
}

// member records a method, a property or a class constant and returns its Decl to complete, nil for none; its key
// and container come from its class after the traversal.
func (c *collector) member(kind agentlsp.Kind, name, node ast.Vertex, body int) *Decl {
	d, ok := c.declaration(kind, name, node, body)
	if !ok {
		return nil
	}
	c.members = append(c.members, member{at: node.GetPosition().StartPos, decl: d})
	return &c.members[len(c.members)-1].decl
}

// signature is the text of [start, body) without trailing white space, or of the first line of [start, end) when
// body is -1.
func (c *collector) signature(start, end, body int) string {
	text := c.lines.src[start:end]
	if body >= 0 {
		text = c.lines.src[start:body]
	} else {
		text, _, _ = bytes.Cut(text, []byte("\n"))
	}
	return string(bytes.TrimRight(text, " \t\r\n"))
}

// doc is the doc comment `/** … */` that ends right before node, with white space and at most one line break
// between them; "" for none.
func (c *collector) doc(node ast.Vertex) string {
	t := docToken(firstToken(node))
	if t == nil {
		return ""
	}
	if pd, ok := c.docs[t.Position.StartPos]; ok {
		return pd.text
	}
	return string(t.Value)
}

// docToken returns the T_DOC_COMMENT token immediately preceding t in its FreeFloating list, with only white space
// and at most one line break between them; nil for none.
func docToken(t *token.Token) *token.Token {
	if t == nil || len(t.FreeFloating) == 0 {
		return nil
	}
	nl := 0
	for i := len(t.FreeFloating) - 1; i >= 0; i-- {
		ff := t.FreeFloating[i]
		switch ff.ID {
		case token.T_WHITESPACE:
			nl += bytes.Count(ff.Value, []byte("\n"))
			if nl > 1 {
				return nil
			}
		case token.T_DOC_COMMENT:
			if ff.Position == nil {
				return nil
			}
			return ff
		default:
			return nil
		}
	}
	return nil
}

// firstToken returns the leftmost token of v, whose FreeFloating list holds any doc comment attached to v.
func firstToken(v ast.Vertex) *token.Token {
	if v == nil {
		return nil
	}
	switch n := v.(type) {
	case *ast.AttributeGroup:
		return n.OpenAttributeTkn
	case *ast.Identifier:
		return n.IdentifierTkn
	case *ast.Name:
		if len(n.Parts) > 0 {
			return firstToken(n.Parts[0])
		}
	case *ast.NameFullyQualified:
		return n.NsSeparatorTkn
	case *ast.NameRelative:
		return n.NsTkn
	case *ast.NamePart:
		return n.StringTkn
	case *ast.Nullable:
		return n.QuestionTkn
	case *ast.Union:
		if len(n.Types) > 0 {
			return firstToken(n.Types[0])
		}
	case *ast.Intersection:
		if len(n.Types) > 0 {
			return firstToken(n.Types[0])
		}
	case *ast.Parameter:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		if len(n.Modifiers) > 0 {
			return firstToken(n.Modifiers[0])
		}
		if n.Type != nil {
			return firstToken(n.Type)
		}
		if n.AmpersandTkn != nil {
			return n.AmpersandTkn
		}
		if n.VariadicTkn != nil {
			return n.VariadicTkn
		}
		return firstToken(n.Var)
	case *ast.StmtClass:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		if len(n.Modifiers) > 0 {
			return firstToken(n.Modifiers[0])
		}
		return n.ClassTkn
	case *ast.StmtInterface:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		return n.InterfaceTkn
	case *ast.StmtTrait:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		return n.TraitTkn
	case *ast.StmtEnum:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		return n.EnumTkn
	case *ast.EnumCase:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		return n.CaseTkn
	case *ast.StmtFunction:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		return n.FunctionTkn
	case *ast.StmtClassMethod:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		if len(n.Modifiers) > 0 {
			return firstToken(n.Modifiers[0])
		}
		return n.FunctionTkn
	case *ast.StmtPropertyList:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		if len(n.Modifiers) > 0 {
			return firstToken(n.Modifiers[0])
		}
		if n.Type != nil {
			return firstToken(n.Type)
		}
		if len(n.Props) > 0 {
			return firstToken(n.Props[0])
		}
	case *ast.StmtProperty:
		return firstToken(n.Var)
	case *ast.StmtClassConstList:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		if len(n.Modifiers) > 0 {
			return firstToken(n.Modifiers[0])
		}
		return n.ConstTkn
	case *ast.StmtConstList:
		return n.ConstTkn
	case *ast.StmtTraitUse:
		return n.UseTkn
	case *ast.StmtExpression:
		return firstToken(n.Expr)
	case *ast.StmtReturn:
		return n.ReturnTkn
	case *ast.StmtEcho:
		return n.EchoTkn
	case *ast.StmtThrow:
		return n.ThrowTkn
	case *ast.StmtIf:
		return n.IfTkn
	case *ast.StmtElse:
		return n.ElseTkn
	case *ast.StmtElseIf:
		return n.ElseIfTkn
	case *ast.StmtFor:
		return n.ForTkn
	case *ast.StmtForeach:
		return n.ForeachTkn
	case *ast.StmtWhile:
		return n.WhileTkn
	case *ast.StmtDo:
		return n.DoTkn
	case *ast.StmtSwitch:
		return n.SwitchTkn
	case *ast.StmtTry:
		return n.TryTkn
	case *ast.StmtCatch:
		return n.CatchTkn
	case *ast.StmtFinally:
		return n.FinallyTkn
	case *ast.StmtUnset:
		return n.UnsetTkn
	case *ast.StmtGlobal:
		return n.GlobalTkn
	case *ast.StmtStatic:
		return n.StaticTkn
	case *ast.StmtBreak:
		return n.BreakTkn
	case *ast.StmtContinue:
		return n.ContinueTkn
	case *ast.StmtGoto:
		return n.GotoTkn
	case *ast.StmtCase:
		return n.CaseTkn
	case *ast.StmtDefault:
		return n.DefaultTkn
	case *ast.ExprClosure:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		if n.StaticTkn != nil {
			return n.StaticTkn
		}
		return n.FunctionTkn
	case *ast.ExprArrowFunction:
		if len(n.AttrGroups) > 0 {
			return firstToken(n.AttrGroups[0])
		}
		if n.StaticTkn != nil {
			return n.StaticTkn
		}
		return n.FnTkn
	case *ast.ExprVariable:
		if n.DollarTkn != nil {
			return n.DollarTkn
		}
		return firstToken(n.Name)
	case *ast.ExprAssign:
		return firstToken(n.Var)
	case *ast.ExprAssignReference:
		return firstToken(n.Var)
	case *ast.ExprAssignBitwiseAnd:
		return firstToken(n.Var)
	case *ast.ExprAssignBitwiseOr:
		return firstToken(n.Var)
	case *ast.ExprAssignBitwiseXor:
		return firstToken(n.Var)
	case *ast.ExprAssignCoalesce:
		return firstToken(n.Var)
	case *ast.ExprAssignConcat:
		return firstToken(n.Var)
	case *ast.ExprAssignDiv:
		return firstToken(n.Var)
	case *ast.ExprAssignMinus:
		return firstToken(n.Var)
	case *ast.ExprAssignMod:
		return firstToken(n.Var)
	case *ast.ExprAssignMul:
		return firstToken(n.Var)
	case *ast.ExprAssignPlus:
		return firstToken(n.Var)
	case *ast.ExprAssignPow:
		return firstToken(n.Var)
	case *ast.ExprAssignShiftLeft:
		return firstToken(n.Var)
	case *ast.ExprAssignShiftRight:
		return firstToken(n.Var)
	case *ast.ExprFunctionCall:
		return firstToken(n.Function)
	case *ast.ExprMethodCall:
		return firstToken(n.Var)
	case *ast.ExprNullsafeMethodCall:
		return firstToken(n.Var)
	case *ast.ExprPropertyFetch:
		return firstToken(n.Var)
	case *ast.ExprNullsafePropertyFetch:
		return firstToken(n.Var)
	case *ast.ExprStaticCall:
		return firstToken(n.Class)
	case *ast.ExprStaticPropertyFetch:
		return firstToken(n.Class)
	case *ast.ExprClassConstFetch:
		return firstToken(n.Class)
	case *ast.ExprArrayDimFetch:
		return firstToken(n.Var)
	case *ast.ExprNew:
		return n.NewTkn
	case *ast.ExprClone:
		return n.CloneTkn
	case *ast.ExprBrackets:
		return n.OpenParenthesisTkn
	case *ast.ExprArray:
		if n.ArrayTkn != nil {
			return n.ArrayTkn
		}
		return n.OpenBracketTkn
	case *ast.ExprList:
		if n.ListTkn != nil {
			return n.ListTkn
		}
		return n.OpenBracketTkn
	case *ast.ExprThrow:
		return n.ThrowTkn
	case *ast.ExprYield:
		return n.YieldTkn
	case *ast.ExprYieldFrom:
		return n.YieldFromTkn
	case *ast.ExprInclude:
		return n.IncludeTkn
	case *ast.ExprIncludeOnce:
		return n.IncludeOnceTkn
	case *ast.ExprRequire:
		return n.RequireTkn
	case *ast.ExprRequireOnce:
		return n.RequireOnceTkn
	case *ast.ExprEval:
		return n.EvalTkn
	case *ast.ExprExit:
		return n.ExitTkn
	case *ast.ExprPrint:
		return n.PrintTkn
	case *ast.ExprIsset:
		return n.IssetTkn
	case *ast.ExprEmpty:
		return n.EmptyTkn
	case *ast.ExprMatch:
		return n.MatchTkn
	case *ast.ExprPostInc:
		return firstToken(n.Var)
	case *ast.ExprPostDec:
		return firstToken(n.Var)
	case *ast.ExprPreInc:
		return n.IncTkn
	case *ast.ExprPreDec:
		return n.DecTkn
	case *ast.ExprBooleanNot:
		return n.ExclamationTkn
	case *ast.ExprBitwiseNot:
		return n.TildaTkn
	case *ast.ExprErrorSuppress:
		return n.AtTkn
	case *ast.ExprUnaryMinus:
		return n.MinusTkn
	case *ast.ExprUnaryPlus:
		return n.PlusTkn
	case *ast.ExprConstFetch:
		return firstToken(n.Const)
	case *ast.ExprInstanceOf:
		return firstToken(n.Expr)
	case *ast.ExprTernary:
		return firstToken(n.Cond)
	case *ast.ExprCastArray:
		return n.CastTkn
	case *ast.ExprCastBool:
		return n.CastTkn
	case *ast.ExprCastDouble:
		return n.CastTkn
	case *ast.ExprCastInt:
		return n.CastTkn
	case *ast.ExprCastObject:
		return n.CastTkn
	case *ast.ExprCastString:
		return n.CastTkn
	case *ast.ExprCastUnset:
		return n.CastTkn
	case *ast.ExprBinaryBitwiseAnd:
		return firstToken(n.Left)
	case *ast.ExprBinaryBitwiseOr:
		return firstToken(n.Left)
	case *ast.ExprBinaryBitwiseXor:
		return firstToken(n.Left)
	case *ast.ExprBinaryBooleanAnd:
		return firstToken(n.Left)
	case *ast.ExprBinaryBooleanOr:
		return firstToken(n.Left)
	case *ast.ExprBinaryCoalesce:
		return firstToken(n.Left)
	case *ast.ExprBinaryConcat:
		return firstToken(n.Left)
	case *ast.ExprBinaryDiv:
		return firstToken(n.Left)
	case *ast.ExprBinaryEqual:
		return firstToken(n.Left)
	case *ast.ExprBinaryGreater:
		return firstToken(n.Left)
	case *ast.ExprBinaryGreaterOrEqual:
		return firstToken(n.Left)
	case *ast.ExprBinaryIdentical:
		return firstToken(n.Left)
	case *ast.ExprBinaryLogicalAnd:
		return firstToken(n.Left)
	case *ast.ExprBinaryLogicalOr:
		return firstToken(n.Left)
	case *ast.ExprBinaryLogicalXor:
		return firstToken(n.Left)
	case *ast.ExprBinaryMinus:
		return firstToken(n.Left)
	case *ast.ExprBinaryMod:
		return firstToken(n.Left)
	case *ast.ExprBinaryMul:
		return firstToken(n.Left)
	case *ast.ExprBinaryNotEqual:
		return firstToken(n.Left)
	case *ast.ExprBinaryNotIdentical:
		return firstToken(n.Left)
	case *ast.ExprBinaryPlus:
		return firstToken(n.Left)
	case *ast.ExprBinaryPow:
		return firstToken(n.Left)
	case *ast.ExprBinaryShiftLeft:
		return firstToken(n.Left)
	case *ast.ExprBinaryShiftRight:
		return firstToken(n.Left)
	case *ast.ExprBinarySmaller:
		return firstToken(n.Left)
	case *ast.ExprBinarySmallerOrEqual:
		return firstToken(n.Left)
	case *ast.ExprBinarySpaceship:
		return firstToken(n.Left)
	case *ast.ScalarString:
		return n.StringTkn
	case *ast.ScalarLnumber:
		return n.NumberTkn
	case *ast.ScalarDnumber:
		return n.NumberTkn
	case *ast.ScalarEncapsed:
		return n.OpenQuoteTkn
	case *ast.ScalarHeredoc:
		return n.OpenHeredocTkn
	case *ast.ScalarMagicConstant:
		return n.MagicConstTkn
	}
	return nil
}

func (c *collector) StmtConstList(n *ast.StmtConstList) {
	c.collectDoc(n, false)
	for _, k := range n.Consts {
		if k, ok := k.(*ast.StmtConstant); ok {
			if d, ok := c.declaration(agentlsp.KindConst, k.Name, n, -1); ok {
				d.Key = constKey(c.qualify(d.Name))
				c.decls = append(c.decls, d)
			}
		}
	}
}

func (c *collector) StmtClassConstList(n *ast.StmtClassConstList) {
	var docRels []Relation
	if p := n.GetPosition(); p != nil {
		pd := c.collectDoc(n, false)
		docRels = c.types(nil, pd.docType("var", ""), p.StartPos)
	}
	priv := hasModifier(n.Modifiers, "private")
	for _, k := range n.Consts {
		if k, ok := k.(*ast.StmtConstant); ok {
			if d := c.member(agentlsp.KindClassConst, k.Name, n, -1); d != nil {
				if len(docRels) > 0 {
					d.Relations = append([]Relation(nil), docRels...)
				} else if k.Expr != nil {
					if r := c.recv(k.Expr); len(r.classes) > 0 && len(r.steps) == 0 {
						for _, cls := range r.classes {
							d.Relations = append(d.Relations, Relation{Kind: RelType, Target: cls})
						}
					}
				}
				if priv {
					d.Relations = append(d.Relations, Relation{Kind: RelPrivate})
				}
			}
		}
	}
}

func (c *collector) EnumCase(n *ast.EnumCase) {
	c.collectDoc(n, false)
	if d := c.member(agentlsp.KindClassConst, n.Name, n, -1); d != nil && n.Position != nil {
		if cls := c.classKeyAt(n.Position.StartPos); cls != "" {
			d.Relations = []Relation{{Kind: RelType, Target: cls}}
		}
	}
}

// define declares the constant its first argument names when that is a string literal.
func (c *collector) define(n *ast.ExprFunctionCall) {
	if n.Position == nil {
		return
	}
	raw, from, end, _, ok := c.stringArg(n.Args, 0, "constant_name")
	if !ok {
		return
	}
	fqn := unescapeClassString(raw)
	p := n.Position
	c.decls = append(c.decls, Decl{
		Key: constKey(fqn), Kind: agentlsp.KindConst, Name: fqn[strings.LastIndex(fqn, `\`)+1:], NS: c.nsID,
		NameRange: Range{Start: c.lines.at(from), End: c.lines.at(end)},
		EditRange: c.stringLastSegment(from, end, raw),
		Range:     c.lines.span(p), Signature: c.signature(p.StartPos, p.EndPos, -1), Doc: c.doc(n),
	})
}

// The use statements come before the code they cover, which the traversal visits after them.
func (c *collector) StmtUse(n *ast.StmtUseList) { c.use(n.Type, nil, n.Uses) }

func (c *collector) StmtGroupUse(n *ast.StmtGroupUseList) {
	prefix, ok := n.Prefix.(*ast.Name)
	if !ok {
		return
	}
	c.skip[prefix] = true
	if prefix.Position != nil {
		c.namespaces = append(c.namespaces, c.lines.span(prefix.Position))
	}
	c.use(n.Type, prefix.Parts, n.Uses)
}

// use adds the aliases of a use statement and records each imported name as a link.
func (c *collector) use(typ ast.Vertex, prefix []ast.Vertex, uses []ast.Vertex) {
	for _, u := range uses {
		use, ok := u.(*ast.StmtUse)
		if !ok {
			continue
		}
		name, ok := use.Use.(*ast.Name)
		if !ok || len(name.Parts) == 0 {
			continue
		}
		c.skip[name] = true
		kind := useKind(typ)
		if use.Type != nil {
			kind = useKind(use.Type)
		}
		fqn := joinParts(append(prefix[:len(prefix):len(prefix)], name.Parts...))
		alias := fqn[strings.LastIndex(fqn, `\`)+1:]
		explicit := false
		var importRange Range
		if name.Position != nil {
			importRange = c.lastPartRange(name.Parts, name.Position)
		}
		if id, ok := use.Alias.(*ast.Identifier); ok {
			alias = string(id.Value)
			explicit = true
			if id.Position != nil {
				importRange = c.lines.span(id.Position)
			}
		}
		c.ns.AddAlias(kind, fqn, alias)
		if explicit {
			if c.explicitAliases[kind] == nil {
				c.explicitAliases[kind] = map[string]bool{}
			}
			c.explicitAliases[kind][aliasNorm(kind, alias)] = true
		}
		key := keyOf(kind, fqn)
		if importRange.Start.Line > 0 {
			c.imports = append(c.imports, Import{
				NS: c.nsID, Kind: kind, Alias: aliasNorm(kind, alias),
				Target: key, Explicit: explicit, Range: importRange,
			})
		}
		if name.Position != nil {
			nameSpan := c.lines.span(name.Position)
			if len(prefix) == 0 && name.Position.StartPos > 0 && c.lines.src[name.Position.StartPos-1] == '\\' {
				nameSpan.Start = c.lines.at(name.Position.StartPos - 1)
			}
			c.links = append(c.links, Link{
				Key:    key,
				Name:   nameSpan,
				Edit:   c.lastPartRange(name.Parts, name.Position),
				Unqual: !explicit,
				NS:     c.nsID,
			})
		}
	}
}

func (c *collector) lastPartRange(parts []ast.Vertex, full *position.Position) Range {
	if len(parts) > 0 {
		if lp, ok := parts[len(parts)-1].(*ast.NamePart); ok {
			if lp.Position != nil {
				return c.lines.span(lp.Position)
			}
			if full != nil && len(lp.Value) > 0 && full.EndPos >= len(lp.Value) {
				return Range{Start: c.lines.at(full.EndPos - len(lp.Value)), End: c.lines.at(full.EndPos)}
			}
		}
	}
	if full != nil {
		return c.lines.span(full)
	}
	return Range{}
}

// useKind is the kind of names a use statement of type typ imports: `use function`, `use const` or classes.
func useKind(typ ast.Vertex) string {
	if id, ok := typ.(*ast.Identifier); ok {
		return Fold(string(id.Value))
	}
	return classRef
}

func (c *collector) NameName(n *ast.Name)                         { c.name(n) }
func (c *collector) NameFullyQualified(n *ast.NameFullyQualified) { c.name(n) }
func (c *collector) NameRelative(n *ast.NameRelative)             { c.name(n) }

// resolveName resolves a name vertex of kind (classRef, functionRef or constRef) by the namespace and use
// statements, returning its key and, for an unqualified non-imported function or constant in a namespace, its
// global fallback key.
func (c *collector) resolveName(n ast.Vertex, kind string) (key, fallback string) {
	key, fallback, _, _, _ = c.resolveLink(n, kind)
	return key, fallback
}

// resolveLink extends resolveName with whether n is an unqualified use through an explicit `use ... as` alias
// (aliased), an unqualified non-aliased name (unqual), and the imported class key when n is a qualified name
// whose leading segment resolves through a class `use` import (prefix).
func (c *collector) resolveLink(n ast.Vertex, kind string) (key, fallback string, aliased, unqual bool, prefix string) {
	var parts []ast.Vertex
	var plain bool
	switch nm := n.(type) {
	case *ast.Name:
		parts, plain = nm.Parts, true
	case *ast.NameFullyQualified:
		parts = nm.Parts
	case *ast.NameRelative:
		parts = nm.Parts
	default:
		return "", "", false, false, ""
	}
	if len(parts) == 0 {
		return "", "", false, false, ""
	}
	single := ""
	if plain && len(parts) == 1 {
		if part, ok := parts[0].(*ast.NamePart); ok {
			single = string(part.Value)
		}
	}
	if reserved[kind][Fold(single)] {
		return "", "", false, false, ""
	}
	// PHP's grammar always parses an unqualified `readonly(...)` call as global `\readonly`, ignoring namespace and
	// `use function` imports.
	if kind == functionRef && Fold(single) == "readonly" {
		return functionKey("readonly"), "", false, true, ""
	}
	fqn, err := c.ns.ResolveName(n, kind)
	if err != nil {
		return "", "", false, false, ""
	}
	key = keyOf(kind, fqn)
	if single != "" {
		if c.explicitAliases[kind][aliasNorm(kind, single)] {
			aliased = true
		} else {
			unqual = true
		}
		if kind != classRef && c.ns.Namespace != "" {
			if _, err := c.ns.ResolveAlias(n, kind); err != nil {
				fallback = keyOf(kind, single)
			}
		}
	} else if plain && len(parts) >= 2 {
		if target, err := c.ns.ResolveAlias(&ast.Name{Parts: parts[:1]}, classRef); err == nil {
			prefix = classKey(target)
		}
	}
	return key, fallback, aliased, unqual, prefix
}

func nameParts(n ast.Vertex) []ast.Vertex {
	switch nm := n.(type) {
	case *ast.Name:
		return nm.Parts
	case *ast.NameFullyQualified:
		return nm.Parts
	case *ast.NameRelative:
		return nm.Parts
	}
	return nil
}

// name records a name in the code as a link to a class, or to a function or a constant where a call or a
// constant fetch has marked it so.
func (c *collector) name(n ast.Vertex) {
	p := n.GetPosition()
	if c.skip[n] || p == nil {
		return
	}
	key, fallback, aliased, unqual, prefix := c.resolveLink(n, c.kinds[n])
	if key == "" {
		return
	}
	var edit Range
	if !aliased {
		edit = c.lastPartRange(nameParts(n), p)
	}
	span := c.lines.span(p)
	c.links = append(c.links, Link{
		Key:      key,
		Fallback: fallback,
		Name:     span,
		Edit:     edit,
		Unqual:   unqual,
		NS:       c.nsID,
	})
	if prefix != "" {
		c.prefixes = append(c.prefixes, Prefix{Target: prefix, Name: span})
	}
}
