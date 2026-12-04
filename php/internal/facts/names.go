package facts

import (
	"bytes"
	"strings"

	"github.com/VKCOM/php-parser/pkg/ast"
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

// The keys of declared names. PHP compares names of classes, functions and methods case-insensitively; a constant
// by its namespace case-insensitively and by its name case-sensitively. Each key starts with a letter of its kind
// and a colon; Qualified drops them. The keys of members are those of MemberKey.

func classKey(fqn string) string    { return "c:" + strings.ToLower(fqn) }
func functionKey(fqn string) string { return "f:" + strings.ToLower(fqn) }

func constKey(fqn string) string {
	i := strings.LastIndex(fqn, `\`)
	return "k:" + strings.ToLower(fqn[:i+1]) + fqn[i+1:]
}

// Qualified is the qualified name of a key: `Ns\Class`, `Ns\Class::method`, `Ns\func`, `Ns\CONST` or
// `Ns\Class::CONST`, in lower case but for the names of constants and properties.
func Qualified(key string) string { return key[2:] }

// IsClassKey reports whether key is the key of a class-like.
func IsClassKey(key string) bool { return strings.HasPrefix(key, "c:") }

// IsFunctionKey reports whether key is the key of a function.
func IsFunctionKey(key string) bool { return strings.HasPrefix(key, "f:") }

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
	return Decl{Kind: kind, Name: string(id.Value), NameRange: c.lines.span(id.Position), Range: c.lines.span(p),
		Signature: c.signature(p.StartPos, p.EndPos, body), Doc: c.doc(p.StartPos)}, true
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

// doc is the doc comment `/** … */` that ends right before start, with white space and at most one line break
// between them; "" for none.
func (c *collector) doc(start int) string {
	open, end := c.docBounds(start)
	if open < 0 {
		return ""
	}
	if pd, ok := c.docs[open]; ok {
		return pd.text
	}
	return string(c.lines.src[open:end])
}

// docBounds is the byte range [open, end) of the doc comment `/** … */` that ends right before start, with white
// space and at most one line break between them; (-1, -1) for none.
func (c *collector) docBounds(start int) (int, int) {
	src := c.lines.src
	end := start
	nl := 0
	for end > 0 {
		switch src[end-1] {
		case ' ', '\t', '\r':
			end--
		case '\n':
			nl++
			if nl > 1 {
				return -1, -1
			}
			end--
		default:
			goto check
		}
	}
check:
	if end < 5 || src[end-1] != '/' || src[end-2] != '*' {
		return -1, -1
	}
	for i := end - 4; i >= 0; i-- {
		if src[i] == '*' && src[i+1] == '/' {
			return -1, -1
		}
		if src[i] == '/' && src[i+1] == '*' && i+2 < end-2 && src[i+2] == '*' {
			return i, end
		}
	}
	return -1, -1
}

func (c *collector) StmtConstList(n *ast.StmtConstList) {
	c.collectDoc(n.Position, false)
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
		pd := c.collectDoc(p, false)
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
	c.collectDoc(n.Position, false)
	if d := c.member(agentlsp.KindClassConst, n.Name, n, -1); d != nil && n.Position != nil {
		if cls := c.classKeyAt(n.Position.StartPos); cls != "" {
			d.Relations = []Relation{{Kind: RelType, Target: cls}}
		}
	}
}

// define declares the constant its first argument names when that is a string literal.
func (c *collector) define(n *ast.ExprFunctionCall) {
	if len(n.Args) == 0 || n.Position == nil {
		return
	}
	arg, ok := n.Args[0].(*ast.Argument)
	if !ok {
		return
	}
	s, ok := arg.Expr.(*ast.ScalarString)
	if !ok || s.Position == nil {
		return
	}
	text := string(c.lines.src[s.Position.StartPos:s.Position.EndPos])
	open := strings.IndexAny(text, `'"`)
	if open < 0 || len(text)-open < 3 {
		return
	}
	fqn := strings.TrimPrefix(strings.ReplaceAll(text[open+1:len(text)-1], `\\`, `\`), `\`)
	p := n.Position
	c.decls = append(c.decls, Decl{
		Key: constKey(fqn), Kind: agentlsp.KindConst, Name: fqn[strings.LastIndex(fqn, `\`)+1:],
		NameRange: Range{Start: c.lines.at(s.Position.StartPos + open + 1), End: c.lines.at(s.Position.EndPos - 1)},
		Range:     c.lines.span(p), Signature: c.signature(p.StartPos, p.EndPos, -1), Doc: c.doc(p.StartPos),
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
		if id, ok := use.Alias.(*ast.Identifier); ok {
			alias = string(id.Value)
		}
		c.ns.AddAlias(kind, fqn, alias)
		if name.Position != nil {
			c.links = append(c.links, Link{Key: keyOf(kind, fqn), Name: c.lines.span(name.Position)})
		}
	}
}

// useKind is the kind of names a use statement of type typ imports: `use function`, `use const` or classes.
func useKind(typ ast.Vertex) string {
	if id, ok := typ.(*ast.Identifier); ok {
		return strings.ToLower(string(id.Value))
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
		return "", ""
	}
	if len(parts) == 0 {
		return "", ""
	}
	single := ""
	if plain && len(parts) == 1 {
		if part, ok := parts[0].(*ast.NamePart); ok {
			single = string(part.Value)
		}
	}
	if reserved[kind][strings.ToLower(single)] {
		return "", ""
	}
	fqn, err := c.ns.ResolveName(n, kind)
	if err != nil {
		return "", ""
	}
	key = keyOf(kind, fqn)
	if single != "" && kind != classRef && c.ns.Namespace != "" {
		if _, err := c.ns.ResolveAlias(n, kind); err != nil {
			fallback = keyOf(kind, single)
		}
	}
	return key, fallback
}

// name records a name in the code as a link to a class, or to a function or a constant where a call or a
// constant fetch has marked it so.
func (c *collector) name(n ast.Vertex) {
	p := n.GetPosition()
	if c.skip[n] || p == nil {
		return
	}
	key, fallback := c.resolveName(n, c.kinds[n])
	if key == "" {
		return
	}
	c.links = append(c.links, Link{Key: key, Fallback: fallback, Name: c.lines.span(p)})
}
