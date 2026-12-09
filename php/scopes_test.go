package php_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// knownScopeCalls is every call in testdata/scopes whose receiver class is known to be Shop\Cart.
var knownScopeCalls = []place{
	{"src/top.php", "add('top-level-new')"},
	{"src/top.php", "add('closure-own')"},
	{"src/top.php", "add('function-body')"},
	{"src/top.php", "add('function-new')"},
	{"src/top.php", "add('function-arrow')"},
	{"src/top.php", "add('function-closure')"},
	{"src/top.php", "add('nested-arrows')"},
	{"src/top.php", "add('closure-in-arrow')"},
	{"src/top.php", "add('method-body')"},
	{"src/top.php", "add('after-anon-hook')"},
	{"src/top.php", "add('ctor-body')"},
	{"src/top.php", "add('ctor-body-after-hook-write')"},
	{"src/superglobals.php", "add('local-session')"},
	{"src/superglobals.php", "add('lower-case-session')"},
}

// A variable's class is known only inside a function, method or closure body, from the writes in that body: any
// file may reach a top-level variable, and any function a superglobal.
func TestReceiverScopes(t *testing.T) {
	cache(t)
	root := newRoot(t, "scopes")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		want []place
	}{
		{"top-level variable", place{"src/top.php", "add('top-level')"}, nil},
		{"new at top level", place{"src/top.php", "add('top-level-new')"}, []place{cartAdd}},
		{"top-level variable in an arrow function", place{"src/top.php", "add('top-level-arrow')"}, nil},
		{"top-level variable imported by a closure", place{"src/top.php", "add('top-level-closure')"}, nil},
		{"top-level variable through nested arrow functions", place{"src/top.php", "add('top-level-nested')"}, nil},
		{"closure's own variable at top level", place{"src/top.php", "add('closure-own')"}, []place{cartAdd}},
		{"variable of a function body", place{"src/top.php", "add('function-body')"}, []place{cartAdd}},
		{"new in a function body", place{"src/top.php", "add('function-new')"}, []place{cartAdd}},
		{"function variable in an arrow function", place{"src/top.php", "add('function-arrow')"}, []place{cartAdd}},
		{"function variable imported by a closure", place{"src/top.php", "add('function-closure')"}, []place{cartAdd}},
		{"function variable through nested arrow functions", place{"src/top.php", "add('nested-arrows')"},
			[]place{cartAdd}},
		{"function variable imported by a closure in an arrow function", place{"src/top.php", "add('closure-in-arrow')"},
			[]place{cartAdd}},
		{"variable of a method body", place{"src/top.php", "add('method-body')"}, []place{cartAdd}},
		{"method variable in a property hook of an anonymous class", place{"src/top.php", "add('method-anon-hook')"}, nil},
		{"function variable in a property hook of an anonymous class", place{"src/top.php", "add('anon-hook-outer')"}, nil},
		{"function variable written in a property hook of an anonymous class",
			place{"src/top.php", "add('after-anon-hook')"}, []place{cartAdd}},
		{"function variable passed to an anonymous class constructor", place{"src/top.php", "add('after-anon-arg')"}, nil},
		{"variable assigned in another property hook of the same class", place{"src/top.php", "add('other-hook')"}, nil},
		{"function variable in a property hook of a local class", place{"src/top.php", "add('local-class-hook')"}, nil},
		{"variable assigned in another promoted property hook", place{"src/top.php", "add('ctor-other-hook')"}, nil},
		{"constructor variable in a promoted property hook", place{"src/top.php", "add('ctor-hook-outer')"}, nil},
		{"variable assigned in a promoted property hook, called in constructor body",
			place{"src/top.php", "add('ctor-from-hook')"}, nil},
		{"variable of a constructor body with promoted property hooks",
			place{"src/top.php", "add('ctor-body')"}, []place{cartAdd}},
		{"constructor variable written in a promoted property hook",
			place{"src/top.php", "add('ctor-body-after-hook-write')"}, []place{cartAdd}},
		{"alias made by another file", place{"src/aliased.php", "add('alias-from-another-file')"}, nil},
		{"global in eval", place{"src/evaluated.php", "add('global-in-eval')"}, nil},
		{"global in a non-.php file", place{"src/included.php", "add('global-in-a-non-php-file')"}, nil},
		{"$_SESSION at top level", place{"src/superglobals.php", "add('session-top-level')"}, nil},
		{"$_SESSION in a function", place{"src/superglobals.php", "add('session-function')"}, nil},
		{"$_SERVER", place{"src/superglobals.php", "add('server')"}, nil},
		{"$_GET", place{"src/superglobals.php", "add('get')"}, nil},
		{"$_POST", place{"src/superglobals.php", "add('post')"}, nil},
		{"$_FILES", place{"src/superglobals.php", "add('files')"}, nil},
		{"$_COOKIE", place{"src/superglobals.php", "add('cookie')"}, nil},
		{"$_REQUEST", place{"src/superglobals.php", "add('request')"}, nil},
		{"$_ENV", place{"src/superglobals.php", "add('env')"}, nil},
		{"local named like a superglobal", place{"src/superglobals.php", "add('local-session')"}, []place{cartAdd}},
		{"superglobal name in another case", place{"src/superglobals.php", "add('lower-case-session')"}, []place{cartAdd}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, locations(t, root, tt.want), definition(t, ix, root, tt.at))
		})
	}
	t.Run("uses from the declaration", func(t *testing.T) {
		assert.ElementsMatch(t, locations(t, root, knownScopeCalls), uses(t, ix, root, cartAdd))
	})
}

// A named function runs with no class scope even when declared inside a method; closures, arrow functions and a
// class declared inside that function keep their own class scope.
func TestNamedFunctionClassScope(t *testing.T) {
	cache(t)
	root := newRoot(t, "scopes")
	ix, _ := open(t, root)

	reportTitle := place{"src/Report.php", "title(): string\n    {\n        return 'report'"}
	innerLabel := place{"src/Report.php", "label(): string"}

	tests := []struct {
		name string
		at   place
		want []place
	}{
		{"$this in named function inside method", place{"src/Report.php", "title();\n        }"}, nil},
		{"constant('self::X') in named function inside method", place{"src/Report.php", "X');"}, nil},
		{"@var self in named function inside method", place{"src/Report.php", "title(); // doc-self"}, nil},
		{"private member in named function inside method", place{"src/Report.php", "secret(); // private-in-func"}, nil},
		{"$this in closure inside method", place{"src/Report.php", "title(); // closure"}, []place{reportTitle}},
		{"$this in arrow function inside method", place{"src/Report.php", "title()); // arrow"}, []place{reportTitle}},
		{"$this in class declared inside named function inside method", place{"src/Report.php", "label();\n"}, []place{innerLabel}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, locations(t, root, tt.want), definition(t, ix, root, tt.at))
		})
	}
	t.Run("references on Report::title exclude named function", func(t *testing.T) {
		want := []place{
			{"src/Report.php", "title(); // closure"},
			{"src/Report.php", "title()); // arrow"},
		}
		assert.ElementsMatch(t, locations(t, root, want), uses(t, ix, root, reportTitle))
	})
	t.Run("outline includes class declared inside named function inside method", func(t *testing.T) {
		syms, err := ix.Outline(filepath.Join(root, "src", "Report.php"))
		require.NoError(t, err)
		assert.Equal(t, []string{
			"class Report: root src/Report.php:3:13 Report",
			"classconst Report::X: root src/Report.php:5:18 X",
			"method Report::title: root src/Report.php:7:21 title",
			"method Report::secret: root src/Report.php:12:22 secret",
			"method Report::register: root src/Report.php:16:21 register",
			"func report_title: root src/Report.php:18:18 report_title",
			"class InnerReport: root src/Report.php:25:19 InnerReport",
			"method InnerReport::label: root src/Report.php:27:33 label",
		}, shownSymbols(t, root, syms))
	})
}
