// Package php answers questions about the .php files under a root: the declarations of classes, interfaces, traits,
// enums, functions, constants, methods, properties and class constants, the places that name them, and the
// class-likes and members that implement or override them. The facts of a file live in the cache database of the
// user under the hash of its content, so roots and worktrees with the same files share them; a root keeps only its
// map «path → hash». The standard library is the phpstorm-stubs the binary embeds (stubs/STUBS.md). The rules are
// those of docs/adr/0001-workspace-index-on-disk.md.
package php

import (
	"cmp"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/internal/cachedb"
	"github.com/hakastein/agent-lsp/internal/position"
	"github.com/hakastein/agent-lsp/php/internal/facts"
)

// rules names the rules by which facts are extracted from a file and resolved. An incompatible change of them gets
// a new name; an incompatible change of the tables gets new tables (php3_…).
const rules = "php2 rules 10"

// parserModule is the module of the PHP parser; the binary may be linked with a module that replaces it.
const parserModule = "github.com/VKCOM/php-parser"

// salt enters the key of the facts of every file: the rules and the parser the binary is linked with. Facts that
// another build extracted are never read.
func salt() ([]byte, error) {
	sum, err := parserSum()
	if err != nil {
		return nil, err
	}
	s := sha256.Sum256(append([]byte(rules+"\x00"), sum[:]...))
	return s[:16], nil
}

// parserSum names the parser the binary is linked with: the sha256 of its module path and version. A binary that
// does not record a version of that module, as with a parser from a local directory or in a test binary, is named
// by the binary file itself.
func parserSum() ([sha256.Size]byte, error) {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path != parserModule {
				continue
			}
			if dep.Replace != nil {
				dep = dep.Replace
			}
			if dep.Version != "" && dep.Version != "(devel)" {
				return sha256.Sum256([]byte(dep.Path + "@" + dep.Version)), nil
			}
		}
	}
	return executableSum()
}

// executableSum is the sha256 of the running binary. On Linux it reads /proc/self/exe, the file the process runs even
// when another file has replaced it at its path since; elsewhere it reads the file at the path the process started
// from.
func executableSum() ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	exe := "/proc/self/exe"
	if runtime.GOOS != "linux" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return sum, err
		}
	}
	f, err := os.Open(exe)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return sum, err
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

// schema holds the PHP tables of the cache database.
//
// php2_files is the map «path → sha256 of the content» of each root, with the size and the modification time the
// file was hashed at: a file whose size and time are the same is not read again. The stubs are a root of their own.
// php2_facts names the facts of a content extracted by a salt; php2_decls, php2_relations, php2_params,
// php2_param_conds, php2_links, php2_prefixes, php2_members, php2_candidates, php2_imports, php2_namespaces,
// php2_ns_names, php2_trait_aliases and php2_named_args are those facts, deleted with their row of php2_facts.
const schema = `
CREATE TABLE IF NOT EXISTS php2_files (
	root TEXT NOT NULL, path TEXT NOT NULL, size INTEGER NOT NULL, mtime INTEGER NOT NULL, hash BLOB NOT NULL,
	used INTEGER NOT NULL, PRIMARY KEY (root, path)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS php2_files_hash ON php2_files (hash);
CREATE INDEX IF NOT EXISTS php2_files_used ON php2_files (used);
CREATE TABLE IF NOT EXISTS php2_facts (
	id INTEGER PRIMARY KEY, hash BLOB NOT NULL, salt BLOB NOT NULL, used INTEGER NOT NULL, UNIQUE (hash, salt));
CREATE INDEX IF NOT EXISTS php2_facts_used ON php2_facts (used);
CREATE TABLE IF NOT EXISTS php2_decls (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	key TEXT NOT NULL, lname TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL, container TEXT NOT NULL,
	ns INTEGER NOT NULL,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL, el INTEGER NOT NULL, ec INTEGER NOT NULL,
	esl INTEGER NOT NULL, esc INTEGER NOT NULL, eel INTEGER NOT NULL, eec INTEGER NOT NULL,
	rsl INTEGER NOT NULL, rsc INTEGER NOT NULL, rel INTEGER NOT NULL, rec INTEGER NOT NULL,
	signature TEXT NOT NULL, doc TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS php2_decls_facts ON php2_decls (facts);
CREATE INDEX IF NOT EXISTS php2_decls_key ON php2_decls (key);
CREATE INDEX IF NOT EXISTS php2_decls_lname ON php2_decls (lname);
CREATE TABLE IF NOT EXISTS php2_links (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	key TEXT NOT NULL, fallback TEXT NOT NULL,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL, el INTEGER NOT NULL, ec INTEGER NOT NULL,
	esl INTEGER NOT NULL, esc INTEGER NOT NULL, eel INTEGER NOT NULL, eec INTEGER NOT NULL,
	unqual INTEGER NOT NULL, ns INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS php2_links_facts ON php2_links (facts, sl);
CREATE INDEX IF NOT EXISTS php2_links_key ON php2_links (key);
CREATE INDEX IF NOT EXISTS php2_links_fallback ON php2_links (fallback) WHERE fallback != '';
CREATE TABLE IF NOT EXISTS php2_relations (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL,
	key TEXT NOT NULL, kind TEXT NOT NULL, target TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS php2_relations_facts ON php2_relations (facts, sl, sc);
CREATE INDEX IF NOT EXISTS php2_relations_key ON php2_relations (key);
CREATE INDEX IF NOT EXISTS php2_relations_target ON php2_relations (target);
CREATE TABLE IF NOT EXISTS php2_members (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	kind TEXT NOT NULL, lname TEXT NOT NULL, name TEXT NOT NULL, receiver TEXT NOT NULL,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL, el INTEGER NOT NULL, ec INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS php2_members_facts ON php2_members (facts, sl);
CREATE INDEX IF NOT EXISTS php2_members_lname ON php2_members (lname);
CREATE TABLE IF NOT EXISTS php2_params (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	key TEXT NOT NULL, pos INTEGER NOT NULL, name TEXT NOT NULL,
	callable INTEGER NOT NULL, byref INTEGER NOT NULL, variadic INTEGER NOT NULL, closure_this TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS php2_params_facts ON php2_params (facts);
CREATE INDEX IF NOT EXISTS php2_params_key ON php2_params (key);
CREATE TABLE IF NOT EXISTS php2_param_conds (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	key TEXT NOT NULL, pos INTEGER NOT NULL, class_key TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS php2_param_conds_facts ON php2_param_conds (facts);
CREATE INDEX IF NOT EXISTS php2_param_conds_key ON php2_param_conds (key);
CREATE TABLE IF NOT EXISTS php2_candidates (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	callee TEXT NOT NULL, arg_pos INTEGER NOT NULL, arg_name TEXT NOT NULL, form INTEGER NOT NULL,
	kind TEXT NOT NULL, target TEXT NOT NULL, lname TEXT NOT NULL, name TEXT NOT NULL, receiver TEXT NOT NULL,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL, el INTEGER NOT NULL, ec INTEGER NOT NULL,
	esl INTEGER NOT NULL, esc INTEGER NOT NULL, eel INTEGER NOT NULL, eec INTEGER NOT NULL,
	csl INTEGER NOT NULL, csc INTEGER NOT NULL, cel INTEGER NOT NULL, cec INTEGER NOT NULL,
	cesl INTEGER NOT NULL, cesc INTEGER NOT NULL, ceel INTEGER NOT NULL, ceec INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS php2_candidates_facts ON php2_candidates (facts);
CREATE INDEX IF NOT EXISTS php2_candidates_lname ON php2_candidates (lname);
CREATE INDEX IF NOT EXISTS php2_candidates_target ON php2_candidates (target);
CREATE TABLE IF NOT EXISTS php2_imports (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	ns INTEGER NOT NULL, kind TEXT NOT NULL, alias TEXT NOT NULL, target TEXT NOT NULL, explicit INTEGER NOT NULL,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL, el INTEGER NOT NULL, ec INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS php2_imports_facts ON php2_imports (facts, ns);
CREATE TABLE IF NOT EXISTS php2_namespaces (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL, el INTEGER NOT NULL, ec INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS php2_namespaces_facts ON php2_namespaces (facts, sl);
CREATE TABLE IF NOT EXISTS php2_ns_names (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	ns INTEGER NOT NULL, name TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS php2_ns_names_facts ON php2_ns_names (facts, ns);
CREATE TABLE IF NOT EXISTS php2_trait_aliases (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	class TEXT NOT NULL, lalias TEXT NOT NULL, alias TEXT NOT NULL, traits TEXT NOT NULL, orig TEXT NOT NULL,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL, el INTEGER NOT NULL, ec INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS php2_trait_aliases_facts ON php2_trait_aliases (facts, sl);
CREATE INDEX IF NOT EXISTS php2_trait_aliases_class ON php2_trait_aliases (class, lalias);
CREATE TABLE IF NOT EXISTS php2_named_args (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	callee TEXT NOT NULL, name TEXT NOT NULL,
	sl INTEGER NOT NULL, sc INTEGER NOT NULL, el INTEGER NOT NULL, ec INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS php2_named_args_facts ON php2_named_args (facts);
CREATE INDEX IF NOT EXISTS php2_named_args_name ON php2_named_args (name);
CREATE TABLE IF NOT EXISTS php2_prefixes (
	facts INTEGER NOT NULL REFERENCES php2_facts (id) ON DELETE CASCADE,
	target TEXT NOT NULL, sl INTEGER NOT NULL, sc INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS php2_prefixes_facts ON php2_prefixes (facts);
CREATE INDEX IF NOT EXISTS php2_prefixes_target ON php2_prefixes (target);
`

// Options are the rules of a root that its files do not state.
type Options struct {
	// Ignore holds extra gitignore lines relative to the root, applied after git rules and the Composer
	// vendor-dir rule.
	Ignore []string
	// Vendor holds the vendor directories of the root, relative to it. Nil finds them: config.vendor-dir and
	// every walked directory with composer/installed.json; non-nil replaces them.
	Vendor []string
	// Autoload holds directories, relative to the root, whose classes the project's own autoloader loads.
	Autoload []string
	// Tests holds directories of test code, relative to the root, beyond those of the PHPUnit configuration.
	Tests []string
}

// querier is the read interface shared by *cachedb.DB and *sql.Tx.
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// Index is the index of the .php files under one root and of the stubs.
type Index struct {
	root     string
	vendors  []string                     // vendor directories relative to root with forward slashes, cleaned
	load     loading                      // root loading rules (Composer, PHPUnit, Options), read-only after Open
	sums     map[string][sha256.Size]byte // root map at Open: path relative to root with forward slashes → sha256
	db       *cachedb.DB
	q        querier
	salt     []byte
	stubs    string // the root of the stubs in php2_files
	stubsDir string // <cache dir>/agent-lsp/php-stubs/<digest>
}

// Open opens the index of root, a directory with a composer.json file or a .git entry, and brings it up to the
// .php files under root: a file whose size or modification time changed is hashed again, and a content whose facts
// the cache does not hold is parsed. Zero Options uses default rules: git ignore rules, PHP's Composer vendor-dir
// rule, and discovered vendor directories. The stubs are parsed once for a cache. Answers come from the files as
// they were at Open. logf, if not nil, receives diagnostic lines; they are not a contract.
func Open(root string, opts Options, logf func(format string, args ...any)) (*Index, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if !exists(filepath.Join(root, "composer.json")) && !exists(filepath.Join(root, ".git")) {
		return nil, fmt.Errorf("php: %s: no composer.json or .git", root)
	}
	cfg, err := readComposer(root)
	if err != nil {
		return nil, err
	}
	explicitVendors, err := normalizeOptionDirs("vendor", opts.Vendor)
	if err != nil {
		return nil, err
	}
	explicitAutoload, err := normalizeOptionDirs("autoload", opts.Autoload)
	if err != nil {
		return nil, err
	}
	explicitTests, err := normalizeOptionDirs("tests", opts.Tests)
	if err != nil {
		return nil, err
	}
	for _, p := range explicitTests {
		if slices.Contains(explicitAutoload, p) {
			return nil, fmt.Errorf("php: %q cannot be in both Autoload and Tests", p)
		}
	}
	s, err := salt()
	if err != nil {
		return nil, err
	}
	stubs, err := embeddedStubs()
	if err != nil {
		return nil, err
	}
	stubDir, err := stubsDir(stubs.digest)
	if err != nil {
		return nil, err
	}
	db, err := cachedb.Open(schema)
	if err != nil {
		return nil, err
	}
	ix := &Index{root: root, vendors: explicitVendors, db: db, q: db, salt: s, stubs: "stubs:" + stubs.digest, stubsDir: stubDir}
	if err := ix.open(stubs, opts, cfg, explicitAutoload, explicitTests, logf); err != nil {
		db.Close()
		return nil, db.Err(err)
	}
	return ix, nil
}

func (ix *Index) open(stubs stubSet, opts Options, cfg composerConfig, explicitAutoload, explicitTests []string, logf func(string, ...any)) error {
	n, parsed, _, err := ix.index(source{key: ix.stubs, paths: stubs.paths, stat: stubs.stat, read: stubs.read}, false, logf)
	if err != nil {
		return err
	}
	logf("php: stubs: %d files, %d parsed", n, parsed)
	paths, installed, err := phpFiles(ix.root, opts.Ignore, cfg.vendorDir, logf)
	if err != nil {
		return err
	}
	if opts.Vendor == nil {
		ix.vendors = mergeVendors(cfg.vendorDir, installed)
	}
	ix.load, err = buildLoading(ix.root, cfg, ix.vendors, explicitAutoload, explicitTests)
	if err != nil {
		return err
	}
	var sums map[string][sha256.Size]byte
	n, parsed, sums, err = ix.index(source{key: ix.root, paths: paths, stat: ix.stat, read: ix.read}, true, logf)
	if err != nil {
		return err
	}
	ix.sums = sums
	logf("php: root: %d files, %d parsed", n, parsed)
	return nil
}

func mergeVendors(vendorDir string, installed []string) []string {
	var out []string
	if vendorDir != "" {
		out = append(out, vendorDir)
	}
	for _, v := range installed {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// Close closes the cache database. A second Close does nothing.
func (ix *Index) Close() error {
	return ix.db.Close()
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// stat is the size and the modification time of the file p under the root, through symlinks.
func (ix *Index) stat(p string) (int64, int64, error) {
	info, err := os.Stat(filepath.Join(ix.root, filepath.FromSlash(p)))
	if err != nil {
		return 0, 0, err
	}
	return info.Size(), info.ModTime().UnixNano(), nil
}

// read reads the file p under the root. A name that is no longer a regular file is not part of the root: ok is
// false. Any other error is returned: the root cannot be known without the file.
func (ix *Index) read(p string) (src []byte, ok bool, err error) {
	src, err = position.ReadFile(filepath.Join(ix.root, filepath.FromSlash(p)))
	if errors.Is(err, position.ErrNotRegular) {
		return nil, false, nil
	}
	return src, err == nil, err
}

// source is the files of a root of php2_files: the .php files under a root or the stubs.
type source struct {
	key   string
	paths []string
	stat  func(p string) (size, mtime int64, err error)
	read  func(p string) (src []byte, ok bool, err error)
}

// stored is a row of php2_files; missing is set when the cache holds no facts of its hash for the salt.
type stored struct {
	size, mtime int64
	hash        []byte
	missing     bool
}

// entry is what index learns of a file of a source.
type entry struct {
	size, mtime int64
	hash        []byte
	skip        bool         // not a regular file
	write       bool         // the row of php2_files is new or changed
	facts       *facts.Facts // facts to store, nil when the cache holds them
	syntax      []string     // syntax errors of the parsed file
}

// index brings the rows of s.key in php2_files up to the files of s and stores the facts the cache does not hold,
// in one transaction; it returns the number of files, the number of files parsed, and (when keepSums is true) the
// path → sha256 map of the indexed files. A file that cannot be read fails it and leaves the previous state.
func (ix *Index) index(s source, keepSums bool, logf func(string, ...any)) (files, parsed int, sums map[string][sha256.Size]byte, err error) {
	rows, err := ix.storedFiles(s.key)
	if err != nil {
		return 0, 0, nil, err
	}
	entries := make([]entry, len(s.paths))
	var g errgroup.Group
	g.SetLimit(runtime.GOMAXPROCS(0))
	for i, p := range s.paths {
		g.Go(func() error {
			if err := ix.prepare(s, p, rows[p], &entries[i]); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return 0, 0, nil, err
	}

	tx, err := ix.db.Begin()
	if err != nil {
		return 0, 0, nil, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for i, p := range s.paths {
		e := &entries[i]
		if e.skip {
			logf("php: skip %s: %v", p, position.ErrNotRegular)
			continue
		}
		files++
		delete(rows, p)
		for _, msg := range e.syntax {
			logf("php: %s: %s", p, msg)
		}
		if e.facts != nil {
			parsed++
			if err := ix.storeFacts(tx, e.hash, *e.facts, now); err != nil {
				return 0, 0, nil, fmt.Errorf("%s: %w", p, err)
			}
		}
		if e.write {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO php2_files (root, path, size, mtime, hash, used)
				VALUES (?, ?, ?, ?, ?, ?)`, s.key, p, e.size, e.mtime, e.hash, now); err != nil {
				return 0, 0, nil, err
			}
			if _, err := tx.Exec(`UPDATE php2_facts SET used = ? WHERE hash = ? AND salt = ?`,
				now, e.hash, ix.salt); err != nil {
				return 0, 0, nil, err
			}
		}
	}
	for p := range rows {
		if _, err := tx.Exec(`DELETE FROM php2_files WHERE root = ? AND path = ?`, s.key, p); err != nil {
			return 0, 0, nil, err
		}
	}
	if err := ix.touch(tx, s.key, now); err != nil {
		return 0, 0, nil, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, nil, err
	}
	if keepSums {
		sums = make(map[string][sha256.Size]byte, files)
		for i, p := range s.paths {
			if entries[i].skip {
				continue
			}
			var sum [sha256.Size]byte
			copy(sum[:], entries[i].hash)
			sums[p] = sum
		}
	}
	return files, parsed, sums, nil
}

// storedFiles is the rows of php2_files of root by path.
func (ix *Index) storedFiles(root string) (map[string]stored, error) {
	rows, err := ix.db.Query(`SELECT f.path, f.size, f.mtime, f.hash, x.id IS NULL FROM php2_files f
		LEFT JOIN php2_facts x ON x.hash = f.hash AND x.salt = ? WHERE f.root = ?`, ix.salt, root)
	out := map[string]stored{}
	err = scanRows(rows, err, func() error {
		var p string
		var r stored
		if err := rows.Scan(&p, &r.size, &r.mtime, &r.hash, &r.missing); err != nil {
			return err
		}
		out[p] = r
		return nil
	})
	return out, err
}

// prepare fills e for the file p of s whose row is r: the hash from r when the size and the time are those of r and
// its facts are stored, otherwise from the content, which is parsed when the cache holds no facts of it.
func (ix *Index) prepare(s source, p string, r stored, e *entry) error {
	var err error
	if e.size, e.mtime, err = s.stat(p); err != nil {
		return err
	}
	if len(r.hash) == sha256.Size && r.size == e.size && r.mtime == e.mtime && !r.missing {
		e.hash = r.hash
		return nil
	}
	src, ok, err := s.read(p)
	if err != nil {
		return err
	}
	if !ok {
		e.skip = true
		return nil
	}
	sum := sha256.Sum256(src)
	e.hash = sum[:]
	e.write = r.hash == nil || r.size != e.size || r.mtime != e.mtime || string(r.hash) != string(e.hash)
	var held bool
	err = ix.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM php2_facts WHERE hash = ? AND salt = ?)`, e.hash, ix.salt).
		Scan(&held)
	if err != nil || held {
		return err
	}
	f, syntax := facts.Parse(src)
	e.facts, e.syntax = &f, syntax
	return nil
}

// storeFacts stores the facts of a content unless another process has just stored them.
func (ix *Index) storeFacts(tx *sql.Tx, hash []byte, f facts.Facts, now int64) error {
	res, err := tx.Exec(`INSERT OR IGNORE INTO php2_facts (hash, salt, used) VALUES (?, ?, ?)`, hash, ix.salt, now)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	decl, err := tx.Prepare(`INSERT INTO php2_decls (facts, key, lname, kind, name, container, ns, sl, sc, el, ec,
		esl, esc, eel, eec, rsl, rsc, rel, rec, signature, doc) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer decl.Close()
	rel, err := tx.Prepare(`INSERT INTO php2_relations (facts, sl, sc, key, kind, target) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer rel.Close()
	param, err := tx.Prepare(`INSERT INTO php2_params (facts, key, pos, name, callable, byref, variadic, closure_this)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer param.Close()
	paramCond, err := tx.Prepare(`INSERT INTO php2_param_conds (facts, key, pos, class_key) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer paramCond.Close()
	for _, d := range f.Decls {
		n, e, r := d.NameRange, d.EditRange, d.Range
		if _, err := decl.Exec(id, d.Key, facts.Fold(d.Name), string(d.Kind), d.Name, d.Container, d.NS,
			n.Start.Line, n.Start.Column, n.End.Line, n.End.Column,
			e.Start.Line, e.Start.Column, e.End.Line, e.End.Column,
			r.Start.Line, r.Start.Column, r.End.Line, r.End.Column, d.Signature, d.Doc); err != nil {
			return err
		}
		for _, t := range d.Relations {
			if _, err := rel.Exec(id, n.Start.Line, n.Start.Column, d.Key, t.Kind, t.Target); err != nil {
				return err
			}
		}
		for _, p := range d.Params {
			if _, err := param.Exec(id, d.Key, p.Pos, p.Name, p.Callable, p.ByRef, p.Variadic, p.ClosureThis); err != nil {
				return err
			}
			if p.CallableIfDecl != "" {
				if _, err := paramCond.Exec(id, d.Key, p.Pos, p.CallableIfDecl); err != nil {
					return err
				}
			}
		}
	}
	member, err := tx.Prepare(`INSERT INTO php2_members (facts, kind, lname, name, receiver, sl, sc, el, ec)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer member.Close()
	for _, m := range f.Members {
		if _, err := member.Exec(id, m.Kind, facts.Fold(m.Name), m.Name, m.Receiver.String(), m.Range.Start.Line,
			m.Range.Start.Column, m.Range.End.Line, m.Range.End.Column); err != nil {
			return err
		}
	}
	cand, err := tx.Prepare(`INSERT INTO php2_candidates (facts, callee, arg_pos, arg_name, form, kind, target, lname, name,
		receiver, sl, sc, el, ec, esl, esc, eel, eec, csl, csc, cel, cec, cesl, cesc, ceel, ceec)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer cand.Close()
	for _, c := range f.Candidates {
		if _, err := cand.Exec(id, c.Callee.String(), c.ArgPos, c.ArgName, c.Form, c.Kind, c.Target, facts.Fold(c.Name),
			c.Name, c.Receiver.String(), c.Range.Start.Line, c.Range.Start.Column, c.Range.End.Line, c.Range.End.Column,
			c.Edit.Start.Line, c.Edit.Start.Column, c.Edit.End.Line, c.Edit.End.Column,
			c.ClassRange.Start.Line, c.ClassRange.Start.Column, c.ClassRange.End.Line, c.ClassRange.End.Column,
			c.ClassEdit.Start.Line, c.ClassEdit.Start.Column, c.ClassEdit.End.Line, c.ClassEdit.End.Column); err != nil {
			return err
		}
	}
	link, err := tx.Prepare(`INSERT INTO php2_links (facts, key, fallback, sl, sc, el, ec, esl, esc, eel, eec, unqual, ns)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer link.Close()
	for _, r := range f.Links {
		if _, err := link.Exec(id, r.Key, r.Fallback,
			r.Name.Start.Line, r.Name.Start.Column, r.Name.End.Line, r.Name.End.Column,
			r.Edit.Start.Line, r.Edit.Start.Column, r.Edit.End.Line, r.Edit.End.Column,
			r.Unqual, r.NS); err != nil {
			return err
		}
	}
	if len(f.Imports) > 0 {
		imp, err := tx.Prepare(`INSERT INTO php2_imports (facts, ns, kind, alias, target, explicit, sl, sc, el, ec)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer imp.Close()
		for _, im := range f.Imports {
			if _, err := imp.Exec(id, im.NS, im.Kind, im.Alias, im.Target, im.Explicit,
				im.Range.Start.Line, im.Range.Start.Column, im.Range.End.Line, im.Range.End.Column); err != nil {
				return err
			}
		}
	}
	if len(f.Namespaces) > 0 {
		ns, err := tx.Prepare(`INSERT INTO php2_namespaces (facts, sl, sc, el, ec) VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer ns.Close()
		for _, r := range f.Namespaces {
			if _, err := ns.Exec(id, r.Start.Line, r.Start.Column, r.End.Line, r.End.Column); err != nil {
				return err
			}
		}
	}
	if len(f.NSNames) > 0 {
		nn, err := tx.Prepare(`INSERT INTO php2_ns_names (facts, ns, name) VALUES (?, ?, ?)`)
		if err != nil {
			return err
		}
		defer nn.Close()
		for _, n := range f.NSNames {
			if _, err := nn.Exec(id, n.NS, n.Name); err != nil {
				return err
			}
		}
	}
	if len(f.TraitAliases) > 0 {
		ta, err := tx.Prepare(`INSERT INTO php2_trait_aliases (facts, class, lalias, alias, traits, orig, sl, sc, el, ec)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer ta.Close()
		for _, a := range f.TraitAliases {
			if _, err := ta.Exec(id, a.Class, facts.Fold(a.Alias), a.Alias, strings.Join(a.Traits, "|"), a.Orig,
				a.Range.Start.Line, a.Range.Start.Column, a.Range.End.Line, a.Range.End.Column); err != nil {
				return err
			}
		}
	}
	if len(f.NamedArgs) > 0 {
		na, err := tx.Prepare(`INSERT INTO php2_named_args (facts, callee, name, sl, sc, el, ec) VALUES (?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer na.Close()
		for _, a := range f.NamedArgs {
			if _, err := na.Exec(id, a.Callee.String(), a.Name,
				a.Range.Start.Line, a.Range.Start.Column, a.Range.End.Line, a.Range.End.Column); err != nil {
				return err
			}
		}
	}
	if len(f.Prefixes) > 0 {
		pf, err := tx.Prepare(`INSERT INTO php2_prefixes (facts, target, sl, sc) VALUES (?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer pf.Close()
		for _, pr := range f.Prefixes {
			if _, err := pf.Exec(id, pr.Target, pr.Name.Start.Line, pr.Name.Start.Column); err != nil {
				return err
			}
		}
	}
	return nil
}

// touch marks the rows of root and their facts used, at most once a day.
func (ix *Index) touch(tx *sql.Tx, root string, now int64) error {
	day := now - int64(24*time.Hour/time.Second)
	res, err := tx.Exec(`UPDATE php2_files SET used = ? WHERE root = ? AND used < ?`, now, root, day)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.Exec(`UPDATE php2_facts SET used = ?1 WHERE salt = ?2 AND used < ?3
		AND hash IN (SELECT hash FROM php2_files WHERE root = ?4)`, now, ix.salt, day, root)
	return err
}

// Definition is the declarations of the symbol at pos: the one the name at pos names, those the member access or
// callback at pos names, or the one declared at pos; they may be under the root, in its vendor directory or in the
// stubs. A place in a file of the root that names nothing declared has none. A position that is not such a place is
// an error that repeats pos and names the problem: a relative path, a file outside the root or one that does not
// exist, a line or a column outside the file. The file is read as it is on disk; a column may stand right after the
// last byte of its line.
func (ix *Index) Definition(pos agentlsp.Position) ([]agentlsp.Declaration, error) {
	r := ix.resolver()
	keys, rel, isDecl, caller, err := ix.symbolAtDetail(pos, r, false)
	if err != nil {
		return nil, err
	}
	var out []agentlsp.Declaration
	for _, key := range keys {
		var syms []keyedSymbol
		if isDecl {
			syms, err = ix.symbols(`d.key = ?`, key)
			if err != nil {
				return nil, err
			}
			for _, s := range syms {
				if s.root == ix.root && s.rel == rel && inRange(pos.Line, pos.Column, s.Line, s.Column, s.EndLine, s.EndColumn) {
					out = append(out, s.Declaration)
				}
			}
			continue
		}
		syms, err = ix.visibleSymbols(r, place{path: rel}, key, caller)
		if err != nil {
			return nil, err
		}
		for _, s := range syms {
			out = append(out, s.Declaration)
		}
	}
	return out, r.err
}

// visibleSymbols returns the declarations of key visible from place at: for a class-like, the declarations in its
// view at that place; for a member, the declarations whose file is in the view of the member's class-like.
func (ix *Index) visibleSymbols(r *resolver, at place, key, caller string) ([]keyedSymbol, error) {
	syms, err := ix.symbols(`d.key = ?`, key)
	if err != nil || at.path == "" {
		return syms, err
	}
	var view keyInfo
	switch {
	case facts.IsClassKey(key):
		view = r.declInfo(at, key, caller, memberSpec{})
	case facts.IsMemberKey(key):
		kind, cls, name := facts.SplitMemberKey(key)
		view = r.declInfo(at, cls, caller, memberSpec{kind: kind, name: name})
	default:
		return syms, nil
	}
	if r.err != nil {
		return nil, r.err
	}
	var out []keyedSymbol
	for _, s := range syms {
		if hasDeclFile(view.entries, s.root, s.rel) {
			out = append(out, s)
		}
	}
	return out, nil
}

// References is the places under the root that name the symbol at pos, in Uses; for a class-like or a member, the
// declarations under the root that extend, implement or use the class-like, or override or implement the member, in
// Implementations. Locations come in the order of files, lines and columns. Its answer to a place where no symbol is
// and its errors on a position are those of Definition.
func (ix *Index) References(pos agentlsp.Position) (agentlsp.References, error) {
	r := ix.resolver()
	keys, err := ix.symbolAt(pos, r, false)
	if err != nil {
		return agentlsp.References{}, err
	}
	var refs agentlsp.References
	for _, key := range keys {
		for _, u := range r.uses(key, true) {
			refs.Uses = append(refs.Uses, u.loc)
		}
		if facts.IsMemberKey(key) || facts.IsClassKey(key) {
			refs.Implementations = append(refs.Implementations, r.implementations(key)...)
		}
	}
	for _, l := range []*[]agentlsp.Location{&refs.Uses, &refs.Implementations} {
		slices.SortFunc(*l, compareLocations)
		*l = slices.Compact(*l)
	}
	return refs, r.err
}

func compareLocations(a, b agentlsp.Location) int {
	return cmp.Or(strings.Compare(a.File, b.File), a.Line-b.Line, a.Column-b.Column, a.EndLine-b.EndLine, a.EndColumn-b.EndColumn)
}

// declared is an SQL condition: a declaration with the key the expression key gives is in the root ?2 or in the
// stubs ?4 for the salt ?1.
func declared(key string) string {
	return `EXISTS (SELECT 1 FROM php2_decls d2 JOIN php2_facts x2 ON x2.id = d2.facts
		JOIN php2_files f2 ON f2.hash = x2.hash WHERE d2.key = ` + key + ` AND x2.salt = ?1 AND f2.root IN (?2, ?4))`
}

// Symbols is the declarations with the name: a bare name (Cart, add), a name in its class (Cart::add), a name in
// its namespace (Shop\Cart, Shop\Cart::add), or a name with a leading `\` (\Cart, \Shop\Cart, \Shop\Cart::add)
// matching only declarations with that full qualified name from the root. Without a leading `\`, a name matches the
// end of a qualified name at a `\` or `::` boundary. Names compare as PHP compares them: ASCII case-insensitively,
// but for the names of constants, class constants and properties. Declarations of the root, its vendor directory and
// the stubs are searched; those of the root come first, then those of its vendor directory, then those of the stubs,
// each in the order of their files and lines.
func (ix *Index) Symbols(name string) ([]agentlsp.Symbol, error) {
	full := strings.HasPrefix(name, `\`)
	q := strings.TrimPrefix(name, `\`)
	i := strings.LastIndexAny(q, `\:`) + 1
	lower, constant := facts.Fold(q), facts.Fold(q[:i])+q[i:]
	syms, err := ix.symbols(`d.lname = ? AND substr(d.key, 3, 1) != '~'`, lower[i:])
	var out []agentlsp.Symbol
	for _, s := range syms {
		want, qualified := lower, facts.Qualified(s.key)
		if s.Kind == agentlsp.KindConst || s.Kind == agentlsp.KindClassConst || s.Kind == agentlsp.KindProperty {
			want = constant
		}
		if qualified == want || !full && (strings.HasSuffix(qualified, `\`+want) || strings.HasSuffix(qualified, "::"+want)) {
			out = append(out, s.Symbol)
		}
	}
	return out, err
}

// Outline is the declarations of a .php file of the root in the order of their ranges: classes, interfaces, traits
// and enums with their methods, properties and constants, functions and constants. A file that is not a file of the
// root is an error; a file of the root that is not indexed has none.
func (ix *Index) Outline(file string) ([]agentlsp.Symbol, error) {
	rel, err := ix.place(agentlsp.Position{File: file, Line: 1, Column: 1})
	if err != nil {
		return nil, fmt.Errorf("php: outline %s: %w", file, err)
	}
	rows, err := ix.q.Query(`SELECT x.id, f.root, f.path, d.key, d.kind, d.name, d.container, d.sl, d.sc, d.el, d.ec,
		d.esl, d.esc, d.eel, d.eec, d.rsl, d.rsc, d.rel, d.rec, d.signature, d.doc FROM php2_files f
		JOIN php2_facts x ON x.hash = f.hash AND x.salt = ? JOIN php2_decls d ON d.facts = x.id
		WHERE f.root = ? AND f.path = ? AND substr(d.key, 3, 1) != '~' ORDER BY d.rsl, d.rsc, d.sl, d.sc`, ix.salt, ix.root, rel)
	syms, err := ix.scanSymbols(rows, err)
	var out []agentlsp.Symbol
	for _, s := range syms {
		out = append(out, s.Symbol)
	}
	return out, err
}

// keyedSymbol is a Symbol with its key, file facts id, root/relative path and narrowed edit location.
type keyedSymbol struct {
	agentlsp.Symbol
	facts int64
	root  string
	rel   string
	key   string
	edit  agentlsp.Location
}

// symbols is the declarations in the root and the stubs that satisfy cond with arg: those of the root, then those
// of its vendor directory, then those of the stubs.
func (ix *Index) symbols(cond, arg string) ([]keyedSymbol, error) {
	rows, err := ix.q.Query(`SELECT x.id, f.root, f.path, d.key, d.kind, d.name, d.container, d.sl, d.sc, d.el, d.ec,
		d.esl, d.esc, d.eel, d.eec, d.rsl, d.rsc, d.rel, d.rec, d.signature, d.doc FROM php2_decls d
		JOIN php2_facts x ON x.id = d.facts JOIN php2_files f ON f.hash = x.hash
		WHERE `+cond+` AND x.salt = ? AND f.root IN (?, ?) ORDER BY f.path, d.sl, d.sc`,
		arg, ix.salt, ix.root, ix.stubs)
	syms, err := ix.scanSymbols(rows, err)
	slices.SortStableFunc(syms, func(a, b keyedSymbol) int { return originOrder[a.Origin] - originOrder[b.Origin] })
	return syms, err
}

// originOrder is the place of an origin in an answer: the root, its vendor directory, the stubs.
var originOrder = map[agentlsp.Origin]int{agentlsp.OriginVendor: 1, agentlsp.OriginStd: 2}

func (ix *Index) scanSymbols(rows *sql.Rows, err error) ([]keyedSymbol, error) {
	var out []keyedSymbol
	err = scanRows(rows, err, func() error {
		var root, p string
		var s keyedSymbol
		n, e, r := &s.Location, &s.edit, &s.Range
		if err := rows.Scan(&s.facts, &root, &p, &s.key, &s.Kind, &s.Name, &s.Container,
			&n.Line, &n.Column, &n.EndLine, &n.EndColumn,
			&e.Line, &e.Column, &e.EndLine, &e.EndColumn,
			&r.Line, &r.Column, &r.EndLine, &r.EndColumn, &s.Signature, &s.Doc); err != nil {
			return err
		}
		s.root, s.rel = root, p
		if root == ix.stubs {
			var err error
			if n.File, err = stubFile(ix.stubsDir, p); err != nil {
				return fmt.Errorf("php: %w", err)
			}
		} else {
			n.File = ix.path(p)
		}
		s.Origin = ix.Origin(n.File)
		e.File = n.File
		r.File = n.File
		out = append(out, s)
		return nil
	})
	return out, ix.db.Err(err)
}

// symbolAt is the keys of the declarations at pos: the one a link there names, those a member access or callback
// there names, or the one whose name is there; none when there is none. A link names its key when a declaration has
// it, otherwise its fallback when one has that. A member access whose receiver has a union type may name several.
// When includeAnon is true (Rename), members of anonymous classes are returned alongside named declarations.
func (ix *Index) symbolAt(pos agentlsp.Position, r *resolver, includeAnon bool) ([]string, error) {
	keys, _, _, _, err := ix.symbolAtDetail(pos, r, includeAnon)
	return keys, err
}

func (ix *Index) symbolAtDetail(pos agentlsp.Position, r *resolver, includeAnon bool) (keys []string, rel string, isDecl bool, caller string, err error) {
	rel, err = ix.place(pos)
	if err != nil {
		return nil, "", false, "", fmt.Errorf("php: position %s:%d:%d: %w", pos.File, pos.Line, pos.Column, err)
	}
	const file = `FROM php2_files f JOIN php2_facts x ON x.hash = f.hash AND x.salt = ?1`
	const at = `f.root = ?2 AND f.path = ?3 AND (t.sl, t.sc) <= (?5, ?6) AND (?5, ?6) <= (t.el, t.ec)`
	args := []any{ix.salt, ix.root, rel, ix.stubs, pos.Line, pos.Column}
	rows, err := ix.q.Query(`SELECT t.key, t.fallback `+file+` JOIN php2_links t ON t.facts = x.id WHERE `+at, args...)
	var linkKeys []string
	if err := scanRows(rows, err, func() error {
		var key, fallback string
		if err := rows.Scan(&key, &fallback); err != nil {
			return err
		}
		linkKeys = append(linkKeys, key, fallback)
		return nil
	}); err != nil {
		return nil, rel, false, "", ix.db.Err(err)
	}
	for _, key := range linkKeys {
		if key != "" && r.isDeclared(key) {
			return []string{key}, rel, false, "", r.err
		}
	}
	rows, err = ix.q.Query(`SELECT x.id, t.kind, t.name, t.receiver `+file+` JOIN php2_members t ON t.facts = x.id WHERE `+at,
		args...)
	type memberAccess struct {
		facts                int64
		kind, name, receiver string
	}
	var accesses []memberAccess
	if err := scanRows(rows, err, func() error {
		var a memberAccess
		if err := rows.Scan(&a.facts, &a.kind, &a.name, &a.receiver); err != nil {
			return err
		}
		accesses = append(accesses, a)
		return nil
	}); err != nil {
		return nil, rel, false, "", ix.db.Err(err)
	}
	for _, a := range accesses {
		p := place{facts: a.facts, path: rel}
		rec := facts.ParseReceiver(a.receiver)
		c := r.effectiveCaller(p, rec)
		for _, k := range r.targets(p, a.kind, a.name, a.receiver) {
			if (!includeAnon && facts.IsAnonKey(k)) || slices.Contains(keys, k) {
				continue
			}
			keys = append(keys, k)
			if caller == "" {
				caller = c
			}
		}
	}
	if len(keys) > 0 || r.err != nil {
		return keys, rel, false, caller, r.err
	}
	if cKeys, err := r.candidateAt(rel, pos); len(cKeys) > 0 || err != nil {
		if err != nil {
			return nil, rel, false, "", err
		}
		for _, k := range cKeys {
			if !includeAnon && facts.IsAnonKey(k) {
				continue
			}
			keys = append(keys, k)
		}
		if len(keys) > 0 {
			return keys, rel, false, "", nil
		}
	}
	anonFilter := ` AND substr(t.key, 3, 1) != '~'`
	if includeAnon {
		anonFilter = ` AND substr(t.key, 1, 3) != 'c:~'`
	}
	var key string
	err = ix.q.QueryRow(`SELECT t.key `+file+` JOIN php2_decls t ON t.facts = x.id WHERE `+at+anonFilter+` LIMIT 1`, args...).
		Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, rel, false, "", nil
	}
	return []string{key}, rel, true, "", ix.db.Err(err)
}

// Origin says where the file at the absolute path lives, by the rule of the Origin of a Declaration: in the stubs,
// under a vendor directory of the root (Options.Vendor when non-nil, otherwise config.vendor-dir and every walked
// directory with composer/installed.json), under the root, or elsewhere, as a dependency. The path is matched as
// given, without resolving symlinks; the file need not exist.
func (ix *Index) Origin(path string) agentlsp.Origin {
	if withinDir(ix.stubsDir, path) {
		return agentlsp.OriginStd
	}
	if rel, ok := ix.rel(path); ok {
		if ix.isVendor(rel) {
			return agentlsp.OriginVendor
		}
		return agentlsp.OriginRoot
	}
	return agentlsp.OriginModule
}

// rel is path relative to the root with forward slashes, or false when path is not under the root.
func (ix *Index) rel(path string) (string, bool) {
	r, err := filepath.Rel(ix.root, path)
	if err != nil || !filepath.IsLocal(r) {
		return "", false
	}
	return filepath.ToSlash(r), true
}

// path is the absolute path of the file p of the root.
func (ix *Index) path(p string) string { return filepath.Join(ix.root, filepath.FromSlash(p)) }

func (ix *Index) isVendor(p string) bool {
	for _, v := range ix.vendors {
		if p == v || strings.HasPrefix(p, v+"/") {
			return true
		}
	}
	return false
}

// place is the path of the file of pos relative to the root, with forward slashes, or what makes pos no place in a
// file of the root (position.Check).
func (ix *Index) place(pos agentlsp.Position) (string, error) {
	if _, err := position.Check(ix.root, pos); err != nil {
		return "", err
	}
	rel, err := filepath.Rel(ix.root, pos.File)
	return filepath.ToSlash(rel), err
}
