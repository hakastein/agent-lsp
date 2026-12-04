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
	repo, err := findGitRepo(root)
	if err != nil {
		return nil, err
	}
	var gitPatterns []gitignore.Pattern
	if repo.ok {
		if gitPatterns, err = loadGitPatterns(repo); err != nil {
			return nil, err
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
	if err := w.walkDir(root, "", repo.rootDomain, entries, []string{canonical}, gitPatterns, false); err != nil {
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
	gitPatterns []gitignore.Pattern, inVendor bool) error {
	m := w.matcher(gitPatterns, inVendor)
	for _, e := range entries {
		if e.Name() == ".git" {
			continue
		}
		p, r := filepath.Join(dir, e.Name()), path.Join(rel, e.Name())
		entrySegs := append(segs[:len(segs):len(segs)], e.Name())
		mode := e.Type()
		if mode&fs.ModeSymlink != 0 {
			info, err := os.Stat(p) // never opens the target: a named pipe does not block it
			switch {
			case err == nil:
				mode = info.Mode().Type()
			case broken(err):
				check := m
				if !inVendor && w.vendorDir != "" && r == w.vendorDir {
					check = w.callerM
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
			enteringVendor := !inVendor && w.vendorDir != "" && r == w.vendorDir
			if enteringVendor {
				if w.callerM != nil && w.callerM.Match(entrySegs, true) {
					continue
				}
			} else if m != nil && m.Match(entrySegs, true) {
				if !inVendor && w.vendorDir != "" && strings.HasPrefix(w.vendorDir, r+"/") &&
					(w.callerM == nil || !w.callerM.Match(entrySegs, true)) {
					if err := w.walkToVendor(p, r, entrySegs, chain); err != nil {
						return err
					}
				}
				continue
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
				w.logf("php: skip %s: a repository of its own", p)
				continue
			}
			nextGit := gitPatterns
			if w.inRepo && !nextInVendor && withinDir(w.rootCanon, canonical) && hasEntry(sub, ".gitignore") {
				own, err := readIgnoreFile(filepath.Join(p, ".gitignore"), entrySegs)
				if err != nil {
					return err
				}
				if len(own) > 0 {
					nextGit = slices.Concat(gitPatterns, own)
				}
			}
			if err := w.walkDir(p, r, entrySegs, sub, append(chain[:len(chain):len(chain)], canonical), nextGit, nextInVendor); err != nil {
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
func (w *walker) walkToVendor(dir, rel string, segs, chain []string) error {
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if slices.Contains(chain, canonical) {
		w.logf("php: skip %s: a symlink cycle", dir)
		return nil
	}
	nextChain := append(chain[:len(chain):len(chain)], canonical)
	rest := strings.TrimPrefix(w.vendorDir, rel+"/")
	seg, _, _ := strings.Cut(rest, "/")
	nextP := filepath.Join(dir, seg)
	nextR := path.Join(rel, seg)
	nextSegs := append(segs[:len(segs):len(segs)], seg)

	info, err := os.Stat(nextP)
	if err != nil {
		if broken(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return nil
	}
	if w.callerM != nil && w.callerM.Match(nextSegs, true) {
		return nil
	}
	if nextR != w.vendorDir {
		return w.walkToVendor(nextP, nextR, nextSegs, nextChain)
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
	return w.walkDir(nextP, nextR, nextSegs, sub, append(nextChain[:len(nextChain):len(nextChain)], vendorCanon), nil, true)
}

func (w *walker) matcher(gitPatterns []gitignore.Pattern, inVendor bool) gitignore.Matcher {
	if inVendor || len(gitPatterns) == 0 {
		return w.callerM
	}
	if len(w.caller) == 0 {
		return gitignore.NewMatcher(gitPatterns)
	}
	return gitignore.NewMatcher(slices.Concat(gitPatterns, w.caller))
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

func findGitRepo(root string) (gitRepo, error) {
	dir := root
	for {
		dotGit := filepath.Join(dir, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() && !isGitDir(dotGit) {
				goto next
			}
			commonDir, err := resolveGitCommonDir(dir, dotGit, info.IsDir())
			if err != nil {
				return gitRepo{}, err
			}
			var domain []string
			if dir != root {
				rel, err := filepath.Rel(dir, root)
				if err != nil {
					return gitRepo{}, err
				}
				domain = strings.Split(filepath.ToSlash(rel), "/")
			}
			return gitRepo{top: dir, commonDir: commonDir, rootDomain: domain, ok: true}, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return gitRepo{}, err
		}
	next:
		parent := filepath.Dir(dir)
		if parent == dir {
			return gitRepo{}, nil
		}
		dir = parent
	}
}

// isGitDir reports whether dir has the layout git itself requires of a .git directory: HEAD, objects/, and refs/
// (or reftable/). An empty or stray .git directory above a root is not a repository.
func isGitDir(dir string) bool {
	return exists(filepath.Join(dir, "HEAD")) &&
		isDir(filepath.Join(dir, "objects")) &&
		(isDir(filepath.Join(dir, "refs")) || isDir(filepath.Join(dir, "reftable")))
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func resolveGitCommonDir(top, dotGit string, isDir bool) (string, error) {
	if isDir {
		return dotGit, nil
	}
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	line = strings.TrimRight(line, "\r")
	raw, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return "", fmt.Errorf("php: %s: missing gitdir", dotGit)
	}
	raw = strings.TrimLeft(raw, " \t")
	if raw == "" {
		return "", fmt.Errorf("php: %s: empty gitdir", dotGit)
	}
	gitDir := filepath.FromSlash(raw)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(top, gitDir)
	}
	gitDir = filepath.Clean(gitDir)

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

func loadGitPatterns(repo gitRepo) ([]gitignore.Pattern, error) {
	var patterns []gitignore.Pattern

	excludesPath, err := resolveExcludesFile(repo)
	if err != nil {
		return nil, err
	}
	if excludesPath != "" {
		ps, err := readIgnoreFile(excludesPath, nil)
		if err != nil {
			return nil, err
		}
		patterns = append(patterns, ps...)
	}

	ps, err := readIgnoreFile(filepath.Join(repo.commonDir, "info", "exclude"), nil)
	if err != nil {
		return nil, err
	}
	patterns = append(patterns, ps...)

	dir := repo.top
	for i := 0; i <= len(repo.rootDomain); i++ {
		var domain []string
		if i > 0 {
			dir = filepath.Join(dir, repo.rootDomain[i-1])
			domain = repo.rootDomain[:i]
		}
		ps, err := readIgnoreFile(filepath.Join(dir, ".gitignore"), domain)
		if err != nil {
			return nil, err
		}
		patterns = append(patterns, ps...)
	}
	return patterns, nil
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
