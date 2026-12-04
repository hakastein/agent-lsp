package php

import (
	"database/sql"
	"errors"
	"slices"
	"strings"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/php/internal/facts"
)

// resolver answers which class-likes a receiver names, which member an access names, and which call arguments are
// callbacks, by the relations and declarations in the root and the stubs. It remembers what it has read for one
// question; the first error of the database stops it, and err holds it.
type resolver struct {
	ix        *Index
	err       error
	declared  map[string]bool
	relations map[string][]facts.Relation
	params    map[string][]facts.Param
	receivers map[string][]string
	resolving map[string]bool
}

func (ix *Index) resolver() *resolver {
	return &resolver{
		ix:        ix,
		declared:  map[string]bool{},
		relations: map[string][]facts.Relation{},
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
	if err := r.ix.db.QueryRow(`SELECT `+declared(`?3`), r.ix.salt, r.ix.root, key, r.ix.stubs).Scan(&ok); err != nil {
		r.err = r.ix.db.Err(err)
	}
	r.declared[key] = ok
	return ok
}

// rels is the relations of the declarations with the key in the root and the stubs.
func (r *resolver) rels(key string) []facts.Relation {
	if rels, seen := r.relations[key]; seen || r.err != nil {
		return rels
	}
	rows, err := r.ix.db.Query(`SELECT DISTINCT t.kind, t.target FROM php1_relations t
		JOIN php1_facts x ON x.id = t.facts JOIN php1_files f ON f.hash = x.hash
		WHERE t.key = ?1 AND x.salt = ?2 AND f.root IN (?3, ?4)`, key, r.ix.salt, r.ix.root, r.ix.stubs)
	var rels []facts.Relation
	r.fail(scanRows(rows, err, func() error {
		var rel facts.Relation
		if err := rows.Scan(&rel.Kind, &rel.Target); err != nil {
			return err
		}
		rels = append(rels, rel)
		return nil
	}))
	r.relations[key] = rels
	return rels
}

func (r *resolver) isAbstract(key string) bool {
	for _, rel := range r.rels(key) {
		if rel.Kind == facts.RelAbstract {
			return true
		}
	}
	return false
}

// declParams is the flagged parameters (callable or by-ref) of the declarations with key in the root and the stubs.
func (r *resolver) declParams(key string) []facts.Param {
	if ps, seen := r.params[key]; seen || r.err != nil {
		return ps
	}
	rows, err := r.ix.db.Query(`SELECT DISTINCT t.pos, t.name, t.callable, t.byref, t.variadic FROM php1_params t
		JOIN php1_facts x ON x.id = t.facts JOIN php1_files f ON f.hash = x.hash
		WHERE t.key = ?1 AND x.salt = ?2 AND f.root IN (?3, ?4)`, key, r.ix.salt, r.ix.root, r.ix.stubs)
	var ps []facts.Param
	r.fail(scanRows(rows, err, func() error {
		var p facts.Param
		if err := rows.Scan(&p.Pos, &p.Name, &p.Callable, &p.ByRef, &p.Variadic); err != nil {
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
func (r *resolver) member(class, kind, name string, seen map[string]bool) string {
	key, _ := r.memberOwner(class, kind, name, seen)
	return key
}

// memberOwner finds the member of kind with name that class has and the class-like that supplies it (class itself
// when declared directly or brought in by its traits, or the ancestor class that declared or used the trait).
func (r *resolver) memberOwner(class, kind, name string, seen map[string]bool) (key, owner string) {
	visit := class + "\x00" + strings.ToLower(name)
	if seen[visit] {
		return "", ""
	}
	seen[visit] = true
	fallback, fallbackOwner := "", ""
	take := func(k, o string) bool {
		if k == "" {
			return false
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
		if take(k, class) {
			return k, class
		}
	}
	if k := r.traitMember(class, kind, name, seen); take(k, class) {
		return k, class
	}
	rels := r.rels(class)
	for _, via := range []string{facts.RelExtends, facts.RelImplements} {
		for _, rel := range rels {
			if rel.Kind != via {
				continue
			}
			if k, o := r.memberOwner(rel.Target, kind, name, seen); take(k, o) {
				return k, o
			}
		}
	}
	return fallback, fallbackOwner
}

// traitMember finds a member of kind with name supplied to class by its traits (honoring insteadof and as).
// Concrete methods take precedence over abstract ones; returns "" when no trait supplies the member.
func (r *resolver) traitMember(class, kind, name string, seen map[string]bool) string {
	rels := r.rels(class)
	lname := strings.ToLower(name)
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
				if key := r.member(trait, kind, orig, seen); take(key) {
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
		if key := r.member(rel.Target, kind, name, seen); take(key) {
			return key
		}
	}
	return fallback
}

// classes is the keys of the class-likes an encoded facts.Receiver names: its base class-likes or function return
// type, followed through each step by the type of the member the step names. Every pass guard on the receiver must
// hold; re-entry on the same receiver breaks recursion as unknown.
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
	for _, g := range rec.Guards {
		if !r.guardOK(g) {
			r.receivers[raw] = nil
			return nil
		}
	}
	var cs []string
	if rec.Func != "" {
		fn := rec.Func
		if !r.isDeclared(fn) && rec.Fallback != "" {
			fn = rec.Fallback
		}
		for _, rel := range r.rels(fn) {
			if rel.Kind == facts.RelType && rel.Target != facts.Static && rel.Target != facts.Self {
				cs = append(cs, rel.Target)
			}
		}
		slices.Sort(cs)
		cs = slices.Compact(cs)
	} else {
		cs = rec.Classes
	}
	for _, step := range rec.Steps {
		var next []string
		for _, c := range cs {
			m, owner := r.memberOwner(c, step.Kind, step.Name, map[string]bool{})
			if m == "" {
				continue
			}
			for _, rel := range r.rels(m) {
				switch {
				case rel.Kind != facts.RelType:
				case rel.Target == facts.Static:
					next = append(next, c)
				case rel.Target == facts.Self:
					next = append(next, owner)
				default:
					next = append(next, rel.Target)
				}
			}
		}
		slices.Sort(next)
		cs = slices.Compact(next)
	}
	r.receivers[raw] = cs
	return cs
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
	cs := r.classes(g.Callee.Receiver.String())
	if len(cs) == 0 {
		return false
	}
	for _, c := range cs {
		key := r.member(c, facts.MemberMethod, g.Callee.Method, map[string]bool{})
		if key == "" {
			if g.Callee.Method == "__construct" && r.isDeclared(c) {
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

// targets is the keys of the members an access of the kind with the name on the encoded receiver names; none when
// the receiver is not known or no class-like of it has the member.
func (r *resolver) targets(kind, name, receiver string) []string {
	if receiver == "" {
		return nil
	}
	var keys []string
	for _, c := range r.classes(receiver) {
		if key := r.member(c, kind, name, map[string]bool{}); key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// isCallableArg reports whether the encoded callee resolves to a declaration whose parameter at argPos (or named
// argName) accepts a callable.
func (r *resolver) isCallableArg(rawCallee string, argPos int, argName string) bool {
	callee := facts.ParseCallee(rawCallee)
	isCallable := func(p facts.Param) bool { return p.Callable }
	if callee.Method == "" {
		if callee.Func == "" {
			return false
		}
		fn := callee.Func
		if !r.isDeclared(fn) && callee.Fallback != "" {
			fn = callee.Fallback
		}
		return r.paramMatches(fn, argPos, argName, isCallable)
	}
	for _, key := range r.targets(facts.MemberMethod, callee.Method, callee.Receiver.String()) {
		if r.paramMatches(key, argPos, argName, isCallable) {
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
func (r *resolver) subtypes(class string) []string {
	var out []string
	queue := []string{class}
	seen := map[string]bool{class: true}
	for len(queue) > 0 && r.err == nil {
		rows, err := r.ix.db.Query(`SELECT DISTINCT t.key FROM php1_relations t
			JOIN php1_facts x ON x.id = t.facts JOIN php1_files f ON f.hash = x.hash
			WHERE t.target = ?1 AND t.kind IN (?2, ?3, ?4) AND x.salt = ?5 AND f.root IN (?6, ?7)`,
			queue[0], facts.RelTrait, facts.RelExtends, facts.RelImplements, r.ix.salt, r.ix.root, r.ix.stubs)
		queue = queue[1:]
		r.fail(scanRows(rows, err, func() error {
			var key string
			if err := rows.Scan(&key); err != nil || seen[key] {
				return err
			}
			seen[key] = true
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
// class-like, the class-likes that extend, implement or use it, also through others; for a member, the members with
// its name those class-likes declare or bring in from traits.
func (r *resolver) implementations(key string) []agentlsp.Location {
	kind, class, name := "", key, ""
	if facts.IsMemberKey(key) {
		kind, class, name = facts.SplitMemberKey(key)
	}
	var implKeys []string
	for _, sub := range r.subtypes(class) {
		implKey := sub
		if kind != "" {
			own := facts.MemberKey(kind, sub, name)
			switch {
			case r.isDeclared(own):
				implKey = own
			case !r.isTraitExcluded(sub, key):
				tr := r.traitMember(sub, kind, name, map[string]bool{})
				if tr == "" || kind == facts.MemberMethod && r.isAbstract(tr) {
					continue
				}
				implKey = tr
			default:
				continue
			}
		}
		if implKey != key && !slices.Contains(implKeys, implKey) {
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
	lname := strings.ToLower(name)
	names := []string{lname}
	for _, sub := range r.subtypes(class) {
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

// members adds to refs.Uses the accesses under the root that resolve to the member with key.
func (r *resolver) members(key string, refs *agentlsp.References) {
	kind, _, name := facts.SplitMemberKey(key)
	lnames := []string{strings.ToLower(name)}
	if kind == facts.MemberMethod {
		lnames = r.methodNames(key)
	}
	type access struct {
		kind, name, receiver string
		at                   agentlsp.Location
	}
	var found []access
	for _, lname := range lnames {
		rows, err := r.ix.db.Query(`SELECT f.path, m.kind, m.name, m.receiver, m.sl, m.sc, m.el, m.ec FROM php1_members m
			JOIN php1_facts x ON x.id = m.facts JOIN php1_files f ON f.hash = x.hash
			WHERE m.lname = ?1 AND x.salt = ?2 AND f.root = ?3`, lname, r.ix.salt, r.ix.root)
		r.fail(scanRows(rows, err, func() error {
			var a access
			var p string
			l := &a.at
			if err := rows.Scan(&p, &a.kind, &a.name, &a.receiver, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			l.File = r.ix.path(p)
			found = append(found, a)
			return nil
		}))
	}
	for _, a := range found {
		if a.kind != kind || kind != facts.MemberMethod && a.name != name {
			continue
		}
		if slices.Contains(r.targets(a.kind, a.name, a.receiver), key) {
			refs.Uses = append(refs.Uses, a.at)
		}
	}
}

// candidateAt resolves a callback candidate at pos in the root file rel to the declaration key(s) it names.
func (r *resolver) candidateAt(rel string, pos agentlsp.Position) ([]string, error) {
	rows, err := r.ix.db.Query(`SELECT t.callee, t.arg_pos, t.arg_name, t.kind, t.target, t.name, t.receiver,
		t.sl, t.sc, t.el, t.ec, t.csl, t.csc, t.cel, t.cec
		FROM php1_files f JOIN php1_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php1_candidates t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3
		AND (((t.sl, t.sc) <= (?4, ?5) AND (?4, ?5) <= (t.el, t.ec))
			OR (t.csl > 0 AND (t.csl, t.csc) <= (?4, ?5) AND (?4, ?5) <= (t.cel, t.cec)))`,
		r.ix.salt, r.ix.root, rel, pos.Line, pos.Column)
	type candRow struct {
		callee, argName, kind, target, name, receiver string
		argPos                                        int
		sl, sc, el, ec, csl, csc, cel, cec            int
	}
	var found []candRow
	if err := scanRows(rows, err, func() error {
		var c candRow
		if err := rows.Scan(&c.callee, &c.argPos, &c.argName, &c.kind, &c.target, &c.name, &c.receiver,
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
		if !r.isCallableArg(c.callee, c.argPos, c.argName) {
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

// candidateUses adds to refs.Uses the callback arguments under the root that resolve to key.
func (r *resolver) candidateUses(key string, refs *agentlsp.References) {
	var where, cols, kindArg string
	var filters []string
	checkTargets := false
	switch {
	case facts.IsFunctionKey(key):
		where, cols, kindArg, filters = `t.target = ?1 AND t.kind = ?2`, `t.sl, t.sc, t.el, t.ec`, facts.CandFunc, []string{key}
	case facts.IsClassKey(key):
		where, cols, kindArg, filters = `t.target = ?1 AND t.kind = ?2`, `t.csl, t.csc, t.cel, t.cec`, facts.CandClassMethod, []string{key}
	case facts.IsMemberKey(key):
		kind, _, _ := facts.SplitMemberKey(key)
		if kind != facts.MemberMethod {
			return
		}
		where, cols, kindArg, filters = `t.lname = ?1 AND t.kind != ?2`, `t.sl, t.sc, t.el, t.ec`, facts.CandFunc, r.methodNames(key)
		checkTargets = true
	default:
		return
	}
	type candUse struct {
		callee, argName, name, receiver string
		argPos                          int
		at                              agentlsp.Location
	}
	var found []candUse
	for _, filter := range filters {
		rows, err := r.ix.db.Query(`SELECT f.path, t.callee, t.arg_pos, t.arg_name, t.name, t.receiver, `+cols+`
			FROM php1_candidates t JOIN php1_facts x ON x.id = t.facts JOIN php1_files f ON f.hash = x.hash
			WHERE `+where+` AND x.salt = ?3 AND f.root = ?4`, filter, kindArg, r.ix.salt, r.ix.root)
		r.fail(scanRows(rows, err, func() error {
			var c candUse
			var p string
			l := &c.at
			if err := rows.Scan(&p, &c.callee, &c.argPos, &c.argName, &c.name, &c.receiver,
				&l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			l.File = r.ix.path(p)
			found = append(found, c)
			return nil
		}))
	}
	for _, c := range found {
		if !r.isCallableArg(c.callee, c.argPos, c.argName) {
			continue
		}
		if !checkTargets || slices.Contains(r.targets(facts.MemberMethod, c.name, c.receiver), key) {
			refs.Uses = append(refs.Uses, c.at)
		}
	}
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
