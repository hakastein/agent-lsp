package php

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/php/internal/facts"
)

// Rename is the edits that rename the symbol at pos to name in the files under the root. Rename writes nothing.
// Edits come in the order of files, lines and columns, with duplicates merged. It refuses declarations outside the
// root (vendor or stubs), magic methods (`__*`), invalid or reserved names, and name conflicts, each with the
// conflicting or external location; renaming a namespace returns agentlsp.ErrNotSupported. Its answer to a place
// where no symbol is and its errors on a position are those of Definition.
func (ix *Index) Rename(pos agentlsp.Position, name string) (agentlsp.Renaming, error) {
	rel, err := ix.place(pos)
	if err != nil {
		return agentlsp.Renaming{}, fmt.Errorf("php: position %s:%d:%d: %w", pos.File, pos.Line, pos.Column, err)
	}
	edits, err := ix.rename(rel, pos, name)
	if err != nil {
		return agentlsp.Renaming{}, fmt.Errorf("php: rename at %s:%d:%d: %w", pos.File, pos.Line, pos.Column, err)
	}
	return agentlsp.Renaming{Edits: edits}, nil
}

func (ix *Index) rename(rel string, pos agentlsp.Position, name string) ([]agentlsp.Edit, error) {
	r := ix.resolver()

	// Check if pos stands on a trait alias name (`foo as bar`).
	if owners, aliasName, err := ix.traitAliasAt(rel, pos); err != nil {
		return nil, err
	} else if len(owners) > 0 {
		return ix.renameMemberFamily(r, nil, owners, facts.MemberMethod, aliasName, name)
	}

	keys, err := ix.symbolAt(pos, r)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		ns, err := ix.isNamespaceAt(r, rel, pos)
		if err != nil {
			return nil, err
		}
		if ns {
			return nil, fmt.Errorf("namespace: %w", agentlsp.ErrNotSupported)
		}
		return nil, nil
	}

	// If pos stands on a member access or callback calling a method via a trait alias, rename the alias.
	if facts.IsMemberKey(keys[0]) {
		kind, _, origName := facts.SplitMemberKey(keys[0])
		if kind == facts.MemberMethod {
			if owners, aliasName, err := ix.traitAliasAccessAt(r, rel, pos, origName); err != nil {
				return nil, err
			} else if len(owners) > 0 {
				return ix.renameMemberFamily(r, nil, owners, facts.MemberMethod, aliasName, name)
			}
		}
		syms, err := ix.symbols(`d.key = ?`, keys[0])
		if err != nil {
			return nil, err
		}
		if len(syms) == 0 {
			return nil, nil
		}
		return ix.renameMemberFamily(r, keys, nil, kind, syms[0].Name, name)
	}

	return ix.renameTopLevel(r, keys, name)
}

func (ix *Index) renameTopLevel(r *resolver, keys []string, name string) ([]agentlsp.Edit, error) {
	if !facts.ValidIdent(name) {
		return nil, fmt.Errorf("invalid PHP identifier %q", name)
	}
	declsByKey := map[string][]keyedSymbol{}
	var symKind agentlsp.Kind
	var oldName string
	for _, k := range keys {
		syms, err := ix.symbols(`d.key = ?`, k)
		if err != nil {
			return nil, err
		}
		if len(syms) == 0 {
			continue
		}
		if symKind == "" {
			symKind = syms[0].Kind
			oldName = syms[0].Name
		}
		for _, s := range syms {
			if s.Origin != agentlsp.OriginRoot {
				return nil, fmt.Errorf("%s is declared outside the root (%s) at %s:%d:%d",
					s.Name, s.Origin, s.File, s.Line, s.Column)
			}
		}
		declsByKey[k] = syms
	}
	if symKind == "" {
		return nil, nil
	}
	if facts.ReservedForKind(symKind, name) {
		return nil, fmt.Errorf("%q is a reserved name for %s", name, symKind)
	}

	for _, k := range keys {
		newKey := facts.ReplaceKeyName(k, name)
		if newKey != k {
			existing, err := ix.symbols(`d.key = ?`, newKey)
			if err != nil {
				return nil, err
			}
			if len(existing) > 0 {
				e := existing[0]
				return nil, fmt.Errorf("would conflict with %s %s at %s:%d:%d", e.Kind, e.Name, e.File, e.Line, e.Column)
			}
		}
		if err := ix.checkTopLevelLinkConflicts(r, k, oldName, name); err != nil {
			return nil, err
		}
	}

	var edits []agentlsp.Edit
	add := func(loc agentlsp.Location) error {
		if origin := ix.Origin(loc.File); origin != agentlsp.OriginRoot {
			return fmt.Errorf("%s is used outside the root (%s) at %s:%d:%d", oldName, origin, loc.File, loc.Line, loc.Column)
		}
		edits = append(edits, agentlsp.Edit{Location: loc, NewText: name})
		return nil
	}
	for _, k := range keys {
		for _, s := range declsByKey[k] {
			loc := s.Location
			// Narrow `define('Ns\\NAME', …)` to the final segment.
			if s.Kind == agentlsp.KindConst && loc.Line == loc.EndLine && loc.EndColumn-loc.Column > len(s.Name) {
				loc.Column = loc.EndColumn - len(s.Name)
			}
			if err := add(loc); err != nil {
				return nil, err
			}
		}
		rows, err := ix.db.Query(`SELECT f.path, r.esl, r.esc, r.eel, r.eec FROM php2_links r
			JOIN php2_facts x ON x.id = r.facts JOIN php2_files f ON f.hash = x.hash
			WHERE x.salt = ?1 AND f.root = ?2 AND r.esl > 0
			AND (r.key = ?3 OR r.fallback = ?3 AND NOT `+declared(`r.key`)+`)`,
			ix.salt, ix.root, k, ix.stubs)
		if err := scanRows(rows, err, func() error {
			var p string
			var l agentlsp.Location
			if err := rows.Scan(&p, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			l.File = ix.path(p)
			return add(l)
		}); err != nil {
			return nil, ix.db.Err(err)
		}
		locs := r.candidateEditLocs(k)
		if r.err != nil {
			return nil, r.err
		}
		for _, l := range locs {
			if err := add(l); err != nil {
				return nil, err
			}
		}
	}
	return sortCompactEdits(edits), r.err
}

func (ix *Index) checkTopLevelLinkConflicts(r *resolver, oldKey, oldName, newName string) error {
	importKind := facts.ImportKindForKey(oldKey)
	oldAlias := facts.ImportAliasForKey(oldKey, oldName)
	newAlias := facts.ImportAliasForKey(oldKey, newName)
	isClass := facts.IsClassKey(oldKey)

	type linkCtx struct {
		factsID  int64
		path     string
		ns       int
		key      string
		fallback string
		unqual   bool
	}
	rows, err := ix.db.Query(`SELECT DISTINCT x.id, f.path, r.ns, r.key, r.fallback, r.unqual FROM php2_links r
		JOIN php2_facts x ON x.id = r.facts JOIN php2_files f ON f.hash = x.hash
		WHERE x.salt = ?1 AND f.root = ?2 AND r.esl > 0
		AND (r.key = ?3 OR r.fallback = ?3 AND NOT `+declared(`r.key`)+`)`,
		ix.salt, ix.root, oldKey, ix.stubs)
	var ctxs []linkCtx
	if err := scanRows(rows, err, func() error {
		var c linkCtx
		if err := rows.Scan(&c.factsID, &c.path, &c.ns, &c.key, &c.fallback, &c.unqual); err != nil {
			return err
		}
		ctxs = append(ctxs, c)
		return nil
	}); err != nil {
		return ix.db.Err(err)
	}

	type fileNS struct {
		factsID int64
		ns      int
	}
	checked := map[fileNS]bool{}
	checkFileNS := func(factsID int64, filePath string, ns int) error {
		key := fileNS{factsID, ns}
		if checked[key] {
			return nil
		}
		checked[key] = true

		// Check conflicting `use` imports in the same file and namespace block.
		impRows, err := ix.db.Query(`SELECT target, sl, sc FROM php2_imports
			WHERE facts = ?1 AND ns = ?2 AND kind = ?3 AND alias = ?4`,
			factsID, ns, importKind, newAlias)
		var conflictLoc *agentlsp.Location
		if err := scanRows(impRows, err, func() error {
			var target string
			var sl, sc int
			if err := impRows.Scan(&target, &sl, &sc); err != nil {
				return err
			}
			if newAlias != oldAlias || target != oldKey {
				if conflictLoc == nil {
					conflictLoc = &agentlsp.Location{File: ix.path(filePath), Line: sl, Column: sc}
				}
			}
			return nil
		}); err != nil {
			return ix.db.Err(err)
		}
		if conflictLoc != nil {
			return fmt.Errorf("would conflict with import %s at %s:%d:%d",
				newName, conflictLoc.File, conflictLoc.Line, conflictLoc.Column)
		}

		// For class-likes, check conflicting class-like declarations in the same file and namespace block.
		if isClass {
			declRows, err := ix.db.Query(`SELECT kind, name, sl, sc FROM php2_decls
				WHERE facts = ?1 AND ns = ?2 AND lname = ?3
				AND kind IN ('class', 'interface', 'trait', 'enum') AND key != ?4 LIMIT 1`,
				factsID, ns, strings.ToLower(newName), oldKey)
			var dKind, dName string
			var sl, sc int
			found := false
			if err := scanRows(declRows, err, func() error {
				found = true
				return declRows.Scan(&dKind, &dName, &sl, &sc)
			}); err != nil {
				return ix.db.Err(err)
			}
			if found {
				return fmt.Errorf("would conflict with %s %s at %s:%d:%d",
					dKind, dName, ix.path(filePath), sl, sc)
			}
		}
		return nil
	}

	// A class-like declaration itself also conflicts with an import of the new name in its own file/namespace.
	if isClass {
		dRows, err := ix.db.Query(`SELECT DISTINCT x.id, f.path, d.ns FROM php2_decls d
			JOIN php2_facts x ON x.id = d.facts JOIN php2_files f ON f.hash = x.hash
			WHERE d.key = ?1 AND x.salt = ?2 AND f.root = ?3`, oldKey, ix.salt, ix.root)
		type declFile struct {
			factsID int64
			path    string
			ns      int
		}
		var dfs []declFile
		if err := scanRows(dRows, err, func() error {
			var df declFile
			if err := dRows.Scan(&df.factsID, &df.path, &df.ns); err != nil {
				return err
			}
			dfs = append(dfs, df)
			return nil
		}); err != nil {
			return ix.db.Err(err)
		}
		for _, df := range dfs {
			if err := checkFileNS(df.factsID, df.path, df.ns); err != nil {
				return err
			}
		}
	}

	for _, c := range ctxs {
		// Fallback shadowing: global function/constant renamed to a name already declared in the caller's namespace.
		if c.fallback == oldKey && c.key != oldKey {
			shadowKey := facts.ReplaceKeyName(c.key, newName)
			if shadowKey != oldKey && r.isDeclared(shadowKey) {
				syms, err := ix.symbols(`d.key = ?`, shadowKey)
				if err != nil {
					return err
				}
				if len(syms) > 0 {
					e := syms[0]
					return fmt.Errorf("would be shadowed by %s %s at %s:%d:%d", e.Kind, e.Name, e.File, e.Line, e.Column)
				}
			}
		}
		if !c.unqual {
			continue
		}
		if err := checkFileNS(c.factsID, c.path, c.ns); err != nil {
			return err
		}
	}
	return r.err
}

func memberAgentKind(kind string) agentlsp.Kind {
	switch kind {
	case facts.MemberMethod:
		return agentlsp.KindMethod
	case facts.MemberProperty:
		return agentlsp.KindProperty
	default:
		return agentlsp.KindClassConst
	}
}

func (ix *Index) renameMemberFamily(r *resolver, seedKeys, seedAliasOwners []string, kind, oldName, name string) ([]agentlsp.Edit, error) {
	if !facts.ValidIdent(name) {
		return nil, fmt.Errorf("invalid PHP identifier %q", name)
	}
	symKind := memberAgentKind(kind)
	if symKind == agentlsp.KindMethod && strings.HasPrefix(oldName, "__") {
		return nil, fmt.Errorf("cannot rename magic method %s", oldName)
	}
	if facts.ReservedForKind(symKind, name) {
		if symKind == agentlsp.KindMethod {
			return nil, fmt.Errorf("cannot rename method to magic name %s", name)
		}
		return nil, fmt.Errorf("%q is a reserved name for %s", name, symKind)
	}

	familyKeys, aliasOwners := r.memberFamily(seedKeys, seedAliasOwners, kind, oldName)
	if r.err != nil {
		return nil, r.err
	}

	declsByKey := map[string][]keyedSymbol{}
	for _, k := range familyKeys {
		syms, err := ix.symbols(`d.key = ?`, k)
		if err != nil {
			return nil, err
		}
		for _, s := range syms {
			if s.Origin != agentlsp.OriginRoot {
				return nil, fmt.Errorf("%s is declared outside the root (%s) at %s:%d:%d",
					s.Name, s.Origin, s.File, s.Line, s.Column)
			}
		}
		declsByKey[k] = syms
	}
	for _, owner := range aliasOwners {
		syms, err := ix.symbols(`d.key = ?`, owner)
		if err != nil {
			return nil, err
		}
		for _, s := range syms {
			if s.Origin != agentlsp.OriginRoot {
				return nil, fmt.Errorf("%s is declared outside the root (%s) at %s:%d:%d",
					oldName, s.Origin, s.File, s.Line, s.Column)
			}
		}
	}

	sameKey := kind == facts.MemberMethod && strings.EqualFold(oldName, name) || kind != facts.MemberMethod && oldName == name
	if !sameKey {
		if err := ix.checkMemberConflicts(r, familyKeys, aliasOwners, kind, oldName, name); err != nil {
			return nil, err
		}
	}

	var edits []agentlsp.Edit
	add := func(loc agentlsp.Location) error {
		if origin := ix.Origin(loc.File); origin != agentlsp.OriginRoot {
			return fmt.Errorf("%s is used outside the root (%s) at %s:%d:%d", oldName, origin, loc.File, loc.Line, loc.Column)
		}
		edits = append(edits, agentlsp.Edit{Location: loc, NewText: name})
		return nil
	}

	ctorKeys := map[string]bool{}
	if kind == facts.MemberProperty {
		for _, k := range familyKeys {
			if !r.isPromoted(k) {
				continue
			}
			_, cls, _ := facts.SplitMemberKey(k)
			ctorKeys[facts.MemberKey(facts.MemberMethod, cls, "__construct")] = true
			for _, s := range declsByKey[k] {
				src, err := os.ReadFile(s.File)
				if err != nil {
					return nil, err
				}
				ranges, err := facts.PromotedParamEdits(src, facts.Position{Line: s.Line, Column: s.Column}, name)
				if err != nil {
					var issue *facts.RenameIssueError
					if errors.As(err, &issue) {
						return nil, fmt.Errorf("%s at %s:%d:%d", issue.Msg, s.File, issue.Pos.Line, issue.Pos.Column)
					}
					return nil, err
				}
				for _, rng := range ranges {
					if err := add(agentlsp.Location{
						File: s.File, Line: rng.Start.Line, Column: rng.Start.Column,
						EndLine: rng.End.Line, EndColumn: rng.End.Column,
					}); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	for _, k := range familyKeys {
		for _, s := range declsByKey[k] {
			if err := add(s.Location); err != nil {
				return nil, err
			}
		}
	}

	lold := strings.ToLower(oldName)
	for _, owner := range aliasOwners {
		rows, err := ix.db.Query(`SELECT f.path, t.sl, t.sc, t.el, t.ec FROM php2_trait_aliases t
			JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
			WHERE t.class = ?1 AND t.lalias = ?2 AND x.salt = ?3 AND f.root = ?4`,
			owner, lold, ix.salt, ix.root)
		if err := scanRows(rows, err, func() error {
			var p string
			var l agentlsp.Location
			if err := rows.Scan(&p, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			l.File = ix.path(p)
			return add(l)
		}); err != nil {
			return nil, ix.db.Err(err)
		}
	}

	// Member accesses in root matching oldName (not through unrelated trait aliases).
	familySet := map[string]bool{}
	for _, k := range familyKeys {
		familySet[k] = true
	}
	type access struct {
		kind, name, receiver string
		at                   agentlsp.Location
	}
	var accesses []access
	rows, err := ix.db.Query(`SELECT f.path, m.kind, m.name, m.receiver, m.sl, m.sc, m.el, m.ec FROM php2_members m
		JOIN php2_facts x ON x.id = m.facts JOIN php2_files f ON f.hash = x.hash
		WHERE m.lname = ?1 AND x.salt = ?2 AND f.root = ?3`, lold, ix.salt, ix.root)
	if err := scanRows(rows, err, func() error {
		var a access
		var p string
		l := &a.at
		if err := rows.Scan(&p, &a.kind, &a.name, &a.receiver, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
			return err
		}
		l.File = ix.path(p)
		accesses = append(accesses, a)
		return nil
	}); err != nil {
		return nil, ix.db.Err(err)
	}
	for _, a := range accesses {
		if a.kind != kind || kind != facts.MemberMethod && a.name != oldName {
			continue
		}
		matched := false
		for _, t := range r.targets(a.kind, a.name, a.receiver) {
			if familySet[t] {
				matched = true
				break
			}
		}
		if !matched && kind == facts.MemberMethod && len(aliasOwners) > 0 {
			for _, owner := range aliasOwners {
				if r.usesTraitAlias(a.receiver, owner, oldName) {
					matched = true
					break
				}
			}
		}
		if matched {
			if err := add(a.at); err != nil {
				return nil, err
			}
		}
	}

	// Callback candidates for methods (matching oldName only).
	if kind == facts.MemberMethod {
		locs := r.methodCandidateEditLocs(familySet, aliasOwners, oldName)
		if r.err != nil {
			return nil, r.err
		}
		for _, l := range locs {
			if err := add(l); err != nil {
				return nil, err
			}
		}
	}

	// Named arguments on resolved constructor calls for promoted properties.
	if len(ctorKeys) > 0 {
		type namedRow struct {
			callee string
			at     agentlsp.Location
		}
		var named []namedRow
		nRows, err := ix.db.Query(`SELECT f.path, t.callee, t.sl, t.sc, t.el, t.ec FROM php2_named_args t
			JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
			WHERE t.name = ?1 AND x.salt = ?2 AND f.root = ?3`, oldName, ix.salt, ix.root)
		if err := scanRows(nRows, err, func() error {
			var nr namedRow
			var p string
			l := &nr.at
			if err := nRows.Scan(&p, &nr.callee, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			l.File = ix.path(p)
			named = append(named, nr)
			return nil
		}); err != nil {
			return nil, ix.db.Err(err)
		}
		for _, nr := range named {
			callee := facts.ParseCallee(nr.callee)
			if callee.Method != "__construct" {
				continue
			}
			rec := callee.Receiver
			rec.StaticAccess = callee.Static
			for _, t := range r.targets(facts.MemberMethod, "__construct", rec.String()) {
				if ctorKeys[t] {
					if err := add(nr.at); err != nil {
						return nil, err
					}
					break
				}
			}
		}
	}

	return sortCompactEdits(edits), r.err
}

// memberFamily computes the connected component of non-private declarations (and trait alias owners for methods)
// linked through extends/implements/use-trait for the member kind and name. Private seed keys stay alone.
func (r *resolver) memberFamily(seedKeys, seedAliasOwners []string, kind, name string) (familyKeys, aliasOwners []string) {
	inFamily := map[string]bool{}
	aliasSet := map[string]bool{}
	expanded := map[string]bool{}
	var queue []string

	enqueue := func(cls string) {
		if !expanded[cls] {
			expanded[cls] = true
			queue = append(queue, cls)
		}
	}
	for _, k := range seedKeys {
		if !inFamily[k] {
			inFamily[k] = true
			familyKeys = append(familyKeys, k)
		}
		if !r.isPrivate(k) {
			_, cls, _ := facts.SplitMemberKey(k)
			enqueue(cls)
		}
	}
	for _, owner := range seedAliasOwners {
		if !aliasSet[owner] {
			aliasSet[owner] = true
			aliasOwners = append(aliasOwners, owner)
		}
		enqueue(owner)
	}

	consider := func(cls string) {
		if mKey := facts.MemberKey(kind, cls, name); r.isDeclared(mKey) && !r.isPrivate(mKey) {
			if !inFamily[mKey] {
				inFamily[mKey] = true
				familyKeys = append(familyKeys, mKey)
			}
			enqueue(cls)
		}
		if kind == facts.MemberMethod && r.hasTraitAliasNamed(cls, name) {
			if !aliasSet[cls] {
				aliasSet[cls] = true
				aliasOwners = append(aliasOwners, cls)
			}
			enqueue(cls)
		}
	}

	for len(queue) > 0 && r.err == nil {
		cls := queue[0]
		queue = queue[1:]
		for _, anc := range r.ancestors(cls) {
			consider(anc)
		}
		for _, sub := range r.subtypes(cls, "", false) {
			consider(sub)
			for _, anc := range r.ancestors(sub) {
				consider(anc)
			}
		}
	}
	return familyKeys, aliasOwners
}

// ancestors returns all class-likes reachable from cls via extends, implements, or use-trait.
func (r *resolver) ancestors(cls string) []string {
	var out []string
	queue := []string{cls}
	seen := map[string]bool{cls: true}
	for len(queue) > 0 && r.err == nil {
		cur := queue[0]
		queue = queue[1:]
		for _, rel := range r.rels(cur) {
			if rel.Kind != facts.RelExtends && rel.Kind != facts.RelImplements && rel.Kind != facts.RelTrait {
				continue
			}
			if !seen[rel.Target] {
				seen[rel.Target] = true
				out = append(out, rel.Target)
				queue = append(queue, rel.Target)
			}
		}
	}
	return out
}

func (r *resolver) hasTraitAliasNamed(cls, name string) bool {
	lname := strings.ToLower(name)
	for _, rel := range r.rels(cls) {
		if rel.Kind != facts.RelTraitAlias {
			continue
		}
		if alias, _, _ := facts.ParseTraitAlias(rel.Target); alias == lname {
			return true
		}
	}
	return false
}

func (ix *Index) checkMemberConflicts(r *resolver, familyKeys, aliasOwners []string, kind, oldName, newName string) error {
	checkedClass := map[string]bool{}
	reportKey := func(conflictKey string) error {
		syms, err := ix.symbols(`d.key = ?`, conflictKey)
		if err != nil {
			return err
		}
		if len(syms) > 0 {
			e := syms[0]
			return fmt.Errorf("would conflict with %s %s at %s:%d:%d", e.Kind, e.Name, e.File, e.Line, e.Column)
		}
		return fmt.Errorf("would conflict with %s", facts.Qualified(conflictKey))
	}
	checkAliasConflict := func(cls string) error {
		if kind != facts.MemberMethod || !r.hasTraitAliasNamed(cls, newName) {
			return nil
		}
		var p string
		var sl, sc int
		err := ix.db.QueryRow(`SELECT f.path, t.sl, t.sc FROM php2_trait_aliases t
			JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
			WHERE t.class = ?1 AND t.lalias = ?2 AND x.salt = ?3 AND f.root IN (?4, ?5) LIMIT 1`,
			cls, strings.ToLower(newName), ix.salt, ix.root, ix.stubs).Scan(&p, &sl, &sc)
		if err == nil {
			return fmt.Errorf("would conflict with trait alias %s at %s:%d:%d", newName, ix.path(p), sl, sc)
		}
		return fmt.Errorf("would conflict with trait alias %s on %s", newName, facts.Qualified(cls))
	}

	checkOne := func(cls string, privateMember bool) error {
		if checkedClass[cls] {
			return nil
		}
		checkedClass[cls] = true
		if err := checkAliasConflict(cls); err != nil {
			return err
		}
		if conflictKey := r.member(cls, kind, newName, "", false, false, map[string]bool{}); conflictKey != "" {
			return reportKey(conflictKey)
		}
		if privateMember {
			// A private member in a trait still collides with a member of the same name in a class using the trait.
			for _, sub := range r.subtypes(cls, "", true) {
				if err := checkAliasConflict(sub); err != nil {
					return err
				}
				if conflictKey := facts.MemberKey(kind, sub, newName); r.isDeclared(conflictKey) {
					return reportKey(conflictKey)
				}
			}
			return nil
		}
		for _, sub := range r.subtypes(cls, "", false) {
			if err := checkAliasConflict(sub); err != nil {
				return err
			}
			if conflictKey := facts.MemberKey(kind, sub, newName); r.isDeclared(conflictKey) {
				return reportKey(conflictKey)
			}
			if conflictKey := r.member(sub, kind, newName, "", false, false, map[string]bool{}); conflictKey != "" && !r.isPrivate(conflictKey) {
				return reportKey(conflictKey)
			}
		}
		return nil
	}

	for _, k := range familyKeys {
		_, cls, _ := facts.SplitMemberKey(k)
		if err := checkOne(cls, r.isPrivate(k)); err != nil {
			return err
		}
	}
	for _, owner := range aliasOwners {
		if err := checkOne(owner, false); err != nil {
			return err
		}
	}
	return r.err
}

// traitAliasAt returns the class keys and alias name when pos stands on a trait alias identifier (`foo as bar`).
func (ix *Index) traitAliasAt(rel string, pos agentlsp.Position) ([]string, string, error) {
	rows, err := ix.db.Query(`SELECT t.class, t.alias FROM php2_files f
		JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_trait_aliases t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3 AND (t.sl, t.sc) <= (?4, ?5) AND (?4, ?5) <= (t.el, t.ec)`,
		ix.salt, ix.root, rel, pos.Line, pos.Column)
	var owners []string
	var aliasName string
	if err := scanRows(rows, err, func() error {
		var cls, alias string
		if err := rows.Scan(&cls, &alias); err != nil {
			return err
		}
		if !slices.Contains(owners, cls) {
			owners = append(owners, cls)
		}
		if aliasName == "" {
			aliasName = alias
		}
		return nil
	}); err != nil {
		return nil, "", ix.db.Err(err)
	}
	return owners, aliasName, nil
}

// traitAliasAccessAt checks whether pos stands on a method access or callback calling origName through a trait alias
// with a different name, returning the class-like(s) declaring the alias and the alias name.
func (ix *Index) traitAliasAccessAt(r *resolver, rel string, pos agentlsp.Position, origName string) ([]string, string, error) {
	type siteRow struct {
		name, receiver string
	}
	var sites []siteRow
	rows, err := ix.db.Query(`SELECT t.name, t.receiver FROM php2_files f
		JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_members t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3 AND t.kind = ?4
		AND (t.sl, t.sc) <= (?5, ?6) AND (?5, ?6) <= (t.el, t.ec)`,
		ix.salt, ix.root, rel, facts.MemberMethod, pos.Line, pos.Column)
	if err := scanRows(rows, err, func() error {
		var s siteRow
		if err := rows.Scan(&s.name, &s.receiver); err != nil {
			return err
		}
		sites = append(sites, s)
		return nil
	}); err != nil {
		return nil, "", ix.db.Err(err)
	}
	cRows, err := ix.db.Query(`SELECT t.callee, t.arg_pos, t.arg_name, t.form, t.name, t.receiver FROM php2_files f
		JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_candidates t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3 AND t.kind != ?4
		AND (t.sl, t.sc) <= (?5, ?6) AND (?5, ?6) <= (t.el, t.ec)`,
		ix.salt, ix.root, rel, facts.CandFunc, pos.Line, pos.Column)
	type candSite struct {
		callee, argName, name, receiver string
		argPos, form                    int
	}
	var cands []candSite
	if err := scanRows(cRows, err, func() error {
		var c candSite
		if err := cRows.Scan(&c.callee, &c.argPos, &c.argName, &c.form, &c.name, &c.receiver); err != nil {
			return err
		}
		cands = append(cands, c)
		return nil
	}); err != nil {
		return nil, "", ix.db.Err(err)
	}
	for _, c := range cands {
		if r.isCallableArg(c.callee, c.argPos, c.argName, c.form) {
			sites = append(sites, siteRow{name: c.name, receiver: c.receiver})
		}
	}

	var owners []string
	var aliasName string
	for _, s := range sites {
		if strings.EqualFold(s.name, origName) {
			continue
		}
		rec := facts.ParseReceiver(s.receiver)
		viaExtends := rec.Parent && len(rec.Steps) == 0
		for _, cls := range r.classes(s.receiver) {
			mKey, owner := r.memberOwner(cls, facts.MemberMethod, s.name, rec.Caller, viaExtends, !rec.StaticAccess, map[string]bool{})
			if mKey == "" || owner == "" {
				continue
			}
			_, _, targetName := facts.SplitMemberKey(mKey)
			if strings.EqualFold(targetName, s.name) {
				continue
			}
			for _, ao := range r.findAliasOwners(owner, s.name) {
				if !slices.Contains(owners, ao) {
					owners = append(owners, ao)
				}
			}
			if aliasName == "" {
				aliasName = s.name
			}
		}
	}
	return owners, aliasName, r.err
}

// findAliasOwners finds the class-like(s) supplying trait alias aliasName on owner (either owner itself or a trait
// transitively used by owner).
func (r *resolver) findAliasOwners(owner, aliasName string) []string {
	var out []string
	queue := []string{owner}
	seen := map[string]bool{owner: true}
	for len(queue) > 0 && r.err == nil {
		cur := queue[0]
		queue = queue[1:]
		if r.hasTraitAliasNamed(cur, aliasName) {
			out = append(out, cur)
		}
		for _, rel := range r.rels(cur) {
			if rel.Kind == facts.RelTrait && !seen[rel.Target] {
				seen[rel.Target] = true
				queue = append(queue, rel.Target)
			}
		}
	}
	return out
}

// usesTraitAlias reports whether an access of method aliasName on rawReceiver resolves through ownerClass's trait alias.
func (r *resolver) usesTraitAlias(rawReceiver, ownerClass, aliasName string) bool {
	if rawReceiver == "" {
		return false
	}
	rec := facts.ParseReceiver(rawReceiver)
	viaExtends := rec.Parent && len(rec.Steps) == 0
	for _, cls := range r.classes(rawReceiver) {
		mKey, owner := r.memberOwner(cls, facts.MemberMethod, aliasName, rec.Caller, viaExtends, !rec.StaticAccess, map[string]bool{})
		if mKey == "" || owner == "" {
			continue
		}
		_, _, targetName := facts.SplitMemberKey(mKey)
		if strings.EqualFold(targetName, aliasName) {
			continue
		}
		if slices.Contains(r.findAliasOwners(owner, aliasName), ownerClass) {
			return true
		}
	}
	return false
}

// isNamespaceAt reports whether pos stands on a namespace declaration, group-use prefix, or namespace import.
func (ix *Index) isNamespaceAt(r *resolver, rel string, pos agentlsp.Position) (bool, error) {
	const file = `FROM php2_files f JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1`
	const at = `f.root = ?2 AND f.path = ?3 AND (t.sl, t.sc) <= (?4, ?5) AND (?4, ?5) <= (t.el, t.ec)`
	var exists bool
	if err := ix.db.QueryRow(`SELECT EXISTS (SELECT 1 `+file+` JOIN php2_namespaces t ON t.facts = x.id WHERE `+at+`)`,
		ix.salt, ix.root, rel, pos.Line, pos.Column).Scan(&exists); err != nil {
		return false, ix.db.Err(err)
	}
	if exists {
		return true, nil
	}
	// Check if pos is on a `use Foo\Bar;` or `use Foo\Bar as B;` where Foo\Bar is a known namespace prefix.
	var candidates []string
	rows, err := ix.db.Query(`SELECT t.key `+file+` JOIN php2_links t ON t.facts = x.id WHERE `+at+`
		UNION SELECT t.target `+file+` JOIN php2_imports t ON t.facts = x.id WHERE `+at,
		ix.salt, ix.root, rel, pos.Line, pos.Column)
	if err := scanRows(rows, err, func() error {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		if facts.IsClassKey(key) {
			candidates = append(candidates, key)
		}
		return nil
	}); err != nil {
		return false, ix.db.Err(err)
	}
	for _, key := range candidates {
		prefix := facts.Qualified(key) + `\`
		var hasDecl bool
		// Range query on d.key avoids LIKE escaping issues with backslashes and underscores.
		for _, pfx := range []string{"c:" + prefix, "f:" + prefix, "k:" + prefix} {
			hi := pfx[:len(pfx)-1] + string(pfx[len(pfx)-1]+1)
			err := ix.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM php2_decls d
				JOIN php2_facts x ON x.id = d.facts JOIN php2_files f ON f.hash = x.hash
				WHERE d.key >= ?1 AND d.key < ?2 AND x.salt = ?3 AND f.root IN (?4, ?5))`,
				pfx, hi, ix.salt, ix.root, ix.stubs).Scan(&hasDecl)
			if err != nil {
				return false, ix.db.Err(err)
			}
			if hasDecl {
				return true, nil
			}
		}
	}
	return false, r.err
}

// candidateEditLocs returns edit locations (last segment inside quotes) of callback candidates resolving to non-member key.
func (r *resolver) candidateEditLocs(key string) []agentlsp.Location {
	var where, cols, kindArg string
	switch {
	case facts.IsFunctionKey(key):
		where, cols, kindArg = `t.target = ?1 AND t.kind = ?2`, `t.esl, t.esc, t.eel, t.eec`, facts.CandFunc
	case facts.IsClassKey(key):
		where, cols, kindArg = `t.target = ?1 AND t.kind = ?2`, `t.cesl, t.cesc, t.ceel, t.ceec`, facts.CandClassMethod
	default:
		return nil
	}
	type candRow struct {
		callee, argName string
		argPos, form    int
		at              agentlsp.Location
	}
	var found []candRow
	rows, err := r.ix.db.Query(`SELECT f.path, t.callee, t.arg_pos, t.arg_name, t.form, `+cols+`
		FROM php2_candidates t JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
		WHERE `+where+` AND x.salt = ?3 AND f.root = ?4`, key, kindArg, r.ix.salt, r.ix.root)
	r.fail(scanRows(rows, err, func() error {
		var c candRow
		var p string
		l := &c.at
		if err := rows.Scan(&p, &c.callee, &c.argPos, &c.argName, &c.form,
			&l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
			return err
		}
		l.File = r.ix.path(p)
		found = append(found, c)
		return nil
	}))
	var out []agentlsp.Location
	for _, c := range found {
		if r.isCallableArg(c.callee, c.argPos, c.argName, c.form) {
			out = append(out, c.at)
		}
	}
	return out
}

// methodCandidateEditLocs returns edit locations of callback candidates calling method oldName resolving to any key
// in familySet or through any trait alias in aliasOwners.
func (r *resolver) methodCandidateEditLocs(familySet map[string]bool, aliasOwners []string, oldName string) []agentlsp.Location {
	type candRow struct {
		callee, argName, name, receiver string
		argPos, form                    int
		at                              agentlsp.Location
	}
	var found []candRow
	rows, err := r.ix.db.Query(`SELECT f.path, t.callee, t.arg_pos, t.arg_name, t.form, t.name, t.receiver,
		t.esl, t.esc, t.eel, t.eec
		FROM php2_candidates t JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
		WHERE t.lname = ?1 AND t.kind != ?2 AND x.salt = ?3 AND f.root = ?4`,
		strings.ToLower(oldName), facts.CandFunc, r.ix.salt, r.ix.root)
	r.fail(scanRows(rows, err, func() error {
		var c candRow
		var p string
		l := &c.at
		if err := rows.Scan(&p, &c.callee, &c.argPos, &c.argName, &c.form, &c.name, &c.receiver,
			&l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
			return err
		}
		l.File = r.ix.path(p)
		found = append(found, c)
		return nil
	}))
	var out []agentlsp.Location
	for _, c := range found {
		if !r.isCallableArg(c.callee, c.argPos, c.argName, c.form) {
			continue
		}
		matched := false
		for _, t := range r.targets(facts.MemberMethod, c.name, c.receiver) {
			if familySet[t] {
				matched = true
				break
			}
		}
		if !matched && len(aliasOwners) > 0 {
			for _, owner := range aliasOwners {
				if r.usesTraitAlias(c.receiver, owner, oldName) {
					matched = true
					break
				}
			}
		}
		if matched {
			out = append(out, c.at)
		}
	}
	return out
}

func sortCompactEdits(edits []agentlsp.Edit) []agentlsp.Edit {
	slices.SortFunc(edits, func(a, b agentlsp.Edit) int {
		return cmp.Or(compareLocations(a.Location, b.Location), strings.Compare(a.NewText, b.NewText))
	})
	return slices.Compact(edits)
}
