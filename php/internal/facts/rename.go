package facts

import (
	"fmt"
	"slices"
	"strings"

	"github.com/VKCOM/php-parser/pkg/ast"
	phperrors "github.com/VKCOM/php-parser/pkg/errors"
	"github.com/VKCOM/php-parser/pkg/visitor"
	"github.com/VKCOM/php-parser/pkg/visitor/traverser"

	agentlsp "github.com/hakastein/agent-lsp"
)

// hardKeywords are PHP reserved keywords that cannot name a class-like, function or top-level constant.
var hardKeywords = map[string]bool{
	"__halt_compiler": true, "abstract": true, "and": true, "array": true, "as": true,
	"break": true, "callable": true, "case": true, "catch": true, "class": true,
	"clone": true, "const": true, "continue": true, "declare": true, "default": true,
	"die": true, "do": true, "echo": true, "else": true, "elseif": true,
	"empty": true, "enddeclare": true, "endfor": true, "endforeach": true, "endif": true,
	"endswitch": true, "endwhile": true, "eval": true, "exit": true, "extends": true,
	"final": true, "finally": true, "fn": true, "for": true, "foreach": true,
	"function": true, "global": true, "goto": true, "if": true, "implements": true,
	"include": true, "include_once": true, "instanceof": true, "insteadof": true, "interface": true,
	"isset": true, "list": true, "match": true, "namespace": true, "new": true,
	"or": true, "print": true, "private": true, "protected": true, "public": true,
	"readonly": true, "require": true, "require_once": true, "return": true, "static": true,
	"switch": true, "throw": true, "trait": true, "try": true, "unset": true,
	"use": true, "var": true, "while": true, "xor": true, "yield": true,
	"__class__": true, "__dir__": true, "__file__": true, "__function__": true,
	"__line__": true, "__method__": true, "__namespace__": true, "__trait__": true,
}

// ValidIdent reports whether name is a valid PHP identifier (`[a-zA-Z_\x80-\xff][a-zA-Z0-9_\x80-\xff]*`).
func ValidIdent(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		b := name[i]
		letter := b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_' || b >= 0x80
		digit := b >= '0' && b <= '9'
		if i == 0 && !letter || i > 0 && !letter && !digit {
			return false
		}
	}
	return true
}

// ReservedForKind reports whether name is reserved in PHP for declarations of kind.
func ReservedForKind(kind agentlsp.Kind, name string) bool {
	lower := strings.ToLower(name)
	switch kind {
	case agentlsp.KindClass, agentlsp.KindInterface, agentlsp.KindTrait, agentlsp.KindEnum:
		return hardKeywords[lower] || reserved[classRef][lower]
	case agentlsp.KindFunc:
		return hardKeywords[lower]
	case agentlsp.KindConst:
		return hardKeywords[lower] || reserved[constRef][lower]
	case agentlsp.KindClassConst:
		return lower == "class"
	case agentlsp.KindMethod:
		return strings.HasPrefix(name, "__")
	}
	return false
}

// RenameIssueError describes a refusal or conflict found while analyzing a file for Rename.
type RenameIssueError struct {
	Pos Position
	Msg string
}

func (e *RenameIssueError) Error() string { return e.Msg }

// PromotedParamEdits finds all edits inside the constructor body and docblock for renaming the promoted constructor
// parameter whose property name starts at propPos to newName. It returns a *RenameIssueError on conflict, parse
// failure, missing constructor (e.g. file changed since Open), or dynamic scope constructs.
func PromotedParamEdits(src []byte, propPos Position, newName string) ([]Range, error) {
	var parseErrs []string
	root, err := parsePHP(src, func(e *phperrors.Error) { parseErrs = append(parseErrs, e.String()) })
	if err != nil || root == nil || len(parseErrs) > 0 {
		return nil, &RenameIssueError{Pos: propPos, Msg: "cannot parse constructor file for promoted parameter"}
	}
	ls := newLines(src)
	finder := &ctorFinder{lines: ls, want: propPos}
	traverser.NewTraverser(finder).Traverse(root)
	if finder.ctor == nil || finder.param == nil {
		return nil, &RenameIssueError{Pos: propPos, Msg: "promoted constructor parameter not found (file changed since Open)"}
	}
	oldName := finder.oldName
	if newName == "this" {
		return nil, &RenameIssueError{Pos: propPos, Msg: "cannot rename promoted parameter to $this"}
	}
	if newName != oldName {
		for _, p := range finder.ctor.Params {
			param, ok := p.(*ast.Parameter)
			if !ok || param == finder.param {
				continue
			}
			if variable(param.Var) == newName {
				return nil, &RenameIssueError{
					Pos: varNameRange(ls, param.Var).Start,
					Msg: fmt.Sprintf("would conflict with parameter $%s", newName),
				}
			}
		}
	}

	var edits []Range
	// Constructor docblock `@param ... $oldName`.
	if t := docToken(firstToken(finder.ctor)); t != nil {
		doc := string(t.Value)
		open := t.Position.StartPos
		forEachBlockTag(doc, func(tag docTag) bool {
			if (tag.kind == "param" || tag.kind == "param-out" || tag.kind == "param-closure-this") &&
				tag.varName == oldName && tag.varStart < tag.varEnd {
				edits = append(edits, Range{Start: ls.at(open + tag.varStart), End: ls.at(open + tag.varEnd)})
			}
			return true
		})
	}

	if finder.ctor.Stmt == nil {
		return nil, &RenameIssueError{Pos: propPos, Msg: "constructor body not found for promoted parameter"}
	}
	stmtPos := finder.ctor.Stmt.GetPosition()
	if stmtPos == nil {
		return nil, &RenameIssueError{Pos: propPos, Msg: "constructor body position unavailable for promoted parameter"}
	}

	w := &paramBodyWalker{
		lines:   ls,
		oldName: oldName,
		newName: newName,
		skipVar: map[ast.Vertex]bool{},
		seenDoc: map[int]bool{},
	}
	traverser.NewTraverser(w).Traverse(finder.ctor.Stmt)

	bodyEdits, err := w.resolve(stmtPos.StartPos, stmtPos.EndPos)
	if err != nil {
		return nil, err
	}
	return append(edits, bodyEdits...), nil
}

type ctorFinder struct {
	visitor.Null
	lines   lines
	want    Position
	ctor    *ast.StmtClassMethod
	param   *ast.Parameter
	oldName string
}

func (f *ctorFinder) StmtClassMethod(n *ast.StmtClassMethod) {
	if f.ctor != nil || !strings.EqualFold(identName(n.Name), "__construct") {
		return
	}
	for _, p := range n.Params {
		param, ok := p.(*ast.Parameter)
		if !ok || len(param.Modifiers) == 0 {
			continue
		}
		r := varNameRange(f.lines, param.Var)
		if r.Start == f.want {
			f.ctor = n
			f.param = param
			f.oldName = variable(param.Var)
			return
		}
	}
}

func varNameRange(ls lines, v ast.Vertex) Range {
	ev, ok := v.(*ast.ExprVariable)
	if !ok {
		return Range{}
	}
	id, ok := ev.Name.(*ast.Identifier)
	if !ok || id.Position == nil {
		return Range{}
	}
	return Range{Start: ls.at(id.Position.StartPos + 1), End: ls.at(id.Position.EndPos)}
}

type varScopeKind int

const (
	varScopeRoot varScopeKind = iota
	varScopeArrow
	varScopeClosure
	varScopeOpaque
)

type varScope struct {
	start, end int
	kind       varScopeKind
	parent     *varScope
	params     map[string]Range
	uses       map[string]Range
	captures   bool
	usesOld    bool
}

type varOcc struct {
	at   int
	name string
	r    Range
	kind string // "var", "global", "compact", "docvar", "dynamic"
	msg  string
}

type paramBodyWalker struct {
	visitor.Null
	lines   lines
	oldName string
	newName string
	skipVar map[ast.Vertex]bool
	seenDoc map[int]bool
	scopes  []*varScope
	occs    []varOcc
}

func (w *paramBodyWalker) addScope(s *varScope) {
	w.scopes = append(w.scopes, s)
}

func (w *paramBodyWalker) StmtFunction(n *ast.StmtFunction) {
	if p := n.GetPosition(); p != nil {
		w.addScope(&varScope{start: p.StartPos, end: p.EndPos, kind: varScopeOpaque})
	}
}

func (w *paramBodyWalker) StmtClass(n *ast.StmtClass) {
	if p := n.GetPosition(); p != nil {
		if body := startOf(n.OpenCurlyBracketTkn); body >= 0 {
			w.addScope(&varScope{start: body, end: p.EndPos, kind: varScopeOpaque})
		}
	}
}

func (w *paramBodyWalker) ExprArrowFunction(n *ast.ExprArrowFunction) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	params := map[string]Range{}
	for _, pv := range n.Params {
		if param, ok := pv.(*ast.Parameter); ok {
			w.skipVar[param.Var] = true
			if name := variable(param.Var); name != "" {
				params[name] = varNameRange(w.lines, param.Var)
			}
		}
	}
	w.addScope(&varScope{start: p.StartPos, end: p.EndPos, kind: varScopeArrow, params: params})
}

func (w *paramBodyWalker) ExprClosure(n *ast.ExprClosure) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	params := map[string]Range{}
	for _, pv := range n.Params {
		if param, ok := pv.(*ast.Parameter); ok {
			w.skipVar[param.Var] = true
			if name := variable(param.Var); name != "" {
				params[name] = varNameRange(w.lines, param.Var)
			}
		}
	}
	uses := map[string]Range{}
	for _, uv := range n.Uses {
		if use, ok := uv.(*ast.ExprClosureUse); ok {
			w.skipVar[use.Var] = true
			if name := variable(use.Var); name != "" {
				uses[name] = varNameRange(w.lines, use.Var)
			}
		}
	}
	w.addScope(&varScope{start: p.StartPos, end: p.EndPos, kind: varScopeClosure, params: params, uses: uses})
}

func (w *paramBodyWalker) ExprStaticPropertyFetch(n *ast.ExprStaticPropertyFetch) {
	w.skipVar[n.Prop] = true
}

func (w *paramBodyWalker) ExprVariable(n *ast.ExprVariable) {
	if w.skipVar[n] || n.Position == nil {
		return
	}
	if _, ok := n.Name.(*ast.Identifier); !ok {
		w.occs = append(w.occs, varOcc{
			at: n.Position.StartPos, kind: "dynamic", r: w.lines.span(n.Position),
			msg: "cannot rename promoted parameter in constructor with variable variables",
		})
		return
	}
	name := variable(n)
	if name == w.oldName || name == w.newName {
		w.occs = append(w.occs, varOcc{at: n.Position.StartPos, name: name, kind: "var", r: varNameRange(w.lines, n)})
	}
}

func (w *paramBodyWalker) StmtGlobal(n *ast.StmtGlobal) {
	w.checkInlineDoc(n)
	for _, v := range n.Vars {
		w.skipVar[v] = true
		p := v.GetPosition()
		if p == nil {
			continue
		}
		if name := variable(v); name == w.oldName || name == w.newName {
			w.occs = append(w.occs, varOcc{at: p.StartPos, name: name, kind: "global", r: varNameRange(w.lines, v)})
		} else if ev, ok := v.(*ast.ExprVariable); ok {
			if _, id := ev.Name.(*ast.Identifier); !id {
				w.occs = append(w.occs, varOcc{
					at: p.StartPos, kind: "dynamic", r: w.lines.span(p),
					msg: "cannot rename promoted parameter in constructor with dynamic global",
				})
			}
		}
	}
}

func (w *paramBodyWalker) ExprEval(n *ast.ExprEval) { w.addDynamic(n, "eval") }
func (w *paramBodyWalker) ExprInclude(n *ast.ExprInclude) {
	w.addDynamic(n, "include")
}
func (w *paramBodyWalker) ExprIncludeOnce(n *ast.ExprIncludeOnce) {
	w.addDynamic(n, "include_once")
}
func (w *paramBodyWalker) ExprRequire(n *ast.ExprRequire) {
	w.addDynamic(n, "require")
}
func (w *paramBodyWalker) ExprRequireOnce(n *ast.ExprRequireOnce) {
	w.addDynamic(n, "require_once")
}

func (w *paramBodyWalker) addDynamic(n ast.Vertex, what string) {
	if p := n.GetPosition(); p != nil {
		w.occs = append(w.occs, varOcc{
			at: p.StartPos, kind: "dynamic", r: w.lines.span(p),
			msg: fmt.Sprintf("cannot rename promoted parameter in constructor with %s", what),
		})
	}
}

func (w *paramBodyWalker) ExprFunctionCall(n *ast.ExprFunctionCall) {
	var parts []ast.Vertex
	var unqualOrGlobal bool
	switch f := n.Function.(type) {
	case *ast.Name:
		parts, unqualOrGlobal = f.Parts, len(f.Parts) == 1
	case *ast.NameFullyQualified:
		parts, unqualOrGlobal = f.Parts, len(f.Parts) == 1
	default:
		return
	}
	if !unqualOrGlobal {
		return
	}
	part, ok := parts[0].(*ast.NamePart)
	if !ok {
		return
	}
	switch strings.ToLower(string(part.Value)) {
	case "extract":
		w.addDynamic(n, "extract")
	case "get_defined_vars":
		w.addDynamic(n, "get_defined_vars")
	case "parse_str", "mb_parse_str":
		if len(n.Args) < 2 || spreads(n.Args) {
			w.addDynamic(n, strings.ToLower(string(part.Value)))
		}
	case "compact":
		for _, a := range n.Args {
			if arg, ok := a.(*ast.Argument); ok {
				w.walkCompact(arg.Expr)
			}
		}
	}
}

func (w *paramBodyWalker) walkCompact(e ast.Vertex) {
	switch n := unbracket(e).(type) {
	case *ast.ScalarString:
		if n.Position == nil {
			return
		}
		text := string(w.lines.src[n.Position.StartPos:n.Position.EndPos])
		open := strings.IndexAny(text, `'"`)
		if open < 0 || len(text)-open < 3 {
			return
		}
		raw := text[open+1 : len(text)-1]
		if raw == w.oldName || raw == w.newName {
			w.occs = append(w.occs, varOcc{
				at: n.Position.StartPos, name: raw, kind: "compact",
				r: Range{Start: w.lines.at(n.Position.StartPos + open + 1), End: w.lines.at(n.Position.EndPos - 1)},
			})
		}
	case *ast.ExprArray:
		for _, item := range n.Items {
			if it, ok := item.(*ast.ExprArrayItem); ok {
				w.walkCompact(it.Val)
			}
		}
	}
}

func (w *paramBodyWalker) checkInlineDoc(n ast.Vertex) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	t := docToken(firstToken(n))
	if t == nil || w.seenDoc[t.Position.StartPos] {
		return
	}
	w.seenDoc[t.Position.StartPos] = true
	doc := string(t.Value)
	open := t.Position.StartPos
	forEachBlockTag(doc, func(tag docTag) bool {
		if tag.kind == "var" && tag.varName == w.oldName && tag.varStart < tag.varEnd {
			w.occs = append(w.occs, varOcc{
				at: p.StartPos, name: w.oldName, kind: "docvar",
				r: Range{Start: w.lines.at(open + tag.varStart), End: w.lines.at(open + tag.varEnd)},
			})
		}
		return true
	})
}

func (w *paramBodyWalker) StmtExpression(n *ast.StmtExpression) { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtReturn(n *ast.StmtReturn)         { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtEcho(n *ast.StmtEcho)             { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtThrow(n *ast.StmtThrow)           { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtIf(n *ast.StmtIf)                 { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtElse(n *ast.StmtElse)             { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtElseIf(n *ast.StmtElseIf)         { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtFor(n *ast.StmtFor)               { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtForeach(n *ast.StmtForeach)       { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtWhile(n *ast.StmtWhile)           { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtDo(n *ast.StmtDo)                 { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtSwitch(n *ast.StmtSwitch)         { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtTry(n *ast.StmtTry)               { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtCatch(n *ast.StmtCatch)           { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtFinally(n *ast.StmtFinally)       { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtStatic(n *ast.StmtStatic)         { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtUnset(n *ast.StmtUnset)           { w.checkInlineDoc(n) }
func (w *paramBodyWalker) ExprAssign(n *ast.ExprAssign)         { w.checkInlineDoc(n) }

func innermostVarScope(scopes []*varScope, at int) *varScope {
	for i := len(scopes) - 1; i > 0; i-- {
		if s := scopes[i]; s.start <= at && at < s.end {
			return s
		}
	}
	return scopes[0]
}

func (w *paramBodyWalker) resolve(start, end int) ([]Range, error) {
	root := &varScope{start: start, end: end + 1, kind: varScopeRoot, captures: true, usesOld: true}
	scopes := append([]*varScope{root}, w.scopes...)
	slices.SortStableFunc(scopes, func(a, b *varScope) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return b.end - a.end
	})
	for i, s := range scopes[1:] {
		s.parent = innermostVarScope(scopes[:i+1], s.start)
		switch s.kind {
		case varScopeArrow:
			_, shadowed := s.params[w.oldName]
			s.captures = s.parent.captures && !shadowed
		case varScopeClosure:
			_, used := s.uses[w.oldName]
			_, shadowed := s.params[w.oldName]
			s.captures = s.parent.captures && used && !shadowed
			if s.captures {
				s.usesOld = true
			}
		case varScopeOpaque:
			s.captures = false
		}
	}
	// Mark arrow functions that actually reference oldName (directly or via a capturing descendant).
	for _, occ := range w.occs {
		if occ.name != w.oldName || occ.kind == "dynamic" {
			continue
		}
		for s := innermostVarScope(scopes, occ.at); s != nil && s.captures; s = s.parent {
			s.usesOld = true
		}
	}
	for _, s := range scopes[1:] {
		if s.kind == varScopeClosure && s.captures {
			for p := s.parent; p != nil && p.captures; p = p.parent {
				p.usesOld = true
			}
		}
	}

	var edits []Range
	// Check closure/arrow captures and parameter conflicts on active scopes.
	for _, s := range scopes[1:] {
		if !s.captures || !s.usesOld {
			continue
		}
		if s.kind == varScopeClosure {
			if r, ok := s.uses[w.oldName]; ok {
				edits = append(edits, r)
			}
			if w.newName != w.oldName {
				if r, ok := s.uses[w.newName]; ok {
					return nil, &RenameIssueError{Pos: r.Start, Msg: fmt.Sprintf("would conflict with captured variable $%s", w.newName)}
				}
			}
		}
		if w.newName != w.oldName {
			if r, ok := s.params[w.newName]; ok {
				return nil, &RenameIssueError{Pos: r.Start, Msg: fmt.Sprintf("would conflict with parameter $%s", w.newName)}
			}
		}
	}
	for _, occ := range w.occs {
		s := innermostVarScope(scopes, occ.at)
		if !s.captures || !s.usesOld {
			continue
		}
		switch occ.kind {
		case "dynamic":
			return nil, &RenameIssueError{Pos: occ.r.Start, Msg: occ.msg}
		case "global":
			if occ.name == w.oldName {
				return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("cannot rename promoted parameter bound with global $%s", w.oldName)}
			}
			if w.newName != w.oldName && occ.name == w.newName {
				return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("would conflict with global $%s", w.newName)}
			}
		case "var", "compact":
			if occ.name == w.oldName {
				edits = append(edits, occ.r)
			} else if w.newName != w.oldName && occ.name == w.newName {
				return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("would conflict with variable $%s", w.newName)}
			}
		case "docvar":
			if occ.name == w.oldName {
				edits = append(edits, occ.r)
			}
		}
	}
	return edits, nil
}
