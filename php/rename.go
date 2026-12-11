package php

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/php/internal/facts"
)

// Rename is the edits that rename the symbol, local variable or parameter at pos to name in the files under the root.
// Rename writes nothing. Edits come in the order of files, lines and columns, with duplicates merged. Sums holds, by
// Edit.File, the SHA-256 of each edited file's content at Open (nil when Edits is empty); every edit of a file is
// computed from that content. Rename runs all index reads in one read-only transaction and verifies that every edited
// file's php2_files row in that transaction still matches the content hash recorded at Open; fresh disk reads for
// variable, parameter and promoted-parameter renames are verified against that hash too. For a class-like member,
// Dynamic holds direct accesses in root code with the same kind and name that resolve to no symbol (for a private
// member, only inside its declaring class-like, traits it uses, classes using its trait, or closures with unknown class
// scope); with opts.Dynamic, Edits rename them too and their files enter Sums. It refuses declarations or uses in
// vendor code, the PHP stubs or outside the root, magic methods (`__*`), invalid or reserved names (including global
// `__autoload` and any `assert` for functions), renaming a function to `readonly` when it has a bare `use function`
// import (including a single-segment group `use` item) or, for a namespaced function, an unqualified call, class
// imports that serve as a namespace prefix of a qualified name, top-level variables, superglobals, `$this`,
// `$http_response_header` (as source or target), variables or parameters named in a `compact()` literal, variables
// bound with `global` or in dynamic scopes (`$$`, `${…}`, `extract`, `eval`, `include*`/`require*`, `get_defined_vars`,
// 1-arg `parse_str`/`mb_parse_str`, dynamic `compact`), files changed since Open (on disk or in the shared cache),
// members whose family or conflict check hits a class-like with several declarations of differing hierarchy, and name
// conflicts, each with the conflicting or external location; renaming a namespace returns agentlsp.ErrNotSupported. Its
// answer to a place where no symbol, variable or parameter is and its errors on a position are those of Definition.
func (ix *Index) Rename(pos agentlsp.Position, name string, opts agentlsp.RenameOptions) (agentlsp.Renaming, error) {
	rel, err := ix.place(pos)
	if err != nil {
		return agentlsp.Renaming{}, fmt.Errorf("php: position %s:%d:%d: %w", pos.File, pos.Line, pos.Column, err)
	}
	tx, err := ix.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return agentlsp.Renaming{}, fmt.Errorf("php: rename at %s:%d:%d: %w", pos.File, pos.Line, pos.Column, ix.db.Err(err))
	}
	defer tx.Rollback()
	rix := *ix
	rix.q = tx
	ren, err := rix.rename(rel, pos, name, opts)
	if err == nil {
		ren.Sums, err = rix.editSums(ren.Edits)
	}
	if err != nil {
		return agentlsp.Renaming{}, fmt.Errorf("php: rename at %s:%d:%d: %w", pos.File, pos.Line, pos.Column, err)
	}
	return ren, nil
}

func (ix *Index) rename(rel string, pos agentlsp.Position, name string, opts agentlsp.RenameOptions) (agentlsp.Renaming, error) {
	r := ix.resolver()

	// Check if pos stands on a trait alias name (`foo as bar`).
	if owners, aliasName, err := ix.traitAliasAt(rel, pos); err != nil {
		return agentlsp.Renaming{}, err
	} else if len(owners) > 0 {
		return ix.renameMemberFamily(r, nil, owners, facts.MemberMethod, aliasName, name, opts)
	}

	keys, err := ix.symbolAt(pos, r, true)
	if err != nil {
		return agentlsp.Renaming{}, err
	}
	if len(keys) == 0 {
		ns, err := ix.isNamespaceAt(r, rel, pos)
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		if ns {
			return agentlsp.Renaming{}, fmt.Errorf("namespace: %w", agentlsp.ErrNotSupported)
		}
		if ren, handled, err := ix.renameNamedArgAt(r, rel, pos, name, opts); handled || err != nil {
			return ren, err
		}
		return ix.renameVarAt(r, rel, pos, name, opts)
	}

	// If pos stands on a member access or callback calling a method via a trait alias, rename the alias.
	if facts.IsMemberKey(keys[0]) {
		kind, _, origName := facts.SplitMemberKey(keys[0])
		if kind == facts.MemberMethod {
			if owners, aliasName, err := ix.traitAliasAccessAt(r, rel, pos, origName); err != nil {
				return agentlsp.Renaming{}, err
			} else if len(owners) > 0 {
				return ix.renameMemberFamily(r, nil, owners, facts.MemberMethod, aliasName, name, opts)
			}
		}
		syms, err := ix.symbols(`d.key = ?`, keys[0])
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		if len(syms) == 0 {
			return agentlsp.Renaming{}, nil
		}
		return ix.renameMemberFamily(r, keys, nil, kind, syms[0].Name, name, opts)
	}

	edits, err := ix.renameTopLevel(r, keys, name)
	if err != nil {
		return agentlsp.Renaming{}, err
	}
	return agentlsp.Renaming{Edits: edits}, nil
}

func (ix *Index) renameTopLevel(r *resolver, keys []string, name string) ([]agentlsp.Edit, error) {
	if !facts.ValidIdent(name) {
		return nil, fmt.Errorf("invalid PHP identifier %q", name)
	}
	declsByKey := map[string][]keyedSymbol{}
	var symKind agentlsp.Kind
	var oldName string
	for _, k := range keys {
		syms, err := ix.rootSymbols(k, "")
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
		declsByKey[k] = syms
	}
	if symKind == "" {
		return nil, nil
	}

	for _, k := range keys {
		if facts.ReservedForKind(symKind, facts.KeyNamespace(k), name) {
			return nil, fmt.Errorf("%q is a reserved name for %s", name, symKind)
		}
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
			// Namespaced function/constant renamed to a name with unqualified fallback uses in that namespace,
			// or a function renamed to readonly with a bare `use function` import (parse error in PHP 8) or,
			// when namespaced, an unqualified call (which PHP resolves globally).
			if facts.IsFunctionKey(k) || facts.IsConstKey(k) {
				toReadonly := facts.IsFunctionKey(k) && facts.Fold(name) == "readonly"
				checkReadonlyCall := toReadonly && facts.KeyNamespace(k) != ""
				var p string
				var sl, sc int
				var reason string
				rows, err := ix.q.Query(`SELECT f.path, r.sl, r.sc,
					CASE
						WHEN ?5 AND r.key = ?4 AND r.esl > 0 AND r.sl = r.esl AND r.sc = r.esc
							AND (r.unqual = 0 OR EXISTS (SELECT 1 FROM php2_imports i WHERE i.facts = r.facts AND i.sl = r.esl AND i.sc = r.esc))
							THEN 'use'
						WHEN ?6 AND r.key = ?4 AND r.unqual = 1
							AND NOT EXISTS (SELECT 1 FROM php2_imports i WHERE i.facts = r.facts AND i.sl = r.esl AND i.sc = r.esc)
							THEN 'call'
						ELSE 'fallback'
					END
					FROM php2_links r
					JOIN php2_facts x ON x.id = r.facts JOIN php2_files f ON f.hash = x.hash
					WHERE x.salt = ?1 AND f.root = ?2
					AND ((r.key = ?3 AND r.fallback != '')
						OR (?5 AND r.key = ?4 AND r.esl > 0 AND r.sl = r.esl AND r.sc = r.esc
							AND (r.unqual = 0 OR EXISTS (SELECT 1 FROM php2_imports i WHERE i.facts = r.facts AND i.sl = r.esl AND i.sc = r.esc)))
						OR (?6 AND r.key = ?4 AND r.unqual = 1
							AND NOT EXISTS (SELECT 1 FROM php2_imports i WHERE i.facts = r.facts AND i.sl = r.esl AND i.sc = r.esc)))
					ORDER BY f.path, r.sl, r.sc LIMIT 1`, ix.salt, ix.root, newKey, k, toReadonly, checkReadonlyCall)
				if err := scanRows(rows, err, func() error {
					return rows.Scan(&p, &sl, &sc, &reason)
				}); err != nil {
					return nil, ix.db.Err(err)
				}
				switch reason {
				case "use":
					return nil, fmt.Errorf("cannot import readonly in use statement at %s:%d:%d",
						ix.path(p), sl, sc)
				case "call":
					return nil, fmt.Errorf("unqualified call would call global readonly() at %s:%d:%d",
						ix.path(p), sl, sc)
				case "fallback":
					return nil, fmt.Errorf("would capture fallback %s %s at %s:%d:%d",
						symKind, name, ix.path(p), sl, sc)
				}
			}
			// Class import that also serves as a namespace prefix for a qualified name would break that name.
			if facts.IsClassKey(k) {
				rows, err := ix.q.Query(`SELECT f.path, r.sl, r.sc FROM php2_prefixes r
					JOIN php2_facts x ON x.id = r.facts JOIN php2_files f ON f.hash = x.hash
					WHERE x.salt = ?1 AND f.root = ?2 AND r.target = ?3
					ORDER BY f.path, r.sl, r.sc`, ix.salt, ix.root, k)
				if err != nil {
					return nil, ix.db.Err(err)
				}
				var p string
				var sl, sc int
				var found bool
				for rows.Next() {
					var path string
					var line, col int
					if err := rows.Scan(&path, &line, &col); err != nil {
						rows.Close()
						return nil, ix.db.Err(err)
					}
					if ix.Origin(ix.path(path)) == agentlsp.OriginRoot {
						p, sl, sc, found = path, line, col, true
						break
					}
				}
				rowsErr := rows.Err()
				rows.Close()
				if rowsErr != nil {
					return nil, ix.db.Err(rowsErr)
				}
				if found {
					return nil, fmt.Errorf("import of %s is a namespace prefix at %s:%d:%d",
						oldName, ix.path(p), sl, sc)
				}
			}
		}
		if err := ix.checkTopLevelLinkConflicts(r, k, oldName, name); err != nil {
			return nil, err
		}
	}

	var edits []agentlsp.Edit
	add := func(loc agentlsp.Location) error {
		if origin := ix.Origin(loc.File); origin != agentlsp.OriginRoot {
			return fmt.Errorf("%s is used %s at %s:%d:%d", oldName, originPlace(origin), loc.File, loc.Line, loc.Column)
		}
		edits = append(edits, agentlsp.Edit{Location: loc, NewText: name})
		return nil
	}
	for _, k := range keys {
		for _, s := range declsByKey[k] {
			if err := add(s.edit); err != nil {
				return nil, err
			}
		}
		for _, u := range r.uses(k, false) {
			if u.edit.Line > 0 {
				if err := add(u.edit); err != nil {
					return nil, err
				}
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
	rows, err := ix.q.Query(`SELECT DISTINCT x.id, f.path, r.ns, r.key, r.fallback, r.unqual FROM php2_links r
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
		impRows, err := ix.q.Query(`SELECT target, sl, sc FROM php2_imports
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
			declRows, err := ix.q.Query(`SELECT kind, name, sl, sc FROM php2_decls
				WHERE facts = ?1 AND ns = ?2 AND lname = ?3
				AND kind IN ('class', 'interface', 'trait', 'enum') AND key != ?4 LIMIT 1`,
				factsID, ns, facts.Fold(newName), oldKey)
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
		dRows, err := ix.q.Query(`SELECT DISTINCT x.id, f.path, d.ns FROM php2_decls d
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

func (ix *Index) renameMemberFamily(r *resolver, seedKeys, seedAliasOwners []string, kind, oldName, name string, opts agentlsp.RenameOptions) (agentlsp.Renaming, error) {
	if !facts.ValidIdent(name) {
		return agentlsp.Renaming{}, fmt.Errorf("invalid PHP identifier %q", name)
	}
	symKind := memberAgentKind(kind)
	if symKind == agentlsp.KindMethod && strings.HasPrefix(oldName, "__") {
		return agentlsp.Renaming{}, fmt.Errorf("cannot rename magic method %s", oldName)
	}
	if facts.ReservedForKind(symKind, "", name) {
		if symKind == agentlsp.KindMethod {
			return agentlsp.Renaming{}, fmt.Errorf("cannot rename method to magic name %s", name)
		}
		return agentlsp.Renaming{}, fmt.Errorf("%q is a reserved name for %s", name, symKind)
	}

	familyKeys, aliasOwners, ambig := r.memberFamily(seedKeys, seedAliasOwners, kind, oldName)
	if r.err != nil {
		return agentlsp.Renaming{}, r.err
	}

	declsByKey := map[string][]keyedSymbol{}
	for _, k := range familyKeys {
		syms, err := ix.rootSymbols(k, "")
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		declsByKey[k] = syms
	}
	for _, owner := range aliasOwners {
		if _, err := ix.rootSymbols(owner, oldName); err != nil {
			return agentlsp.Renaming{}, err
		}
	}
	if ambig.cls != "" {
		label, err := ix.memberLabel(seedKeys, seedAliasOwners, oldName)
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		return agentlsp.Renaming{}, ix.ambiguousClassError(label, ambig)
	}

	sameKey := kind == facts.MemberMethod && facts.Fold(oldName) == facts.Fold(name) || kind != facts.MemberMethod && oldName == name
	if !sameKey {
		label, err := ix.memberLabel(seedKeys, seedAliasOwners, oldName)
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		if err := ix.checkMemberConflicts(r, familyKeys, aliasOwners, declsByKey, kind, oldName, name, label); err != nil {
			return agentlsp.Renaming{}, err
		}
	}

	var edits []agentlsp.Edit
	add := func(loc agentlsp.Location) error {
		if origin := ix.Origin(loc.File); origin != agentlsp.OriginRoot {
			return fmt.Errorf("%s is used %s at %s:%d:%d", oldName, originPlace(origin), loc.File, loc.Line, loc.Column)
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
				src, err := ix.source(s.File)
				if err != nil {
					return agentlsp.Renaming{}, err
				}
				ranges, err := facts.PromotedParamEdits(src, facts.Position{Line: s.Line, Column: s.Column}, name)
				if err != nil {
					return agentlsp.Renaming{}, formatRenameIssue(s.File, err)
				}
				for _, rng := range ranges {
					if err := add(agentlsp.Location{
						File: s.File, Line: rng.Start.Line, Column: rng.Start.Column,
						EndLine: rng.End.Line, EndColumn: rng.End.Column,
					}); err != nil {
						return agentlsp.Renaming{}, err
					}
				}
			}
		}
	}

	for _, k := range familyKeys {
		for _, s := range declsByKey[k] {
			if err := add(s.edit); err != nil {
				return agentlsp.Renaming{}, err
			}
		}
		for _, u := range r.uses(k, false) {
			if u.edit.Line > 0 {
				if err := add(u.edit); err != nil {
					return agentlsp.Renaming{}, err
				}
			}
		}
	}

	lold := facts.Fold(oldName)
	for _, owner := range aliasOwners {
		rows, err := ix.q.Query(`SELECT f.path, t.sl, t.sc, t.el, t.ec FROM php2_trait_aliases t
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
			return agentlsp.Renaming{}, ix.db.Err(err)
		}
	}
	if kind == facts.MemberMethod && len(aliasOwners) > 0 {
		for _, l := range r.traitAliasUses(aliasOwners, oldName) {
			if err := add(l); err != nil {
				return agentlsp.Renaming{}, err
			}
		}
	}

	// Named arguments on resolved constructor calls for promoted properties.
	if len(ctorKeys) > 0 {
		var err error
		edits, err = ix.appendNamedArgEdits(edits, []string{oldName}, name, oldName, func(at place, callee facts.Callee, _ string) bool {
			if callee.Method != "__construct" {
				return false
			}
			rec := callee.Receiver
			rec.StaticAccess = callee.Static
			for _, t := range r.targets(at, facts.MemberMethod, "__construct", rec.String()) {
				if ctorKeys[t] {
					return true
				}
			}
			return false
		})
		if err != nil {
			return agentlsp.Renaming{}, err
		}
	}

	var privateCallers []string
	if len(aliasOwners) == 0 && len(familyKeys) > 0 {
		allPrivate := true
		for _, k := range familyKeys {
			if !r.isPrivate(k) {
				allPrivate = false
				break
			}
		}
		if allPrivate {
			addCaller := func(c string) {
				if !slices.Contains(privateCallers, c) {
					privateCallers = append(privateCallers, c)
				}
			}
			for _, k := range familyKeys {
				_, cls, _ := facts.SplitMemberKey(k)
				addCaller(cls)
				for _, tr := range r.usedTraits(cls) {
					addCaller(tr)
				}
				for _, sub := range r.subtypes(cls, k, true) {
					addCaller(sub)
					for _, tr := range r.usedTraits(sub) {
						addCaller(tr)
					}
				}
			}
		}
	}

	resolved := make(map[agentlsp.Location]bool, len(edits))
	for _, e := range edits {
		resolved[e.Location] = true
	}
	var dynamic []agentlsp.Location
	for _, loc := range r.unresolvedUses(kind, oldName, privateCallers) {
		if !resolved[loc] {
			dynamic = append(dynamic, loc)
		}
	}
	slices.SortFunc(dynamic, compareLocations)
	dynamic = slices.Compact(dynamic)
	if opts.Dynamic {
		for _, loc := range dynamic {
			if err := add(loc); err != nil {
				return agentlsp.Renaming{}, err
			}
		}
	}
	if r.err != nil {
		return agentlsp.Renaming{}, r.err
	}
	return agentlsp.Renaming{Edits: sortCompactEdits(edits), Dynamic: dynamic}, nil
}

type ambigResult struct {
	cls     string
	entries []keyDecl
}

// classAmbiguous reports whether cls has an ambiguous hierarchy for non-test code or for test code looking up spec,
// returning the declarations remaining in the ambiguous view.
func (r *resolver) classAmbiguous(cls string, spec memberSpec) ambigResult {
	if nonTest := r.viewInfo(false, cls, memberSpec{}); nonTest.ambigHier {
		return ambigResult{cls: cls, entries: nonTest.entries}
	}
	if testView := r.viewInfo(true, cls, spec); testView.ambigHier {
		return ambigResult{cls: cls, entries: testView.entries}
	}
	return ambigResult{}
}

// viewRels returns the hierarchy relations of cls across its unambiguous non-test and test views for spec.
func (r *resolver) viewRels(cls string, spec memberSpec) []facts.Relation {
	nonTest := r.viewInfo(false, cls, memberSpec{})
	testView := r.viewInfo(true, cls, spec)
	if !nonTest.ambigHier && len(nonTest.rels) > 0 {
		if !testView.ambigHier && len(testView.rels) > 0 {
			return append(slices.Clone(nonTest.rels), testView.rels...)
		}
		return nonTest.rels
	}
	if !testView.ambigHier {
		return testView.rels
	}
	return nil
}

// firstAmbiguous returns the lexicographically first class-like in classes whose non-test view or test view for spec
// disagrees on hierarchy, or zero when every class in classes has an unambiguous hierarchy.
func (r *resolver) firstAmbiguous(classes []string, spec memberSpec) ambigResult {
	var ambig []ambigResult
	seen := map[string]bool{}
	for _, cls := range classes {
		if seen[cls] {
			continue
		}
		seen[cls] = true
		if res := r.classAmbiguous(cls, spec); res.cls != "" {
			ambig = append(ambig, res)
		}
	}
	if len(ambig) == 0 {
		return ambigResult{}
	}
	slices.SortFunc(ambig, func(a, b ambigResult) int { return strings.Compare(a.cls, b.cls) })
	return ambig[0]
}

// ambiguousHierarchy returns the lexicographically first class-like in cls's upward hierarchy (cls itself via
// declInfo at place when at.path != "", plus its traits, parents and interfaces via views) whose declarations
// disagree on hierarchy, or zero when unambiguous.
func (r *resolver) ambiguousHierarchy(at place, cls string, spec memberSpec) ambigResult {
	var initRels []facts.Relation
	if at.path != "" {
		info := r.declInfo(at, cls, cls, spec)
		if info.ambigHier {
			return ambigResult{cls: cls, entries: info.entries}
		}
		initRels = info.rels
	} else {
		if res := r.classAmbiguous(cls, spec); res.cls != "" {
			return res
		}
		initRels = r.viewRels(cls, spec)
	}
	var queue, seenList []string
	seen := map[string]bool{cls: true}
	enqueueRels := func(rels []facts.Relation) {
		for _, rel := range rels {
			if rel.Kind != facts.RelExtends && rel.Kind != facts.RelImplements && rel.Kind != facts.RelTrait {
				continue
			}
			if !seen[rel.Target] {
				seen[rel.Target] = true
				queue = append(queue, rel.Target)
				seenList = append(seenList, rel.Target)
			}
		}
	}
	enqueueRels(initRels)
	for len(queue) > 0 && r.err == nil {
		cur := queue[0]
		queue = queue[1:]
		if r.classAmbiguous(cur, spec).cls != "" {
			continue
		}
		enqueueRels(r.viewRels(cur, spec))
	}
	return r.firstAmbiguous(seenList, spec)
}

// memberFamily computes the connected component of non-private declarations (and trait alias owners for methods)
// linked through extends/implements/use-trait for the member kind and name, and reports any class-like in that
// family (or trait with a private member used by other classes) whose view declarations disagree on hierarchy.
// Private seed keys stay alone.
func (r *resolver) memberFamily(seedKeys, seedAliasOwners []string, kind, name string) (familyKeys, aliasOwners []string, ambig ambigResult) {
	spec := memberSpec{kind: kind, name: name}
	inFamily := map[string]bool{}
	aliasSet := map[string]bool{}
	expanded := map[string]bool{}
	var queue []string
	var checked []string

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
		_, cls, _ := facts.SplitMemberKey(k)
		if !r.isPrivate(k) {
			enqueue(cls)
		} else if len(r.subtypes(cls, k, true)) > 0 {
			checked = append(checked, cls)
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
		if kind == facts.MemberMethod && r.hasTraitAliasNamed(place{}, cls, name) {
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
		checked = append(checked, cls)
		for _, anc := range r.ancestors(cls, spec) {
			checked = append(checked, anc)
			consider(anc)
		}
		for _, sub := range r.subtypes(cls, "", false) {
			checked = append(checked, sub)
			consider(sub)
			for _, anc := range r.ancestors(sub, spec) {
				checked = append(checked, anc)
				consider(anc)
			}
		}
	}
	return familyKeys, aliasOwners, r.firstAmbiguous(checked, spec)
}

func (ix *Index) memberLabel(seedKeys, seedAliasOwners []string, name string) (string, error) {
	if len(seedKeys) > 0 {
		syms, err := ix.symbols(`d.key = ?`, seedKeys[0])
		if err != nil {
			return "", err
		}
		if len(syms) > 0 && syms[0].Container != "" {
			return syms[0].Container + "::" + name, nil
		}
	}
	if len(seedAliasOwners) > 0 {
		syms, err := ix.symbols(`d.key = ?`, seedAliasOwners[0])
		if err != nil {
			return "", err
		}
		if len(syms) > 0 {
			return syms[0].Name + "::" + name, nil
		}
	}
	return name, nil
}

func (ix *Index) ambiguousClassError(memberLabel string, ambig ambigResult) error {
	syms, err := ix.symbols(`d.key = ?`, ambig.cls)
	if err != nil {
		return err
	}
	if len(ambig.entries) > 0 {
		var filtered []keyedSymbol
		for _, s := range syms {
			if hasDeclFile(ambig.entries, s.root, s.rel) {
				filtered = append(filtered, s)
			}
		}
		if len(filtered) > 0 {
			syms = filtered
		}
	}
	if len(syms) == 0 {
		return fmt.Errorf("%s: the class %s has several declarations", memberLabel, facts.Qualified(ambig.cls))
	}
	locs := make([]string, len(syms))
	for i, s := range syms {
		locs[i] = fmt.Sprintf("%s:%d:%d", s.File, s.Line, s.Column)
	}
	where := strings.Join(locs, ", ")
	if len(locs) >= 2 {
		where = strings.Join(locs[:len(locs)-1], ", ") + " and " + locs[len(locs)-1]
	}
	return fmt.Errorf("%s: the %s %s has several declarations, at %s", memberLabel, syms[0].Kind, syms[0].Name, where)
}

// usedTraits returns all traits used by cls, directly or through nested traits.
func (r *resolver) usedTraits(cls string) []string {
	var out []string
	queue := []string{cls}
	seen := map[string]bool{cls: true}
	for len(queue) > 0 && r.err == nil {
		cur := queue[0]
		queue = queue[1:]
		for _, rel := range r.rels(cur) {
			if rel.Kind != facts.RelTrait || seen[rel.Target] {
				continue
			}
			seen[rel.Target] = true
			out = append(out, rel.Target)
			queue = append(queue, rel.Target)
		}
	}
	return out
}

// ancestors returns all class-likes reachable from cls via extends, implements, or use-trait.
func (r *resolver) ancestors(cls string, spec memberSpec) []string {
	var out []string
	queue := []string{cls}
	seen := map[string]bool{cls: true}
	for len(queue) > 0 && r.err == nil {
		cur := queue[0]
		queue = queue[1:]
		for _, rel := range r.viewRels(cur, spec) {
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

func (r *resolver) hasTraitAliasNamed(at place, cls, name string) bool {
	lname := facts.Fold(name)
	for _, rel := range r.declInfo(at, cls, cls, memberSpec{kind: facts.MemberMethod, name: name}).rels {
		if rel.Kind != facts.RelTraitAlias {
			continue
		}
		if alias, _, _ := facts.ParseTraitAlias(rel.Target); alias == lname {
			return true
		}
	}
	return false
}

func (ix *Index) checkMemberConflicts(r *resolver, familyKeys, aliasOwners []string, declsByKey map[string][]keyedSymbol, kind, oldName, newName, label string) error {
	checked := map[declRef]bool{}
	oldSpec := memberSpec{kind: kind, name: oldName}
	newSpec := memberSpec{kind: kind, name: newName}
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
	checkAliasConflict := func(at place, cls string) error {
		if kind != facts.MemberMethod || !r.hasTraitAliasNamed(at, cls, newName) {
			return nil
		}
		var p string
		var sl, sc int
		err := ix.q.QueryRow(`SELECT f.path, t.sl, t.sc FROM php2_trait_aliases t
			JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
			WHERE t.class = ?1 AND t.lalias = ?2 AND x.salt = ?3 AND f.root IN (?4, ?5) LIMIT 1`,
			cls, facts.Fold(newName), ix.salt, ix.root, ix.stubs).Scan(&p, &sl, &sc)
		if err == nil {
			return fmt.Errorf("would conflict with trait alias %s at %s:%d:%d", newName, ix.path(p), sl, sc)
		}
		return fmt.Errorf("would conflict with trait alias %s on %s", newName, facts.Qualified(cls))
	}

	checkOne := func(at place, cls string, privateMember bool) error {
		ref := declRef{path: at.path, key: cls}
		if checked[ref] {
			return nil
		}
		checked[ref] = true
		if ambig := r.ambiguousHierarchy(at, cls, oldSpec); ambig.cls != "" {
			return ix.ambiguousClassError(label, ambig)
		}
		if ambig := r.ambiguousHierarchy(at, cls, newSpec); ambig.cls != "" {
			return ix.ambiguousClassError(label, ambig)
		}
		if err := checkAliasConflict(at, cls); err != nil {
			return err
		}
		if conflictKey := facts.MemberKey(kind, cls, newName); r.isDeclared(conflictKey) {
			return reportKey(conflictKey)
		}
		if conflictKey := r.member(at, cls, kind, newName, cls, false, false, facts.ScopeClass, map[string]bool{}); conflictKey != "" {
			return reportKey(conflictKey)
		}
		if privateMember {
			// A private member in a trait still collides with a member of the same name in a class using the trait.
			for _, sub := range r.subtypes(cls, "", true) {
				if ambig := r.ambiguousHierarchy(place{}, sub, oldSpec); ambig.cls != "" {
					return ix.ambiguousClassError(label, ambig)
				}
				if ambig := r.ambiguousHierarchy(place{}, sub, newSpec); ambig.cls != "" {
					return ix.ambiguousClassError(label, ambig)
				}
				if err := checkAliasConflict(place{}, sub); err != nil {
					return err
				}
				if conflictKey := facts.MemberKey(kind, sub, newName); r.isDeclared(conflictKey) {
					return reportKey(conflictKey)
				}
			}
			return nil
		}
		for _, sub := range r.subtypes(cls, "", false) {
			if ambig := r.ambiguousHierarchy(place{}, sub, oldSpec); ambig.cls != "" {
				return ix.ambiguousClassError(label, ambig)
			}
			if ambig := r.ambiguousHierarchy(place{}, sub, newSpec); ambig.cls != "" {
				return ix.ambiguousClassError(label, ambig)
			}
			if err := checkAliasConflict(place{}, sub); err != nil {
				return err
			}
			if conflictKey := facts.MemberKey(kind, sub, newName); r.isDeclared(conflictKey) {
				return reportKey(conflictKey)
			}
			for _, subAt := range []place{{view: viewNonTest}, {view: viewTest}} {
				if conflictKey := r.member(subAt, sub, kind, newName, "", false, false, facts.ScopeClass, map[string]bool{}); conflictKey != "" && !r.isPrivate(conflictKey) {
					return reportKey(conflictKey)
				}
			}
		}
		return nil
	}

	for _, k := range familyKeys {
		_, cls, _ := facts.SplitMemberKey(k)
		priv := r.isPrivate(k)
		if syms := declsByKey[k]; len(syms) > 0 {
			for _, s := range syms {
				if err := checkOne(place{facts: s.facts, path: s.rel}, cls, priv); err != nil {
					return err
				}
			}
			continue
		}
		if err := checkOne(place{}, cls, priv); err != nil {
			return err
		}
	}
	for _, owner := range aliasOwners {
		if err := checkOne(place{}, owner, false); err != nil {
			return err
		}
	}
	return r.err
}

// traitAliasAt returns the class keys and alias name when pos stands on a trait alias identifier (`foo as bar`).
func (ix *Index) traitAliasAt(rel string, pos agentlsp.Position) ([]string, string, error) {
	rows, err := ix.q.Query(`SELECT t.class, t.alias FROM php2_files f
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
		facts          int64
		name, receiver string
	}
	var sites []siteRow
	rows, err := ix.q.Query(`SELECT x.id, t.name, t.receiver FROM php2_files f
		JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_members t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3 AND t.kind = ?4
		AND (t.sl, t.sc) <= (?5, ?6) AND (?5, ?6) <= (t.el, t.ec)`,
		ix.salt, ix.root, rel, facts.MemberMethod, pos.Line, pos.Column)
	if err := scanRows(rows, err, func() error {
		var s siteRow
		if err := rows.Scan(&s.facts, &s.name, &s.receiver); err != nil {
			return err
		}
		sites = append(sites, s)
		return nil
	}); err != nil {
		return nil, "", ix.db.Err(err)
	}
	cRows, err := ix.q.Query(`SELECT x.id, t.callee, t.arg_pos, t.arg_name, t.form, t.name, t.receiver FROM php2_files f
		JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_candidates t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3 AND t.kind != ?4
		AND (t.sl, t.sc) <= (?5, ?6) AND (?5, ?6) <= (t.el, t.ec)`,
		ix.salt, ix.root, rel, facts.CandFunc, pos.Line, pos.Column)
	type candSite struct {
		facts                           int64
		callee, argName, name, receiver string
		argPos, form                    int
	}
	var cands []candSite
	if err := scanRows(cRows, err, func() error {
		var c candSite
		if err := cRows.Scan(&c.facts, &c.callee, &c.argPos, &c.argName, &c.form, &c.name, &c.receiver); err != nil {
			return err
		}
		cands = append(cands, c)
		return nil
	}); err != nil {
		return nil, "", ix.db.Err(err)
	}
	for _, c := range cands {
		if r.isCallableArg(place{facts: c.facts, path: rel}, c.callee, c.argPos, c.argName, c.form) {
			sites = append(sites, siteRow{facts: c.facts, name: c.name, receiver: c.receiver})
		}
	}

	var owners []string
	var aliasName string
	for _, s := range sites {
		if facts.Fold(s.name) == facts.Fold(origName) {
			continue
		}
		at := place{facts: s.facts, path: rel}
		rec := facts.ParseReceiver(s.receiver)
		viaExtends := rec.Parent && len(rec.Steps) == 0
		caller := r.effectiveCaller(at, rec)
		for _, cls := range r.classes(at, s.receiver) {
			mKey, owner := r.memberOwner(at, cls, facts.MemberMethod, s.name, caller, viaExtends, !rec.StaticAccess, rec.MemberScope, map[string]bool{})
			if mKey == "" || owner == "" {
				continue
			}
			_, _, targetName := facts.SplitMemberKey(mKey)
			if facts.Fold(targetName) == facts.Fold(s.name) {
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
		if r.hasTraitAliasNamed(place{}, cur, aliasName) {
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
func (r *resolver) usesTraitAlias(at place, rawReceiver, ownerClass, aliasName string) bool {
	if rawReceiver == "" {
		return false
	}
	rec := facts.ParseReceiver(rawReceiver)
	viaExtends := rec.Parent && len(rec.Steps) == 0
	caller := r.effectiveCaller(at, rec)
	for _, cls := range r.classes(at, rawReceiver) {
		mKey, owner := r.memberOwner(at, cls, facts.MemberMethod, aliasName, caller, viaExtends, !rec.StaticAccess, rec.MemberScope, map[string]bool{})
		if mKey == "" || owner == "" {
			continue
		}
		_, _, targetName := facts.SplitMemberKey(mKey)
		if facts.Fold(targetName) == facts.Fold(aliasName) {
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
	if err := ix.q.QueryRow(`SELECT EXISTS (SELECT 1 `+file+` JOIN php2_namespaces t ON t.facts = x.id WHERE `+at+`)`,
		ix.salt, ix.root, rel, pos.Line, pos.Column).Scan(&exists); err != nil {
		return false, ix.db.Err(err)
	}
	if exists {
		return true, nil
	}
	// Check if pos is on a `use Foo\Bar;` or `use Foo\Bar as B;` where Foo\Bar is a known namespace prefix.
	var candidates []string
	rows, err := ix.q.Query(`SELECT t.key `+file+` JOIN php2_links t ON t.facts = x.id WHERE `+at+`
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
			err := ix.q.QueryRow(`SELECT EXISTS (SELECT 1 FROM php2_decls d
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

// traitAliasUses returns member accesses and callback arguments calling method oldName through any trait alias in
// aliasOwners.
func (r *resolver) traitAliasUses(aliasOwners []string, oldName string) []agentlsp.Location {
	lold := facts.Fold(oldName)
	var out []agentlsp.Location
	matchesOwner := func(at place, receiver string) bool {
		for _, owner := range aliasOwners {
			if r.usesTraitAlias(at, receiver, owner, oldName) {
				return true
			}
		}
		return false
	}

	for _, a := range r.memberRows(facts.MemberMethod, oldName, []string{lold}) {
		if matchesOwner(place{facts: a.facts, path: a.path}, a.receiver) {
			out = append(out, a.at)
		}
	}

	type candRow struct {
		facts                     int64
		path                      string
		callee, argName, receiver string
		argPos, form              int
		at                        agentlsp.Location
	}
	var cands []candRow
	cRows, err := r.ix.q.Query(`SELECT x.id, f.path, t.callee, t.arg_pos, t.arg_name, t.form, t.receiver,
		t.esl, t.esc, t.eel, t.eec
		FROM php2_candidates t JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
		WHERE t.lname = ?1 AND t.kind != ?2 AND x.salt = ?3 AND f.root = ?4`,
		lold, facts.CandFunc, r.ix.salt, r.ix.root)
	r.fail(scanRows(cRows, err, func() error {
		var c candRow
		l := &c.at
		if err := cRows.Scan(&c.facts, &c.path, &c.callee, &c.argPos, &c.argName, &c.form, &c.receiver,
			&l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
			return err
		}
		l.File = r.ix.path(c.path)
		cands = append(cands, c)
		return nil
	}))
	for _, c := range cands {
		at := place{facts: c.facts, path: c.path}
		if r.isCallableArg(at, c.callee, c.argPos, c.argName, c.form) && matchesOwner(at, c.receiver) {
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

func formatRenameIssue(file string, err error) error {
	var issue *facts.RenameIssueError
	if errors.As(err, &issue) {
		return fmt.Errorf("%s at %s:%d:%d", issue.Msg, file, issue.Pos.Line, issue.Pos.Column)
	}
	return err
}

func (ix *Index) fileSum(path string) (string, [sha256.Size]byte, bool) {
	rel, ok := ix.rel(path)
	if !ok {
		return "", [sha256.Size]byte{}, false
	}
	sum, ok := ix.sums[rel]
	return rel, sum, ok
}

func (ix *Index) editSums(edits []agentlsp.Edit) (map[string][sha256.Size]byte, error) {
	if len(edits) == 0 {
		return nil, nil
	}
	sums := make(map[string][sha256.Size]byte)
	for _, e := range edits {
		if _, seen := sums[e.File]; seen {
			continue
		}
		rel, want, ok := ix.fileSum(e.File)
		if !ok {
			return nil, fmt.Errorf("file changed since Open at %s", e.File)
		}
		var hash []byte
		err := ix.q.QueryRow(`SELECT hash FROM php2_files WHERE root = ?1 AND path = ?2`, ix.root, rel).Scan(&hash)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("file changed since Open at %s", e.File)
		}
		if err != nil {
			return nil, ix.db.Err(err)
		}
		if !bytes.Equal(hash, want[:]) {
			return nil, fmt.Errorf("file changed since Open at %s", e.File)
		}
		sums[e.File] = want
	}
	return sums, nil
}

// source reads path from disk and checks that its SHA-256 matches the content recorded at Open.
func (ix *Index) source(path string) ([]byte, error) {
	_, want, ok := ix.fileSum(path)
	if !ok {
		return nil, fmt.Errorf("file changed since Open at %s", path)
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if sha256.Sum256(src) != want {
		return nil, fmt.Errorf("file changed since Open at %s", path)
	}
	return src, nil
}

func (ix *Index) varFileFor(cache map[string]*facts.VarFile, file string) (*facts.VarFile, error) {
	if vf, ok := cache[file]; ok {
		return vf, nil
	}
	src, err := ix.source(file)
	if err != nil {
		return nil, err
	}
	vf, err := facts.ParseVarFile(src)
	if err != nil {
		return nil, formatRenameIssue(file, err)
	}
	cache[file] = vf
	return vf, nil
}

// originPlace names a non-root origin for Rename refusal errors.
func originPlace(o agentlsp.Origin) string {
	switch o {
	case agentlsp.OriginVendor:
		return "in vendor code"
	case agentlsp.OriginStd:
		return "in the PHP stubs"
	default:
		return "outside the root"
	}
}

// rootSymbols returns all declarations of key, or an error with location if any declaration is not in the root.
func (ix *Index) rootSymbols(key, label string) ([]keyedSymbol, error) {
	syms, err := ix.symbols(`d.key = ?`, key)
	if err != nil {
		return nil, err
	}
	for _, s := range syms {
		if s.Origin != agentlsp.OriginRoot {
			who := label
			if who == "" {
				who = s.Name
			}
			return nil, fmt.Errorf("%s is declared %s at %s:%d:%d",
				who, originPlace(s.Origin), s.File, s.Line, s.Column)
		}
	}
	return syms, nil
}

// appendNamedArgEdits finds all named argument locations under the root matching names and match, rejects any not in
// the root, and appends their rename edits.
func (ix *Index) appendNamedArgEdits(edits []agentlsp.Edit, names []string, newName, label string, match func(at place, callee facts.Callee, name string) bool) ([]agentlsp.Edit, error) {
	for _, argName := range names {
		type namedRow struct {
			facts  int64
			path   string
			callee string
			at     agentlsp.Location
		}
		var rowsData []namedRow
		rows, err := ix.q.Query(`SELECT x.id, f.path, t.callee, t.sl, t.sc, t.el, t.ec FROM php2_named_args t
			JOIN php2_facts x ON x.id = t.facts JOIN php2_files f ON f.hash = x.hash
			WHERE t.name = ?1 AND x.salt = ?2 AND f.root = ?3`, argName, ix.salt, ix.root)
		if err := scanRows(rows, err, func() error {
			var nr namedRow
			l := &nr.at
			if err := rows.Scan(&nr.facts, &nr.path, &nr.callee, &l.Line, &l.Column, &l.EndLine, &l.EndColumn); err != nil {
				return err
			}
			l.File = ix.path(nr.path)
			rowsData = append(rowsData, nr)
			return nil
		}); err != nil {
			return nil, ix.db.Err(err)
		}
		for _, nr := range rowsData {
			if !match(place{facts: nr.facts, path: nr.path}, facts.ParseCallee(nr.callee), argName) {
				continue
			}
			if origin := ix.Origin(nr.at.File); origin != agentlsp.OriginRoot {
				return nil, fmt.Errorf("%s is used %s at %s:%d:%d",
					label, originPlace(origin), nr.at.File, nr.at.Line, nr.at.Column)
			}
			edits = append(edits, agentlsp.Edit{Location: nr.at, NewText: newName})
		}
	}
	return edits, nil
}

func (ix *Index) declKeyAt(rel string, pos facts.Position) (string, error) {
	var key string
	err := ix.q.QueryRow(`SELECT d.key FROM php2_files f
		JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_decls d ON d.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3 AND d.sl = ?4 AND d.sc = ?5 AND substr(d.key, 1, 3) != 'c:~' LIMIT 1`,
		ix.salt, ix.root, rel, pos.Line, pos.Column).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return key, ix.db.Err(err)
}

func (ix *Index) renamePromotedAt(r *resolver, file string, propPos facts.Position, oldName, newName string, opts agentlsp.RenameOptions) (agentlsp.Renaming, error) {
	propKeys, err := ix.symbolAt(agentlsp.Position{File: file, Line: propPos.Line, Column: propPos.Column}, r, true)
	if err != nil {
		return agentlsp.Renaming{}, err
	}
	if len(propKeys) == 0 {
		return agentlsp.Renaming{}, fmt.Errorf("promoted constructor parameter not found at %s:%d:%d", file, propPos.Line, propPos.Column)
	}
	return ix.renameMemberFamily(r, propKeys, nil, facts.MemberProperty, oldName, newName, opts)
}

// renameNamedArgAt handles Rename when pos stands on a named call argument (`f(x: 1)`, `$o->m(x: 1)`,
// `new C(x: 1)`, `#[Attr(x: 1)]`).
func (ix *Index) renameNamedArgAt(r *resolver, rel string, pos agentlsp.Position, name string, opts agentlsp.RenameOptions) (agentlsp.Renaming, bool, error) {
	type argRow struct {
		facts        int64
		callee, name string
	}
	var found []argRow
	rows, err := ix.q.Query(`SELECT x.id, t.callee, t.name FROM php2_files f
		JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1
		JOIN php2_named_args t ON t.facts = x.id
		WHERE f.root = ?2 AND f.path = ?3 AND (t.sl, t.sc) <= (?4, ?5) AND (?4, ?5) <= (t.el, t.ec)`,
		ix.salt, ix.root, rel, pos.Line, pos.Column)
	if err := scanRows(rows, err, func() error {
		var a argRow
		if err := rows.Scan(&a.facts, &a.callee, &a.name); err != nil {
			return err
		}
		found = append(found, a)
		return nil
	}); err != nil {
		return agentlsp.Renaming{}, false, ix.db.Err(err)
	}
	if len(found) == 0 {
		return agentlsp.Renaming{}, false, nil
	}

	varFiles := map[string]*facts.VarFile{}
	for _, a := range found {
		callee := facts.ParseCallee(a.callee)
		var targetKeys []string
		isMethod := callee.Method != ""
		if !isMethod {
			if callee.Func == "" {
				continue
			}
			fn := callee.Func
			if !r.isDeclared(fn) && callee.Fallback != "" {
				fn = callee.Fallback
			}
			targetKeys = []string{fn}
		} else {
			rec := callee.Receiver
			rec.StaticAccess = callee.Static
			targetKeys = r.targets(place{facts: a.facts, path: rel}, facts.MemberMethod, callee.Method, rec.String())
		}
		if r.err != nil {
			return agentlsp.Renaming{}, true, r.err
		}
		if len(targetKeys) == 0 {
			continue
		}

		var merged []agentlsp.Edit
		var mergedDyn []agentlsp.Location
		resolved := false
		for _, key := range targetKeys {
			syms, err := ix.symbols(`d.key = ?`, key)
			if err != nil {
				return agentlsp.Renaming{}, true, err
			}
			if len(syms) == 0 {
				continue
			}
			resolved = true
			if !facts.ValidIdent(name) {
				return agentlsp.Renaming{}, true, fmt.Errorf("invalid PHP identifier %q", name)
			}
			if _, err := ix.rootSymbols(key, ""); err != nil {
				return agentlsp.Renaming{}, true, err
			}
			vf, err := ix.varFileFor(varFiles, syms[0].File)
			if err != nil {
				return agentlsp.Renaming{}, true, err
			}
			pd, ok := vf.ParamByName(facts.Position{Line: syms[0].Line, Column: syms[0].Column}, a.name)
			if !ok || pd.Variadic {
				continue
			}
			var edits []agentlsp.Edit
			switch {
			case pd.Promoted:
				ren, err := ix.renamePromotedAt(r, syms[0].File, pd.PropPos, pd.Name, name, opts)
				if err != nil {
					return agentlsp.Renaming{}, true, err
				}
				edits = ren.Edits
				mergedDyn = append(mergedDyn, ren.Dynamic...)
			case isMethod:
				edits, err = ix.renameMethodParam(r, key, pd.Pos, name, varFiles)
			default:
				edits, err = ix.renameFuncParam(r, key, pd.Pos, name, varFiles)
			}
			if err != nil {
				return agentlsp.Renaming{}, true, err
			}
			merged = append(merged, edits...)
		}
		if resolved {
			slices.SortFunc(mergedDyn, compareLocations)
			mergedDyn = slices.Compact(mergedDyn)
			return agentlsp.Renaming{Edits: sortCompactEdits(merged), Dynamic: mergedDyn}, true, nil
		}
	}
	return agentlsp.Renaming{}, false, nil
}

// renameVarAt parses the file at pos on demand (writing nothing to the cache) and renames the local variable or
// parameter standing at pos.
func (ix *Index) renameVarAt(r *resolver, rel string, pos agentlsp.Position, name string, opts agentlsp.RenameOptions) (agentlsp.Renaming, error) {
	if _, indexed := ix.sums[rel]; !indexed {
		return agentlsp.Renaming{}, nil
	}
	varFiles := map[string]*facts.VarFile{}
	vf, err := ix.varFileFor(varFiles, pos.File)
	if err != nil {
		return agentlsp.Renaming{}, err
	}
	target, err := vf.VarAt(facts.Position{Line: pos.Line, Column: pos.Column})
	if err != nil {
		return agentlsp.Renaming{}, formatRenameIssue(pos.File, err)
	}
	if target.Kind == facts.VarNone {
		return agentlsp.Renaming{}, nil
	}
	if !facts.ValidIdent(name) {
		return agentlsp.Renaming{}, fmt.Errorf("invalid PHP identifier %q", name)
	}
	if origin := ix.Origin(pos.File); origin != agentlsp.OriginRoot {
		return agentlsp.Renaming{}, fmt.Errorf("$%s is declared %s at %s:%d:%d",
			target.Name, originPlace(origin), pos.File, target.Pos.Line, target.Pos.Column)
	}

	switch target.Kind {
	case facts.VarPromotedParam:
		return ix.renamePromotedAt(r, pos.File, target.PropPos, target.Name, name, opts)

	case facts.VarLocal, facts.VarClosureParam:
		ranges, err := target.Edits(name)
		if err != nil {
			return agentlsp.Renaming{}, formatRenameIssue(pos.File, err)
		}
		return agentlsp.Renaming{Edits: sortCompactEdits(appendRangeEdits(nil, pos.File, ranges, name))}, nil

	case facts.VarFuncParam:
		funcKey, err := ix.declKeyAt(rel, target.DeclPos)
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		if funcKey == "" {
			return agentlsp.Renaming{}, fmt.Errorf("function declaration not found (file changed since Open) at %s:%d:%d",
				pos.File, target.DeclPos.Line, target.DeclPos.Column)
		}
		edits, err := ix.renameFuncParam(r, funcKey, target.ParamPos, name, varFiles)
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		return agentlsp.Renaming{Edits: edits}, nil

	case facts.VarMethodParam:
		mKey, err := ix.declKeyAt(rel, target.DeclPos)
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		if mKey == "" {
			return agentlsp.Renaming{}, fmt.Errorf("method declaration not found (file changed since Open) at %s:%d:%d",
				pos.File, target.DeclPos.Line, target.DeclPos.Column)
		}
		edits, err := ix.renameMethodParam(r, mKey, target.ParamPos, name, varFiles)
		if err != nil {
			return agentlsp.Renaming{}, err
		}
		return agentlsp.Renaming{Edits: edits}, nil
	}
	return agentlsp.Renaming{}, nil
}

func appendRangeEdits(edits []agentlsp.Edit, file string, ranges []facts.Range, newName string) []agentlsp.Edit {
	for _, rng := range ranges {
		edits = append(edits, agentlsp.Edit{
			Location: agentlsp.Location{
				File: file, Line: rng.Start.Line, Column: rng.Start.Column,
				EndLine: rng.End.Line, EndColumn: rng.End.Column,
			},
			NewText: newName,
		})
	}
	return edits
}

func (ix *Index) renameFuncParam(r *resolver, funcKey string, paramPos int, name string, varFiles map[string]*facts.VarFile) ([]agentlsp.Edit, error) {
	syms, err := ix.rootSymbols(funcKey, "")
	if err != nil {
		return nil, err
	}
	if len(syms) == 0 {
		return nil, nil
	}

	var edits []agentlsp.Edit
	var oldNames []string
	for _, s := range syms {
		vf, err := ix.varFileFor(varFiles, s.File)
		if err != nil {
			return nil, err
		}
		oldName, variadic, ranges, err := vf.DeclParamEdits(facts.Position{Line: s.Line, Column: s.Column}, paramPos, name)
		if err != nil {
			return nil, formatRenameIssue(s.File, err)
		}
		edits = appendRangeEdits(edits, s.File, ranges, name)
		if oldName != "" && !variadic && !slices.Contains(oldNames, oldName) {
			oldNames = append(oldNames, oldName)
		}
	}

	if len(oldNames) > 0 {
		edits, err = ix.appendNamedArgEdits(edits, oldNames, name, "parameter", func(_ place, callee facts.Callee, _ string) bool {
			if callee.Method != "" || callee.Func == "" {
				return false
			}
			fn := callee.Func
			if !r.isDeclared(fn) && callee.Fallback != "" {
				fn = callee.Fallback
			}
			return fn == funcKey
		})
		if err != nil {
			return nil, err
		}
	}
	return sortCompactEdits(edits), r.err
}

func (ix *Index) renameMethodParam(r *resolver, mKey string, paramPos int, name string, varFiles map[string]*facts.VarFile) ([]agentlsp.Edit, error) {
	_, _, methodName := facts.SplitMemberKey(mKey)
	var familyKeys []string
	var ambig ambigResult
	if facts.Fold(methodName) == "__construct" {
		familyKeys = r.ctorFamily(mKey)
		if !r.isPrivate(mKey) {
			classes := make([]string, 0, len(familyKeys))
			for _, k := range familyKeys {
				_, cls, _ := facts.SplitMemberKey(k)
				classes = append(classes, cls)
			}
			ambig = r.firstAmbiguous(classes, memberSpec{kind: facts.MemberMethod, name: "__construct"})
		}
	} else {
		familyKeys, _, ambig = r.memberFamily([]string{mKey}, nil, facts.MemberMethod, methodName)
	}
	if r.err != nil {
		return nil, r.err
	}

	declsByKey := map[string][]keyedSymbol{}
	for _, k := range familyKeys {
		syms, err := ix.rootSymbols(k, "")
		if err != nil {
			return nil, err
		}
		declsByKey[k] = syms
	}
	if ambig.cls != "" {
		displayName := methodName
		if syms := declsByKey[mKey]; len(syms) > 0 {
			displayName = syms[0].Name
		}
		label, err := ix.memberLabel([]string{mKey}, nil, displayName)
		if err != nil {
			return nil, err
		}
		return nil, ix.ambiguousClassError(label, ambig)
	}

	var edits []agentlsp.Edit
	oldNamesByKey := map[string][]string{}
	var allOldNames []string
	for _, k := range familyKeys {
		for _, s := range declsByKey[k] {
			vf, err := ix.varFileFor(varFiles, s.File)
			if err != nil {
				return nil, err
			}
			oldName, variadic, ranges, err := vf.DeclParamEdits(facts.Position{Line: s.Line, Column: s.Column}, paramPos, name)
			if err != nil {
				return nil, formatRenameIssue(s.File, err)
			}
			edits = appendRangeEdits(edits, s.File, ranges, name)
			if oldName != "" && !variadic {
				if !slices.Contains(oldNamesByKey[k], oldName) {
					oldNamesByKey[k] = append(oldNamesByKey[k], oldName)
				}
				if !slices.Contains(allOldNames, oldName) {
					allOldNames = append(allOldNames, oldName)
				}
			}
		}
	}

	if len(allOldNames) > 0 {
		var err error
		edits, err = ix.appendNamedArgEdits(edits, allOldNames, name, "parameter", func(at place, callee facts.Callee, argName string) bool {
			if callee.Method == "" {
				return false
			}
			rec := callee.Receiver
			rec.StaticAccess = callee.Static
			for _, t := range r.targets(at, facts.MemberMethod, callee.Method, rec.String()) {
				if slices.Contains(oldNamesByKey[t], argName) {
					return true
				}
			}
			return false
		})
		if err != nil {
			return nil, err
		}
	}
	return sortCompactEdits(edits), r.err
}

// ctorFamily computes the connected component of non-private __construct declarations linked by an abstract
// (interface or abstract class) __construct contract. Concrete constructors without an abstract __construct
// contract are exempt from LSP signature compatibility in PHP and stay alone.
func (r *resolver) ctorFamily(seedKey string) []string {
	if r.isPrivate(seedKey) {
		return []string{seedKey}
	}
	_, seedCls, _ := facts.SplitMemberKey(seedKey)
	inFamily := map[string]bool{seedKey: true}
	family := []string{seedKey}
	expanded := map[string]bool{}
	var queue []string

	enqueueAbstract := func(cls string) {
		if !expanded[cls] {
			expanded[cls] = true
			queue = append(queue, cls)
		}
	}
	addMember := func(cls string) string {
		k := facts.MemberKey(facts.MemberMethod, cls, "__construct")
		if !r.isDeclared(k) || r.isPrivate(k) {
			return ""
		}
		if !inFamily[k] {
			inFamily[k] = true
			family = append(family, k)
		}
		return k
	}

	ctorSpec := memberSpec{kind: facts.MemberMethod, name: "__construct"}
	if r.isAbstract(seedKey) {
		enqueueAbstract(seedCls)
	}
	for _, anc := range r.ancestors(seedCls, ctorSpec) {
		k := facts.MemberKey(facts.MemberMethod, anc, "__construct")
		if r.isDeclared(k) && !r.isPrivate(k) && r.isAbstract(k) {
			addMember(anc)
			enqueueAbstract(anc)
		}
	}
	for len(queue) > 0 && r.err == nil {
		absCls := queue[0]
		queue = queue[1:]
		for _, sub := range r.subtypes(absCls, "", false) {
			if k := addMember(sub); k != "" && r.isAbstract(k) {
				enqueueAbstract(sub)
			}
			for _, anc := range r.ancestors(sub, ctorSpec) {
				k := facts.MemberKey(facts.MemberMethod, anc, "__construct")
				if r.isDeclared(k) && !r.isPrivate(k) && r.isAbstract(k) {
					addMember(anc)
					enqueueAbstract(anc)
				}
			}
		}
	}
	return family
}
