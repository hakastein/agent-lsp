package php

import (
	"database/sql"
	"errors"
	"slices"
	"strings"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/php/internal/facts"
)

// keyInfo is what the declarations of one key in the root and the stubs say about its hierarchy, modifiers and types.
type keyInfo struct {
	decls     [][]facts.Relation // relations grouped by each declaration (facts, sl, sc)
	rels      []facts.Relation   // hierarchy/relations of the first declaration, nil when ambigHier is true
	ambigHier bool               // two or more declarations disagree on extends/implements/trait/adaptation
	abstract  bool               // declared and every declaration has RelAbstract
	private   bool               // any declaration has RelPrivate
	promoted  bool               // any declaration has RelPromoted
}

// resolver answers which class-likes a receiver names, which member an access names, and which call arguments are
// callbacks, by the relations and declarations in the root and the stubs. It remembers what it has read for one
// question; the first error of the database stops it, and err holds it.
type resolver struct {
	ix        *Index
	err       error
	declared  map[string]bool
	keys      map[string]keyInfo
	params    map[string][]facts.Param
	receivers map[string][]string
	resolving map[string]bool
}

func (ix *Index) resolver() *resolver {
	return &resolver{
		ix:        ix,
		declared:  map[string]bool{},
		keys:      map[string]keyInfo{},
		params:    map[string][]facts.Param{},
		receivers: map[string][]string{},
		resolving: map[string]bool{},
	}
}

// isDeclared reports whether a declaration with the key is in the root or the stubs.
func (r *resolver) isDeclared(key string) bool {
	ok, seen := r.declared[key]
	if seen || r.err != nil {
		return ok
	}
	if err := r.ix.q.QueryRow(`SELECT `+declared(`?3`), r.ix.salt, r.ix.root, key, r.ix.stubs).Scan(&ok); err != nil {
		r.err = r.ix.db.Err(err)
	}
	r.declared[key] = ok
	return ok
}

// loadKey reads the declarations and relations of key in the root and the stubs, grouped per declaration so differing
// hierarchies or return/member types across duplicate declarations are detected.
func (r *resolver) loadKey(key string) keyInfo {
	if info, seen := r.keys[key]; seen || r.err != nil {
		return info
	}
	rows, err := r.ix.q.Query(`SELECT DISTINCT d.facts, d.sl, d.sc, COALESCE(t.kind, ''), COALESCE(t.target, '')
		FROM php2_decls d
		JOIN php2_facts x ON x.id = d.facts JOIN php2_files f ON f.hash = x.hash
		LEFT JOIN php2_relations t ON t.facts = d.facts AND t.sl = d.sl AND t.sc = d.sc AND t.key = d.key
		WHERE d.key = ?1 AND x.salt = ?2 AND f.root IN (?3, ?4)`, key, r.ix.salt, r.ix.root, r.ix.stubs)
	type declID struct {
		facts  int64
		sl, sc int
	}
	var order []declID
	byDecl := map[declID][]facts.Relation{}
	r.fail(scanRows(rows, err, func() error {
		var id declID
		var kind, target string
		if err := rows.Scan(&id.facts, &id.sl, &id.sc, &kind, &target); err != nil {
			return err
		}
		if _, exists := byDecl[id]; !exists {
			order = append(order, id)
			byDecl[id] = nil
		}
		if kind != "" {
			byDecl[id] = append(byDecl[id], facts.Relation{Kind: kind, Target: target})
		}
		return nil
	}))
	var info keyInfo
	if len(order) > 0 {
		info.decls = make([][]facts.Relation, len(order))
		allAbstract := true
		var firstHier []string
		for i, id := range order {
			rels := byDecl[id]
			info.decls[i] = rels
			hasAbs := false
			for _, rel := range rels {
				if rel.Kind == facts.RelAbstract {
					hasAbs = true
				}
				if rel.Kind == facts.RelPrivate {
					info.private = true
				}
				if rel.Kind == facts.RelPromoted {
					info.promoted = true
				}
			}
			if !hasAbs {
				allAbstract = false
			}
			if len(order) > 1 {
				h := hierarchySig(rels)
				if i == 0 {
					firstHier = h
				} else if !slices.Equal(firstHier, h) {
					info.ambigHier = true
				}
			}
		}
		info.abstract = allAbstract
		if !info.ambigHier {
			info.rels = info.decls[0]
		}
	}
	r.declared[key] = len(order) > 0
	r.keys[key] = info
	return info
}

func hierarchySig(rels []facts.Relation) []string {
	var out []string
	for _, rel := range rels {
		switch rel.Kind {
		case facts.RelTrait, facts.RelExtends, facts.RelImplements, facts.RelTraitExclude, facts.RelTraitAlias:
			out = append(out, rel.Kind+":"+rel.Target)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// rels is the relations of key when its hierarchy is unambiguous; nil otherwise.
func (r *resolver) rels(key string) []facts.Relation {
	return r.loadKey(key).rels
}

func (r *resolver) isAbstract(key string) bool { return r.loadKey(key).abstract }
func (r *resolver) isPrivate(key string) bool  { return r.loadKey(key).private }
func (r *resolver) isPromoted(key string) bool { return r.loadKey(key).promoted }

// effectiveTypes is the resolved type targets (class keys, facts.Static or facts.Self) of the declaration(s) with key,
// checking PHPDoc compatibility against the native type for each declaration and verifying that multiple declarations
// agree. Returns ok=false when two declarations disagree on their effective type.
func (r *resolver) effectiveTypes(key, declClass, owner string) ([]string, bool) {
	info := r.loadKey(key)
	if len(info.decls) == 0 {
		return nil, true
	}
	var first []string
	for i, rels := range info.decls {
		var native, doc []string
		for _, rel := range rels {
			switch rel.Kind {
			case facts.RelType:
				native = append(native, rel.Target)
			case facts.RelDocType:
				doc = append(doc, rel.Target)
			}
		}
		chosen := native
		if len(doc) > 0 && r.docCompatible(doc, native, declClass, owner) {
			chosen = doc
		}
		eff := expandTypes(chosen)
		if i == 0 {
			first = eff
		} else if !slices.Equal(first, eff) {
			return nil, false
		}
	}
	return first, true
}

func expandTypes(in []string) []string {
	var out []string
	for _, branch := range in {
		for _, part := range strings.Split(branch, "&") {
			if part == "" || part == facts.Iterable || part == facts.Callable {
				continue
			}
			out = append(out, part)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// docCompatible reports whether every union branch in doc is compatible with at least one union branch in native
// under the current hierarchy; an intersection branch `A&B` in native requires compatibility with every member of it.
func (r *resolver) docCompatible(doc, native []string, declClass, owner string) bool {
	if len(doc) == 0 || len(native) == 0 {
		return false
	}
	for _, dBranch := range doc {
		ok := false
		for _, nBranch := range native {
			if r.docBranchCompatible(dBranch, nBranch, declClass, owner) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func (r *resolver) docBranchCompatible(dBranch, nBranch, declClass, owner string) bool {
	dParts := strings.Split(dBranch, "&")
	for _, n := range strings.Split(nBranch, "&") {
		matched := false
		for _, d := range dParts {
			if r.typeCompatible(d, n, declClass, owner) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (r *resolver) typeCompatible(d, n, declClass, owner string) bool {
	switch n {
	case facts.Iterable:
		return r.docClassMatches(d, declClass, owner, func(cls string) bool {
			return r.isSubtypeOf(cls, "c:traversable")
		})
	case facts.Callable:
		return r.docClassMatches(d, declClass, owner, r.isCallableClass)
	case facts.Static:
		return d == facts.Static
	case facts.Self:
		if d == facts.Static || d == facts.Self {
			return true
		}
		return owner != "" && r.isSubtypeOf(d, owner)
	default:
		return r.docClassMatches(d, declClass, owner, func(cls string) bool {
			return r.isSubtypeOf(cls, n)
		})
	}
}

func (r *resolver) docClassMatches(d, declClass, owner string, check func(string) bool) bool {
	switch d {
	case facts.Static:
		if declClass != "" && check(declClass) {
			return true
		}
		return owner != "" && owner != declClass && check(owner)
	case facts.Self:
		return owner != "" && check(owner)
	default:
		return check(d)
	}
}

func (r *resolver) isCallableClass(cls string) bool {
	if cls == "c:closure" {
		return true
	}
	return r.member(cls, facts.MemberMethod, "__invoke", "", false, false, false, map[string]bool{}) != ""
}

// isSubtypeOf reports whether class-like sub is sup or extends/implements sup (transitively).
func (r *resolver) isSubtypeOf(sub, sup string) bool {
	if sub == sup {
		return true
	}
	queue := []string{sub}
	seen := map[string]bool{sub: true}
	for len(queue) > 0 && r.err == nil {
		cur := queue[0]
		queue = queue[1:]
		info := r.loadKey(cur)
		if info.ambigHier {
			continue
		}
		for _, rel := range info.rels {
			if rel.Kind != facts.RelExtends && rel.Kind != facts.RelImplements {
				continue
			}
			if rel.Target == sup {
				return true
			}
			if !seen[rel.Target] {
				seen[rel.Target] = true
				queue = append(queue, rel.Target)
			}
		}
	}
	return false
}

// declParams is the flagged parameters (callable, by-ref or @param-closure-this) of the declarations with key in the
// root and the stubs.
func (r *resolver) declParams(key string) []facts.Param {
	if ps, seen := r.params[key]; seen || r.err != nil {
		return ps
	}
	rows, err := r.ix.q.Query(`SELECT DISTINCT t.pos, t.name, t.callable, t.byref, t.variadic, t.closure_this FROM php2_params t
		JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
		WHERE t.key = ?1 AND x.salt = ?2 AND f.root IN (?3, ?4)`, key, r.ix.salt, r.ix.root, r.ix.stubs)
	var ps []facts.Param
	r.fail(scanRows(rows, err, func() error {
		var p facts.Param
		if err := rows.Scan(&p.Pos, &p.Name, &p.Callable, &p.ByRef, &p.Variadic, &p.ClosureThis); err != nil {
			return err
		}
		ps = append(ps, p)
		return nil
	}))
	r.params[key] = ps
	return ps
}

func (r *resolver) fail(err error) {
	if err != nil && r.err == nil {
		r.err = r.ix.db.Err(err)
	}
}

// member is the key of the member of the kind with the name that the class-like class has.
func (r *resolver) member(class, kind, name, caller string, viaExtends, objAccess, anyScope bool, seen map[string]bool) string {
	key, _ := r.memberOwner(class, kind, name, caller, viaExtends, objAccess, anyScope, seen)
	return key
}

// memberOwner finds the member of kind with name that class has and the class-like that supplies it (class itself
// when declared directly or brought in by its traits, or the ancestor class that declared or used the trait).
// For object accesses (`->`/`?->`), when caller is an ancestor class of class and declares a private method or
// property with that name, PHP binds directly to caller's private member; static accesses (`::`) look up on class
// first. A private member is visible only when caller is its declaring class-like or the class using its trait;
// with anyScope (method_exists/property_exists and internal lookups), own and trait private members match while
// inherited private members never do.
func (r *resolver) memberOwner(class, kind, name, caller string, viaExtends, objAccess, anyScope bool, seen map[string]bool) (key, owner string) {
	visit := class + "\x00" + facts.Fold(name)
	if seen[visit] {
		return "", ""
	}
	seen[visit] = true
	info := r.loadKey(class)
	if info.ambigHier {
		return "", ""
	}
	if objAccess && !viaExtends && caller != "" && caller != class && kind != facts.MemberConst && r.isSubtypeOf(class, caller) {
		if k := r.ownOrTraitPrivate(caller, kind, name); k != "" {
			return k, caller
		}
	}
	fallback, fallbackOwner := "", ""
	take := func(k, o string, inherited bool) bool {
		if k == "" {
			return false
		}
		if r.isPrivate(k) {
			_, declClass, _ := facts.SplitMemberKey(k)
			switch {
			case anyScope: // method_exists/property_exists and trait/internal lookups: own and trait members, never an inherited private
				if inherited {
					return false
				}
			case caller == "" || (caller != o && caller != declClass):
				return false
			}
		}
		if kind == facts.MemberMethod && r.isAbstract(k) {
			if fallback == "" {
				fallback, fallbackOwner = k, o
			}
			return false
		}
		return true
	}
	if k := facts.MemberKey(kind, class, name); r.isDeclared(k) {
		if take(k, class, viaExtends) {
			return k, class
		}
	}
	if k := r.traitMember(class, kind, name, seen); take(k, class, viaExtends) {
		return k, class
	}
	rels := info.rels
	for _, via := range []string{facts.RelExtends, facts.RelImplements} {
		nextExt := viaExtends || via == facts.RelExtends
		for _, rel := range rels {
			if rel.Kind != via {
				continue
			}
			if k, o := r.memberOwner(rel.Target, kind, name, caller, nextExt, false, anyScope, seen); take(k, o, false) {
				return k, o
			}
		}
	}
	return fallback, fallbackOwner
}

func (r *resolver) ownOrTraitPrivate(class, kind, name string) string {
	if r.loadKey(class).ambigHier {
		return ""
	}
	if k := facts.MemberKey(kind, class, name); r.isDeclared(k) && r.isPrivate(k) {
		return k
	}
	if k := r.traitMember(class, kind, name, map[string]bool{}); k != "" && r.isPrivate(k) {
		return k
	}
	return ""
}

// traitMember finds a member of kind with name supplied to class by its traits (honoring insteadof and as).
// Concrete methods take precedence over abstract ones; returns "" when no trait supplies the member.
func (r *resolver) traitMember(class, kind, name string, seen map[string]bool) string {
	info := r.loadKey(class)
	if info.ambigHier {
		return ""
	}
	rels := info.rels
	lname := facts.Fold(name)
	fallback := ""
	take := func(key string) bool {
		if key == "" {
			return false
		}
		if kind == facts.MemberMethod && r.isAbstract(key) {
			if fallback == "" {
				fallback = key
			}
			return false
		}
		return true
	}
	if kind == facts.MemberMethod {
		for _, rel := range rels {
			if rel.Kind != facts.RelTraitAlias {
				continue
			}
			alias, trait, orig := facts.ParseTraitAlias(rel.Target)
			if alias != lname {
				continue
			}
			if trait != "" {
				if key := r.member(trait, kind, orig, "", false, false, true, seen); take(key) {
					return key
				}
			} else if orig != lname {
				if key := r.traitMember(class, kind, orig, seen); take(key) {
					return key
				}
			}
		}
	}
	var excluded map[string]bool
	if kind == facts.MemberMethod {
		for _, rel := range rels {
			if rel.Kind != facts.RelTraitExclude {
				continue
			}
			if _, tr, m := facts.SplitMemberKey(rel.Target); m == lname {
				if excluded == nil {
					excluded = map[string]bool{}
				}
				excluded[tr] = true
			}
		}
	}
	for _, rel := range rels {
		if rel.Kind != facts.RelTrait || excluded[rel.Target] {
			continue
		}
		if key := r.member(rel.Target, kind, name, "", false, false, true, seen); take(key) {
			return key
		}
	}
	return fallback
}

// classes is the keys of the class-likes an encoded facts.Receiver names: its base class-likes (with PHPDoc narrowing),
// function return type, or closure `$this` binding, followed through each step by the type of the member the step
// names. Every pass guard on the receiver must hold; re-entry on the same receiver breaks recursion as unknown.
func (r *resolver) classes(raw string) []string {
	if cs, seen := r.receivers[raw]; seen {
		return cs
	}
	if r.resolving[raw] {
		return nil
	}
	r.resolving[raw] = true
	defer delete(r.resolving, raw)
	rec := facts.ParseReceiver(raw)
	if rec.Empty() {
		r.receivers[raw] = nil
		return nil
	}
	for _, g := range rec.Guards {
		if !r.guardOK(g) {
			r.receivers[raw] = nil
			return nil
		}
	}
	var cs []string
	switch {
	case rec.Func != "":
		fn := rec.Func
		if !r.isDeclared(fn) && rec.Fallback != "" {
			fn = rec.Fallback
		}
		types, ok := r.effectiveTypes(fn, "", "")
		if !ok {
			r.receivers[raw] = nil
			return nil
		}
		for _, t := range types {
			if t != facts.Static && t != facts.Self {
				cs = append(cs, t)
			}
		}
	case len(rec.This) > 0:
		cs = r.closureThisAt(rec.This, 0, rec.Classes)
	default:
		chosen := rec.Classes
		if len(rec.DocClasses) > 0 && r.docCompatible(rec.DocClasses, rec.Classes, rec.Caller, rec.Caller) {
			chosen = rec.DocClasses
		}
		for _, t := range expandTypes(chosen) {
			if t == facts.Static || t == facts.Self {
				if rec.Caller != "" {
					cs = append(cs, rec.Caller)
				}
			} else {
				cs = append(cs, t)
			}
		}
	}
	slices.Sort(cs)
	cs = slices.Compact(cs)
	stepCaller := r.effectiveCaller(rec)
	for i, step := range rec.Steps {
		viaExtends := i == 0 && rec.Parent
		objAccess := !step.Static
		var next []string
		for _, c := range cs {
			m, owner := r.memberOwner(c, step.Kind, step.Name, stepCaller, viaExtends, objAccess, false, map[string]bool{})
			if m == "" {
				continue
			}
			_, declClass, _ := facts.SplitMemberKey(m)
			types, ok := r.effectiveTypes(m, declClass, owner)
			if !ok {
				continue
			}
			for _, t := range types {
				switch t {
				case facts.Static:
					if i == 0 && rec.Parent && rec.Caller != "" {
						next = append(next, rec.Caller)
					} else {
						next = append(next, c)
					}
				case facts.Self:
					next = append(next, owner)
				default:
					next = append(next, t)
				}
			}
		}
		slices.Sort(next)
		cs = slices.Compact(next)
	}
	r.receivers[raw] = cs
	return cs
}

// closureThisAt resolves `$this` inside a closure (or nested closures) by walking its call chain from innermost to
// outermost: a resolved callee parameter with `@param-closure-this` binds `$this` to its type; without the tag it
// falls back to the surrounding scope; an unresolved callee leaves `$this` unknown.
func (r *resolver) closureThisAt(guards []facts.Guard, idx int, fallback []string) []string {
	if idx >= len(guards) {
		return fallback
	}
	g := guards[idx]
	var bound []string
	hasUnbound := false
	if g.Callee.Method == "" {
		if g.Callee.Func == "" {
			return nil
		}
		fn := g.Callee.Func
		if !r.isDeclared(fn) {
			if g.Callee.Fallback == "" || !r.isDeclared(g.Callee.Fallback) {
				return nil
			}
			fn = g.Callee.Fallback
		}
		ct := r.paramClosureThis(fn, g.ArgPos, g.ArgName)
		if len(ct) == 0 {
			hasUnbound = true
		} else {
			for _, t := range ct {
				if t != facts.Static && t != facts.Self {
					bound = append(bound, t)
				}
			}
		}
	} else {
		rec := g.Callee.Receiver
		viaExtends := rec.Parent && len(rec.Steps) == 0
		cs := r.classes(rec.String())
		if len(cs) == 0 {
			return nil
		}
		caller := r.effectiveCaller(rec)
		for _, c := range cs {
			m, owner := r.memberOwner(c, facts.MemberMethod, g.Callee.Method, caller, viaExtends, !g.Callee.Static, false, map[string]bool{})
			if m == "" {
				if g.Callee.Method == "__construct" && r.isDeclared(c) && !r.loadKey(c).ambigHier {
					hasUnbound = true
					continue
				}
				return nil
			}
			if isClosureRebind(m) {
				return nil
			}
			ct := r.paramClosureThis(m, g.ArgPos, g.ArgName)
			if len(ct) == 0 {
				hasUnbound = true
				continue
			}
			for _, t := range ct {
				switch t {
				case facts.Static:
					if rec.Parent && len(rec.Steps) == 0 && rec.Caller != "" {
						bound = append(bound, rec.Caller)
					} else {
						bound = append(bound, c)
					}
				case facts.Self:
					bound = append(bound, owner)
				default:
					bound = append(bound, t)
				}
			}
		}
	}
	if hasUnbound {
		bound = append(bound, r.closureThisAt(guards, idx+1, fallback)...)
	}
	return bound
}

func isClosureRebind(methodKey string) bool {
	switch methodKey {
	case "m:closure::bind", "m:closure::bindto", "m:closure::call", "m:closure::fromcallable":
		return true
	}
	return false
}

func (r *resolver) paramClosureThis(key string, argPos int, argName string) []string {
	var out []string
	for _, p := range r.declParams(key) {
		if p.ClosureThis == "" {
			continue
		}
		if argName != "" {
			if p.Name != argName {
				continue
			}
		} else if p.Pos != argPos && (!p.Variadic || argPos < p.Pos) {
			continue
		}
		for _, branch := range strings.Split(p.ClosureThis, "|") {
			for _, t := range strings.Split(branch, "&") {
				if t != "" && !slices.Contains(out, t) {
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// guardOK reports whether g's callee resolves to declared target(s) and none of them takes argument (ArgPos/ArgName)
// by reference. A declared class with no __construct in its hierarchy has no constructor parameters.
func (r *resolver) guardOK(g facts.Guard) bool {
	if g.Callee.Method == "" {
		if g.Callee.Func == "" {
			return false
		}
		fn := g.Callee.Func
		if !r.isDeclared(fn) {
			if g.Callee.Fallback == "" || !r.isDeclared(g.Callee.Fallback) {
				return false
			}
			fn = g.Callee.Fallback
		}
		return !r.paramMatches(fn, g.ArgPos, g.ArgName, func(p facts.Param) bool { return p.ByRef })
	}
	rec := g.Callee.Receiver
	viaExtends := rec.Parent && len(rec.Steps) == 0
	cs := r.classes(rec.String())
	if len(cs) == 0 {
		return false
	}
	caller := r.effectiveCaller(rec)
	for _, c := range cs {
		key := r.member(c, facts.MemberMethod, g.Callee.Method, caller, viaExtends, !g.Callee.Static, false, map[string]bool{})
		if key == "" {
			if g.Callee.Method == "__construct" && r.isDeclared(c) && !r.loadKey(c).ambigHier {
				continue
			}
			return false
		}
		if r.paramMatches(key, g.ArgPos, g.ArgName, func(p facts.Param) bool { return p.ByRef }) {
			return false
		}
	}
	return true
}

// scopeUnknown reports whether any enclosing closure in scope is passed to a callee parameter declaring
// `@param-closure-this` or to `Closure::bind`/`bindTo`/`call`/`fromCallable`, leaving its class scope unknown.
func (r *resolver) scopeUnknown(scope []facts.Guard) bool {
	for _, g := range scope {
		if g.Callee.Method == "" {
			if g.Callee.Func == "" {
				continue
			}
			fn := g.Callee.Func
			if !r.isDeclared(fn) {
				if g.Callee.Fallback == "" || !r.isDeclared(g.Callee.Fallback) {
					continue
				}
				fn = g.Callee.Fallback
			}
			if len(r.paramClosureThis(fn, g.ArgPos, g.ArgName)) > 0 {
				return true
			}
			continue
		}
		rec := g.Callee.Receiver
		rec.StaticAccess = g.Callee.Static
		for _, m := range r.targets(facts.MemberMethod, g.Callee.Method, rec.String()) {
			if isClosureRebind(m) || len(r.paramClosureThis(m, g.ArgPos, g.ArgName)) > 0 {
				return true
			}
		}
	}
	return false
}

func (r *resolver) effectiveCaller(rec facts.Receiver) string {
	if r.scopeUnknown(rec.Scope) {
		return ""
	}
	return rec.Caller
}

// targets is the keys of the members an access of the kind with the name on the encoded receiver names; none when
// the receiver is not known or no class-like of it has the member.
func (r *resolver) targets(kind, name, receiver string) []string {
	if receiver == "" {
		return nil
	}
	rec := facts.ParseReceiver(receiver)
	if rec.Empty() {
		return nil
	}
	viaExtends := rec.Parent && len(rec.Steps) == 0
	objAccess := !rec.StaticAccess
	caller := r.effectiveCaller(rec)
	var keys []string
	for _, c := range r.classes(receiver) {
		if key := r.member(c, kind, name, caller, viaExtends, objAccess, rec.AnyScope, map[string]bool{}); key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// isCallableArg reports whether the encoded callee resolves to a declaration whose parameter at argPos (or named
// argName) accepts a callable of the given form (CallableString or CallableArray).
func (r *resolver) isCallableArg(rawCallee string, argPos int, argName string, form int) bool {
	callee := facts.ParseCallee(rawCallee)
	accepts := func(p facts.Param) bool { return p.Callable&form != 0 }
	if callee.Method == "" {
		if callee.Func == "" {
			return false
		}
		fn := callee.Func
		if !r.isDeclared(fn) && callee.Fallback != "" {
			fn = callee.Fallback
		}
		return r.paramMatches(fn, argPos, argName, accepts)
	}
	rec := callee.Receiver
	rec.StaticAccess = callee.Static
	for _, key := range r.targets(facts.MemberMethod, callee.Method, rec.String()) {
		if r.paramMatches(key, argPos, argName, accepts) {
			return true
		}
	}
	return false
}

func (r *resolver) paramMatches(key string, argPos int, argName string, flag func(facts.Param) bool) bool {
	for _, p := range r.declParams(key) {
		if !flag(p) {
			continue
		}
		if argName != "" {
			if p.Name == argName {
				return true
			}
		} else if p.Pos == argPos || p.Variadic && argPos >= p.Pos {
			return true
		}
	}
	return false
}

// subtypes is the keys of the class-likes that extend, implement or use the class-like class, also through others.
// When memberKey is non-empty, subtypes that exclude memberKey via `insteadof` stop the walk; when traitOnly is set,
// only `use` trait edges are followed (private class members cannot be overridden via `extends`).
func (r *resolver) subtypes(class, memberKey string, traitOnly bool) []string {
	var out []string
	queue := []string{class}
	seen := map[string]bool{class: true}
	for len(queue) > 0 && r.err == nil {
		var rows *sql.Rows
		var err error
		if traitOnly {
			rows, err = r.ix.q.Query(`SELECT DISTINCT t.key FROM php2_relations t
				JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
				WHERE t.target = ?1 AND t.kind = ?2 AND x.salt = ?3 AND f.root IN (?4, ?5)`,
				queue[0], facts.RelTrait, r.ix.salt, r.ix.root, r.ix.stubs)
		} else {
			rows, err = r.ix.q.Query(`SELECT DISTINCT t.key FROM php2_relations t
				JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
				WHERE t.target = ?1 AND t.kind IN (?2, ?3, ?4) AND x.salt = ?5 AND f.root IN (?6, ?7)`,
				queue[0], facts.RelTrait, facts.RelExtends, facts.RelImplements, r.ix.salt, r.ix.root, r.ix.stubs)
		}
		queue = queue[1:]
		r.fail(scanRows(rows, err, func() error {
			var key string
			if err := rows.Scan(&key); err != nil || seen[key] {
				return err
			}
			seen[key] = true
			if memberKey != "" && r.isTraitExcluded(key, memberKey) {
				return nil
			}
			out = append(out, key)
			queue = append(queue, key)
			return nil
		}))
	}
	return out
}

func (r *resolver) isTraitExcluded(class, memberKey string) bool {
	for _, rel := range r.rels(class) {
		if rel.Kind == facts.RelTraitExclude && rel.Target == memberKey {
			return true
		}
	}
	return false
}

// implementations is the declarations under the root that implement or override the symbol with the key: for a
// class-like, the class-likes that extend, implement or use it, also through others; for a member, the concrete
// members with its name that those class-likes declare, bring in from traits, or inherit from a parent class.
func (r *resolver) implementations(key string) []agentlsp.Location {
	kind, class, name := "", key, ""
	if facts.IsMemberKey(key) {
		kind, class, name = facts.SplitMemberKey(key)
	}
	subs := r.subtypes(class, key, kind != "" && r.isPrivate(key))
	var implKeys []string
	for _, sub := range subs {
		implKey := sub
		if kind != "" {
			implKey = r.member(sub, kind, name, "", false, false, true, map[string]bool{})
			if implKey == "" || implKey == key || kind == facts.MemberMethod && r.isAbstract(implKey) {
				continue
			}
		}
		if implKey != key && !facts.IsAnonKey(implKey) && !slices.Contains(implKeys, implKey) {
			implKeys = append(implKeys, implKey)
		}
	}
	var out []agentlsp.Location
	for _, implKey := range implKeys {
		syms, err := r.ix.symbols(`d.key = ?`, implKey)
		r.fail(err)
		for _, s := range syms {
			if s.Origin != agentlsp.OriginStd {
				out = append(out, s.Location)
			}
		}
	}
	return out
}

// methodNames is the lower-case names under which the method key may be called: its own name and any trait aliases
// in subtypes of its class-like.
func (r *resolver) methodNames(key string) []string {
	_, class, name := facts.SplitMemberKey(key)
	lname := facts.Fold(name)
	names := []string{lname}
	for _, sub := range r.subtypes(class, "", false) {
		for _, rel := range r.rels(sub) {
			if rel.Kind != facts.RelTraitAlias {
				continue
			}
			alias, _, orig := facts.ParseTraitAlias(rel.Target)
			if orig == lname && alias != "" && !slices.Contains(names, alias) {
				names = append(names, alias)
			}
		}
	}
	return names
}

// useSite is one resolved place under the root that names a symbol: loc is the full range for References, edit is
// the narrowed range for Rename (zero when through an explicit `use ... as` alias and not edited).
type useSite struct {
	loc  agentlsp.Location
	edit agentlsp.Location
}

// uses returns every resolved link, member access, and callback argument under the root that names key. When
// includeAliases is true (References), method uses include calls through trait aliases; when false (Rename), only
// sites spelling the method's own name are returned.
func (r *resolver) uses(key string, includeAliases bool) []useSite {
	var out []useSite
	if !facts.IsMemberKey(key) {
		out = append(out, r.linkUses(key)...)
	} else {
		out = append(out, r.memberUses(key, includeAliases)...)
	}
	out = append(out, r.candidateUses(key, includeAliases)...)
	return out
}

func (r *resolver) linkUses(key string) []useSite {
	rows, err := r.ix.q.Query(`SELECT f.path, r.sl, r.sc, r.el, r.ec, r.esl, r.esc, r.eel, r.eec FROM php2_links r
		JOIN php2_facts x ON x.id = r.facts JOIN php2_files f ON f.hash = x.hash
		WHERE x.salt = ?1 AND f.root = ?2 AND (r.key = ?3 OR r.fallback = ?3 AND NOT `+declared(`r.key`)+`)`,
		r.ix.salt, r.ix.root, key, r.ix.stubs)
	var out []useSite
	r.fail(scanRows(rows, err, func() error {
		var p string
		var u useSite
		l, e := &u.loc, &u.edit
		if err := rows.Scan(&p, &l.Line, &l.Column, &l.EndLine, &l.EndColumn,
			&e.Line, &e.Column, &e.EndLine, &e.EndColumn); err != nil {
			return err
		}
		l.File = r.ix.path(p)
		if e.Line > 0 {
			e.File = l.File
		}
		out = append(out, u)
		return nil
	}))
	return out
}

type memberRow struct {
	kind, name, receiver string
	at                   agentlsp.Location
}

// memberRows reads every member access under the root matching kind, name (folded for methods, exact otherwise) and
// any folded name in lnames.
func (r *resolver) memberRows(kind, name string, lnames []string) []memberRow {
	var found []memberRow
	for _, lname := range lnames {
		rows, err := r.ix.q.Query(`SELECT f.path, m.kind, m.name, m.receiver, m.sl, m.sc, m.el, m.ec FROM php2_members m
			JOIN php2_facts x ON x.id = m.facts JOIN php2_files f ON f.hash = x.hash
			WHERE m.lname = ?1 AND x.salt = ?2 AND f.root = ?3`, lname, r.ix.salt, r.ix.root)
		r.fail(scanRows(rows, err, func() error {
			var a memberRow
			var p string
			l := &a.at
			if err := rows.Scan(&p, &a.kind, &a.name, &a.receiver, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			if a.kind != kind || kind != facts.MemberMethod && a.name != name {
				return nil
			}
			l.File = r.ix.path(p)
			found = append(found, a)
			return nil
		}))
	}
	return found
}

// memberUses returns the member accesses under the root that resolve to the member with key.
func (r *resolver) memberUses(key string, includeAliases bool) []useSite {
	kind, _, name := facts.SplitMemberKey(key)
	lnames := []string{facts.Fold(name)}
	if includeAliases && kind == facts.MemberMethod {
		lnames = r.methodNames(key)
	}
	var out []useSite
	for _, a := range r.memberRows(kind, name, lnames) {
		if slices.Contains(r.targets(a.kind, a.name, a.receiver), key) {
			out = append(out, useSite{loc: a.at, edit: a.at})
		}
	}
	return out
}

// unresolvedUses returns direct member accesses in root code with kind and name that resolve to no symbol. When
// privateCallers is non-nil, only accesses whose enclosing class-like is in privateCallers match.
func (r *resolver) unresolvedUses(kind, name string, privateCallers []string) []agentlsp.Location {
	var out []agentlsp.Location
	for _, a := range r.memberRows(kind, name, []string{facts.Fold(name)}) {
		if r.ix.Origin(a.at.File) != agentlsp.OriginRoot {
			continue
		}
		rec := facts.ParseReceiver(a.receiver)
		if rec.Indirect {
			continue
		}
		if privateCallers != nil && !slices.Contains(privateCallers, rec.Caller) && !r.scopeUnknown(rec.Scope) {
			continue
		}
		if len(r.targets(a.kind, a.name, a.receiver)) == 0 {
			out = append(out, a.at)
		}
	}
	return out
}

// candidateAt resolves a callback candidate at pos in the root file rel to the declaration key(s) it names.
func (r *resolver) candidateAt(rel string, pos agentlsp.Position) ([]string, error) {
	rows, err := r.ix.q.Query(`SELECT t.callee, t.arg_pos, t.arg_name, t.form, t.kind, t.target, t.name, t.receiver,
		t.sl, t.sc, t.el, t.ec, t.csl, t.csc, t.cel, t.cec
		FROM php2_files f JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_candidates t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3
		AND (((t.sl, t.sc) <= (?4, ?5) AND (?4, ?5) <= (t.el, t.ec))
			OR (t.csl > 0 AND (t.csl, t.csc) <= (?4, ?5) AND (?4, ?5) <= (t.cel, t.cec)))`,
		r.ix.salt, r.ix.root, rel, pos.Line, pos.Column)
	type candRow struct {
		callee, argName, kind, target, name, receiver string
		argPos, form                                  int
		sl, sc, el, ec, csl, csc, cel, cec            int
	}
	var found []candRow
	if err := scanRows(rows, err, func() error {
		var c candRow
		if err := rows.Scan(&c.callee, &c.argPos, &c.argName, &c.form, &c.kind, &c.target, &c.name, &c.receiver,
			&c.sl, &c.sc, &c.el, &c.ec, &c.csl, &c.csc, &c.cel, &c.cec); err != nil {
			return err
		}
		found = append(found, c)
		return nil
	}); err != nil {
		return nil, r.ix.db.Err(err)
	}
	var keys []string
	for _, c := range found {
		if !r.isCallableArg(c.callee, c.argPos, c.argName, c.form) {
			continue
		}
		if c.csl > 0 && inRange(pos.Line, pos.Column, c.csl, c.csc, c.cel, c.cec) {
			if c.target != "" && r.isDeclared(c.target) && !slices.Contains(keys, c.target) {
				keys = append(keys, c.target)
			}
			continue
		}
		if c.kind == facts.CandFunc {
			if c.target != "" && r.isDeclared(c.target) && !slices.Contains(keys, c.target) {
				keys = append(keys, c.target)
			}
			continue
		}
		for _, k := range r.targets(facts.MemberMethod, c.name, c.receiver) {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	return keys, r.err
}

// candidateUses returns the callback arguments under the root that resolve to key.
func (r *resolver) candidateUses(key string, includeAliases bool) []useSite {
	var where, cols, kindArg string
	var filters []string
	checkTargets := false
	switch {
	case facts.IsFunctionKey(key):
		where, cols, kindArg = `t.target = ?1 AND t.kind = ?2`, `t.sl, t.sc, t.el, t.ec, t.esl, t.esc, t.eel, t.eec`, facts.CandFunc
		filters = []string{key}
	case facts.IsClassKey(key):
		where, cols, kindArg = `t.target = ?1 AND t.kind = ?2`, `t.csl, t.csc, t.cel, t.cec, t.cesl, t.cesc, t.ceel, t.ceec`, facts.CandClassMethod
		filters = []string{key}
	case facts.IsMemberKey(key):
		kind, _, name := facts.SplitMemberKey(key)
		if kind != facts.MemberMethod {
			return nil
		}
		where, cols, kindArg = `t.lname = ?1 AND t.kind != ?2`, `t.sl, t.sc, t.el, t.ec, t.esl, t.esc, t.eel, t.eec`, facts.CandFunc
		if includeAliases {
			filters = r.methodNames(key)
		} else {
			filters = []string{facts.Fold(name)}
		}
		checkTargets = true
	default:
		return nil
	}
	type candUse struct {
		callee, argName, name, receiver string
		argPos, form                    int
		site                            useSite
	}
	var found []candUse
	for _, filter := range filters {
		rows, err := r.ix.q.Query(`SELECT f.path, t.callee, t.arg_pos, t.arg_name, t.form, t.name, t.receiver, `+cols+`
			FROM php2_candidates t JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
			WHERE `+where+` AND x.salt = ?3 AND f.root = ?4`, filter, kindArg, r.ix.salt, r.ix.root)
		r.fail(scanRows(rows, err, func() error {
			var c candUse
			var p string
			l, e := &c.site.loc, &c.site.edit
			if err := rows.Scan(&p, &c.callee, &c.argPos, &c.argName, &c.form, &c.name, &c.receiver,
				&l.Line, &l.Column, &l.EndLine, &l.EndColumn,
				&e.Line, &e.Column, &e.EndLine, &e.EndColumn); err != nil {
				return err
			}
			l.File = r.ix.path(p)
			if e.Line > 0 {
				e.File = l.File
			}
			found = append(found, c)
			return nil
		}))
	}
	var out []useSite
	for _, c := range found {
		if !r.isCallableArg(c.callee, c.argPos, c.argName, c.form) {
			continue
		}
		if !checkTargets || slices.Contains(r.targets(facts.MemberMethod, c.name, c.receiver), key) {
			out = append(out, c.site)
		}
	}
	return out
}

func inRange(line, col, sl, sc, el, ec int) bool {
	return (sl < line || sl == line && sc <= col) && (line < el || line == el && col <= ec)
}

// scanRows calls scan for each row of rows, the result of a query that failed with err if not nil, and closes them.
func scanRows(rows *sql.Rows, err error, scan func() error) error {
	if err != nil {
		return err
	}
	for rows.Next() {
		if err := scan(); err != nil {
			rows.Close()
			return err
		}
	}
	return errors.Join(rows.Err(), rows.Close())
}
