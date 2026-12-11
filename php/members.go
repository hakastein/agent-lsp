package php

import (
	"database/sql"
	"errors"
	"slices"
	"strings"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/php/internal/facts"
)

// place is the facts of the file where an access stands; the declaration of the access's class scope is read from it.
type place struct{ facts int64 }

type declRef struct {
	facts int64
	key   string
}

type recvKey struct {
	facts int64
	raw   string
}

type ctxKey struct {
	facts   int64
	lexical string
	levels  string
}

type closureCtx struct {
	this     []string
	thisOK   bool
	scopes   []string
	scopeOK  bool
	static   []string
	staticOK bool
}

type keyDecl struct {
	facts int64
	rels  []facts.Relation
}

// keyInfo is what the declarations of one key in the root and the stubs say about its hierarchy, modifiers and types.
type keyInfo struct {
	entries   []keyDecl          // each declaration of the key with its file facts id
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
	ix           *Index
	err          error
	declared     map[string]bool
	keys         map[string]keyInfo
	decls        map[declRef]keyInfo
	params       map[string][]facts.Param
	receivers    map[recvKey][]string
	resolving    map[recvKey]bool
	contexts     map[ctxKey]closureCtx
	resolvingCtx map[ctxKey]bool
}

func (ix *Index) resolver() *resolver {
	return &resolver{
		ix:           ix,
		declared:     map[string]bool{},
		keys:         map[string]keyInfo{},
		decls:        map[declRef]keyInfo{},
		params:       map[string][]facts.Param{},
		receivers:    map[recvKey][]string{},
		resolving:    map[recvKey]bool{},
		contexts:     map[ctxKey]closureCtx{},
		resolvingCtx: map[ctxKey]bool{},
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
	var entries []keyDecl
	if len(order) > 0 {
		entries = make([]keyDecl, len(order))
		for i, id := range order {
			entries[i] = keyDecl{facts: id.facts, rels: byDecl[id]}
		}
	}
	info := buildKeyInfo(entries)
	r.declared[key] = len(order) > 0
	r.keys[key] = info
	return info
}

func buildKeyInfo(entries []keyDecl) keyInfo {
	var info keyInfo
	if len(entries) == 0 {
		return info
	}
	info.entries = entries
	info.decls = make([][]facts.Relation, len(entries))
	allAbstract := true
	var firstHier []string
	for i, e := range entries {
		rels := e.rels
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
		if len(entries) > 1 {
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
	return info
}

// declInfo is what the declarations of key say, for an access at a place: when key is the class scope of the place
// (caller) and the file of the place declares it, only that declaration; otherwise every declaration of key.
func (r *resolver) declInfo(at place, key, caller string) keyInfo {
	if at.facts == 0 || caller == "" || key != caller {
		return r.loadKey(key)
	}
	ref := declRef{facts: at.facts, key: key}
	if info, seen := r.decls[ref]; seen || r.err != nil {
		return info
	}
	all := r.loadKey(key)
	var local []keyDecl
	for _, e := range all.entries {
		if e.facts == at.facts {
			local = append(local, e)
		}
	}
	if len(local) == 0 {
		r.decls[ref] = all
		return all
	}
	info := buildKeyInfo(local)
	r.decls[ref] = info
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
		chosen := r.resolveDocBranches(native)
		if resolvedDoc := r.resolveDocBranches(doc); len(resolvedDoc) > 0 && r.docCompatible(resolvedDoc, chosen, declClass, owner) {
			chosen = resolvedDoc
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

// resolveDocBranches resolves conditional pseudo-type keys in PHPDoc union/intersection branches: a conditional key
// is kept (unmarked) only when that class-like is declared, and omitted otherwise, dropping any branch left empty.
func (r *resolver) resolveDocBranches(branches []string) []string {
	hasCond := false
	for _, b := range branches {
		if facts.HasConditionalKey(b) {
			hasCond = true
			break
		}
	}
	if !hasCond {
		return branches
	}
	var out []string
	for _, branch := range branches {
		var parts []string
		for _, part := range strings.Split(branch, "&") {
			if part == "" {
				continue
			}
			if raw, cond := facts.ParseConditionalKey(part); cond {
				if !r.isDeclared(raw) {
					continue
				}
				part = raw
			}
			parts = append(parts, part)
		}
		if len(parts) == 0 {
			continue
		}
		if len(parts) > 1 {
			slices.Sort(parts)
			parts = slices.Compact(parts)
		}
		out = append(out, strings.Join(parts, "&"))
	}
	return out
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
	return r.member(place{}, cls, facts.MemberMethod, "__invoke", "", false, false, facts.ScopeCaller, map[string]bool{}) != ""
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
	rows, err := r.ix.q.Query(`SELECT DISTINCT t.pos, t.name, t.callable, COALESCE(c.class_key, ''), t.byref, t.variadic, t.closure_this
		FROM php2_params t
		JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
		LEFT JOIN php2_param_conds c ON c.facts = t.facts AND c.key = t.key AND c.pos = t.pos
		WHERE t.key = ?1 AND x.salt = ?2 AND f.root IN (?3, ?4)`, key, r.ix.salt, r.ix.root, r.ix.stubs)
	var ps []facts.Param
	r.fail(scanRows(rows, err, func() error {
		var p facts.Param
		if err := rows.Scan(&p.Pos, &p.Name, &p.Callable, &p.CallableIfDecl, &p.ByRef, &p.Variadic, &p.ClosureThis); err != nil {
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
func (r *resolver) member(at place, class, kind, name, caller string, viaExtends, objAccess bool, scope facts.MemberScope, seen map[string]bool) string {
	key, _ := r.memberOwner(at, class, kind, name, caller, viaExtends, objAccess, scope, seen)
	return key
}

// memberOwner finds the member of kind with name that class has and the class-like that supplies it (class itself
// when declared directly or brought in by its traits, or the ancestor class that declared or used the trait).
// For object accesses (`->`/`?->`), when caller is an ancestor class of class and declares a private method or
// property with that name, PHP binds directly to caller's private member; static accesses (`::`) look up on class
// first. Private visibility follows scope: ScopeCaller requires caller to be the declaring class-like or the class
// using its trait; ScopeClass (class-name method_exists, property_exists, trait adaptations and internal checks)
// allows own and trait private members but never inherited privates; ScopeAny (object method_exists) allows any
// private member.
func (r *resolver) memberOwner(at place, class, kind, name, caller string, viaExtends, objAccess bool, scope facts.MemberScope, seen map[string]bool) (key, owner string) {
	visit := class + "\x00" + facts.Fold(name)
	if seen[visit] {
		return "", ""
	}
	seen[visit] = true
	info := r.declInfo(at, class, caller)
	if info.ambigHier {
		return "", ""
	}
	if objAccess && !viaExtends && caller != "" && caller != class && kind != facts.MemberConst && r.isSubtypeOf(class, caller) {
		if k := r.ownOrTraitPrivate(at, caller, kind, name); k != "" {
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
			switch scope {
			case facts.ScopeAny:
			case facts.ScopeClass:
				if inherited {
					return false
				}
			default:
				if caller == "" || (caller != o && caller != declClass) {
					return false
				}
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
	if k := r.traitMember(at, class, kind, name, caller, seen); take(k, class, viaExtends) {
		return k, class
	}
	rels := info.rels
	for _, via := range []string{facts.RelExtends, facts.RelImplements} {
		nextExt := viaExtends || via == facts.RelExtends
		for _, rel := range rels {
			if rel.Kind != via {
				continue
			}
			if k, o := r.memberOwner(place{}, rel.Target, kind, name, caller, nextExt, false, scope, seen); take(k, o, false) {
				return k, o
			}
		}
	}
	return fallback, fallbackOwner
}

func (r *resolver) ownOrTraitPrivate(at place, class, kind, name string) string {
	if r.declInfo(at, class, class).ambigHier {
		return ""
	}
	if k := facts.MemberKey(kind, class, name); r.isDeclared(k) && r.isPrivate(k) {
		return k
	}
	if k := r.traitMember(at, class, kind, name, class, map[string]bool{}); k != "" && r.isPrivate(k) {
		return k
	}
	return ""
}

// traitMember finds a member of kind with name supplied to class by its traits (honoring insteadof and as).
// Concrete methods take precedence over abstract ones; returns "" when no trait supplies the member.
func (r *resolver) traitMember(at place, class, kind, name, caller string, seen map[string]bool) string {
	info := r.declInfo(at, class, caller)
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
				if key := r.member(place{}, trait, kind, orig, "", false, false, facts.ScopeClass, seen); take(key) {
					return key
				}
			} else if orig != lname {
				if key := r.traitMember(at, class, kind, orig, caller, seen); take(key) {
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
		if key := r.member(place{}, rel.Target, kind, name, "", false, false, facts.ScopeClass, seen); take(key) {
			return key
		}
	}
	return fallback
}

// classes is the keys of the class-likes an encoded facts.Receiver names: its base class-likes (with PHPDoc narrowing),
// function return type, or closure `$this` binding, followed through each step by the type of the member the step
// names. Every pass guard on the receiver must hold; re-entry on the same receiver breaks recursion as unknown.
func (r *resolver) classes(at place, raw string) []string {
	rk := recvKey{facts: at.facts, raw: raw}
	if cs, seen := r.receivers[rk]; seen {
		return cs
	}
	if r.resolving[rk] {
		return nil
	}
	r.resolving[rk] = true
	defer delete(r.resolving, rk)
	rec := facts.ParseReceiver(raw)
	if rec.Empty() {
		r.receivers[rk] = nil
		return nil
	}
	for _, g := range rec.Guards {
		if !r.guardOK(at, g) {
			r.receivers[rk] = nil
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
			r.receivers[rk] = nil
			return nil
		}
		for _, t := range types {
			if t != facts.Static && t != facts.Self {
				cs = append(cs, t)
			}
		}
	case rec.Base != facts.BaseClasses:
		ctx := r.closureContext(at, rec.Levels, rec.Caller)
		switch rec.Base {
		case facts.BaseThis:
			if ctx.thisOK {
				cs = append(cs, ctx.this...)
			}
		case facts.BaseSelf:
			if ctx.scopeOK {
				cs = append(cs, ctx.scopes...)
			}
		case facts.BaseStatic:
			if ctx.staticOK {
				cs = append(cs, ctx.static...)
			}
		case facts.BaseParent:
			if ctx.scopeOK {
				for _, sc := range ctx.scopes {
					for _, rel := range r.declInfo(at, sc, sc).rels {
						if rel.Kind == facts.RelExtends {
							cs = append(cs, rel.Target)
						}
					}
				}
			}
		}
	default:
		chosen := r.resolveDocBranches(rec.Classes)
		if resolvedDoc := r.resolveDocBranches(rec.DocClasses); len(resolvedDoc) > 0 && r.docCompatible(resolvedDoc, chosen, rec.Caller, rec.Caller) {
			chosen = resolvedDoc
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
	stepCaller := r.effectiveCaller(at, rec)
	for i, step := range rec.Steps {
		viaExtends := i == 0 && rec.Parent
		objAccess := !step.Static
		var next []string
		for _, c := range cs {
			m, owner := r.memberOwner(at, c, step.Kind, step.Name, stepCaller, viaExtends, objAccess, facts.ScopeCaller, map[string]bool{})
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
					if i == 0 && rec.Parent {
						if len(rec.Levels) > 0 {
							ctx := r.closureContext(at, rec.Levels, rec.Caller)
							if ctx.staticOK {
								next = append(next, ctx.static...)
							}
						} else if rec.Caller != "" {
							next = append(next, rec.Caller)
						}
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
	r.receivers[rk] = cs
	return cs
}

func appendUnique(dst []string, items ...string) []string {
	for _, s := range items {
		if s != "" && !slices.Contains(dst, s) {
			dst = append(dst, s)
		}
	}
	return dst
}

func branchStatic(this []string, thisOK bool, scopes []string, scopeOK bool) ([]string, bool) {
	if !thisOK {
		return nil, false
	}
	if len(this) > 0 {
		return this, true
	}
	if !scopeOK {
		return nil, false
	}
	return scopes, true
}

// closureContext is what the enclosing closures of a place make of `$this`, the class scope, and `static`, applied
// from the outermost level inward over the lexical class: each has ok false when unknown, and no class scope is ok
// with no classes.
func (r *resolver) closureContext(at place, levels []facts.Level, lexical string) closureCtx {
	ck := ctxKey{facts: at.facts, lexical: lexical, levels: facts.EncodeLevels(levels)}
	if ctx, seen := r.contexts[ck]; seen {
		return ctx
	}
	if r.resolvingCtx[ck] {
		return closureCtx{}
	}
	r.resolvingCtx[ck] = true
	defer delete(r.resolvingCtx, ck)

	ctx := closureCtx{thisOK: true, scopeOK: true, staticOK: true}
	if lexical != "" {
		ctx.this = []string{lexical}
		ctx.scopes = []string{lexical}
		ctx.static = []string{lexical}
	}
	for i := len(levels) - 1; i >= 0; i-- {
		lv := levels[i]
		switch {
		case lv.Unknown:
			if lv.Static {
				ctx = closureCtx{thisOK: true}
			} else {
				ctx = closureCtx{}
			}
		case len(lv.Binds) > 0:
			guardsOK := true
			for _, g := range lv.Guards {
				if !r.guardOK(at, g) {
					guardsOK = false
					break
				}
			}
			if !guardsOK {
				if lv.Static {
					ctx = closureCtx{thisOK: true}
				} else {
					ctx = closureCtx{}
				}
				continue
			}
			var nextThis, nextScopes, nextStatic []string
			nextThisOK, nextScopeOK, nextStaticOK := true, true, true
			if lv.Lexical {
				if !lv.Static {
					if !ctx.thisOK {
						nextThisOK = false
					} else {
						nextThis = appendUnique(nextThis, ctx.this...)
					}
				}
				if !ctx.scopeOK {
					nextScopeOK = false
				} else {
					nextScopes = appendUnique(nextScopes, ctx.scopes...)
				}
				if !ctx.staticOK {
					nextStaticOK = false
				} else {
					nextStatic = appendUnique(nextStatic, ctx.static...)
				}
			}
			for _, b := range lv.Binds {
				var bThis []string
				var bThisOK bool
				if lv.Static || b.NoThis {
					bThisOK = true
				} else {
					cs := r.classes(at, b.This.String())
					if len(cs) > 0 {
						bThis, bThisOK = cs, true
					}
				}
				if !bThisOK {
					nextThisOK = false
				} else {
					nextThis = appendUnique(nextThis, bThis...)
				}
				var bScopes []string
				var bScopeOK bool
				switch {
				case b.Keep:
					bScopes, bScopeOK = ctx.scopes, ctx.scopeOK
				case b.NoScope:
					bScopeOK = true
				case b.FromThis:
					bScopes, bScopeOK = bThis, bThisOK
				default:
					cs := r.classes(at, b.Scope.String())
					if len(cs) > 0 {
						bScopes, bScopeOK = cs, true
					}
				}
				if !bScopeOK {
					nextScopeOK = false
				} else {
					nextScopes = appendUnique(nextScopes, bScopes...)
				}
				bStatic, bStaticOK := branchStatic(bThis, bThisOK, bScopes, bScopeOK)
				if !bStaticOK {
					nextStaticOK = false
				} else {
					nextStatic = appendUnique(nextStatic, bStatic...)
				}
			}
			if !nextThisOK {
				nextThis = nil
			}
			if !nextScopeOK {
				nextScopes = nil
			}
			if !nextStaticOK {
				nextStatic = nil
			}
			ctx = closureCtx{
				this: nextThis, thisOK: nextThisOK,
				scopes: nextScopes, scopeOK: nextScopeOK,
				static: nextStatic, staticOK: nextStaticOK,
			}
		case lv.Arg != nil:
			bound, hasTag, hasUnbound := r.argClosureThis(at, *lv.Arg)
			if !hasTag {
				if lv.Static {
					ctx.this, ctx.thisOK = nil, true
				}
				continue
			}
			ctx.scopes, ctx.scopeOK = nil, false
			if lv.Static {
				ctx.this, ctx.thisOK = nil, true
				ctx.static, ctx.staticOK = nil, false
				continue
			}
			nextThis, nextThisOK := bound, true
			if hasUnbound {
				if !ctx.thisOK {
					nextThis, nextThisOK = nil, false
				} else {
					nextThis = appendUnique(nextThis, ctx.this...)
				}
			}
			if nextThisOK && len(nextThis) == 0 {
				nextThisOK = false
			}
			ctx.this, ctx.thisOK = nextThis, nextThisOK
			ctx.static, ctx.staticOK = nextThis, nextThisOK
		case lv.Static:
			ctx.this, ctx.thisOK = nil, true
		}
	}
	r.contexts[ck] = ctx
	return ctx
}

// argClosureThis resolves `@param-closure-this` for a closure argument guard g: bound classes from tagged targets,
// whether any resolved target had the tag, and whether any resolved target lacked it.
func (r *resolver) argClosureThis(at place, g facts.Guard) (bound []string, hasTag, hasUnbound bool) {
	if g.Callee.Method == "" {
		if g.Callee.Func == "" {
			return nil, false, false
		}
		fn := g.Callee.Func
		if !r.isDeclared(fn) {
			if g.Callee.Fallback == "" || !r.isDeclared(g.Callee.Fallback) {
				return nil, false, false
			}
			fn = g.Callee.Fallback
		}
		ct := r.paramClosureThis(fn, g.ArgPos, g.ArgName)
		if len(ct) == 0 {
			return nil, false, true
		}
		for _, t := range ct {
			if t != facts.Static && t != facts.Self {
				bound = appendUnique(bound, t)
			}
		}
		return bound, true, false
	}
	rec := g.Callee.Receiver
	viaExtends := rec.Parent && len(rec.Steps) == 0
	cs := r.classes(at, rec.String())
	if len(cs) == 0 {
		return nil, false, false
	}
	caller := r.effectiveCaller(at, rec)
	for _, c := range cs {
		m, owner := r.memberOwner(at, c, facts.MemberMethod, g.Callee.Method, caller, viaExtends, !g.Callee.Static, facts.ScopeCaller, map[string]bool{})
		if m == "" {
			hasUnbound = true
			continue
		}
		ct := r.paramClosureThis(m, g.ArgPos, g.ArgName)
		if len(ct) == 0 {
			hasUnbound = true
			continue
		}
		hasTag = true
		for _, t := range ct {
			switch t {
			case facts.Static:
				if rec.Parent && len(rec.Steps) == 0 {
					if len(rec.Levels) > 0 {
						ctx := r.closureContext(at, rec.Levels, rec.Caller)
						if ctx.staticOK {
							bound = appendUnique(bound, ctx.static...)
						}
					} else if rec.Caller != "" {
						bound = appendUnique(bound, rec.Caller)
					}
				} else {
					bound = appendUnique(bound, c)
				}
			case facts.Self:
				bound = appendUnique(bound, owner)
			default:
				bound = appendUnique(bound, t)
			}
		}
	}
	return bound, hasTag, hasUnbound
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
		for _, branch := range r.resolveDocBranches(strings.Split(p.ClosureThis, "|")) {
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
func (r *resolver) guardOK(at place, g facts.Guard) bool {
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
	cs := r.classes(at, rec.String())
	if len(cs) == 0 {
		return false
	}
	caller := r.effectiveCaller(at, rec)
	for _, c := range cs {
		key := r.member(at, c, facts.MemberMethod, g.Callee.Method, caller, viaExtends, !g.Callee.Static, facts.ScopeCaller, map[string]bool{})
		if key == "" {
			if g.Callee.Method == "__construct" && r.isDeclared(c) && !r.declInfo(at, c, caller).ambigHier {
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

func (r *resolver) effectiveCaller(at place, rec facts.Receiver) string {
	if len(rec.Levels) == 0 {
		return rec.Caller
	}
	ctx := r.closureContext(at, rec.Levels, rec.Caller)
	if !ctx.scopeOK || len(ctx.scopes) != 1 {
		return ""
	}
	return ctx.scopes[0]
}

// targets is the keys of the members an access of the kind with the name on the encoded receiver names; none when
// the receiver is not known or no class-like of it has the member.
func (r *resolver) targets(at place, kind, name, receiver string) []string {
	if receiver == "" {
		return nil
	}
	rec := facts.ParseReceiver(receiver)
	if rec.Empty() {
		return nil
	}
	viaExtends := rec.Parent && len(rec.Steps) == 0
	objAccess := !rec.StaticAccess
	caller := r.effectiveCaller(at, rec)
	var keys []string
	for _, c := range r.classes(at, receiver) {
		if key := r.member(at, c, kind, name, caller, viaExtends, objAccess, rec.MemberScope, map[string]bool{}); key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// isCallableArg reports whether the encoded callee resolves to a declaration whose parameter at argPos (or named
// argName) accepts a callable of the given form (CallableString or CallableArray).
func (r *resolver) isCallableArg(at place, rawCallee string, argPos int, argName string, form int) bool {
	callee := facts.ParseCallee(rawCallee)
	accepts := func(p facts.Param) bool {
		if p.Callable&form != 0 {
			return true
		}
		return form == facts.CallableString && p.CallableIfDecl != "" && r.isDeclared(p.CallableIfDecl)
	}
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
	for _, key := range r.targets(at, facts.MemberMethod, callee.Method, rec.String()) {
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
			implKey = r.member(place{}, sub, kind, name, "", false, false, facts.ScopeClass, map[string]bool{})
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
	facts                int64
	kind, name, receiver string
	at                   agentlsp.Location
}

// memberRows reads every member access under the root matching kind, name (folded for methods, exact otherwise) and
// any folded name in lnames.
func (r *resolver) memberRows(kind, name string, lnames []string) []memberRow {
	var found []memberRow
	for _, lname := range lnames {
		rows, err := r.ix.q.Query(`SELECT x.id, f.path, m.kind, m.name, m.receiver, m.sl, m.sc, m.el, m.ec FROM php2_members m
			JOIN php2_facts x ON x.id = m.facts JOIN php2_files f ON f.hash = x.hash
			WHERE m.lname = ?1 AND x.salt = ?2 AND f.root = ?3`, lname, r.ix.salt, r.ix.root)
		r.fail(scanRows(rows, err, func() error {
			var a memberRow
			var p string
			l := &a.at
			if err := rows.Scan(&a.facts, &p, &a.kind, &a.name, &a.receiver, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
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
		if slices.Contains(r.targets(place{facts: a.facts}, a.kind, a.name, a.receiver), key) {
			out = append(out, useSite{loc: a.at, edit: a.at})
		}
	}
	return out
}

// unresolvedUses returns direct member accesses in root code with kind and name that resolve to no symbol. When
// privateCallers is non-nil, only accesses whose enclosing class-like is in privateCallers or whose closure scope
// is unknown match.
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
		at := place{facts: a.facts}
		if privateCallers != nil {
			if len(rec.Levels) == 0 {
				if !slices.Contains(privateCallers, rec.Caller) {
					continue
				}
			} else {
				ctx := r.closureContext(at, rec.Levels, rec.Caller)
				if ctx.scopeOK {
					matched := false
					for _, sc := range ctx.scopes {
						if slices.Contains(privateCallers, sc) {
							matched = true
							break
						}
					}
					if !matched {
						continue
					}
				}
			}
		}
		if len(r.targets(at, a.kind, a.name, a.receiver)) == 0 {
			out = append(out, a.at)
		}
	}
	return out
}

// candidateAt resolves a callback candidate at pos in the root file rel to the declaration key(s) it names.
func (r *resolver) candidateAt(rel string, pos agentlsp.Position) ([]string, error) {
	rows, err := r.ix.q.Query(`SELECT x.id, t.callee, t.arg_pos, t.arg_name, t.form, t.kind, t.target, t.name, t.receiver,
		t.sl, t.sc, t.el, t.ec, t.csl, t.csc, t.cel, t.cec
		FROM php2_files f JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_candidates t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3
		AND (((t.sl, t.sc) <= (?4, ?5) AND (?4, ?5) <= (t.el, t.ec))
			OR (t.csl > 0 AND (t.csl, t.csc) <= (?4, ?5) AND (?4, ?5) <= (t.cel, t.cec)))`,
		r.ix.salt, r.ix.root, rel, pos.Line, pos.Column)
	type candRow struct {
		facts                                         int64
		callee, argName, kind, target, name, receiver string
		argPos, form                                  int
		sl, sc, el, ec, csl, csc, cel, cec            int
	}
	var found []candRow
	if err := scanRows(rows, err, func() error {
		var c candRow
		if err := rows.Scan(&c.facts, &c.callee, &c.argPos, &c.argName, &c.form, &c.kind, &c.target, &c.name, &c.receiver,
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
		at := place{facts: c.facts}
		if !r.isCallableArg(at, c.callee, c.argPos, c.argName, c.form) {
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
		for _, k := range r.targets(at, facts.MemberMethod, c.name, c.receiver) {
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
		facts                           int64
		callee, argName, name, receiver string
		argPos, form                    int
		site                            useSite
	}
	var found []candUse
	for _, filter := range filters {
		rows, err := r.ix.q.Query(`SELECT x.id, f.path, t.callee, t.arg_pos, t.arg_name, t.form, t.name, t.receiver, `+cols+`
			FROM php2_candidates t JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
			WHERE `+where+` AND x.salt = ?3 AND f.root = ?4`, filter, kindArg, r.ix.salt, r.ix.root)
		r.fail(scanRows(rows, err, func() error {
			var c candUse
			var p string
			l, e := &c.site.loc, &c.site.edit
			if err := rows.Scan(&c.facts, &p, &c.callee, &c.argPos, &c.argName, &c.form, &c.name, &c.receiver,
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
		at := place{facts: c.facts}
		if !r.isCallableArg(at, c.callee, c.argPos, c.argName, c.form) {
			continue
		}
		if !checkTargets || slices.Contains(r.targets(at, facts.MemberMethod, c.name, c.receiver), key) {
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
