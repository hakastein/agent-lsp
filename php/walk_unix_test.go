//go:build unix

package php_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnreadableGitRuleFileFailsOpen(t *testing.T) {
	tests := []struct {
		name   string
		gitDir bool
		files  map[string]string
		lock   string
	}{
		{
			name:   "unreadable .gitignore",
			gitDir: true,
			files:  map[string]string{".gitignore": "skip/\n", "src/Keep.php": walkProbePHP},
			lock:   ".gitignore",
		},
		{
			name:   "unreadable info/exclude",
			gitDir: true,
			files:  map[string]string{".git/info/exclude": "skip/\n", "src/Keep.php": walkProbePHP},
			lock:   ".git/info/exclude",
		},
		{
			name:   "unreadable repo config",
			gitDir: true,
			files:  map[string]string{".git/config": "[core]\n", "src/Keep.php": walkProbePHP},
			lock:   ".git/config",
		},
		{
			name: "unreadable commondir",
			files: map[string]string{
				".git":            "gitdir: wtgit\n",
				"wtgit/commondir": "../common\n",
				"src/Keep.php":    walkProbePHP,
			},
			lock: "wtgit/commondir",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			skipAsRoot(t, true)
			cache(t)
			base, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			root := filepath.Join(base, "root")
			if tt.gitDir {
				initGitDir(t, root)
			}
			writeTree(t, root, tt.files)
			locked := filepath.Join(root, filepath.FromSlash(tt.lock))
			spoil, _ := chmod(t, locked, 0, 0o600)
			spoil()

			_, _, err = tryOpen(t, root)

			require.Error(t, err)
			assert.Contains(t, err.Error(), locked+": permission denied")
		})
	}
}

func TestUnsearchableComposerDirFailsOpen(t *testing.T) {
	skipAsRoot(t, true)
	cache(t)
	root := filepath.Join(t.TempDir(), "root")
	writeTree(t, root, map[string]string{
		"composer.json":                 `{}`,
		"tools/composer/installed.json": "{}\n",
		"tools/Pkg.php":                 walkProbePHP,
	})
	composerDir := filepath.Join(root, "tools", "composer")
	spoil, _ := chmod(t, composerDir, 0o600, 0o755)
	spoil()

	_, _, err := tryOpen(t, root)

	require.Error(t, err)
	assert.Contains(t, err.Error(), filepath.Join(composerDir, "installed.json")+": permission denied")
}
