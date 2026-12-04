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
	callables map[string][]facts.CallableParam
	receivers map[string][]string
}

func (ix *Index) resolver() *resolver {
	return &resolver{
		ix:        ix,
		declared:  map[string]bool{},
		relations: map[string][]facts.Relation{},
		callables: map[string][]facts.CallableParam{},
		receivers: map[string][]string{},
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

// callableParams is the callable parameters of the declarations with key in the root and the stubs.
func (r *resolver) callableParams(key string) []facts.CallableParam {
	if ps, seen := r.callables[key]; seen || r.err != nil {
		return ps
	}
	rows, err := r.ix.db.Query(`SELECT DISTINCT t.pos, t.name FROM php1_callables t
		JOIN php1_facts x ON x.id = t.facts JOIN php1_files f ON f.hash = x.hash
		WHERE t.key = ?1 AND x.salt = ?2 AND f.root IN (?3, ?4)`, key, r.ix.salt, r.ix.root, r.ix.stubs)
	var ps []facts.CallableParam
	r.fail(scanRows(rows, err, func() error {
		var p facts.CallableParam
		if err := rows.Scan(&p.Pos, &p.Name); err != nil {
			return err
		}
		ps = append(ps, p)
		return nil
	}))
	r.callables[key] = ps
	return ps
}

func (r *resolver) fail(err error) {
	if err != nil && r.err == nil {
		r.err = r.ix.db.Err(err)
	}
}

// member is the key of the member of the kind with the name that the class-like class has: its own, or the first
// found in its traits, then its parents, then its interfaces, as PHP finds it; "" for none.
func (r *resolver) member(class, kind, name string, seen map[string]bool) string {
	if seen[class] {
		return ""
	}
	seen[class] = true
	if key := facts.MemberKey(kind, class, name); r.isDeclared(key) {
		return key
	}
	rels := r.rels(class)
	for _, via := range []string{facts.RelTrait, facts.RelExtends, facts.RelImplements} {
		for _, rel := range rels {
			if rel.Kind != via {
				continue
			}
			if key := r.member(rel.Target, kind, name, seen); key != "" {
				return key
			}
		}
	}
	return ""
}

// classes is the keys of the class-likes an encoded facts.Receiver names: its base class-likes or function return
// type, followed through each step by the type of the member the step names.
func (r *resolver) classes(raw string) []string {
	if cs, seen := r.receivers[raw]; seen {
		return cs
	}
	rec := facts.ParseReceiver(raw)
	var cs []string
	if rec.Func != "" {
		fn := rec.Func
		if !r.isDeclared(fn) && rec.Fallback != "" {
			fn = rec.Fallback
		}
		for _, rel := range r.rels(fn) {
			if rel.Kind == facts.RelType && rel.Target != facts.Static {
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
			m := r.member(c, step.Kind, step.Name, map[string]bool{})
			if m == "" {
				continue
			}
			for _, rel := range r.rels(m) {
				switch {
				case rel.Kind != facts.RelType:
				case rel.Target == facts.Static:
					next = append(next, c)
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
	if callee.Method == "" {
		if callee.Func == "" {
			return false
		}
		fn := callee.Func
		if !r.isDeclared(fn) && callee.Fallback != "" {
			fn = callee.Fallback
		}
		return r.hasCallableParam(fn, argPos, argName)
	}
	for _, key := range r.targets(facts.MemberMethod, callee.Method, callee.Receiver.String()) {
		if r.hasCallableParam(key, argPos, argName) {
			return true
		}
	}
	return false
}

func (r *resolver) hasCallableParam(key string, argPos int, argName string) bool {
	for _, p := range r.callableParams(key) {
		if argName != "" {
			if p.Name == argName {
				return true
			}
		} else if p.Pos == argPos {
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
			WHERE t.target = ?1 AND t.kind != ?2 AND x.salt = ?3 AND f.root IN (?4, ?5)`,
			queue[0], facts.RelType, r.ix.salt, r.ix.root, r.ix.stubs)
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

// implementations is the declarations under the root that implement or override the symbol with the key: for a
// class-like, the class-likes that extend, implement or use it, also through others; for a member, the members with
// its name those class-likes declare.
func (r *resolver) implementations(key string) []agentlsp.Location {
	kind, class, name := "", key, ""
	if facts.IsMemberKey(key) {
		kind, class, name = facts.SplitMemberKey(key)
	}
	var out []agentlsp.Location
	for _, sub := range r.subtypes(class) {
		if kind != "" {
			sub = facts.MemberKey(kind, sub, name)
		}
		syms, err := r.ix.symbols(`d.key = ?`, sub)
		r.fail(err)
		for _, s := range syms {
			if s.Origin != agentlsp.OriginStd {
				out = append(out, s.Location)
			}
		}
	}
	return out
}

// members adds to refs.Uses the accesses under the root that resolve to the member with key.
func (r *resolver) members(key string, refs *agentlsp.References) {
	kind, _, name := facts.SplitMemberKey(key)
	rows, err := r.ix.db.Query(`SELECT f.path, m.kind, m.name, m.receiver, m.sl, m.sc, m.el, m.ec FROM php1_members m
		JOIN php1_facts x ON x.id = m.facts JOIN php1_files f ON f.hash = x.hash
		WHERE m.lname = ?1 AND x.salt = ?2 AND f.root = ?3`, strings.ToLower(name), r.ix.salt, r.ix.root)
	type access struct {
		kind, name, receiver string
		at                   agentlsp.Location
	}
	var found []access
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
	type candUse struct {
		callee, argName, name, receiver string
		argPos                          int
		at                              agentlsp.Location
	}
	switch {
	case facts.IsFunctionKey(key):
		rows, err := r.ix.db.Query(`SELECT f.path, t.callee, t.arg_pos, t.arg_name, t.sl, t.sc, t.el, t.ec
			FROM php1_candidates t JOIN php1_facts x ON x.id = t.facts JOIN php1_files f ON f.hash = x.hash
			WHERE t.target = ?1 AND t.target != '' AND t.kind = ?2 AND x.salt = ?3 AND f.root = ?4`,
			key, facts.CandFunc, r.ix.salt, r.ix.root)
		var found []candUse
		r.fail(scanRows(rows, err, func() error {
			var c candUse
			var p string
			l := &c.at
			if err := rows.Scan(&p, &c.callee, &c.argPos, &c.argName, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			l.File = r.ix.path(p)
			found = append(found, c)
			return nil
		}))
		for _, c := range found {
			if r.isCallableArg(c.callee, c.argPos, c.argName) {
				refs.Uses = append(refs.Uses, c.at)
			}
		}
	case facts.IsClassKey(key):
		rows, err := r.ix.db.Query(`SELECT f.path, t.callee, t.arg_pos, t.arg_name, t.csl, t.csc, t.cel, t.cec
			FROM php1_candidates t JOIN php1_facts x ON x.id = t.facts JOIN php1_files f ON f.hash = x.hash
			WHERE t.target = ?1 AND t.target != '' AND t.kind = ?2 AND x.salt = ?3 AND f.root = ?4`,
			key, facts.CandClassMethod, r.ix.salt, r.ix.root)
		var found []candUse
		r.fail(scanRows(rows, err, func() error {
			var c candUse
			var p string
			l := &c.at
			if err := rows.Scan(&p, &c.callee, &c.argPos, &c.argName, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			l.File = r.ix.path(p)
			found = append(found, c)
			return nil
		}))
		for _, c := range found {
			if r.isCallableArg(c.callee, c.argPos, c.argName) {
				refs.Uses = append(refs.Uses, c.at)
			}
		}
	case facts.IsMemberKey(key):
		kind, _, name := facts.SplitMemberKey(key)
		if kind != facts.MemberMethod {
			return
		}
		rows, err := r.ix.db.Query(`SELECT f.path, t.callee, t.arg_pos, t.arg_name, t.name, t.receiver,
			t.sl, t.sc, t.el, t.ec
			FROM php1_candidates t JOIN php1_facts x ON x.id = t.facts JOIN php1_files f ON f.hash = x.hash
			WHERE t.lname = ?1 AND t.kind != ?2 AND x.salt = ?3 AND f.root = ?4`,
			strings.ToLower(name), facts.CandFunc, r.ix.salt, r.ix.root)
		var found []candUse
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
		for _, c := range found {
			if r.isCallableArg(c.callee, c.argPos, c.argName) &&
				slices.Contains(r.targets(facts.MemberMethod, c.name, c.receiver), key) {
				refs.Uses = append(refs.Uses, c.at)
			}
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
