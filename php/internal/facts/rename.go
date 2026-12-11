package facts

import (
	"fmt"
	"slices"
	"strings"

	"github.com/VKCOM/php-parser/pkg/ast"
	phperrors "github.com/VKCOM/php-parser/pkg/errors"
	"github.com/VKCOM/php-parser/pkg/token"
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

// ReservedForKind reports whether name is reserved in PHP for declarations of kind in namespace ns ("" for global or
// class members).
func ReservedForKind(kind agentlsp.Kind, ns, name string) bool {
	lower := Fold(name)
	switch kind {
	case agentlsp.KindClass, agentlsp.KindInterface, agentlsp.KindTrait, agentlsp.KindEnum:
		return hardKeywords[lower] || reserved[classRef][lower]
	case agentlsp.KindFunc:
		if lower == "readonly" {
			return false
		}
		if lower == "assert" || ns == "" && lower == "__autoload" {
			return true
		}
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

// VarTargetKind classifies what variable or parameter stands at a position in a PHP file.
type VarTargetKind int

const (
	VarNone          VarTargetKind = iota
	VarLocal                       // local variable in a function, method, closure, or arrow function
	VarFuncParam                   // parameter of a StmtFunction
	VarMethodParam                 // parameter of a StmtClassMethod
	VarClosureParam                // parameter of an ExprClosure or ExprArrowFunction
	VarPromotedParam               // promoted constructor parameter (property)
)

// VarFile is the scope tree and variable occurrences of one PHP file built by paramBodyWalker.
type VarFile struct {
	lines  lines
	scopes []*varScope
	occs   []varOcc
}

// VarTarget describes the variable or parameter found at a position in a VarFile.
type VarTarget struct {
	Kind     VarTargetKind
	Name     string   // variable or parameter name without "$"
	Pos      Position // position of the hit name (for error reporting)
	DeclPos  Position // start of function/method name identifier (VarFuncParam, VarMethodParam)
	PropPos  Position // start of promoted property name without "$" (VarPromotedParam)
	ParamPos int      // 0-based parameter index (VarFuncParam, VarMethodParam, VarClosureParam)
	Variadic bool
	file     *VarFile
	scope    *varScope
}

// ParamDecl describes one parameter of a function or method declaration.
type ParamDecl struct {
	Pos      int
	Name     string
	PropPos  Position
	Promoted bool
	Variadic bool
}

// ParseVarFile parses src and builds its variable scope tree in a single paramBodyWalker pass.
// Syntax errors return a *RenameIssueError at the first parse error position.
func ParseVarFile(src []byte) (*VarFile, error) {
	var parseErrs []*phperrors.Error
	root, err := parsePHP(src, func(e *phperrors.Error) { parseErrs = append(parseErrs, e) })
	ls := newLines(src)
	if err != nil || root == nil || len(parseErrs) > 0 {
		pos := Position{Line: 1, Column: 1}
		if len(parseErrs) > 0 && parseErrs[0].Pos != nil {
			pos = ls.at(parseErrs[0].Pos.StartPos)
		}
		return nil, &RenameIssueError{Pos: pos, Msg: "cannot parse file for variable rename"}
	}
	w := &paramBodyWalker{
		lines:   ls,
		skipVar: map[ast.Vertex]bool{},
		seenDoc: map[int]bool{},
	}
	traverser.NewTraverser(w).Traverse(root)

	top := &varScope{start: 0, end: len(src) + 1, kind: varScopeTop}
	scopes := append([]*varScope{top}, w.scopes...)
	slices.SortStableFunc(scopes, func(a, b *varScope) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return b.end - a.end
	})
	for i, s := range scopes[1:] {
		s.parent = innermostVarScope(scopes[:i+1], s.start)
	}
	return &VarFile{lines: ls, scopes: scopes, occs: w.occs}, nil
}

// PromotedParamEdits finds all edits inside the constructor body and docblock for renaming the promoted constructor
// parameter whose property name starts at propPos to newName. It returns a *RenameIssueError on conflict, parse
// failure, missing constructor (e.g. file changed since Open), or dynamic scope constructs.
func PromotedParamEdits(src []byte, propPos Position, newName string) ([]Range, error) {
	vf, err := ParseVarFile(src)
	if err != nil {
		return nil, &RenameIssueError{Pos: propPos, Msg: "cannot parse constructor file for promoted parameter"}
	}
	var ctor *varScope
	var param paramInfo
	found := false
	for _, s := range vf.scopes {
		if s.kind != varScopeMethod || Fold(s.declName) != "__construct" {
			continue
		}
		for _, p := range s.params {
			if p.promoted && p.r.Start == propPos {
				ctor, param, found = s, p, true
				break
			}
		}
		if found {
			break
		}
	}
	if !found {
		return nil, &RenameIssueError{Pos: propPos, Msg: "promoted constructor parameter not found (file changed since Open)"}
	}
	if err := checkVarTargetName(newName, propPos, "promoted parameter"); err != nil {
		return nil, err
	}
	return vf.resolve(ctor, param.name, newName, true, param.pos, "promoted parameter in constructor")
}

// VarAt finds the variable or parameter standing at pos in vf. It returns a *RenameIssueError for `$this`,
// superglobals, `$http_response_header`, variable variables, top-level variables, or variables in opaque scopes (such
// as class bodies outside methods).
func (vf *VarFile) VarAt(pos Position) (VarTarget, error) {
	// 1. Parameter declarations on any function, method, closure, or arrow function.
	for _, s := range vf.scopes[1:] {
		for _, p := range s.params {
			if !rangeContains(p.full, pos) {
				continue
			}
			if p.name == "this" {
				return VarTarget{}, &RenameIssueError{Pos: p.r.Start, Msg: "cannot rename $this"}
			}
			if label := phpDefinedVar(p.name); label != "" {
				return VarTarget{}, &RenameIssueError{Pos: p.r.Start, Msg: "cannot rename " + label}
			}
			return vf.targetForScope(s, p.name, p.r.Start), nil
		}
	}

	// 2. Docblock `@param` / `@param-out` / `@param-closure-this` tags on any function, method, closure, or arrow.
	for _, s := range vf.scopes[1:] {
		if s.doc == nil || s.doc.Position == nil {
			continue
		}
		open := s.doc.Position.StartPos
		var hit paramInfo
		found := false
		forEachBlockTag(string(s.doc.Value), func(tag docTag) bool {
			if (tag.kind != "param" && tag.kind != "param-out" && tag.kind != "param-closure-this") ||
				tag.varName == "" || tag.varStart >= tag.varEnd {
				return true
			}
			full := Range{Start: vf.lines.at(open + tag.varStart - 1), End: vf.lines.at(open + tag.varEnd)}
			if !rangeContains(full, pos) {
				return true
			}
			if p, ok := s.paramByName[tag.varName]; ok {
				hit, found = p, true
				return false
			}
			return true
		})
		if found {
			if label := phpDefinedVar(hit.name); label != "" {
				return VarTarget{}, &RenameIssueError{Pos: hit.r.Start, Msg: "cannot rename " + label}
			}
			return vf.targetForScope(s, hit.name, hit.r.Start), nil
		}
	}

	// 3. Closure `use ($x)` captures: walk upward from the closure's parent scope.
	for _, s := range vf.scopes[1:] {
		if s.kind != varScopeClosure {
			continue
		}
		for name, u := range s.uses {
			if !rangeContains(u.full, pos) {
				continue
			}
			if label := phpDefinedVar(name); label != "" {
				return VarTarget{}, &RenameIssueError{Pos: u.r.Start, Msg: "cannot rename " + label}
			}
			return vf.resolveVarTarget(s.parent, name, u.r.Start)
		}
	}

	// 4. Body occurrences (prefer non-dynamic over outer dynamic spans such as `$$x`).
	var dynHit *varOcc
	for i := range vf.occs {
		occ := &vf.occs[i]
		if !rangeContains(occ.full, pos) {
			continue
		}
		switch occ.kind {
		case "dynamic":
			if dynHit == nil {
				dynHit = occ
			}
		case "this":
			return VarTarget{}, &RenameIssueError{Pos: occ.r.Start, Msg: "cannot rename $this"}
		case "var", "global", "compact", "docvar":
			if label := phpDefinedVar(occ.name); label != "" {
				return VarTarget{}, &RenameIssueError{Pos: occ.r.Start, Msg: "cannot rename " + label}
			}
			s := innermostVarScope(vf.scopes, occ.at)
			return vf.resolveVarTarget(s, occ.name, occ.r.Start)
		}
	}
	if dynHit != nil {
		return VarTarget{}, &RenameIssueError{Pos: dynHit.r.Start, Msg: fmt.Sprintf("cannot rename variable with %s", dynHit.msg)}
	}
	return VarTarget{Kind: VarNone}, nil
}

func (vf *VarFile) resolveVarTarget(start *varScope, name string, hitPos Position) (VarTarget, error) {
	owner := ownerScope(start, name)
	switch owner.kind {
	case varScopeTop:
		return VarTarget{}, &RenameIssueError{Pos: hitPos, Msg: fmt.Sprintf("cannot rename top-level variable $%s", name)}
	case varScopeOpaque:
		return VarTarget{}, &RenameIssueError{Pos: hitPos, Msg: fmt.Sprintf("cannot rename variable $%s outside function or method scope", name)}
	}
	return vf.targetForScope(owner, name, hitPos), nil
}

func ownerScope(s *varScope, name string) *varScope {
	for s != nil {
		if _, isParam := s.paramByName[name]; isParam {
			return s
		}
		switch s.kind {
		case varScopeArrow:
			s = s.parent
		case varScopeClosure:
			if _, used := s.uses[name]; used {
				s = s.parent
			} else {
				return s
			}
		default:
			return s
		}
	}
	return nil
}

func (vf *VarFile) targetForScope(s *varScope, name string, hitPos Position) VarTarget {
	if p, ok := s.paramByName[name]; ok {
		if p.promoted {
			return VarTarget{Kind: VarPromotedParam, Name: name, Pos: hitPos, PropPos: p.r.Start}
		}
		t := VarTarget{
			Name:     name,
			Pos:      hitPos,
			DeclPos:  s.declNamePos,
			ParamPos: p.pos,
			Variadic: p.variadic,
			file:     vf,
			scope:    s,
		}
		switch s.kind {
		case varScopeFunc:
			t.Kind = VarFuncParam
		case varScopeMethod:
			t.Kind = VarMethodParam
		default:
			t.Kind = VarClosureParam
		}
		return t
	}
	return VarTarget{Kind: VarLocal, Name: name, Pos: hitPos, file: vf, scope: s}
}

// Edits returns the single-file edits for renaming a local variable or closure/arrow/anonymous-method parameter.
func (t VarTarget) Edits(newName string) ([]Range, error) {
	subject := "variable"
	isParam := false
	paramIdx := -1
	if t.Kind != VarLocal {
		subject = "parameter"
		isParam = true
		paramIdx = t.ParamPos
	}
	if err := checkVarTargetName(newName, t.Pos, subject); err != nil {
		return nil, err
	}
	return t.file.resolve(t.scope, t.Name, newName, isParam, paramIdx, subject)
}

// ParamByName finds the parameter named name on the function or method whose name starts at declPos.
func (vf *VarFile) ParamByName(declPos Position, name string) (ParamDecl, bool) {
	s := vf.declScopeAt(declPos)
	if s == nil {
		return ParamDecl{}, false
	}
	p, ok := s.paramByName[name]
	if !ok {
		return ParamDecl{}, false
	}
	return ParamDecl{Pos: p.pos, Name: p.name, PropPos: p.r.Start, Promoted: p.promoted, Variadic: p.variadic}, true
}

// DeclParamEdits computes the edits in vf for renaming the parameter at 0-based position paramPos of the function
// or method whose name starts at declPos to newName. If the declaration has fewer than paramPos+1 parameters, it
// still checks for a parameter name conflict with newName and returns an empty oldName and no edits.
func (vf *VarFile) DeclParamEdits(declPos Position, paramPos int, newName string) (oldName string, variadic bool, edits []Range, err error) {
	s := vf.declScopeAt(declPos)
	if s == nil {
		return "", false, nil, &RenameIssueError{Pos: declPos, Msg: "declaration not found (file changed since Open)"}
	}
	if err := checkVarTargetName(newName, declPos, "parameter"); err != nil {
		return "", false, nil, err
	}
	if paramPos >= len(s.params) {
		if p, exists := s.paramByName[newName]; exists {
			return "", false, nil, &RenameIssueError{
				Pos: p.r.Start,
				Msg: fmt.Sprintf("would conflict with parameter $%s", newName),
			}
		}
		return "", false, nil, nil
	}
	p := s.params[paramPos]
	if p.promoted {
		return "", false, nil, &RenameIssueError{
			Pos: p.r.Start,
			Msg: fmt.Sprintf("parameter $%s is a promoted property", p.name),
		}
	}
	edits, err = vf.resolve(s, p.name, newName, true, paramPos, "parameter")
	if err != nil {
		return "", false, nil, err
	}
	return p.name, p.variadic, edits, nil
}

func (vf *VarFile) declScopeAt(declPos Position) *varScope {
	for _, s := range vf.scopes[1:] {
		if (s.kind == varScopeFunc || s.kind == varScopeMethod) && s.declNamePos == declPos {
			return s
		}
	}
	return nil
}

// phpDefinedVar returns the refusal label for a variable name defined by PHP itself (a superglobal or
// `$http_response_header`), or "" for a regular variable name.
func phpDefinedVar(name string) string {
	switch {
	case superglobals[name]:
		return "superglobal $" + name
	case name == "http_response_header":
		return "$http_response_header"
	}
	return ""
}

func checkVarTargetName(newName string, at Position, subject string) error {
	if newName == "this" {
		return &RenameIssueError{Pos: at, Msg: fmt.Sprintf("cannot rename %s to $this", subject)}
	}
	if label := phpDefinedVar(newName); label != "" {
		return &RenameIssueError{Pos: at, Msg: fmt.Sprintf("cannot rename %s to %s", subject, label)}
	}
	return nil
}

func rangeContains(r Range, pos Position) bool {
	if r.Start.Line == 0 {
		return false
	}
	return posLessEq(r.Start, pos) && posLessEq(pos, r.End)
}

func posLessEq(a, b Position) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Column <= b.Column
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

func varFullRange(ls lines, v ast.Vertex) Range {
	ev, ok := v.(*ast.ExprVariable)
	if !ok {
		return Range{}
	}
	id, ok := ev.Name.(*ast.Identifier)
	if !ok || id.Position == nil {
		return Range{}
	}
	return ls.span(id.Position)
}

func varRawName(v ast.Vertex) string {
	ev, ok := v.(*ast.ExprVariable)
	if !ok {
		return ""
	}
	id, ok := ev.Name.(*ast.Identifier)
	if !ok {
		return ""
	}
	return strings.TrimPrefix(string(id.Value), "$")
}

type varScopeKind int

const (
	varScopeTop varScopeKind = iota
	varScopeOpaque
	varScopeFunc
	varScopeMethod
	varScopeClosure
	varScopeArrow
)

type paramInfo struct {
	pos      int
	name     string
	r        Range // identifier without "$"
	full     Range // "$name"
	promoted bool
	variadic bool
}

type varRange struct {
	r    Range // identifier without "$"
	full Range // "$name"
}

type varScope struct {
	start, end  int
	kind        varScopeKind
	parent      *varScope
	declName    string               // function or method name
	declNamePos Position             // start of function or method name identifier
	doc         *token.Token         // docblock directly preceding function/method/closure/arrow
	params      []paramInfo          // ordered parameters
	paramByName map[string]paramInfo // parameter name -> paramInfo
	uses        map[string]varRange  // closure `use ($x)` variables
}

type varOcc struct {
	at   int
	name string
	r    Range  // editable identifier range without "$"
	full Range  // hit-test range (includes "$" for variables and docblock tags)
	kind string // "var", "this", "global", "compact", "docvar", "dynamic"
	msg  string
}

type paramBodyWalker struct {
	visitor.Null
	lines   lines
	skipVar map[ast.Vertex]bool
	seenDoc map[int]bool
	scopes  []*varScope
	occs    []varOcc
}

func (w *paramBodyWalker) addScope(s *varScope) {
	w.scopes = append(w.scopes, s)
}

func (w *paramBodyWalker) collectParams(params []ast.Vertex) ([]paramInfo, map[string]paramInfo) {
	if len(params) == 0 {
		return nil, nil
	}
	out := make([]paramInfo, 0, len(params))
	byName := make(map[string]paramInfo, len(params))
	for i, pv := range params {
		param, ok := pv.(*ast.Parameter)
		if !ok {
			continue
		}
		w.skipVar[param.Var] = true
		tail := param.Var
		if param.DefaultValue != nil {
			tail = param.DefaultValue
		}
		if p := param.GetPosition(); p != nil && tail != nil {
			if tp := tail.GetPosition(); tp != nil && p.EndPos > tp.EndPos {
				w.addScope(&varScope{start: tp.EndPos, end: p.EndPos, kind: varScopeOpaque})
			}
		}
		name := varRawName(param.Var)
		info := paramInfo{
			pos:      i,
			name:     name,
			r:        varNameRange(w.lines, param.Var),
			full:     varFullRange(w.lines, param.Var),
			promoted: len(param.Modifiers) > 0,
			variadic: param.VariadicTkn != nil,
		}
		out = append(out, info)
		if name != "" {
			byName[name] = info
		}
	}
	return out, byName
}

func (w *paramBodyWalker) StmtClass(n *ast.StmtClass) {
	if p := n.GetPosition(); p != nil {
		if body := startOf(n.OpenCurlyBracketTkn); body >= 0 {
			w.addScope(&varScope{start: body, end: p.EndPos, kind: varScopeOpaque})
		}
	}
}

func (w *paramBodyWalker) StmtInterface(n *ast.StmtInterface) {
	if p := n.GetPosition(); p != nil {
		if body := startOf(n.OpenCurlyBracketTkn); body >= 0 {
			w.addScope(&varScope{start: body, end: p.EndPos, kind: varScopeOpaque})
		}
	}
}

func (w *paramBodyWalker) StmtTrait(n *ast.StmtTrait) {
	if p := n.GetPosition(); p != nil {
		if body := startOf(n.OpenCurlyBracketTkn); body >= 0 {
			w.addScope(&varScope{start: body, end: p.EndPos, kind: varScopeOpaque})
		}
	}
}

func (w *paramBodyWalker) StmtEnum(n *ast.StmtEnum) {
	if p := n.GetPosition(); p != nil {
		if body := startOf(n.OpenCurlyBracketTkn); body >= 0 {
			w.addScope(&varScope{start: body, end: p.EndPos, kind: varScopeOpaque})
		}
	}
}

func (w *paramBodyWalker) StmtProperty(n *ast.StmtProperty) {
	w.skipVar[n.Var] = true
}

func (w *paramBodyWalker) ExprStaticPropertyFetch(n *ast.ExprStaticPropertyFetch) {
	w.skipVar[n.Prop] = true
}

func (w *paramBodyWalker) StmtFunction(n *ast.StmtFunction) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	params, byName := w.collectParams(n.Params)
	var declPos Position
	if id, ok := n.Name.(*ast.Identifier); ok && id.Position != nil {
		declPos = w.lines.at(id.Position.StartPos)
	}
	w.addScope(&varScope{
		start:       p.StartPos,
		end:         p.EndPos,
		kind:        varScopeFunc,
		declName:    identName(n.Name),
		declNamePos: declPos,
		doc:         docToken(firstToken(n)),
		params:      params,
		paramByName: byName,
	})
}

func (w *paramBodyWalker) StmtClassMethod(n *ast.StmtClassMethod) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	params, byName := w.collectParams(n.Params)
	var declPos Position
	if id, ok := n.Name.(*ast.Identifier); ok && id.Position != nil {
		declPos = w.lines.at(id.Position.StartPos)
	}
	w.addScope(&varScope{
		start:       p.StartPos,
		end:         p.EndPos,
		kind:        varScopeMethod,
		declName:    identName(n.Name),
		declNamePos: declPos,
		doc:         docToken(firstToken(n)),
		params:      params,
		paramByName: byName,
	})
}

func (w *paramBodyWalker) ExprArrowFunction(n *ast.ExprArrowFunction) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	params, byName := w.collectParams(n.Params)
	w.addScope(&varScope{
		start:       p.StartPos,
		end:         p.EndPos,
		kind:        varScopeArrow,
		doc:         docToken(firstToken(n)),
		params:      params,
		paramByName: byName,
	})
}

func (w *paramBodyWalker) ExprClosure(n *ast.ExprClosure) {
	p := n.GetPosition()
	if p == nil {
		return
	}
	params, byName := w.collectParams(n.Params)
	uses := map[string]varRange{}
	for _, uv := range n.Uses {
		if use, ok := uv.(*ast.ExprClosureUse); ok {
			w.skipVar[use.Var] = true
			if name := variable(use.Var); name != "" {
				uses[name] = varRange{r: varNameRange(w.lines, use.Var), full: varFullRange(w.lines, use.Var)}
			}
		}
	}
	w.addScope(&varScope{
		start:       p.StartPos,
		end:         p.EndPos,
		kind:        varScopeClosure,
		doc:         docToken(firstToken(n)),
		params:      params,
		paramByName: byName,
		uses:        uses,
	})
}

func (w *paramBodyWalker) ExprVariable(n *ast.ExprVariable) {
	if w.skipVar[n] || n.Position == nil {
		return
	}
	id, ok := n.Name.(*ast.Identifier)
	if !ok {
		r := w.lines.span(n.Position)
		w.occs = append(w.occs, varOcc{at: n.Position.StartPos, kind: "dynamic", r: r, full: r, msg: "variable variables"})
		return
	}
	name := strings.TrimPrefix(string(id.Value), "$")
	if name == "" {
		return
	}
	r, full := varNameRange(w.lines, n), varFullRange(w.lines, n)
	if name == "this" {
		w.occs = append(w.occs, varOcc{at: n.Position.StartPos, name: "this", kind: "this", r: r, full: full})
		return
	}
	w.occs = append(w.occs, varOcc{at: n.Position.StartPos, name: name, kind: "var", r: r, full: full})
}

func (w *paramBodyWalker) ScalarEncapsedStringVar(n *ast.ScalarEncapsedStringVar) {
	if n.Position == nil {
		return
	}
	id, ok := n.Name.(*ast.Identifier)
	if !ok || id.Position == nil {
		r := w.lines.span(n.Position)
		w.occs = append(w.occs, varOcc{at: n.Position.StartPos, kind: "dynamic", r: r, full: r, msg: "variable variables"})
		return
	}
	name := string(id.Value)
	r := w.lines.span(id.Position)
	full := Range{Start: w.lines.at(n.Position.StartPos), End: r.End}
	if name == "this" {
		w.occs = append(w.occs, varOcc{at: n.Position.StartPos, name: "this", kind: "this", r: r, full: full})
		return
	}
	w.occs = append(w.occs, varOcc{at: n.Position.StartPos, name: name, kind: "var", r: r, full: full})
}

func (w *paramBodyWalker) StmtGlobal(n *ast.StmtGlobal) {
	w.checkInlineDoc(n)
	for _, v := range n.Vars {
		w.skipVar[v] = true
		p := v.GetPosition()
		if p == nil {
			continue
		}
		if name := varRawName(v); name == "this" {
			w.occs = append(w.occs, varOcc{
				at: p.StartPos, name: "this", kind: "this",
				r: varNameRange(w.lines, v), full: varFullRange(w.lines, v),
			})
		} else if name != "" {
			w.occs = append(w.occs, varOcc{
				at: p.StartPos, name: name, kind: "global",
				r: varNameRange(w.lines, v), full: varFullRange(w.lines, v),
			})
		} else if ev, ok := v.(*ast.ExprVariable); ok {
			if _, id := ev.Name.(*ast.Identifier); !id {
				r := w.lines.span(p)
				w.occs = append(w.occs, varOcc{at: p.StartPos, kind: "dynamic", r: r, full: r, msg: "dynamic global"})
			}
		}
	}
}

func (w *paramBodyWalker) ExprEval(n *ast.ExprEval)               { w.addDynamic(n, "eval") }
func (w *paramBodyWalker) ExprInclude(n *ast.ExprInclude)         { w.addDynamic(n, "include") }
func (w *paramBodyWalker) ExprIncludeOnce(n *ast.ExprIncludeOnce) { w.addDynamic(n, "include_once") }
func (w *paramBodyWalker) ExprRequire(n *ast.ExprRequire)         { w.addDynamic(n, "require") }
func (w *paramBodyWalker) ExprRequireOnce(n *ast.ExprRequireOnce) { w.addDynamic(n, "require_once") }

func (w *paramBodyWalker) addDynamic(n ast.Vertex, what string) {
	if p := n.GetPosition(); p != nil {
		r := w.lines.span(p)
		w.occs = append(w.occs, varOcc{at: p.StartPos, kind: "dynamic", r: r, full: r, msg: what})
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
	switch fn := Fold(string(part.Value)); fn {
	case "extract":
		w.addDynamic(n, "extract")
	case "get_defined_vars":
		w.addDynamic(n, "get_defined_vars")
	case "parse_str", "mb_parse_str":
		if len(n.Args) < 2 || spreads(n.Args) {
			w.addDynamic(n, fn)
		}
	case "compact":
		for _, a := range n.Args {
			arg, ok := a.(*ast.Argument)
			if !ok {
				continue
			}
			if arg.VariadicTkn != nil {
				w.addDynamic(arg, "dynamic compact")
				continue
			}
			w.walkCompact(arg.Expr)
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
		if !ValidIdent(raw) || raw == "this" {
			return
		}
		r := Range{Start: w.lines.at(n.Position.StartPos + open + 1), End: w.lines.at(n.Position.EndPos - 1)}
		w.occs = append(w.occs, varOcc{at: n.Position.StartPos, name: raw, kind: "compact", r: r, full: r})
	case *ast.ExprArray:
		for _, item := range n.Items {
			it, ok := item.(*ast.ExprArrayItem)
			if !ok {
				continue
			}
			if it.EllipsisTkn != nil {
				w.addDynamic(it, "dynamic compact")
				continue
			}
			w.walkCompact(it.Val)
		}
	default:
		w.addDynamic(e, "dynamic compact")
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
		if tag.kind == "var" && tag.varName != "" && tag.varStart < tag.varEnd {
			r := Range{Start: w.lines.at(open + tag.varStart), End: w.lines.at(open + tag.varEnd)}
			full := Range{Start: w.lines.at(open + tag.varStart - 1), End: r.End}
			w.occs = append(w.occs, varOcc{at: p.StartPos, name: tag.varName, kind: "docvar", r: r, full: full})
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
func (w *paramBodyWalker) StmtCase(n *ast.StmtCase)             { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtDefault(n *ast.StmtDefault)       { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtTry(n *ast.StmtTry)               { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtCatch(n *ast.StmtCatch)           { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtFinally(n *ast.StmtFinally)       { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtStatic(n *ast.StmtStatic)         { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtUnset(n *ast.StmtUnset)           { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtBreak(n *ast.StmtBreak)           { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtContinue(n *ast.StmtContinue)     { w.checkInlineDoc(n) }
func (w *paramBodyWalker) StmtGoto(n *ast.StmtGoto)             { w.checkInlineDoc(n) }
func (w *paramBodyWalker) ExprAssign(n *ast.ExprAssign)         { w.checkInlineDoc(n) }

func innermostVarScope(scopes []*varScope, at int) *varScope {
	for i := len(scopes) - 1; i > 0; i-- {
		if s := scopes[i]; s.start <= at && at < s.end {
			return s
		}
	}
	return scopes[0]
}

func (vf *VarFile) resolve(root *varScope, oldName, newName string, isParam bool, paramIdx int, subject string) ([]Range, error) {
	capturesOld := map[*varScope]bool{root: true}
	usesOld := map[*varScope]bool{root: true}
	capturesNew := map[*varScope]bool{root: true}

	for _, s := range vf.scopes[1:] {
		if s == root || s.start < root.start || s.end > root.end {
			continue
		}
		if capturesOld[s.parent] {
			switch s.kind {
			case varScopeArrow:
				if _, shadowed := s.paramByName[oldName]; !shadowed {
					capturesOld[s] = true
				}
			case varScopeClosure:
				_, used := s.uses[oldName]
				_, shadowed := s.paramByName[oldName]
				if used && !shadowed {
					capturesOld[s] = true
					usesOld[s] = true
					for p := s.parent; p != nil && capturesOld[p]; p = p.parent {
						usesOld[p] = true
					}
				}
			}
		}
		if newName != oldName && capturesNew[s.parent] {
			switch s.kind {
			case varScopeArrow:
				if _, shadowed := s.paramByName[newName]; !shadowed {
					capturesNew[s] = true
				}
			case varScopeClosure:
				_, used := s.uses[newName]
				_, shadowed := s.paramByName[newName]
				if used && !shadowed {
					capturesNew[s] = true
				}
			}
		}
	}

	// Mark arrow functions that actually reference oldName (directly or via a capturing descendant).
	for _, occ := range vf.occs {
		if occ.at < root.start || occ.at >= root.end {
			continue
		}
		if occ.name != oldName || occ.kind == "dynamic" {
			continue
		}
		for s := innermostVarScope(vf.scopes, occ.at); s != nil && capturesOld[s]; s = s.parent {
			usesOld[s] = true
		}
	}

	var edits []Range
	if newName != oldName {
		if p, ok := root.paramByName[newName]; ok && (!isParam || p.pos != paramIdx) {
			return nil, &RenameIssueError{Pos: p.r.Start, Msg: fmt.Sprintf("would conflict with parameter $%s", newName)}
		}
		if root.kind == varScopeClosure {
			if u, ok := root.uses[newName]; ok {
				return nil, &RenameIssueError{Pos: u.r.Start, Msg: fmt.Sprintf("would conflict with captured variable $%s", newName)}
			}
		}
	}
	if isParam {
		if paramIdx >= 0 && paramIdx < len(root.params) && root.params[paramIdx].r.Start.Line > 0 {
			edits = append(edits, root.params[paramIdx].r)
		}
		if root.doc != nil && root.doc.Position != nil {
			open := root.doc.Position.StartPos
			forEachBlockTag(string(root.doc.Value), func(tag docTag) bool {
				if (tag.kind == "param" || tag.kind == "param-out" || tag.kind == "param-closure-this") &&
					tag.varName == oldName && tag.varStart < tag.varEnd {
					edits = append(edits, Range{Start: vf.lines.at(open + tag.varStart), End: vf.lines.at(open + tag.varEnd)})
				}
				return true
			})
		}
	}

	// Check closure/arrow captures and parameter conflicts on descendant scopes inside root.
	for _, s := range vf.scopes[1:] {
		if s == root || s.start < root.start || s.end > root.end {
			continue
		}
		if usesOld[s] {
			if s.kind == varScopeClosure {
				if u, ok := s.uses[oldName]; ok {
					edits = append(edits, u.r)
				}
				if newName != oldName {
					if u, ok := s.uses[newName]; ok {
						return nil, &RenameIssueError{Pos: u.r.Start, Msg: fmt.Sprintf("would conflict with captured variable $%s", newName)}
					}
				}
			}
			if newName != oldName {
				if p, ok := s.paramByName[newName]; ok {
					return nil, &RenameIssueError{Pos: p.r.Start, Msg: fmt.Sprintf("would conflict with parameter $%s", newName)}
				}
			}
		} else if newName != oldName && capturesNew[s] && s.kind == varScopeClosure {
			if u, ok := s.uses[newName]; ok {
				return nil, &RenameIssueError{Pos: u.r.Start, Msg: fmt.Sprintf("would conflict with captured variable $%s", newName)}
			}
		}
	}

	for _, occ := range vf.occs {
		if occ.at < root.start || occ.at >= root.end {
			continue
		}
		s := innermostVarScope(vf.scopes, occ.at)
		if usesOld[s] {
			switch occ.kind {
			case "dynamic":
				return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("cannot rename %s with %s", subject, occ.msg)}
			case "global":
				if occ.name == oldName {
					return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("cannot rename %s bound with global $%s", subject, oldName)}
				}
				if newName != oldName && occ.name == newName {
					return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("would conflict with global $%s", newName)}
				}
			case "var":
				if occ.name == oldName {
					edits = append(edits, occ.r)
				} else if newName != oldName && occ.name == newName {
					return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("would conflict with variable $%s", newName)}
				}
			case "compact":
				if occ.name == oldName {
					return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("cannot rename %s named in compact()", subject)}
				}
				if newName != oldName && occ.name == newName {
					return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("would conflict with variable $%s", newName)}
				}
			case "docvar":
				if occ.name == oldName {
					edits = append(edits, occ.r)
				}
			}
		} else if newName != oldName && capturesNew[s] && occ.name == newName {
			switch occ.kind {
			case "global":
				return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("would conflict with global $%s", newName)}
			case "var", "compact":
				return nil, &RenameIssueError{Pos: occ.r.Start, Msg: fmt.Sprintf("would conflict with variable $%s", newName)}
			}
		}
	}
	return edits, nil
}
