package php_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/php"
)

// Origin of a file follows the rule of the Origin of a Declaration; the file need not exist.
func TestOrigin(t *testing.T) {
	cache(t)
	root := newRoot(t, "decls")
	ix, _ := open(t, root)

	customRoot := filepath.Join(t.TempDir(), "custom")
	writeTree(t, customRoot, map[string]string{
		"composer.json":        `{"config":{"vendor-dir":"deps"}}`,
		"src/App.php":          "<?php\nclass App {}\n",
		"deps/acme/Pkg.php":    "<?php\nclass Pkg {}\n",
		"sub/vendor/Inner.php": "<?php\nclass Inner {}\n",
	})
	customIx, _ := open(t, customRoot)

	vrRoot := newRoot(t, "vendorrules")
	vrDefault, _ := open(t, vrRoot)
	vrExplicit, _ := openWith(t, vrRoot, php.Options{Vendor: []string{"views/partner/vendor"}})
	vrBackslash, _ := openWith(t, vrRoot, php.Options{Vendor: []string{`views\partner\vendor\`}})
	vrEmpty, _ := openWith(t, vrRoot, php.Options{Vendor: []string{}})

	edgeRoot := filepath.Join(t.TempDir(), "edge")
	initGitDir(t, edgeRoot)
	writeTree(t, edgeRoot, map[string]string{
		".gitignore":                             "ignored-tool/\nexplicit-ignored/\n",
		"composer.json":                          `{}`,
		"src/App.php":                            "<?php\nclass EdgeApp {}\n",
		"no-installed/composer/autoload.php":     "<?php\nclass NoInstalled {}\n",
		"dir-installed/composer/installed.json/": "",
		"dir-installed/Pkg.php":                  "<?php\nclass DirInstalled {}\n",
		"ignored-tool/composer/installed.json":   "{}\n",
		"ignored-tool/Pkg.php":                   "<?php\nclass IgnoredTool {}\n",
		"explicit-ignored/Pkg.php":               "<?php\nclass ExplicitIgnored {}\n",
	})
	edgeIx, _ := open(t, edgeRoot)
	edgeExplicitIx, _ := openWith(t, edgeRoot, php.Options{Vendor: []string{"explicit-ignored"}})

	stubSyms, err := ix.Symbols("ReflectionClass")
	require.NoError(t, err)
	require.Len(t, stubSyms, 1)
	stubPath := stubSyms[0].File

	tests := []struct {
		name string
		ix   *php.Index
		path string
		want agentlsp.Origin
	}{
		{"file of the root", ix, filepath.Join(root, "src", "Shop", "Cart.php"), agentlsp.OriginRoot},
		{"nonexistent file of the root", ix, filepath.Join(root, "src", "Missing.php"), agentlsp.OriginRoot},
		{"file in vendor", ix, filepath.Join(root, "vendor", "acme", "lib", "src", "Client.php"), agentlsp.OriginVendor},
		{"nonexistent file in vendor", ix, filepath.Join(root, "vendor", "acme", "Missing.php"), agentlsp.OriginVendor},
		{"file in config.vendor-dir", customIx, filepath.Join(customRoot, "deps", "acme", "Pkg.php"), agentlsp.OriginVendor},
		{"file with a vendor segment outside vendor-dir", customIx, filepath.Join(customRoot, "sub", "vendor", "Inner.php"), agentlsp.OriginRoot},
		{"sibling sharing vendor-dir prefix", customIx, filepath.Join(customRoot, "deps-extra", "App.php"), agentlsp.OriginRoot},
		{"stub file from Symbols", ix, stubPath, agentlsp.OriginStd},
		{"nonexistent file under stubs directory", ix, filepath.Join(filepath.Dir(stubPath), "Missing.php"), agentlsp.OriginStd},
		{"file outside the root", ix, filepath.Join(root, "..", "other", "Lib.php"), agentlsp.OriginModule},
		{"file outside the root with vendor segment", ix, filepath.Join(root, "..", "vendor", "Lib.php"), agentlsp.OriginModule},
		{"project directory with vendor segment", vrDefault, filepath.Join(vrRoot, "views", "partner", "vendor", "acme.html.php"), agentlsp.OriginRoot},
		{"vendor-dir in vendorrules", vrDefault, filepath.Join(vrRoot, "vendor", "acme", "lib", "src", "Lib.php"), agentlsp.OriginVendor},
		{"nonexistent file under vendor-dir in vendorrules", vrDefault, filepath.Join(vrRoot, "vendor", "acme", "Missing.php"), agentlsp.OriginVendor},
		{"nested Composer install", vrDefault, filepath.Join(vrRoot, "tools", "cs", "vendor", "fixer", "src", "Fixer.php"), agentlsp.OriginVendor},
		{"sibling of nested Composer install", vrDefault, filepath.Join(vrRoot, "tools", "cs", "run.php"), agentlsp.OriginRoot},
		{"explicit vendor directory", vrExplicit, filepath.Join(vrRoot, "views", "partner", "vendor", "acme.html.php"), agentlsp.OriginVendor},
		{"explicit vendor directory with backslashes", vrBackslash, filepath.Join(vrRoot, "views", "partner", "vendor", "acme.html.php"), agentlsp.OriginVendor},
		{"explicit vendor replaces vendor-dir", vrExplicit, filepath.Join(vrRoot, "vendor", "acme", "lib", "src", "Lib.php"), agentlsp.OriginRoot},
		{"explicit vendor replaces nested installed.json", vrExplicit, filepath.Join(vrRoot, "tools", "cs", "vendor", "fixer", "src", "Fixer.php"), agentlsp.OriginRoot},
		{"empty explicit vendor disables vendor-dir", vrEmpty, filepath.Join(vrRoot, "vendor", "acme", "lib", "src", "Lib.php"), agentlsp.OriginRoot},
		{"empty explicit vendor disables nested installed.json", vrEmpty, filepath.Join(vrRoot, "tools", "cs", "vendor", "fixer", "src", "Fixer.php"), agentlsp.OriginRoot},
		{"composer dir without installed.json", edgeIx, filepath.Join(edgeRoot, "no-installed", "composer", "autoload.php"), agentlsp.OriginRoot},
		{"composer/installed.json as directory", edgeIx, filepath.Join(edgeRoot, "dir-installed", "Pkg.php"), agentlsp.OriginRoot},
		{"installed.json inside git-ignored dir", edgeIx, filepath.Join(edgeRoot, "ignored-tool", "Pkg.php"), agentlsp.OriginRoot},
		{"explicit vendor on git-ignored dir still marks origin", edgeExplicitIx, filepath.Join(edgeRoot, "explicit-ignored", "Pkg.php"), agentlsp.OriginVendor},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.ix.Origin(tt.path))
		})
	}

	// Explicit Vendor does not change the walk: git-ignored explicit-ignored/Pkg.php is not indexed.
	syms, err := edgeExplicitIx.Symbols("ExplicitIgnored")
	require.NoError(t, err)
	assert.Empty(t, syms)
}

func TestOriginInstalledJsonSymlink(t *testing.T) {
	cache(t)
	root := filepath.Join(t.TempDir(), "root")
	target := filepath.Join(t.TempDir(), "real-installed.json")
	require.NoError(t, os.WriteFile(target, []byte("{}\n"), 0o600))
	writeTree(t, root, map[string]string{
		"composer.json":           `{}`,
		"tools/composer/keep.php": "<?php\nclass Keep {}\n",
		"tools/Pkg.php":           "<?php\nclass ToolPkg {}\n",
	})
	symlink(t, target, filepath.Join(root, "tools", "composer", "installed.json"))

	ix, _ := open(t, root)
	assert.Equal(t, agentlsp.OriginVendor, ix.Origin(filepath.Join(root, "tools", "Pkg.php")))
}

func TestOpenVendorErrors(t *testing.T) {
	cache(t)
	root := newRoot(t, "vendorrules")

	tests := []struct {
		name   string
		vendor []string
		want   string
	}{
		{"absolute path", []string{"/abs"}, `php: vendor "/abs": not a path under the root`},
		{"parent traversal", []string{"../x"}, `php: vendor "../x": not a path under the root`},
		{"dot", []string{"."}, `php: vendor ".": not a path under the root`},
		{"empty entry", []string{""}, `php: vendor "": not a path under the root`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := tryOpenWith(t, root, php.Options{Vendor: tt.vendor})
			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestSymbolsOrderWithVendorSegmentInRoot(t *testing.T) {
	cache(t)
	root := newRoot(t, "vendorrules")
	ix, _ := open(t, root)

	syms, err := ix.Symbols("PartnerBanner")
	require.NoError(t, err)
	require.Len(t, syms, 2)
	assert.Equal(t, []string{
		filepath.Join(root, "views", "partner", "vendor", "acme.html.php"),
		filepath.Join(root, "vendor", "acme", "lib", "src", "Lib.php"),
	}, []string{syms[0].File, syms[1].File})
	assert.Equal(t, []agentlsp.Origin{agentlsp.OriginRoot, agentlsp.OriginVendor}, []agentlsp.Origin{syms[0].Origin, syms[1].Origin})
}

// Symbol.Origin in answers matches Index.Origin(Symbol.File) for root, vendor, config.vendor-dir and stubs.
func TestOriginMatchesSymbolOrigin(t *testing.T) {
	cache(t)
	root := newRoot(t, "decls")
	ix, _ := open(t, root)

	customRoot := filepath.Join(t.TempDir(), "custom")
	writeTree(t, customRoot, map[string]string{
		"composer.json":     `{"config":{"vendor-dir":"deps"}}`,
		"src/App.php":       "<?php\nclass App {}\n",
		"deps/acme/Pkg.php": "<?php\nclass Pkg {}\n",
	})
	customIx, _ := open(t, customRoot)

	tests := []struct {
		name   string
		ix     *php.Index
		symbol string
		want   agentlsp.Origin
	}{
		{"root symbol", ix, `Shop\Cart`, agentlsp.OriginRoot},
		{"vendor symbol", ix, `Vendor\Lib\Client`, agentlsp.OriginVendor},
		{"config.vendor-dir symbol", customIx, "Pkg", agentlsp.OriginVendor},
		{"stub symbol", ix, "ReflectionClass", agentlsp.OriginStd},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			syms, err := tt.ix.Symbols(tt.symbol)
			require.NoError(t, err)
			require.Len(t, syms, 1)
			assert.Equal(t, tt.want, syms[0].Origin)
			assert.Equal(t, syms[0].Origin, tt.ix.Origin(syms[0].File))
		})
	}
}
