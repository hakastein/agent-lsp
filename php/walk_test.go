package php_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hakastein/agent-lsp/php"
)

const walkProbePHP = "<?php\n\nclass WalkProbe {}\n"

// writeTree creates files (and directories for entries ending in "/") relative to base.
func writeTree(t *testing.T, base string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(base, filepath.FromSlash(rel))
		if rel[len(rel)-1] == '/' {
			require.NoError(t, os.MkdirAll(p, 0o755))
			continue
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
}

// initGitDir creates the minimal .git directory layout (HEAD, objects/, refs/) without invoking git.
func initGitDir(t *testing.T, dir string) {
	t.Helper()
	writeTree(t, dir, map[string]string{
		".git/HEAD":     "ref: refs/heads/main\n",
		".git/objects/": "",
		".git/refs/":    "",
	})
}

// walkProbes returns "<origin> <relpath>" for every WalkProbe class indexed in root.
func walkProbes(t *testing.T, ix *php.Index, root string) []string {
	t.Helper()
	syms, err := ix.Symbols("WalkProbe")
	require.NoError(t, err)
	out := make([]string, 0, len(syms))
	for _, s := range syms {
		origin := string(s.Origin)
		if origin == "" {
			origin = "root"
		}
		rel, err := filepath.Rel(root, s.File)
		require.NoError(t, err)
		out = append(out, fmt.Sprintf("%s %s", origin, filepath.ToSlash(rel)))
	}
	return out
}

func TestWalkIgnoreRules(t *testing.T) {
	type env struct {
		root string
		home string
	}
	tests := []struct {
		name    string
		arrange func(t *testing.T, e env) (root string, ignore []string)
		want    []string
	}{
		{
			name: "root .gitignore",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":       "# comment\n\nignored.php\nbuild/\n",
					"src/keep.php":     walkProbePHP,
					"src/ignored.php":  walkProbePHP,
					"build/gen.php":    walkProbePHP,
					"build/sub/hi.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/keep.php"},
		},
		{
			name: "nested .gitignore with anchored rule",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					"only.php":            walkProbePHP,
					"sub/.gitignore":      "/only.php\n",
					"sub/only.php":        walkProbePHP,
					"sub/keep.php":        walkProbePHP,
					"sub/deeper/only.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root only.php", "root sub/deeper/only.php", "root sub/keep.php"},
		},
		{
			name: ".gitignore above root when root is a subdirectory of the repo",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":            "/app/gen/\n*.tmp.php\n",
					"app/composer.json":     "{}",
					"app/src/Keep.php":      walkProbePHP,
					"app/src/a.tmp.php":     walkProbePHP,
					"app/gen/Skip.php":      walkProbePHP,
					"other/OutsideRoot.php": walkProbePHP,
				})
				return filepath.Join(e.root, "app"), nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "root inside directory ignored by enclosing repo is walked without git rules",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":                       "/sandbox/\n",
					"sandbox/proj/composer.json":       "{}",
					"sandbox/proj/.gitignore":          "not_applied.php\n",
					"sandbox/proj/src/Keep.php":        walkProbePHP,
					"sandbox/proj/not_applied.php":     walkProbePHP,
					"sandbox/proj/caller_skip.php":     walkProbePHP,
					"sandbox/proj/vendor/acme/Dep.php": walkProbePHP,
				})
				return filepath.Join(e.root, "sandbox", "proj"), []string{"caller_skip.php"}
			},
			want: []string{
				"root not_applied.php",
				"root src/Keep.php",
				"vendor vendor/acme/Dep.php",
			},
		},
		{
			name: "info/exclude in .git directory",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".git/info/exclude": "local/\n",
					"src/Keep.php":      walkProbePHP,
					"local/Skip.php":    walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "info/exclude in worktree via commondir",
			arrange: func(t *testing.T, e env) (string, []string) {
				repo := filepath.Join(e.root, "main")
				wt := filepath.Join(e.root, "wt")
				initGitDir(t, repo)
				writeTree(t, repo, map[string]string{
					".git/info/exclude":           "scratch/\n",
					".git/worktrees/wt/HEAD":      "ref: refs/heads/wt\n",
					".git/worktrees/wt/commondir": "../..\n",
				})
				writeTree(t, wt, map[string]string{
					".git":             "gitdir: " + filepath.ToSlash(filepath.Join(repo, ".git", "worktrees", "wt")) + "\n",
					"src/Keep.php":     walkProbePHP,
					"scratch/Skip.php": walkProbePHP,
				})
				return wt, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "core.excludesFile from global ~/.gitconfig with tilde expansion",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.home, map[string]string{
					".gitconfig":     "[CORE]\n\texcludesFile = \"~/.my_git_ignore\" ; comment\n",
					".my_git_ignore": "global_skip/\n",
				})
				writeTree(t, e.root, map[string]string{
					"src/Keep.php":         walkProbePHP,
					"global_skip/Skip.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "repo config core.excludesFile overrides global ~/.gitconfig",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.home, map[string]string{
					".gitconfig":     "[core]\n\texcludesfile = ~/.global_ignore\n",
					".global_ignore": "from_global/\n",
				})
				writeTree(t, e.root, map[string]string{
					".git/config":          "[core]\n\texcludesFile = .repo_ignore\n",
					".repo_ignore":         "from_repo/\n",
					"src/Keep.php":         walkProbePHP,
					"from_global/Keep.php": walkProbePHP,
					"from_repo/Skip.php":   walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root from_global/Keep.php", "root src/Keep.php"},
		},
		{
			name: "core.excludesFile from $XDG_CONFIG_HOME/git/config",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				xdg := filepath.Join(e.home, "xdg")
				t.Setenv("XDG_CONFIG_HOME", xdg)
				writeTree(t, xdg, map[string]string{
					"git/config":    "[core]\n\texcludesFile = " + filepath.ToSlash(filepath.Join(xdg, "custom_ignore")) + "\n",
					"custom_ignore": "xdg_cfg_skip/\n",
				})
				writeTree(t, e.root, map[string]string{
					"src/Keep.php":          walkProbePHP,
					"xdg_cfg_skip/Skip.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "default ~/.config/git/ignore",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.home, map[string]string{
					".config/git/ignore": "default_skip/\n",
				})
				writeTree(t, e.root, map[string]string{
					"src/Keep.php":          walkProbePHP,
					"default_skip/Skip.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "default $XDG_CONFIG_HOME/git/ignore",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				xdg := filepath.Join(e.home, "xdg")
				t.Setenv("XDG_CONFIG_HOME", xdg)
				writeTree(t, xdg, map[string]string{
					"git/ignore": "xdg_skip/\n",
				})
				writeTree(t, e.root, map[string]string{
					"src/Keep.php":      walkProbePHP,
					"xdg_skip/Skip.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "vendor ignored by git is still indexed, ignoring package .gitignore and nested .git",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				initGitDir(t, filepath.Join(e.root, "vendor", "acme", "pkg"))
				writeTree(t, e.root, map[string]string{
					".gitignore":                     "/vendor/\n*.ignored.php\n",
					"src/Keep.php":                   walkProbePHP,
					"src/a.ignored.php":              walkProbePHP,
					"vendor/acme/pkg/.gitignore":     "*.php\n",
					"vendor/acme/pkg/.git/junk.php":  walkProbePHP,
					"vendor/acme/pkg/src/Lib.php":    walkProbePHP,
					"vendor/acme/pkg/a.ignored.php":  walkProbePHP,
					"vendor/acme/wt/.git":            "gitdir: /elsewhere\n",
					"vendor/acme/wt/WorktreePkg.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{
				"root src/Keep.php",
				"vendor vendor/acme/pkg/a.ignored.php",
				"vendor vendor/acme/pkg/src/Lib.php",
				"vendor vendor/acme/wt/WorktreePkg.php",
			},
		},
		{
			name: "composer config.vendor-dir custom directory",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				initGitDir(t, filepath.Join(e.root, "deps", "acme", "pkg"))
				writeTree(t, e.root, map[string]string{
					".gitignore":               "deps/\n",
					"composer.json":            `{"config":{"vendor-dir":"deps"}}`,
					"src/Keep.php":             walkProbePHP,
					"deps/acme/pkg/.gitignore": "*.php\n",
					"deps/acme/pkg/Client.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php", "vendor deps/acme/pkg/Client.php"},
		},
		{
			name: "composer config.vendor-dir nested inside git-ignored parent",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":               "third_party/\n",
					"composer.json":            `{"config":{"vendor-dir":"third_party/deps"}}`,
					"src/Keep.php":             walkProbePHP,
					"third_party/Sibling.php":  walkProbePHP,
					"third_party/deps/Pkg.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php", "vendor third_party/deps/Pkg.php"},
		},
		{
			name: "intermediate nested repo stops descent to composer config.vendor-dir",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				initGitDir(t, filepath.Join(e.root, "third_party", "sub"))
				writeTree(t, e.root, map[string]string{
					".gitignore":                   "third_party/\n",
					"composer.json":                `{"config":{"vendor-dir":"third_party/sub/deps"}}`,
					"src/Keep.php":                 walkProbePHP,
					"third_party/sub/deps/Pkg.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "composer config.vendor-dir outside root disables vendor rule",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":           "/vendor/\n",
					"composer.json":        `{"config":{"vendor-dir":"../shared-vendor"}}`,
					"src/Keep.php":         walkProbePHP,
					"vendor/acme/Skip.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "composer empty array config defaults to vendor",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":          "/vendor/\n",
					"composer.json":       `{"config": []}`,
					"src/Keep.php":        walkProbePHP,
					"vendor/acme/Dep.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root src/Keep.php", "vendor vendor/acme/Dep.php"},
		},
		{
			name: "caller ignore excludes entire vendor",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					"src/Keep.php":         walkProbePHP,
					"vendor/acme/Skip.php": walkProbePHP,
				})
				return e.root, []string{"/vendor/"}
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "caller ignore excludes one package inside vendor",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":               "/vendor/\n",
					"src/Keep.php":             walkProbePHP,
					"vendor/acme/big/Big.php":  walkProbePHP,
					"vendor/acme/ok/Small.php": walkProbePHP,
				})
				return e.root, []string{"/vendor/acme/big/"}
			},
			want: []string{"root src/Keep.php", "vendor vendor/acme/ok/Small.php"},
		},
		{
			name: "nested repositories are skipped while empty .git dir and broken .git files are walked",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				initGitDir(t, filepath.Join(e.root, "subrepo"))
				wtMain := t.TempDir()
				initGitDir(t, wtMain)
				writeTree(t, wtMain, map[string]string{
					".git/worktrees/wt/HEAD":      "ref: refs/heads/wt\n",
					".git/worktrees/wt/commondir": "../..\n",
				})
				wtGitdir := filepath.ToSlash(filepath.Join(wtMain, ".git", "worktrees", "wt"))
				writeTree(t, e.root, map[string]string{
					"src/Keep.php":             walkProbePHP,
					"subrepo/Hidden.php":       walkProbePHP,
					"worktree/.git":            "gitdir: " + wtGitdir + "\n",
					"worktree/Hidden.php":      walkProbePHP,
					"empty_git/.git/":          "",
					"empty_git/Keep.php":       walkProbePHP,
					"plain_git_file/.git":      "not a gitdir\n",
					"plain_git_file/Keep.php":  walkProbePHP,
					"broken_git_file/.git":     "gitdir: /nonexistent/x\n",
					"broken_git_file/Keep.php": walkProbePHP,
					"gitfile_to_file/notadir":  "hello\n",
					"gitfile_to_file/.git":     "gitdir: ./notadir\n",
					"gitfile_to_file/Keep.php": walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{
				"root broken_git_file/Keep.php",
				"root empty_git/Keep.php",
				"root gitfile_to_file/Keep.php",
				"root plain_git_file/Keep.php",
				"root src/Keep.php",
			},
		},
		{
			name: "root outside any git repo ignores .gitignore and applies caller ignore",
			arrange: func(t *testing.T, e env) (string, []string) {
				writeTree(t, e.root, map[string]string{
					".git/":               "",
					"app/composer.json":   "{}",
					"app/.gitignore":      "not_a_repo.php\n",
					"app/not_a_repo.php":  walkProbePHP,
					"app/caller_skip.php": walkProbePHP,
					"app/src/Keep.php":    walkProbePHP,
				})
				return filepath.Join(e.root, "app"), []string{"caller_skip.php"}
			},
			want: []string{"root not_a_repo.php", "root src/Keep.php"},
		},
		{
			name: "negation last match wins, dir-only, double-star, bracket negation",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":       "*.gen.php\n!keep.gen.php\nagain.gen.php\n!again.gen.php\nagain.gen.php\nonlydir/\na/**/mid.php\n[!a].php\n",
					"a.php":            walkProbePHP,
					"b.php":            walkProbePHP,
					"skip.gen.php":     walkProbePHP,
					"keep.gen.php":     walkProbePHP,
					"again.gen.php":    walkProbePHP,
					"onlydir/Skip.php": walkProbePHP,
					"a/x/y/mid.php":    walkProbePHP,
					"a/x/y/Keep.php":   walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root a.php", "root a/x/y/Keep.php", "root keep.gen.php"},
		},
		{
			name: "caller negation re-includes git-ignored directory, but not file inside excluded directory",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore":         "dir1/\ndir2/\n",
					"dir1/Reinc.php":     walkProbePHP,
					"dir2/StillSkip.php": walkProbePHP,
					"src/Keep.php":       walkProbePHP,
				})
				return e.root, []string{"!/dir1/", "!/dir2/StillSkip.php"}
			},
			want: []string{"root dir1/Reinc.php", "root src/Keep.php"},
		},
		{
			name: "fork gitignore case: a/**/* with !a/b still ignores a/b/c.php",
			arrange: func(t *testing.T, e env) (string, []string) {
				initGitDir(t, e.root)
				writeTree(t, e.root, map[string]string{
					".gitignore": "a/**/*\n!a/b\n",
					"top.php":    walkProbePHP,
					"a/b/c.php":  walkProbePHP,
				})
				return e.root, nil
			},
			want: []string{"root top.php"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			cacheAt(t, home)
			root := filepath.Join(t.TempDir(), "root")
			require.NoError(t, os.MkdirAll(root, 0o755))
			openRoot, ignore := tt.arrange(t, env{root: root, home: home})

			ix, _ := openWith(t, openRoot, php.Options{Ignore: ignore})

			assert.Equal(t, tt.want, walkProbes(t, ix, openRoot))
		})
	}
}

func TestWalkSymlinkIgnoreRules(t *testing.T) {
	tests := []struct {
		name    string
		arrange func(t *testing.T, base string) (root string, ignore []string)
		want    []string
	}{
		{
			name: "git dir-only rule does not exclude symlink to dir; non-dir-only rule, caller dir-only rule and target-path rule apply; outside .gitignore ignored",
			arrange: func(t *testing.T, base string) (string, []string) {
				root := filepath.Join(base, "root")
				outside := filepath.Join(base, "outside")
				initGitDir(t, root)
				writeTree(t, root, map[string]string{
					".gitignore":   "dir_only_link/\ndir_only_link/ignored.php\nskip_link\nreinc_link\nvia_link/ignored.php\n",
					"src/Keep.php": walkProbePHP,
				})
				writeTree(t, outside, map[string]string{
					"dir_only/Keep.php":    walkProbePHP,
					"dir_only/ignored.php": walkProbePHP,
					"kept/.gitignore":      "*.php\n",
					"kept/Keep.php":        walkProbePHP,
					"kept/ignored.php":     walkProbePHP,
					"skipped/Skip.php":     walkProbePHP,
					"caller_skip/Skip.php": walkProbePHP,
					"reinc/Keep.php":       walkProbePHP,
				})
				symlink(t, filepath.Join(outside, "dir_only"), filepath.Join(root, "dir_only_link"))
				symlink(t, filepath.Join(outside, "kept"), filepath.Join(root, "via_link"))
				symlink(t, filepath.Join(outside, "skipped"), filepath.Join(root, "skip_link"))
				symlink(t, filepath.Join(outside, "caller_skip"), filepath.Join(root, "caller_skip_link"))
				symlink(t, filepath.Join(outside, "reinc"), filepath.Join(root, "reinc_link"))
				return root, []string{"/caller_skip_link/", "!/reinc_link/"}
			},
			want: []string{
				"root dir_only_link/Keep.php",
				"root reinc_link/Keep.php",
				"root src/Keep.php",
				"root via_link/Keep.php",
			},
		},
		{
			name: "caller dir-only rule excludes Composer path-repository symlink inside vendor",
			arrange: func(t *testing.T, base string) (string, []string) {
				root := filepath.Join(base, "root")
				initGitDir(t, root)
				writeTree(t, root, map[string]string{
					".gitignore":               "/vendor/\n",
					"src/Keep.php":             walkProbePHP,
					"vendor/acme/ok/Small.php": walkProbePHP,
					"pkgs/big/b.php":           walkProbePHP,
				})
				symlink(t, filepath.Join("..", "..", "pkgs", "big"), filepath.Join(root, "vendor", "acme", "big"))
				return root, []string{"/vendor/acme/big/"}
			},
			want: []string{
				"root pkgs/big/b.php",
				"root src/Keep.php",
				"vendor vendor/acme/ok/Small.php",
			},
		},
		{
			name: "caller dir-only rule excludes symlinked vendor directory",
			arrange: func(t *testing.T, base string) (string, []string) {
				root := filepath.Join(base, "root")
				deps := filepath.Join(base, "deps")
				initGitDir(t, root)
				writeTree(t, root, map[string]string{
					".gitignore":   "/vendor/\n",
					"src/Keep.php": walkProbePHP,
				})
				writeTree(t, deps, map[string]string{
					"acme/a.php": walkProbePHP,
				})
				symlink(t, deps, filepath.Join(root, "vendor"))
				return root, []string{"/vendor/"}
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "symlinked .gitignore at root and subdirectory is not read",
			arrange: func(t *testing.T, base string) (string, []string) {
				root := filepath.Join(base, "root")
				outside := filepath.Join(base, "outside")
				initGitDir(t, root)
				writeTree(t, outside, map[string]string{
					"root_ignore": "root_kept.php\n",
					"sub_ignore":  "sub_kept.php\n",
				})
				writeTree(t, root, map[string]string{
					"root_kept.php":    walkProbePHP,
					"sub/sub_kept.php": walkProbePHP,
				})
				symlink(t, filepath.Join(outside, "root_ignore"), filepath.Join(root, ".gitignore"))
				symlink(t, filepath.Join(outside, "sub_ignore"), filepath.Join(root, "sub", ".gitignore"))
				return root, nil
			},
			want: []string{"root root_kept.php", "root sub/sub_kept.php"},
		},
		{
			name: "symlink to directory inside git-ignored directory re-included by caller",
			arrange: func(t *testing.T, base string) (string, []string) {
				root := filepath.Join(base, "root")
				initGitDir(t, root)
				writeTree(t, root, map[string]string{
					".gitignore":               "ignored/\ntarget/\n",
					"ignored/realdir/Real.php": walkProbePHP,
					"ignored/sub/":             "",
					"target/Sym.php":           walkProbePHP,
				})
				symlink(t, filepath.Join("..", "target"), filepath.Join(root, "ignored", "lnk"))
				symlink(t, filepath.Join("..", "..", "target"), filepath.Join(root, "ignored", "sub", "lnk"))
				return root, []string{"!/ignored/"}
			},
			want: []string{
				"root ignored/lnk/Sym.php",
				"root ignored/realdir/Real.php",
				"root ignored/sub/lnk/Sym.php",
			},
		},
		{
			name: "nested .git file pointing to symlink loop is walked",
			arrange: func(t *testing.T, base string) (string, []string) {
				root := filepath.Join(base, "root")
				initGitDir(t, root)
				writeTree(t, root, map[string]string{
					"sub/.git":     "gitdir: ./loop_a\n",
					"sub/Keep.php": walkProbePHP,
				})
				symlink(t, "loop_b", filepath.Join(root, "sub", "loop_a"))
				symlink(t, "loop_a", filepath.Join(root, "sub", "loop_b"))
				return root, nil
			},
			want: []string{"root sub/Keep.php"},
		},
		{
			name: "root opened via symlink finds enclosing repo from canonical path",
			arrange: func(t *testing.T, base string) (string, []string) {
				mono := filepath.Join(base, "mono")
				links := filepath.Join(base, "links")
				initGitDir(t, mono)
				writeTree(t, mono, map[string]string{
					".gitignore":        "/app/gen/\n",
					"app/composer.json": "{}",
					"app/src/Keep.php":  walkProbePHP,
					"app/gen/g.php":     walkProbePHP,
				})
				require.NoError(t, os.MkdirAll(links, 0o755))
				link := filepath.Join(links, "app")
				symlink(t, filepath.Join(mono, "app"), link)
				return link, nil
			},
			want: []string{"root src/Keep.php"},
		},
		{
			name: "root symlink inside repo A pointing into repo B uses rules of repo B",
			arrange: func(t *testing.T, base string) (string, []string) {
				repoA := filepath.Join(base, "repoA")
				repoB := filepath.Join(base, "repoB")
				initGitDir(t, repoA)
				initGitDir(t, repoB)
				writeTree(t, repoA, map[string]string{
					".gitignore": "from_a.php\n",
				})
				writeTree(t, repoB, map[string]string{
					".gitignore":         "from_b.php\n",
					"proj/composer.json": "{}",
					"proj/from_a.php":    walkProbePHP,
					"proj/from_b.php":    walkProbePHP,
				})
				link := filepath.Join(repoA, "link_to_b")
				symlink(t, filepath.Join(repoB, "proj"), link)
				return link, nil
			},
			want: []string{"root from_a.php"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			cacheAt(t, home)
			openRoot, ignore := tt.arrange(t, t.TempDir())

			ix, _ := openWith(t, openRoot, php.Options{Ignore: ignore})

			assert.Equal(t, tt.want, walkProbes(t, ix, openRoot))
		})
	}
}

func TestOpenFailsOnBrokenGitFile(t *testing.T) {
	tests := []struct {
		name    string
		arrange func(t *testing.T, base string) (root, badGit string)
	}{
		{
			name: "nonexistent gitdir above root",
			arrange: func(t *testing.T, base string) (string, string) {
				writeTree(t, base, map[string]string{
					".git":              "gitdir: /nonexistent/x\n",
					"app/composer.json": "{}",
					"app/src/Keep.php":  walkProbePHP,
				})
				return filepath.Join(base, "app"), filepath.Join(base, ".git")
			},
		},
		{
			name: "gitdir pointing to empty directory above root",
			arrange: func(t *testing.T, base string) (string, string) {
				writeTree(t, base, map[string]string{
					"notgit/":           "",
					".git":              "gitdir: notgit\n",
					"app/composer.json": "{}",
					"app/src/Keep.php":  walkProbePHP,
				})
				return filepath.Join(base, "app"), filepath.Join(base, ".git")
			},
		},
		{
			name: "plain .git file without gitdir above root",
			arrange: func(t *testing.T, base string) (string, string) {
				writeTree(t, base, map[string]string{
					".git":              "not a gitdir\n",
					"app/composer.json": "{}",
					"app/src/Keep.php":  walkProbePHP,
				})
				return filepath.Join(base, "app"), filepath.Join(base, ".git")
			},
		},
		{
			name: "nonexistent gitdir at root",
			arrange: func(t *testing.T, base string) (string, string) {
				writeTree(t, base, map[string]string{
					".git":         "gitdir: /nonexistent/x\n",
					"src/Keep.php": walkProbePHP,
				})
				return base, filepath.Join(base, ".git")
			},
		},
		{
			name: "gitdir pointing to regular file at root",
			arrange: func(t *testing.T, base string) (string, string) {
				writeTree(t, base, map[string]string{
					"composer.json": "{}",
					"notadir":       "hello\n",
					".git":          "gitdir: ./notadir\n",
					"src/Keep.php":  walkProbePHP,
				})
				return base, filepath.Join(base, ".git")
			},
		},
		{
			name: "gitdir pointing to regular file above root",
			arrange: func(t *testing.T, base string) (string, string) {
				writeTree(t, base, map[string]string{
					"notadir":           "hello\n",
					".git":              "gitdir: ./notadir\n",
					"app/composer.json": "{}",
					"app/src/Keep.php":  walkProbePHP,
				})
				return filepath.Join(base, "app"), filepath.Join(base, ".git")
			},
		},
		{
			name: "gitdir pointing to symlink loop above root",
			arrange: func(t *testing.T, base string) (string, string) {
				writeTree(t, base, map[string]string{
					".git":              "gitdir: ./loop_a\n",
					"app/composer.json": "{}",
					"app/src/Keep.php":  walkProbePHP,
				})
				symlink(t, "loop_b", filepath.Join(base, "loop_a"))
				symlink(t, "loop_a", filepath.Join(base, "loop_b"))
				return filepath.Join(base, "app"), filepath.Join(base, ".git")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			base, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			root, badGit := tt.arrange(t, base)

			_, _, err = tryOpen(t, root)

			require.Error(t, err)
			assert.Contains(t, err.Error(), badGit)
		})
	}
}

func TestOpenFailsOnInvalidComposerJSON(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"invalid JSON", "{not json"},
		{"top-level array", "[]"},
		{"non-object config", `{"config": 123}`},
		{"non-empty array config", `{"config": ["vendor"]}`},
		{"null config", `{"config": null}`},
		{"non-string vendor-dir", `{"config": {"vendor-dir": 42}}`},
		{"null vendor-dir", `{"config": {"vendor-dir": null}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := filepath.Join(t.TempDir(), "root")
			writeTree(t, root, map[string]string{
				"composer.json": tt.content,
				"src/Keep.php":  walkProbePHP,
			})

			_, _, err := tryOpen(t, root)

			require.Error(t, err)
			assert.Contains(t, err.Error(), filepath.Join(root, "composer.json"))
		})
	}
}
