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

	t.Run("exclude-from-classmap does not apply to PSR-4 when only optimize-autoloader is true", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{
  "config": {
    "optimize-autoloader": true
  },
  "autoload": {
    "psr-4": {"App\\": "src/"},
    "exclude-from-classmap": ["src/Types.php"]
  }
}`), 0o644))
		ix, _ := open(t, root)
		assert.Equal(t, []string{"root src/Types.php:11:18 INCOME"},
			shownDefinition(t, ix, root, place{"src/Report.php", "INCOME ."}))
	})

	t.Run("exclude-from-classmap glob matches Composer semantics (** requires at least one char)", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{
  "config": {
    "classmap-authoritative": true
  },
  "autoload": {
    "psr-4": {"App\\": "src/"},
    "exclude-from-classmap": ["src/**/Tests/"]
  }
}`), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "src", "Tests"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "src", "Foo", "Tests"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "Tests", "Bar.php"), []byte(`<?php
namespace App\Tests;
class BarBase {}
class Bar extends BarBase { public const K = 1; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "legacy", "Bar.php"), []byte(`<?php
namespace App\Tests;
class Bar { public const K = 2; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "Foo", "Tests", "Baz.php"), []byte(`<?php
namespace App\Foo\Tests;
class BazBase {}
class Baz extends BazBase { public const K = 1; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "legacy", "Baz.php"), []byte(`<?php
namespace App\Foo\Tests;
class Baz { public const K = 2; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "GlobUse.php"), []byte(`<?php
namespace App;
class GlobUse {
    public function run(): int {
        return \App\Tests\Bar::K + \App\Foo\Tests\Baz::K;
    }
}
`), 0o644))
		ix, _ := open(t, root)
		// src/Tests/Bar.php is NOT excluded by src/**/Tests/ (Composer's ** -> .+? requires >= 1 char).
		assert.Equal(t, []string{"root src/Tests/Bar.php:4:42 K"},
			shownDefinition(t, ix, root, place{"src/GlobUse.php", "K +"}))
		// src/Foo/Tests/Baz.php IS excluded by src/**/Tests/, leaving both copies unloaded with differing hierarchies.
		assert.Empty(t, shownDefinition(t, ix, root, place{"src/GlobUse.php", "K;"}))
	})

	t.Run("root exclude-from-classmap applies to vendor package classmap", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{
  "autoload": {
    "psr-4": {"App\\": "src/"},
    "exclude-from-classmap": ["vendor/acme/lib/extra/"]
  }
}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "composer", "installed.json"), []byte(`{
  "packages": [
    {
      "name": "acme/lib",
      "install-path": "../acme/lib",
      "autoload": {
        "classmap": ["extra/"]
      }
    }
  ]
}`), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "vendor", "acme", "lib", "extra"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "acme", "lib", "extra", "Pkg.php"), []byte(`<?php
namespace Acme;
class PkgBase {}
class Pkg extends PkgBase { public const V = 1; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "copies", "Pkg.php"), []byte(`<?php
namespace Acme;
class Pkg { public const V = 2; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "PkgUse.php"), []byte(`<?php
namespace App;
class PkgUse { public function v(): int { return \Acme\Pkg::V; } }
`), 0o644))
		ix, _ := open(t, root)
		// vendor/acme/lib/extra/Pkg.php is excluded by root's exclude-from-classmap -> both copies unloaded -> empty.
		assert.Empty(t, shownDefinition(t, ix, root, place{"src/PkgUse.php", "V;"}))
	})

	t.Run("autoload-dev exclude-from-classmap applies in dev mode", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{
  "autoload": {
    "psr-4": {"App\\": "src/"}
  },
  "autoload-dev": {
    "exclude-from-classmap": ["vendor/acme/lib/extra/"]
  }
}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "composer", "installed.json"), []byte(`{
  "packages": [
    {
      "name": "acme/lib",
      "install-path": "../acme/lib",
      "autoload": {
        "classmap": ["extra/"]
      }
    }
  ]
}`), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "vendor", "acme", "lib", "extra"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "acme", "lib", "extra", "Pkg.php"), []byte(`<?php
namespace Acme;
class PkgBase {}
class Pkg extends PkgBase { public const V = 1; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "copies", "Pkg.php"), []byte(`<?php
namespace Acme;
class Pkg { public const V = 2; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "PkgUse.php"), []byte(`<?php
namespace App;
class PkgUse { public function v(): int { return \Acme\Pkg::V; } }
`), 0o644))
		ix, _ := open(t, root)
		// vendor/acme/lib/extra/Pkg.php is excluded by autoload-dev exclude-from-classmap -> both copies unloaded -> empty.
		assert.Empty(t, shownDefinition(t, ix, root, place{"src/PkgUse.php", "V;"}))
	})

	t.Run("package exclude-from-classmap with .. resolves from the install path", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{
  "autoload": {
    "psr-4": {"App\\": "src/"}
  }
}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "composer", "installed.json"), []byte(`{
  "packages": [
    {
      "name": "acme/lib",
      "install-path": "../acme/lib",
      "autoload": {
        "classmap": ["extra/"],
        "exclude-from-classmap": ["../lib/extra/"]
      }
    }
  ]
}`), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "vendor", "acme", "lib", "extra"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "vendor", "acme", "lib", "extra", "Pkg.php"), []byte(`<?php
namespace Acme;
class PkgBase {}
class Pkg extends PkgBase { public const V = 1; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "copies", "Pkg.php"), []byte(`<?php
namespace Acme;
class Pkg { public const V = 2; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "PkgUse.php"), []byte(`<?php
namespace App;
class PkgUse { public function v(): int { return \Acme\Pkg::V; } }
`), 0o644))
		ix, _ := open(t, root)
		// vendor/acme/lib/extra/Pkg.php is excluded by the package's ../lib/extra/ -> both copies unloaded -> empty.
		assert.Empty(t, shownDefinition(t, ix, root, place{"src/PkgUse.php", "V;"}))
	})

	t.Run("PSR-4 path comparison is case-sensitive against declared namespace and class name", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.MkdirAll(filepath.Join(root, "src", "model"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "model", "User.php"), []byte(`<?php
namespace App\Model;
class UserBase {}
class User extends UserBase { public const ID = 1; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "lib", "User.php"), []byte(`<?php
namespace App\Model;
class User { public const ID = 2; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "UserUse.php"), []byte(`<?php
namespace App;
class UserUse { public function id(): int { return \App\Model\User::ID; } }
`), 0o644))
		ix, _ := open(t, root)
		// src/model/User.php does not match App\Model\User case-sensitively, so classmap lib/User.php wins.
		assert.Equal(t, []string{"root lib/User.php:3:27 ID"},
			shownDefinition(t, ix, root, place{"src/UserUse.php", "ID;"}))
	})

	t.Run("PSR-4 uses declared namespace casing even when a group use prefix has different casing", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		require.NoError(t, os.MkdirAll(filepath.Join(root, "src", "Model"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "Model", "Account.php"), []byte(`<?php
namespace App\Model;
use App\model\{HelperA, HelperB};
class AccountBase {}
class Account extends AccountBase { public const CODE = 1; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "legacy", "Account.php"), []byte(`<?php
namespace App\Model;
class Account { public const CODE = 2; }
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "AccountUse.php"), []byte(`<?php
namespace App;
class AccountUse { public function code(): int { return \App\Model\Account::CODE; } }
`), 0o644))
		ix, _ := open(t, root)
		assert.Equal(t, []string{"root src/Model/Account.php:5:50 CODE"},
			shownDefinition(t, ix, root, place{"src/AccountUse.php", "CODE;"}))
	})

	t.Run("tests colocated with source via PHPUnit suffix keep single-declaration classes visible", func(t *testing.T) {
		cache(t)
		root := filepath.Join(t.TempDir(), "colocated")
		require.NoError(t, os.MkdirAll(filepath.Join(root, "src"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "bin"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{
  "autoload": {"psr-4": {"App\\": "src/"}}
}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "phpunit.xml.dist"), []byte(`<?xml version="1.0"?>
<phpunit><testsuites><testsuite name="unit"><directory suffix="Test.php">src</directory></testsuite></testsuites></phpunit>
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "Clock.php"), []byte(`<?php
namespace App;
class Clock {
    public function now(): int { return 1; }
}
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "src", "ClockTest.php"), []byte(`<?php
namespace App;
class ClockTest {
    public function check(): int { return (new Clock())->now(); }
}
`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, "bin", "run.php"), []byte(`<?php
use App\Clock;
(new Clock())->now();
`), 0o644))

		ix, _ := open(t, root)
		assert.Equal(t, []string{"root src/Clock.php:4:21 now"},
			shownDefinition(t, ix, root, place{"bin/run.php", "now();"}))
		assert.Equal(t, shownRefs{uses: []string{
			"root bin/run.php:3:16 now",
			"root src/ClockTest.php:4:58 now",
		}}, references(t, ix, root, place{"src/Clock.php", "now(): int"}))

		ren, err := ix.Rename(startPos(identLocation(t, root, place{"src/Clock.php", "now(): int"})), "current", agentlsp.RenameOptions{})
		require.NoError(t, err)
		wantEdits := renameEdits(t, root, []place{
			{"bin/run.php", "now();"},
			{"src/Clock.php", "now(): int"},
			{"src/ClockTest.php", "now();"},
		}, "current")
		assert.Equal(t, agentlsp.Renaming{
			Edits: wantEdits,
			Sums:  editSums(t, wantEdits),
		}, ren)
	})

	t.Run("byte-identical copy in tests keeps distinct file role despite shared facts", func(t *testing.T) {
		cache(t)
		root := newRoot(t, "loading")
		srcBytes, err := os.ReadFile(filepath.Join(root, "src", "Types.php"))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, "tests", "TypesCopyTest.php"), srcBytes, 0o644))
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
