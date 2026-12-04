package php

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-git/go-git/v6/plumbing/format/gitignore"
)

// phpFiles lists the .php files under root, relative, with forward slashes, sorted, following git ignore rules,
// PHP's Composer vendor-dir rule and caller ignore patterns in that order.
func phpFiles(root string, ignore []string, vendorDir string, logf func(string, ...any)) ([]string, error) {
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	repo, err := findGitRepo(canonical)
	if err != nil {
		return nil, err
	}
	var gitPatterns []gitignore.Pattern
	if repo.ok {
		var rootIgnored bool
		if gitPatterns, rootIgnored, err = loadGitPatterns(repo); err != nil {
			return nil, err
		}
		if rootIgnored {
			logf("php: %s: ignored by the repository at %s; git rules do not apply", root, repo.top)
			repo = gitRepo{}
			gitPatterns = nil
		}
	}
	caller := parseIgnoreLines(ignore, repo.rootDomain)
	var callerM gitignore.Matcher
	if len(caller) > 0 {
		callerM = gitignore.NewMatcher(caller)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	w := walker{
		rootCanon: canonical,
		vendorDir: vendorDir,
		inRepo:    repo.ok,
		caller:    caller,
		callerM:   callerM,
		logf:      logf,
	}
	if err := w.walkDir(root, "", repo.rootDomain, entries, []string{canonical}, gitPatterns, nil, false); err != nil {
		return nil, err
	}
	slices.Sort(w.paths)
	return w.paths, nil
}

type walker struct {
	rootCanon string
	vendorDir string
	inRepo    bool
	caller    []gitignore.Pattern
	callerM   gitignore.Matcher
	paths     []string
	logf      func(string, ...any)
}

func (w *walker) walkDir(dir, rel string, segs []string, entries []fs.DirEntry, chain []string,
	gitPatterns, reincludes []gitignore.Pattern, inVendor bool) error {
	m := w.matcher(gitPatterns, reincludes, inVendor)
	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}
		p, r := filepath.Join(dir, e.Name()), path.Join(rel, e.Name())
		entrySegs := append(segs[:len(segs):len(segs)], e.Name())
		mode := e.Type()
		isSymlink := mode&fs.ModeSymlink != 0
		if isSymlink {
			info, err := os.Stat(p) // never opens the target: a named pipe does not block it
			switch {
			case err == nil:
				mode = info.Mode().Type()
			case broken(err):
				check := m
				if !inVendor && w.vendorDir != "" && r == w.vendorDir {
					check = w.matcher(nil, reincludes, true)
				}
				if check != nil && check.Match(entrySegs, false) {
					continue
				}
				if !strings.HasSuffix(e.Name(), ".php") {
					w.logf("php: skip %s: %v", p, err)
					continue
				}
				return err
			default:
				return err
			}
		}
		switch {
		case mode.IsDir():
			// For git a symlink is a file, so dir-only patterns (ending in "/") do not exclude a symlink to a dir.
			matchAsDir := !isSymlink
			enteringVendor := !inVendor && w.vendorDir != "" && r == w.vendorDir
			nextReincludes := reincludes
			if enteringVendor {
				vm := w.matcher(nil, reincludes, true)
				if vm != nil {
					if vm.Match(entrySegs, matchAsDir) {
						continue
					}
					if isSymlink && vm.Match(entrySegs, true) {
						nextReincludes = appendReincludeDir(reincludes, entrySegs)
					}
				}
			} else if m != nil {
				if m.Match(entrySegs, matchAsDir) {
					if !inVendor && w.vendorDir != "" && strings.HasPrefix(w.vendorDir, r+"/") {
						vm := w.matcher(nil, reincludes, true)
						if vm == nil || !vm.Match(entrySegs, matchAsDir) {
							vReincludes := reincludes
							if isSymlink && vm != nil && vm.Match(entrySegs, true) {
								vReincludes = appendReincludeDir(reincludes, entrySegs)
							}
							if err := w.walkToVendor(p, r, entrySegs, chain, vReincludes); err != nil {
								return err
							}
						}
					}
					continue
				}
				if isSymlink && m.Match(entrySegs, true) {
					nextReincludes = appendReincludeDir(reincludes, entrySegs)
				}
			}
			canonical, err := filepath.EvalSymlinks(p)
			if err != nil {
				return err
			}
			if slices.Contains(chain, canonical) {
				w.logf("php: skip %s: a symlink cycle", p)
				continue
			}
			sub, err := os.ReadDir(p)
			if err != nil {
				return err
			}
			nextInVendor := inVendor || enteringVendor
			if !nextInVendor && hasEntry(sub, ".git") {
				_, _, isRepo, err := gitDirOf(p)
				if err != nil {
					return err
				}
				if isRepo {
					w.logf("php: skip %s: a repository of its own", p)
					continue
				}
			}
			nextGit := gitPatterns
			if nextInVendor {
				nextGit = nil
			} else if w.inRepo && withinDir(w.rootCanon, canonical) && hasEntry(sub, ".gitignore") {
				own, err := readGitignoreFile(filepath.Join(p, ".gitignore"), entrySegs)
				if err != nil {
					return err
				}
				if len(own) > 0 {
					nextGit = slices.Concat(gitPatterns, own)
				}
			}
			if err := w.walkDir(p, r, entrySegs, sub, append(chain[:len(chain):len(chain)], canonical),
				nextGit, nextReincludes, nextInVendor); err != nil {
				return err
			}
		case mode.IsRegular() && strings.HasSuffix(e.Name(), ".php"):
			if m != nil && m.Match(entrySegs, false) {
				continue
			}
			w.paths = append(w.paths, r)
		}
	}
	return nil
}

// walkToVendor descends from a git-ignored ancestor directory along the exact path to w.vendorDir so sibling entries
// stay ignored while the Composer vendor directory is still walked under caller rules.
func (w *walker) walkToVendor(dir, rel string, segs, chain []string, reincludes []gitignore.Pattern) error {
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if slices.Contains(chain, canonical) {
		w.logf("php: skip %s: a symlink cycle", dir)
		return nil
	}
	_, _, isRepo, err := gitDirOf(dir)
	if err != nil {
		return err
	}
	if isRepo {
		w.logf("php: skip %s: a repository of its own", dir)
		return nil
	}
	nextChain := append(chain[:len(chain):len(chain)], canonical)
	rest := strings.TrimPrefix(w.vendorDir, rel+"/")
	seg, _, _ := strings.Cut(rest, "/")
	nextP := filepath.Join(dir, seg)
	nextR := path.Join(rel, seg)
	nextSegs := append(segs[:len(segs):len(segs)], seg)

	linfo, err := os.Lstat(nextP)
	if err != nil {
		if broken(err) {
			return nil
		}
		return err
	}
	isSymlink := linfo.Mode()&fs.ModeSymlink != 0
	info := linfo
	if isSymlink {
		info, err = os.Stat(nextP)
		if err != nil {
			if broken(err) {
				return nil
			}
			return err
		}
	}
	if !info.IsDir() {
		return nil
	}
	vm := w.matcher(nil, reincludes, true)
	nextReincludes := reincludes
	if vm != nil {
		if vm.Match(nextSegs, !isSymlink) {
			return nil
		}
		if isSymlink && vm.Match(nextSegs, true) {
			nextReincludes = appendReincludeDir(reincludes, nextSegs)
		}
	}
	if nextR != w.vendorDir {
		return w.walkToVendor(nextP, nextR, nextSegs, nextChain, nextReincludes)
	}
	vendorCanon, err := filepath.EvalSymlinks(nextP)
	if err != nil {
		return err
	}
	if slices.Contains(nextChain, vendorCanon) {
		w.logf("php: skip %s: a symlink cycle", nextP)
		return nil
	}
	sub, err := os.ReadDir(nextP)
	if err != nil {
		return err
	}
	return w.walkDir(nextP, nextR, nextSegs, sub, append(nextChain[:len(nextChain):len(nextChain)], vendorCanon),
		nil, nextReincludes, true)
}

func (w *walker) matcher(gitPatterns, reincludes []gitignore.Pattern, inVendor bool) gitignore.Matcher {
	if len(reincludes) == 0 {
		if inVendor || len(gitPatterns) == 0 {
			return w.callerM
		}
		if len(w.caller) == 0 {
			return gitignore.NewMatcher(gitPatterns)
		}
		return gitignore.NewMatcher(slices.Concat(gitPatterns, w.caller))
	}
	if inVendor || len(gitPatterns) == 0 {
		return gitignore.NewMatcher(slices.Concat(w.caller, reincludes))
	}
	return gitignore.NewMatcher(slices.Concat(gitPatterns, w.caller, reincludes))
}

// appendReincludeDir adds an exact-directory inclusion for a symlinked directory that matched a dir-only exclude rule,
// so Matcher.Match's ancestor loop does not treat the symlink itself as an excluded directory for its descendants.
func appendReincludeDir(reincludes []gitignore.Pattern, segs []string) []gitignore.Pattern {
	var b strings.Builder
	b.WriteString("!/")
	for i, seg := range segs {
		if i > 0 {
			b.WriteByte('/')
		}
		for j := 0; j < len(seg); j++ {
			switch seg[j] {
			case '\\', '*', '?', '[':
				b.WriteByte('\\')
			}
			b.WriteByte(seg[j])
		}
	}
	b.WriteByte('/')
	return append(reincludes[:len(reincludes):len(reincludes)], gitignore.ParsePattern(b.String(), nil))
}

func hasEntry(entries []fs.DirEntry, name string) bool {
	for _, e := range entries {
		if e.Name() == name {
			return true
		}
	}
	return false
}

func withinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	return err == nil && filepath.IsLocal(rel)
}

// broken reports whether err, from following a symlink, says that the symlink leads nowhere: its target does not
// exist or the chain of symlinks does not end.
func broken(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, errSymlinkLoop)
}

// composerVendorDir reads config.vendor-dir from root/composer.json. Without composer.json it defaults to "vendor";
// an absolute path or one outside root disables the rule ("").
func composerVendorDir(root string) (string, error) {
	p := filepath.Join(root, "composer.json")
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "vendor", nil
	}
	if err != nil {
		return "", err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("php: %s: %w", p, err)
	}
	if doc == nil {
		return "", fmt.Errorf("php: %s: expected a JSON object", p)
	}
	rawCfg, ok := doc["config"]
	if !ok {
		return "vendor", nil
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(rawCfg, &cfg); err != nil {
		return "", fmt.Errorf("php: %s: config: %w", p, err)
	}
	if cfg == nil {
		return "", fmt.Errorf("php: %s: config: expected a JSON object", p)
	}
	rawDir, ok := cfg["vendor-dir"]
	if !ok {
		return "vendor", nil
	}
	trimmed := bytes.TrimSpace(rawDir)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("php: %s: config.vendor-dir: expected a string", p)
	}
	var dir string
	if err := json.Unmarshal(trimmed, &dir); err != nil {
		return "", fmt.Errorf("php: %s: config.vendor-dir: %w", p, err)
	}
	return normalizeVendorDir(dir), nil
}

func normalizeVendorDir(dir string) string {
	if dir == "" || filepath.IsAbs(dir) || strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, `\`) ||
		(len(dir) >= 2 && (dir[0] >= 'a' && dir[0] <= 'z' || dir[0] >= 'A' && dir[0] <= 'Z') && dir[1] == ':') {
		return ""
	}
	clean := path.Clean(strings.ReplaceAll(dir, `\`, "/"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

type gitRepo struct {
	top        string
	commonDir  string
	rootDomain []string
	ok         bool
}

func findGitRepo(canonical string) (gitRepo, error) {
	for dir := canonical; ; {
		gitDir, dirEntry, ok, err := gitDirOf(dir)
		if err != nil {
			return gitRepo{}, err
		}
		if ok {
			commonDir, err := resolveCommonDir(gitDir, dirEntry)
			if err != nil {
				return gitRepo{}, err
			}
			var domain []string
			if dir != canonical {
				rel, err := filepath.Rel(dir, canonical)
				if err != nil {
					return gitRepo{}, err
				}
				domain = strings.Split(filepath.ToSlash(rel), "/")
			}
			return gitRepo{top: dir, commonDir: commonDir, rootDomain: domain, ok: true}, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return gitRepo{}, nil
		}
		dir = parent
	}
}

// gitDirOf reports whether dir is a git repository root: a .git directory with HEAD, objects/ and refs/ (or
// reftable/), or a regular .git file starting with "gitdir:" and a non-empty path.
func gitDirOf(dir string) (gitDir string, isDirectory, ok bool, err error) {
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Stat(dotGit)
	if broken(err) {
		return "", false, false, nil
	}
	if err != nil {
		return "", false, false, err
	}
	if info.IsDir() {
		if !isGitDir(dotGit) {
			return "", false, false, nil
		}
		return dotGit, true, true, nil
	}
	if !info.Mode().IsRegular() {
		return "", false, false, nil
	}
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return "", false, false, err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	line = strings.TrimRight(line, "\r")
	raw, hasPrefix := strings.CutPrefix(line, "gitdir:")
	if !hasPrefix {
		return "", false, false, nil
	}
	raw = strings.TrimLeft(raw, " \t")
	if raw == "" {
		return "", false, false, nil
	}
	gd := filepath.FromSlash(raw)
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	return filepath.Clean(gd), false, true, nil
}

func isGitDir(dir string) bool {
	return exists(filepath.Join(dir, "HEAD")) &&
		isDir(filepath.Join(dir, "objects")) &&
		(isDir(filepath.Join(dir, "refs")) || isDir(filepath.Join(dir, "reftable")))
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func resolveCommonDir(gitDir string, isDirectory bool) (string, error) {
	if isDirectory {
		return gitDir, nil
	}
	commonPath := filepath.Join(gitDir, "commondir")
	commonData, err := os.ReadFile(commonPath)
	if errors.Is(err, fs.ErrNotExist) {
		return gitDir, nil
	}
	if err != nil {
		return "", err
	}
	rel, _, _ := strings.Cut(string(commonData), "\n")
	rel = strings.TrimRight(rel, "\r")
	if rel == "" {
		return gitDir, nil
	}
	cd := filepath.FromSlash(rel)
	if !filepath.IsAbs(cd) {
		cd = filepath.Join(gitDir, cd)
	}
	return filepath.Clean(cd), nil
}

func loadGitPatterns(repo gitRepo) (patterns []gitignore.Pattern, rootIgnored bool, err error) {
	excludesPath, err := resolveExcludesFile(repo)
	if err != nil {
		return nil, false, err
	}
	if excludesPath != "" {
		ps, err := readIgnoreFile(excludesPath, nil)
		if err != nil {
			return nil, false, err
		}
		patterns = append(patterns, ps...)
	}

	ps, err := readIgnoreFile(filepath.Join(repo.commonDir, "info", "exclude"), nil)
	if err != nil {
		return nil, false, err
	}
	patterns = append(patterns, ps...)

	dir := repo.top
	for i := 0; i <= len(repo.rootDomain); i++ {
		if i > 0 {
			if len(patterns) > 0 && gitignore.NewMatcher(patterns).Match(repo.rootDomain[:i], true) {
				return nil, true, nil
			}
			dir = filepath.Join(dir, repo.rootDomain[i-1])
		}
		var domain []string
		if i > 0 {
			domain = repo.rootDomain[:i]
		}
		ps, err := readGitignoreFile(filepath.Join(dir, ".gitignore"), domain)
		if err != nil {
			return nil, false, err
		}
		patterns = append(patterns, ps...)
	}
	return patterns, false, nil
}

func resolveExcludesFile(repo gitRepo) (string, error) {
	home, homeErr := os.UserHomeDir()
	xdg := os.Getenv("XDG_CONFIG_HOME")

	// Highest to lowest precedence: repo config, ~/.gitconfig, XDG git/config.
	var configs []string
	configs = append(configs, filepath.Join(repo.commonDir, "config"))
	if homeErr == nil && home != "" {
		configs = append(configs, filepath.Join(home, ".gitconfig"))
	}
	if xdg != "" {
		configs = append(configs, filepath.Join(xdg, "git", "config"))
	} else if homeErr == nil && home != "" {
		configs = append(configs, filepath.Join(home, ".config", "git", "config"))
	}

	for _, cfg := range configs {
		val, found, err := readCoreExcludesFile(cfg)
		if err != nil {
			return "", err
		}
		if found {
			if val == "" {
				return "", nil
			}
			return expandGitPath(val, repo.top, home, homeErr)
		}
	}

	if xdg != "" {
		return filepath.Join(xdg, "git", "ignore"), nil
	}
	if homeErr == nil && home != "" {
		return filepath.Join(home, ".config", "git", "ignore"), nil
	}
	return "", nil
}

func expandGitPath(val, top, home string, homeErr error) (string, error) {
	if val == "~" || strings.HasPrefix(val, "~/") || strings.HasPrefix(val, `~\`) {
		if homeErr != nil {
			return "", homeErr
		}
		if val == "~" {
			return home, nil
		}
		return filepath.Join(home, filepath.FromSlash(val[2:])), nil
	}
	p := filepath.FromSlash(val)
	if !filepath.IsAbs(p) {
		p = filepath.Join(top, p)
	}
	return p, nil
}

// readCoreExcludesFile reads the last core.excludesFile setting from a git config file.
func readCoreExcludesFile(path string) (val string, found bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	lines := strings.Split(text, "\n")
	inCore := false
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		s := strings.TrimLeft(line, " \t")
		if s == "" || s[0] == '#' || s[0] == ';' {
			continue
		}
		for strings.HasSuffix(line, `\`) && hasOddTrailingBackslashes(line) && i+1 < len(lines) {
			i++
			line = line[:len(line)-1] + strings.TrimRight(lines[i], "\r")
		}
		s = strings.TrimLeft(line, " \t")
		if s[0] == '[' {
			end := strings.IndexByte(s, ']')
			if end < 0 {
				continue
			}
			inCore = strings.EqualFold(s[1:end], "core")
			s = strings.TrimLeft(s[end+1:], " \t")
			if s == "" || s[0] == '#' || s[0] == ';' {
				continue
			}
		}
		if !inCore {
			continue
		}
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(s[:eq])
		if !strings.EqualFold(key, "excludesfile") {
			continue
		}
		val = parseGitConfigValue(s[eq+1:])
		found = true
	}
	return val, found, nil
}

func hasOddTrailingBackslashes(s string) bool {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

func parseGitConfigValue(raw string) string {
	s := strings.TrimLeft(raw, " \t")
	var b strings.Builder
	inQuote := false
	lastNonSpace := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !inQuote && (c == '#' || c == ';') {
			break
		}
		if c == '"' {
			inQuote = !inQuote
			lastNonSpace = b.Len()
			continue
		}
		if c == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteByte(s[i])
			}
			lastNonSpace = b.Len()
			continue
		}
		b.WriteByte(c)
		if inQuote || (c != ' ' && c != '\t') {
			lastNonSpace = b.Len()
		}
	}
	return b.String()[:lastNonSpace]
}

// readGitignoreFile reads a .gitignore file unless it is a symlink (git >= 2.32 skips symlinked .gitignore).
func readGitignoreFile(p string, domain []string) ([]gitignore.Pattern, error) {
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil, nil
	}
	return readIgnoreFile(p, domain)
}

func readIgnoreFile(p string, domain []string) ([]gitignore.Pattern, error) {
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	return parseIgnoreLines(strings.Split(text, "\n"), domain), nil
}

func parseIgnoreLines(lines, domain []string) []gitignore.Pattern {
	var ps []gitignore.Pattern
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "#") || strings.TrimRight(line, " ") == "" {
			continue
		}
		ps = append(ps, gitignore.ParsePattern(line, domain))
	}
	return ps
}
