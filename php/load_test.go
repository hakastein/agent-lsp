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

func TestLoadingRules(t *testing.T) {
	cache(t)
	root := newRoot(t, "loading")
	ixDefault, _ := open(t, root)
	ixAutoload, _ := openWith(t, root, php.Options{Autoload: []string{"custom"}})
	ixTests, _ := openWith(t, root, php.Options{Tests: []string{"legacy"}})
	ixOverride, _ := openWith(t, root, php.Options{
		Autoload: []string{"tests/TypesDouble.php"},
		Tests:    []string{"src/Types.php"},
	})

	tests := []struct {
		name string
		ix   *php.Index
		at   place
		want []string
	}{
		{
			name: "non-test place resolves loaded declaration over test double and unloaded copy",
			ix:   ixDefault,
			at:   place{"src/Report.php", "INCOME ."},
			want: []string{"root src/Types.php:11:18 INCOME"},
		},
		{
			name: "test place resolves member present in one declaration",
			ix:   ixDefault,
			at:   place{"tests/ReportTest.php", "INCOME ."},
			want: []string{"root src/Types.php:11:18 INCOME"},
		},
		{
			name: "test place resolves member present only on test double",
			ix:   ixDefault,
			at:   place{"tests/ReportTest.php", "ONLY_DOUBLE ."},
			want: []string{"root tests/TypesDouble.php:7:18 ONLY_DOUBLE"},
		},
		{
			name: "PSR-4 checks path against class name so classmap copy wins over wrong path",
			ix:   ixDefault,
			at:   place{"src/Report.php", "TAG;"},
			want: []string{"root lib/Other.php:11:18 TAG"},
		},
		{
			name: "exclude-from-classmap leaves both copies unloaded and differing hierarchies empty",
			ix:   ixDefault,
			at:   place{"src/Report.php", "CODE;"},
			want: nil,
		},
		{
			name: "vendor installed.json PSR-4 wins over unloaded copy",
			ix:   ixDefault,
			at:   place{"src/Report.php", "LABEL;"},
			want: []string{"vendor vendor/acme/lib/src/Thing.php:11:18 LABEL"},
		},
		{
			name: "PSR-0 keeps prefix and maps short-name underscores to path separators",
			ix:   ixDefault,
			at:   place{"src/Report.php", "KIND;"},
			want: []string{"root psr0/Legacy/Util/Str.php:9:18 KIND"},
		},
		{
			name: "explicit Autoload resolves custom directory over unloaded copy",
			ix:   ixAutoload,
			at:   place{"src/Report.php", "VALUE;"},
			want: []string{"root custom/Own.php:11:18 VALUE"},
		},
		{
			name: "without explicit Autoload unloaded copies with differing hierarchies stay empty",
			ix:   ixDefault,
			at:   place{"src/Report.php", "VALUE;"},
			want: nil,
		},
		{
			name: "explicit Tests marks directory as test code so it sees all declarations",
			ix:   ixTests,
			at:   place{"legacy/LegacyCheck.php", "ONLY_DOUBLE ."},
			want: []string{"root tests/TypesDouble.php:7:18 ONLY_DOUBLE"},
		},
		{
			name: "explicit Tests does not disturb non-test resolution of loaded declaration",
			ix:   ixTests,
			at:   place{"src/Report.php", "INCOME ."},
			want: []string{"root src/Types.php:11:18 INCOME"},
		},
		{
			name: "PHPUnit exclude keeps directory non-test so it competes with unloaded copy",
			ix:   ixDefault,
			at:   place{"src/Report.php", "VAL;"},
			want: nil,
		},
		{
			name: "Definition on class name from non-test place returns only visible declaration",
			ix:   ixDefault,
			at:   place{"src/Report.php", "Types();"},
			want: []string{"root src/Types.php:9:7 Types"},
		},
		{
			name: "Definition on class name from test place returns all declarations of key",
			ix:   ixDefault,
			at:   place{"tests/ReportTest.php", "Types();"},
			want: []string{
				"root devtests/DevDouble.php:5:7 Types",
				"root legacy/Types.php:5:7 Types",
				"root src/Types.php:9:7 Types",
				"root tests/TypesDouble.php:5:7 Types",
			},
		},
		{
			name: "explicit Autoload and Tests override discovered rules",
			ix:   ixOverride,
			at:   place{"src/Report.php", "Types();"},
			want: []string{"root tests/TypesDouble.php:5:7 Types"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, shownDefinition(t, tt.ix, root, tt.at))
		})
	}

	t.Run("changing Options.Autoload or Tests reuses cached facts without reparsing", func(t *testing.T) {
		_, log := openWith(t, root, php.Options{Autoload: []string{"custom"}, Tests: []string{"legacy"}})
		assert.Contains(t, log, indexed(19, 0))
	})
}

func TestLoadingVariants(t *testing.T) {
	t.Run("exclude-from-classmap applies to PSR-4 when classmap-authoritative is true", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{
  "config": {
    "classmap-authoritative": true
  },
  "autoload": {
    "psr-4": {"App\\": "src/"},
    "exclude-from-classmap": ["src/Types.php"]
  }
}`), 0o644))
		ix, _ := open(t, root)
		// src/Types.php is excluded from PSR-4, so src/Types.php and legacy/Types.php are both unloaded with differing hierarchies.
		assert.Empty(t, shownDefinition(t, ix, root, place{"src/Report.php", "INCOME ."}))
	})

	t.Run("phpunit.xml takes precedence over phpunit.xml.dist", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		// phpunit.xml marks only spec/ as tests, NOT tests/; so tests/TypesDouble.php is non-test (unloaded)
		// and tests/ReportTest.php is non-test (cannot see ONLY_DOUBLE on unloaded TypesDouble when src/Types.php wins).
		require.NoError(t, os.WriteFile(filepath.Join(root, "phpunit.xml"), []byte(`<?xml version="1.0"?>
<phpunit><testsuites><testsuite name="only-spec"><directory>spec</directory></testsuite></testsuites></phpunit>
`), 0o644))
		ix, _ := open(t, root)
		assert.Empty(t, shownDefinition(t, ix, root, place{"tests/ReportTest.php", "ONLY_DOUBLE ."}))
	})

	t.Run("PHPUnit directory glob expands on disk", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.Remove(filepath.Join(root, "phpunit.xml.dist")))
		require.NoError(t, os.WriteFile(filepath.Join(root, "phpunit.dist.xml"), []byte(`<?xml version="1.0"?>
<phpunit><testsuites><testsuite name="glob"><directory>t*s</directory><directory>missing/*</directory></testsuite></testsuites></phpunit>
`), 0o644))
		ix, _ := open(t, root)
		assert.Equal(t, []string{"root tests/TypesDouble.php:7:18 ONLY_DOUBLE"},
			shownDefinition(t, ix, root, place{"tests/ReportTest.php", "ONLY_DOUBLE ."}))
	})

	t.Run("Composer 1 installed.json array without install-path", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "composer", "installed.json"), []byte(`[
  {"name": "acme/lib", "autoload": {"psr-4": {"Acme\\": "src/"}}}
]`), 0o644))
		ix, _ := open(t, root)
		assert.Equal(t, []string{"vendor vendor/acme/lib/src/Thing.php:11:18 LABEL"},
			shownDefinition(t, ix, root, place{"src/Report.php", "LABEL;"}))
	})

	t.Run("Definition on member declared in both real class and test double returns only real class", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.WriteFile(filepath.Join(root, "tests", "TypesDouble.php"), []byte(`<?php

namespace App;

class Types
{
    public const INCOME = 'double-income';
    public const ONLY_DOUBLE = 'double';
}
`), 0o644))
		ix, _ := open(t, root)
		assert.Equal(t, []string{"root src/Types.php:11:18 INCOME"},
			shownDefinition(t, ix, root, place{"src/Report.php", "INCOME ."}))
	})

	t.Run("byte-identical copy in tests keeps distinct file role despite shared facts", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		srcBytes, err := os.ReadFile(filepath.Join(root, "src", "Types.php"))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, "tests", "TypesCopy.php"), srcBytes, 0o644))
		ix, _ := open(t, root)
		assert.Equal(t, []string{"root src/Types.php:9:7 Types"},
			shownDefinition(t, ix, root, place{"src/Report.php", "Types();"}))
	})
}

func TestLoadingRename(t *testing.T) {
	t.Run("Rename member of class with test double edits real declaration, non-test and test uses", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		ix, _ := open(t, root)

		got, err := ix.Rename(startPos(identLocation(t, root, place{"src/Types.php", "INCOME = 'income'"})), "INCOME_DOC", agentlsp.RenameOptions{})
		require.NoError(t, err)
		wantEdits := renameEdits(t, root, []place{
			{"src/Report.php", "INCOME ."},
			{"src/Types.php", "INCOME = 'income'"},
			{"tests/ReportTest.php", "INCOME ."},
		}, "INCOME_DOC")
		assert.Equal(t, agentlsp.Renaming{
			Edits: wantEdits,
			Sums:  editSums(t, wantEdits),
		}, got)
		require.NoError(t, ix.Close())

		applyEdits(t, got.Edits)
		_, logs := open(t, root)
		assert.NotContains(t, logs, "syntax error", "syntax error after applying edits: %s", logs)
	})

	t.Run("Rename member ambiguous for non-test places refuses with both locations", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.Remove(filepath.Join(root, "vendor", "composer", "installed.json")))
		ix, _ := openWith(t, root, php.Options{Vendor: []string{}})

		_, err := ix.Rename(startPos(identLocation(t, root, place{"copies/Thing.php", "LABEL = 'copy-thing'"})), "TITLE", agentlsp.RenameOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Thing::LABEL: the class Thing has several declarations, at ")
		assert.Contains(t, err.Error(), filepath.Join("copies", "Thing.php")+":5:7")
		assert.Contains(t, err.Error(), filepath.Join("vendor", "acme", "lib", "src", "Thing.php")+":9:7")
	})
}

func TestLoadingOpenErrors(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, root string)
		opts  php.Options
		want  string
	}{
		{
			name: "same path in Autoload and Tests",
			opts: php.Options{Autoload: []string{"x/"}, Tests: []string{"./x"}},
			want: `"x" cannot be in both Autoload and Tests`,
		},
		{
			name: "invalid Autoload path",
			opts: php.Options{Autoload: []string{"../out"}},
			want: `autoload "../out": not a path under the root`,
		},
		{
			name: "invalid Tests path",
			opts: php.Options{Tests: []string{"."}},
			want: `tests ".": not a path under the root`,
		},
		{
			name: "malformed phpunit.xml.dist",
			setup: func(t *testing.T, root string) {
				require.NoError(t, os.WriteFile(filepath.Join(root, "phpunit.xml.dist"), []byte(`<phpunit><testsuites>`), 0o644))
			},
			want: "phpunit.xml.dist",
		},
		{
			name: "malformed installed.json",
			setup: func(t *testing.T, root string) {
				require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "composer", "installed.json"), []byte(`{bad`), 0o644))
			},
			want: "installed.json",
		},
		{
			name: "non-string path in composer.json autoload",
			setup: func(t *testing.T, root string) {
				require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{"autoload":{"classmap":[123]}}`), 0o644))
			},
			want: "composer.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache(t)
			root := newRoot(t, "loading")
			if tt.setup != nil {
				tt.setup(t, root)
			}
			_, _, err := tryOpenWith(t, root, tt.opts)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}
