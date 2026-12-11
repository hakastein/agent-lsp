package php

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hakastein/agent-lsp/php/internal/facts"
)

type autoKind int

const (
	autoPSR4 autoKind = iota
	autoPSR0
	autoClassmap
	autoFiles
	autoExplicit
)

type autoRule struct {
	kind   autoKind
	prefix string
	path   string // relative to root with '/'; "." means the root itself
}

type phpunitDirRule struct {
	dir    string
	prefix string
	suffix string
}

type testSuiteRule struct {
	dirs     []phpunitDirRule
	files    []string
	excludes []string
}

// loading is what the root's Composer autoloaders, PHPUnit configuration and Options say about its files: which
// are test code and which classes a file can be loaded for. Open builds it; questions only read it.
type loading struct {
	explicitTests    []string
	explicitAutoload []string
	phpunitSuites    []testSuiteRule
	autoloadDev      []string
	autoload         []autoRule
	excludes         []*regexp.Regexp // merged exclude-from-classmap of root and all vendor packages
	authoritative    bool             // config.classmap-authoritative
}

type composerConfig struct {
	vendorDir     string
	autoload      []autoRule
	autoloadDev   []string
	excludes      []*regexp.Regexp
	authoritative bool
}

// test reports whether path (relative to the root with '/') is test code. Explicit Options.Tests and Options.Autoload
// take precedence over discovered PHPUnit and autoload-dev rules by longest matching prefix.
func (l loading) test(p string) bool {
	bestLen := -1
	bestTest := false
	for _, dir := range l.explicitTests {
		if matchPrefix(p, dir) && len(dir) > bestLen {
			bestLen = len(dir)
			bestTest = true
		}
	}
	for _, dir := range l.explicitAutoload {
		if matchPrefix(p, dir) && len(dir) > bestLen {
			bestLen = len(dir)
			bestTest = false
		}
	}
	if bestLen >= 0 {
		return bestTest
	}
	for _, s := range l.phpunitSuites {
		if !s.matches(p) {
			continue
		}
		if matchAnyPrefix(p, s.excludes) {
			continue
		}
		return true
	}
	return matchAnyPrefix(p, l.autoloadDev)
}

func (s testSuiteRule) matches(p string) bool {
	for _, f := range s.files {
		if p == f {
			return true
		}
	}
	for _, d := range s.dirs {
		rel, ok := relUnderDir(p, d.dir)
		if !ok {
			continue
		}
		base := path.Base(rel)
		if strings.HasPrefix(base, d.prefix) && strings.HasSuffix(base, d.suffix) {
			return true
		}
	}
	return false
}

func (l loading) isExcluded(p string) bool {
	for _, re := range l.excludes {
		if re.MatchString(p) {
			return true
		}
	}
	return false
}

// loads reports whether a Composer autoload rule (root or vendor installed.json) or explicit Options.Autoload loads
// the class from path (relative to the root with '/'). fqn is called lazily when a PSR-4 or PSR-0 rule needs the
// original-case fully qualified class name (without leading '\') for case-sensitive path comparison.
func (l loading) loads(p, classKey string, fqn func() string) bool {
	excluded := false
	excludedChecked := false
	checkExcluded := func() bool {
		if !excludedChecked {
			excluded = l.isExcluded(p)
			excludedChecked = true
		}
		return excluded
	}
	var resolvedFQN string
	fqnResolved := false
	getFQN := func() string {
		if !fqnResolved {
			resolvedFQN = fqn()
			fqnResolved = true
		}
		return resolvedFQN
	}
	for _, r := range l.autoload {
		switch r.kind {
		case autoExplicit:
			if matchPrefix(p, r.path) {
				return true
			}
		case autoFiles:
			if p == r.path {
				return true
			}
		case autoClassmap:
			if matchPrefix(p, r.path) && !checkExcluded() {
				return true
			}
		case autoPSR4:
			if r.matchesPSR4(p, classKey, getFQN) && (!l.authoritative || !checkExcluded()) {
				return true
			}
		case autoPSR0:
			if r.matchesPSR0(p, classKey, getFQN) && (!l.authoritative || !checkExcluded()) {
				return true
			}
		}
	}
	return false
}

func (r autoRule) matchesPSR4(p, classKey string, getFQN func() string) bool {
	rel, ok := relUnderDir(p, r.path)
	if !ok || !strings.HasSuffix(rel, ".php") {
		return false
	}
	qualified := facts.Qualified(classKey)
	foldedPrefix := facts.Fold(r.prefix)
	if foldedPrefix != "" && !strings.HasPrefix(qualified, foldedPrefix) {
		return false
	}
	foldedExpected := strings.ReplaceAll(strings.TrimPrefix(qualified, foldedPrefix), `\`, "/") + ".php"
	if facts.Fold(rel) != foldedExpected {
		return false
	}
	fqn := getFQN()
	if fqn == "" {
		return false
	}
	if r.prefix != "" && !strings.HasPrefix(fqn, r.prefix) {
		return false
	}
	expected := strings.ReplaceAll(strings.TrimPrefix(fqn, r.prefix), `\`, "/") + ".php"
	return rel == expected
}

func (r autoRule) matchesPSR0(p, classKey string, getFQN func() string) bool {
	rel, ok := relUnderDir(p, r.path)
	if !ok || !strings.HasSuffix(rel, ".php") {
		return false
	}
	qualified := facts.Qualified(classKey)
	foldedPrefix := facts.Fold(r.prefix)
	if foldedPrefix != "" && !strings.HasPrefix(qualified, foldedPrefix) {
		return false
	}
	var foldedExpected string
	if i := strings.LastIndexByte(qualified, '\\'); i >= 0 {
		ns := strings.ReplaceAll(qualified[:i], `\`, "/")
		short := strings.ReplaceAll(qualified[i+1:], "_", "/")
		foldedExpected = ns + "/" + short + ".php"
	} else {
		foldedExpected = strings.ReplaceAll(qualified, "_", "/") + ".php"
	}
	if facts.Fold(rel) != foldedExpected {
		return false
	}
	fqn := getFQN()
	if fqn == "" {
		return false
	}
	if r.prefix != "" && !strings.HasPrefix(fqn, r.prefix) {
		return false
	}
	var expected string
	if i := strings.LastIndexByte(fqn, '\\'); i >= 0 {
		ns := strings.ReplaceAll(fqn[:i], `\`, "/")
		short := strings.ReplaceAll(fqn[i+1:], "_", "/")
		expected = ns + "/" + short + ".php"
	} else {
		expected = strings.ReplaceAll(fqn, "_", "/") + ".php"
	}
	return rel == expected
}

func matchPrefix(p, dir string) bool {
	if dir == "." {
		return true
	}
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func matchAnyPrefix(p string, dirs []string) bool {
	for _, dir := range dirs {
		if matchPrefix(p, dir) {
			return true
		}
	}
	return false
}

func relUnderDir(p, dir string) (string, bool) {
	if dir == "." {
		return p, true
	}
	if strings.HasPrefix(p, dir+"/") {
		return p[len(dir)+1:], true
	}
	return "", false
}

// normalizeOptionDirs validates and cleans relative directories passed in Options (Vendor, Autoload, Tests).
func normalizeOptionDirs(kind string, raw []string) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		clean := normalizeVendorDir(s)
		if clean == "" {
			return nil, fmt.Errorf("php: %s %q: not a path under the root", kind, s)
		}
		if !slices.Contains(out, clean) {
			out = append(out, clean)
		}
	}
	return out, nil
}

// buildLoading assembles the root's loading rules from composer.json, vendor installed.json files, PHPUnit
// configuration, and explicit Options.Autoload / Options.Tests.
func buildLoading(root string, cfg composerConfig, vendors, explicitAutoload, explicitTests []string) (loading, error) {
	vendorRules, vendorExcludes, err := readInstalled(root, vendors)
	if err != nil {
		return loading{}, err
	}
	suites, err := readPHPUnit(root)
	if err != nil {
		return loading{}, err
	}
	autoload := make([]autoRule, 0, len(cfg.autoload)+len(vendorRules)+len(explicitAutoload))
	autoload = append(autoload, cfg.autoload...)
	autoload = append(autoload, vendorRules...)
	for _, dir := range explicitAutoload {
		autoload = append(autoload, autoRule{kind: autoExplicit, path: dir})
	}
	excludes := make([]*regexp.Regexp, 0, len(cfg.excludes)+len(vendorExcludes))
	excludes = append(excludes, cfg.excludes...)
	excludes = append(excludes, vendorExcludes...)
	return loading{
		explicitTests:    explicitTests,
		explicitAutoload: explicitAutoload,
		phpunitSuites:    suites,
		autoloadDev:      cfg.autoloadDev,
		autoload:         autoload,
		excludes:         excludes,
		authoritative:    cfg.authoritative,
	}, nil
}

// readComposer reads config.vendor-dir, config.classmap-authoritative, autoload and autoload-dev from
// root/composer.json. Without composer.json it defaults vendor-dir to "vendor" and returns no rules.
func readComposer(root string) (composerConfig, error) {
	p := filepath.Join(root, "composer.json")
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return composerConfig{vendorDir: "vendor"}, nil
	}
	if err != nil {
		return composerConfig{}, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return composerConfig{}, fmt.Errorf("php: %s: %w", p, err)
	}
	if doc == nil {
		return composerConfig{}, fmt.Errorf("php: %s: expected a JSON object", p)
	}
	out := composerConfig{vendorDir: "vendor"}
	if rawCfg, ok := doc["config"]; ok {
		cfg, err := decodeJSONObject(p, "config", rawCfg)
		if err != nil {
			return composerConfig{}, err
		}
		if rawDir, ok := cfg["vendor-dir"]; ok {
			dir, err := decodeJSONString(p, "config.vendor-dir", rawDir)
			if err != nil {
				return composerConfig{}, err
			}
			out.vendorDir = normalizeVendorDir(dir)
		}
		if rawAuth, ok := cfg["classmap-authoritative"]; ok {
			var b bool
			if err := json.Unmarshal(rawAuth, &b); err != nil {
				return composerConfig{}, fmt.Errorf("php: %s: config.classmap-authoritative: %w", p, err)
			}
			out.authoritative = b
		}
	}
	if rawAuto, ok := doc["autoload"]; ok {
		rules, excludes, err := parseAutoload(p, "autoload", "", rawAuto)
		if err != nil {
			return composerConfig{}, err
		}
		out.autoload = rules
		out.excludes = excludes
	}
	if rawDev, ok := doc["autoload-dev"]; ok {
		paths, err := parseAutoloadDev(p, rawDev)
		if err != nil {
			return composerConfig{}, err
		}
		out.autoloadDev = paths
	}
	return out, nil
}

func decodeJSONObject(file, field string, raw json.RawMessage) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		// PHP encodes an empty associative array as [], which Composer treats as an empty object.
		var empty []json.RawMessage
		if json.Unmarshal(raw, &empty) == nil && empty != nil && len(empty) == 0 {
			return nil, nil
		}
		return nil, fmt.Errorf("php: %s: %s: %w", file, field, err)
	}
	if obj == nil {
		return nil, fmt.Errorf("php: %s: %s: expected a JSON object", file, field)
	}
	return obj, nil
}

func decodeJSONString(file, field string, raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("php: %s: %s: expected a string", file, field)
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("php: %s: %s: %w", file, field, err)
	}
	return s, nil
}

func decodeJSONStringList(file, field string, raw json.RawMessage) ([]string, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("php: %s: %s: %w", file, field, err)
	}
	if items == nil {
		return nil, fmt.Errorf("php: %s: %s: expected a JSON array", file, field)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, err := decodeJSONString(file, field, item)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func decodeJSONStringOrList(file, field string, raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		s, err := decodeJSONString(file, field, trimmed)
		if err != nil {
			return nil, err
		}
		return []string{s}, nil
	}
	return decodeJSONStringList(file, field, trimmed)
}

func parseAutoload(file, field, base string, raw json.RawMessage) ([]autoRule, []*regexp.Regexp, error) {
	obj, err := decodeJSONObject(file, field, raw)
	if err != nil {
		return nil, nil, err
	}
	if len(obj) == 0 {
		return nil, nil, nil
	}
	var excludes []*regexp.Regexp
	if rawExcl, ok := obj["exclude-from-classmap"]; ok {
		pats, err := decodeJSONStringList(file, field+".exclude-from-classmap", rawExcl)
		if err != nil {
			return nil, nil, err
		}
		for _, pat := range pats {
			if re := compileExcludePattern(base, pat); re != nil {
				excludes = append(excludes, re)
			}
		}
	}
	var rules []autoRule
	for _, spec := range []struct {
		key  string
		kind autoKind
	}{
		{"psr-4", autoPSR4},
		{"psr-0", autoPSR0},
	} {
		rawMap, ok := obj[spec.key]
		if !ok {
			continue
		}
		m, err := decodeJSONObject(file, field+"."+spec.key, rawMap)
		if err != nil {
			return nil, nil, err
		}
		for prefix, rawPaths := range m {
			paths, err := decodeJSONStringOrList(file, field+"."+spec.key, rawPaths)
			if err != nil {
				return nil, nil, err
			}
			for _, rel := range paths {
				if p, ok := resolveRelPath(base, rel); ok {
					rules = append(rules, autoRule{
						kind:   spec.kind,
						prefix: prefix,
						path:   p,
					})
				}
			}
		}
	}
	if rawCM, ok := obj["classmap"]; ok {
		paths, err := decodeJSONStringList(file, field+".classmap", rawCM)
		if err != nil {
			return nil, nil, err
		}
		for _, rel := range paths {
			if p, ok := resolveRelPath(base, rel); ok {
				rules = append(rules, autoRule{
					kind: autoClassmap,
					path: p,
				})
			}
		}
	}
	if rawFiles, ok := obj["files"]; ok {
		paths, err := decodeJSONStringList(file, field+".files", rawFiles)
		if err != nil {
			return nil, nil, err
		}
		for _, rel := range paths {
			if p, ok := resolveRelPath(base, rel); ok {
				rules = append(rules, autoRule{
					kind: autoFiles,
					path: p,
				})
			}
		}
	}
	return rules, excludes, nil
}

func parseAutoloadDev(file string, raw json.RawMessage) ([]string, error) {
	rules, _, err := parseAutoload(file, "autoload-dev", "", raw)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, r := range rules {
		if !slices.Contains(paths, r.path) {
			paths = append(paths, r.path)
		}
	}
	return paths, nil
}

// resolveRelPath resolves rel (from a Composer or PHPUnit file) relative to base (relative to root, with '/').
// Returns ("", false) if rel is absolute or escapes the root.
func resolveRelPath(base, rel string) (string, bool) {
	if isAbsRelPath(rel) {
		return "", false
	}
	norm := strings.ReplaceAll(rel, `\`, "/")
	joined := norm
	if base != "" && base != "." {
		if norm == "" || norm == "." {
			joined = base
		} else {
			joined = base + "/" + norm
		}
	}
	clean := path.Clean(joined)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

func isAbsRelPath(p string) bool {
	return filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) ||
		(len(p) >= 2 && (p[0] >= 'a' && p[0] <= 'z' || p[0] >= 'A' && p[0] <= 'Z') && p[1] == ':')
}

// compileExcludePattern compiles a Composer exclude-from-classmap pattern relative to base into a regexp matching
// root-relative slash paths.
func compileExcludePattern(base, raw string) *regexp.Regexp {
	pat := strings.ReplaceAll(raw, `\`, "/")
	pat = strings.TrimLeft(pat, "/")
	for strings.HasPrefix(pat, "./") {
		pat = strings.TrimPrefix(pat, "./")
	}
	if pat == "" {
		return nil
	}
	if base != "" && base != "." {
		pat = base + "/" + pat
	}
	dirOnly := strings.HasSuffix(pat, "/")
	var b strings.Builder
	b.WriteByte('^')
	for i := 0; i < len(pat); {
		if strings.HasPrefix(pat[i:], "**") {
			b.WriteString(`.+?`)
			i += 2
		} else if pat[i] == '*' {
			b.WriteString(`[^/]+?`)
			i++
		} else {
			b.WriteString(regexp.QuoteMeta(pat[i : i+1]))
			i++
		}
	}
	if dirOnly {
		b.WriteString(`.*$`)
	} else {
		b.WriteString(`(?:/.*)?$`)
	}
	return regexp.MustCompile(b.String())
}

// readInstalled reads autoload rules and exclude-from-classmap patterns of installed packages from
// <vendor>/composer/installed.json for each vendor directory of the root. Supports both Composer 2
// ({"packages": [...]}) and Composer 1 ([...]).
func readInstalled(root string, vendors []string) ([]autoRule, []*regexp.Regexp, error) {
	type installedPkg struct {
		Name        string          `json:"name"`
		InstallPath string          `json:"install-path"`
		Autoload    json.RawMessage `json:"autoload"`
	}
	var all []autoRule
	var allExcludes []*regexp.Regexp
	for _, v := range vendors {
		p := filepath.Join(root, filepath.FromSlash(v), "composer", "installed.json")
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		trimmed := bytes.TrimSpace(data)
		var pkgs []installedPkg
		switch {
		case len(trimmed) > 0 && trimmed[0] == '[':
			if err := json.Unmarshal(trimmed, &pkgs); err != nil {
				return nil, nil, fmt.Errorf("php: %s: %w", p, err)
			}
		case len(trimmed) > 0 && trimmed[0] == '{':
			var doc struct {
				Packages []installedPkg `json:"packages"`
			}
			if err := json.Unmarshal(trimmed, &doc); err != nil {
				return nil, nil, fmt.Errorf("php: %s: %w", p, err)
			}
			pkgs = doc.Packages
		default:
			return nil, nil, fmt.Errorf("php: %s: expected a JSON object or array", p)
		}
		composerDir := path.Join(v, "composer")
		for _, pkg := range pkgs {
			rawAuto := bytes.TrimSpace(pkg.Autoload)
			if len(rawAuto) == 0 || bytes.Equal(rawAuto, []byte("null")) {
				continue
			}
			var pkgDir string
			var ok bool
			if pkg.InstallPath != "" {
				pkgDir, ok = resolveRelPath(composerDir, pkg.InstallPath)
			} else if pkg.Name != "" {
				pkgDir, ok = resolveRelPath(v, pkg.Name)
			}
			if !ok {
				continue
			}
			rules, excludes, err := parseAutoload(p, "autoload", pkgDir, rawAuto)
			if err != nil {
				return nil, nil, err
			}
			all = append(all, rules...)
			allExcludes = append(allExcludes, excludes...)
		}
	}
	return all, allExcludes, nil
}

type phpunitConfigXML struct {
	XMLName    xml.Name           `xml:"phpunit"`
	TestSuites []phpunitSuitesXML `xml:"testsuites"`
	Direct     []phpunitSuiteXML  `xml:"testsuite"`
}

type phpunitSuitesXML struct {
	Suites []phpunitSuiteXML `xml:"testsuite"`
}

type phpunitDirXML struct {
	Prefix string  `xml:"prefix,attr"`
	Suffix *string `xml:"suffix,attr"`
	Path   string  `xml:",chardata"`
}

type phpunitSuiteXML struct {
	Dirs     []phpunitDirXML   `xml:"directory"`
	Files    []string          `xml:"file"`
	Excludes []string          `xml:"exclude"`
	Nested   []phpunitSuiteXML `xml:"testsuite"`
}

// readPHPUnit reads testsuite directories (with prefix/suffix; default suffix is "Test.php"), files and excludes from
// the first PHPUnit configuration file found in root, in PHPUnit's own precedence order: phpunit.xml,
// phpunit.dist.xml, phpunit.xml.dist.
func readPHPUnit(root string) ([]testSuiteRule, error) {
	var p string
	var data []byte
	for _, name := range []string{"phpunit.xml", "phpunit.dist.xml", "phpunit.xml.dist"} {
		cand := filepath.Join(root, name)
		b, err := os.ReadFile(cand)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		p, data = cand, b
		break
	}
	if p == "" {
		return nil, nil
	}
	var cfg phpunitConfigXML
	if err := xml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("php: %s: %w", p, err)
	}
	var suites []testSuiteRule
	var collect func(s phpunitSuiteXML)
	collect = func(s phpunitSuiteXML) {
		var rule testSuiteRule
		for _, d := range s.Dirs {
			suffix := "Test.php"
			if d.Suffix != nil {
				suffix = *d.Suffix
			}
			for _, dir := range expandPHPUnitPath(root, d.Path, true) {
				rule.dirs = append(rule.dirs, phpunitDirRule{dir: dir, prefix: d.Prefix, suffix: suffix})
			}
		}
		for _, f := range s.Files {
			rule.files = append(rule.files, expandPHPUnitPath(root, f, false)...)
		}
		for _, e := range s.Excludes {
			rule.excludes = append(rule.excludes, expandPHPUnitPath(root, e, true)...)
		}
		if len(rule.dirs) > 0 || len(rule.files) > 0 {
			suites = append(suites, rule)
		}
		for _, sub := range s.Nested {
			collect(sub)
		}
	}
	for _, ts := range cfg.TestSuites {
		for _, s := range ts.Suites {
			collect(s)
		}
	}
	for _, s := range cfg.Direct {
		collect(s)
	}
	return suites, nil
}

func expandPHPUnitPath(root, raw string, allowGlob bool) []string {
	s := strings.TrimSpace(raw)
	if s == "" || isAbsRelPath(s) {
		return nil
	}
	clean, ok := resolveRelPath("", s)
	if !ok {
		return nil
	}
	if allowGlob && strings.ContainsAny(clean, "*?[") {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(clean)))
		if err != nil || len(matches) == 0 {
			return nil
		}
		var out []string
		for _, m := range matches {
			rel, err := filepath.Rel(root, m)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			out = append(out, filepath.ToSlash(rel))
		}
		return out
	}
	return []string{clean}
}
