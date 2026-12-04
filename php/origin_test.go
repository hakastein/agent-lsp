package php_test

import (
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
		{"file with a vendor segment under custom vendor-dir", customIx, filepath.Join(customRoot, "sub", "vendor", "Inner.php"), agentlsp.OriginVendor},
		{"sibling sharing vendor-dir prefix", customIx, filepath.Join(customRoot, "deps-extra", "App.php"), agentlsp.OriginRoot},
		{"stub file from Symbols", ix, stubPath, agentlsp.OriginStd},
		{"nonexistent file under stubs directory", ix, filepath.Join(filepath.Dir(stubPath), "Missing.php"), agentlsp.OriginStd},
		{"file outside the root", ix, filepath.Join(root, "..", "other", "Lib.php"), agentlsp.OriginModule},
		{"file outside the root with vendor segment", ix, filepath.Join(root, "..", "vendor", "Lib.php"), agentlsp.OriginModule},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.ix.Origin(tt.path))
		})
	}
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
