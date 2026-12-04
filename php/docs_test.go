package php_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDocReferences(t *testing.T) {
	cache(t)
	root := newRoot(t, "docs")
	ix, _ := open(t, root)

	tests := []struct {
		name  string
		at    place
		want  []place
		impls []place
	}{
		{"class in PHPDoc tags, complex types and FQSEN, excluding prose, shape keys, URLs and comments",
			place{"src/Domain/Foo.php", "Foo extends"},
			[]place{
				{"src/Consumer/App.php", `Domain\Foo as AliasedFoo`},
				{"src/Consumer/App.php", "AliasedFoo $aliased"},
				{"src/Consumer/App.php", `\Domain\Foo $fqn`},
				{"src/Consumer/App.php", "AliasedFoo::bar()"},
				{"src/Consumer/App.php", "AliasedFoo $topLevel"},
				{"src/Domain/SelfSee.php", "Foo\n{"},
				{"src/Domain/Templates.php", "Foo\n * @template-covariant"},
				{"src/Domain/Usage.php", "Foo $propMain"},
				{"src/Domain/Usage.php", "Foo $propRead"},
				{"src/Domain/Usage.php", "Foo virtualGet"},
				{"src/Domain/Usage.php", "Foo $arg = null"},
				{"src/Domain/Usage.php", "Foo $arg)"},
				{"src/Domain/Usage.php", "Foo>(T $in)"},
				{"src/Domain/Usage.php", "Foo\n * @extends"},
				{"src/Domain/Usage.php", "Foo>\n * @implements"},
				{"src/Domain/Usage.php", "Foo description"},
				{"src/Domain/Usage.php", "Foo::bar()"},
				{"src/Domain/Usage.php", "Foo::QUX\n"},
				{"src/Domain/Usage.php", "Foo} и"},
				{"src/Domain/Usage.php", "Foo::$baz"},
				{"src/Domain/Usage.php", "Foo $a prose"},
				{"src/Domain/Usage.php", "Foo[] $listArr"},
				{"src/Domain/Usage.php", "Foo> $map"},
				{"src/Domain/Usage.php", "Foo} $shape"},
				{"src/Domain/Usage.php", "Foo,\n     *     constKey"},
				{"src/Domain/Usage.php", "Foo::QUX,\n"},
				{"src/Domain/Usage.php", "Foo> $typedList"},
				{"src/Domain/Usage.php", "Foo> $clsStr"},
				{"src/Domain/Usage.php", "Foo): Bar $cb"},
				{"src/Domain/Usage.php", "Foo $x, Bar &$y"},
				{"src/Domain/Usage.php", "Foo|Bar) $cbParams"},
				{"src/Domain/Usage.php", "Foo): Bar $cl"},
				{"src/Domain/Usage.php", "Foo> $cov"},
				{"src/Domain/Usage.php", "Foo ? Bar : Collection"},
				{"src/Domain/Usage.php", "Foo&Bar)|null"},
				{"src/Domain/Usage.php", "Foo $nullable"},
				{"src/Domain/Usage.php", "Foo::QUX $constVal"},
				{"src/Domain/Usage.php", "Foo::class $classConst"},
				{"src/Domain/Usage.php", "Foo $stanParam"},
				{"src/Domain/Usage.php", "Foo\n     * @psalm-return"},
				{"src/Domain/Usage.php", "Foo $inlineVar"},
			},
			[]place{{"src/Domain/SelfSee.php", "SelfSee extends"}},
		},
		{"class in @property-write, @method, @template-extends, @uses, shapes, callables and @psalm-return",
			place{"src/Domain/Foo.php", "Bar\n{"},
			[]place{
				{"src/Domain/Usage.php", "Bar $propWrite"},
				{"src/Domain/Usage.php", "Bar $in)"},
				{"src/Domain/Usage.php", "Bar virtualStatic"},
				{"src/Domain/Usage.php", "Bar>\n * @template-implements"},
				{"src/Domain/Usage.php", "Bar\n * @see https"},
				{"src/Domain/Usage.php", "Bar, Foo?: Bar"},
				{"src/Domain/Usage.php", "Bar} $shapeKeySameAsClass"},
				{"src/Domain/Usage.php", "Bar $cb"},
				{"src/Domain/Usage.php", "Bar &$y"},
				{"src/Domain/Usage.php", "Bar) $cbParams"},
				{"src/Domain/Usage.php", "Bar $cl"},
				{"src/Domain/Usage.php", "Bar : Collection"},
				{"src/Domain/Usage.php", "Bar)|null"},
				{"src/Domain/Usage.php", "Bar\n     * @throws"},
			},
			nil,
		},
		{"method referenced via @see Foo::bar(), @see AliasedFoo::bar() and @see self::bar()",
			place{"src/Domain/Foo.php", "bar(): void"},
			[]place{
				{"src/Consumer/App.php", "bar()\n * @see aliasedHelper"},
				{"src/Domain/SelfSee.php", "bar()\n * @see static"},
				{"src/Domain/Usage.php", "bar()\n * @see Foo::QUX"},
			},
			nil,
		},
		{"property referenced via {@see Foo::$baz} and @see static::$baz",
			place{"src/Domain/Foo.php", "baz = 0"},
			[]place{
				{"src/Domain/SelfSee.php", "baz\n * @see parent"},
				{"src/Domain/Usage.php", "baz} и"},
			},
			nil,
		},
		{"class constant referenced via @see Foo::QUX and type expressions",
			place{"src/Domain/Foo.php", "QUX = 1"},
			[]place{
				{"src/Domain/Usage.php", "QUX\n * @see helperFunc"},
				{"src/Domain/Usage.php", "QUX,\n     * }"},
				{"src/Domain/Usage.php", "QUX $constVal"},
			},
			nil,
		},
		{"parent method referenced via @see parent::baseMethod()",
			place{"src/Domain/Foo.php", "baseMethod(): void"},
			[]place{{"src/Domain/SelfSee.php", "baseMethod()\n */"}},
			nil,
		},
		{"function referenced via @see helperFunc() and aliased @see aliasedHelper()",
			place{"src/Domain/Foo.php", "helperFunc(): void"},
			[]place{
				{"src/Consumer/App.php", `Domain\helperFunc as aliasedHelper`},
				{"src/Consumer/App.php", "aliasedHelper()"},
				{"src/Domain/Usage.php", "helperFunc()\n * Кириллица"},
			},
			nil,
		},
		{"exception in @throws",
			place{"src/Domain/Foo.php", "CustomError extends"},
			[]place{{"src/Domain/Usage.php", "CustomError\n     * @deprecated"}},
			nil,
		},
		{"generic base in @extends and @template-extends",
			place{"src/Domain/Foo.php", "Collection\n{"},
			[]place{
				{"src/Domain/Usage.php", "Collection<int, Foo>"},
				{"src/Domain/Usage.php", "Collection<int, Bar>"},
				{"src/Domain/Usage.php", "Collection implements"},
				{"src/Domain/Usage.php", "Collection) $cond"},
			},
			[]place{{"src/Domain/Usage.php", "Usage extends"}},
		},
		{"interface in @implements and @template-implements",
			place{"src/Domain/Foo.php", "Contract\n{"},
			[]place{
				{"src/Domain/Usage.php", "Contract\n * @use"},
				{"src/Domain/Usage.php", "Contract\n * @template-use"},
				{"src/Domain/Usage.php", "Contract\n{"},
			},
			[]place{{"src/Domain/Usage.php", "Usage extends"}},
		},
		{"trait in @use and @template-use",
			place{"src/Domain/Foo.php", "HelperTrait\n{"},
			[]place{
				{"src/Domain/Usage.php", "HelperTrait\n * @template-extends"},
				{"src/Domain/Usage.php", "HelperTrait\n * @phpstan-type"},
				{"src/Domain/Usage.php", "HelperTrait;"},
			},
			[]place{{"src/Domain/Usage.php", "Usage extends"}},
		},
		{"class T excludes @template T on class, its members, and functions, keeping outside @param T",
			place{"src/Domain/Foo.php", "T\n{"},
			[]place{{"src/Domain/Templates.php", "T $real"}},
			nil,
		},
		{"class Alias excluded when shadowed by @phpstan-type Alias",
			place{"src/Domain/Foo.php", "Alias\n{"},
			nil,
			nil,
		},
		{"class Min excluded inside int<min, max>",
			place{"src/Domain/Foo.php", "Min\n{"},
			nil,
			nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, locations(t, root, tt.want), uses(t, ix, root, tt.at, tt.impls...))
		})
	}
}

func TestDocDefinition(t *testing.T) {
	cache(t)
	root := newRoot(t, "docs")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		want []string
	}{
		{"@param class in same namespace", place{"src/Domain/Usage.php", "Foo $a prose"},
			[]string{"root src/Domain/Foo.php:12:7 Foo"}},
		{"@param class via use alias", place{"src/Consumer/App.php", "AliasedFoo $aliased"},
			[]string{"root src/Domain/Foo.php:12:7 Foo"}},
		{"@param fully qualified class", place{"src/Consumer/App.php", `\Domain\Foo $fqn`},
			[]string{"root src/Domain/Foo.php:12:7 Foo"}},
		{"@param relative qualified class via use namespace", place{"src/Consumer/App.php", `Sub\Item $subItem`},
			[]string{"root src/Domain/Sub/Item.php:5:7 Item"}},
		{"@see aliased class method", place{"src/Consumer/App.php", "bar()\n * @see aliasedHelper"},
			[]string{"root src/Domain/Foo.php:18:21 bar"}},
		{"@see self method", place{"src/Domain/SelfSee.php", "bar()\n * @see static"},
			[]string{"root src/Domain/Foo.php:18:21 bar"}},
		{"@see static property", place{"src/Domain/SelfSee.php", "baz\n * @see parent"},
			[]string{"root src/Domain/Foo.php:16:24 baz"}},
		{"@see parent method", place{"src/Domain/SelfSee.php", "baseMethod()\n */"},
			[]string{"root src/Domain/Foo.php:7:28 baseMethod"}},
		{"inline {@see Foo::$baz}", place{"src/Domain/Usage.php", "baz} и"},
			[]string{"root src/Domain/Foo.php:16:24 baz"}},
		{"@see Foo::QUX", place{"src/Domain/Usage.php", "QUX\n * @see helperFunc"},
			[]string{"root src/Domain/Foo.php:14:18 QUX"}},
		{"@see function", place{"src/Domain/Usage.php", "helperFunc()\n * Кириллица"},
			[]string{"root src/Domain/Foo.php:55:10 helperFunc"}},
		{"@see aliased function", place{"src/Consumer/App.php", "aliasedHelper()"},
			[]string{"root src/Domain/Foo.php:55:10 helperFunc"}},
		{"@see global fallback function in stubs", place{"src/Consumer/App.php", "strlen()"},
			[]string{"std Core/Core.php:58:10 strlen"}},
		{"Closure in callable signature resolves to std Closure", place{"src/Domain/Usage.php", `\Closure(Foo): Bar $cl`},
			[]string{"std Core/Core_c.php:664:13 Closure"}},
		{"prose word matching class is not a link", place{"src/Domain/Usage.php", "Foo and Bar"}, nil},
		{"description after type is not a link", place{"src/Domain/Usage.php", "Foo\n     * @param Foo[]"}, nil},
		{"template declaration T is not a link", place{"src/Domain/Templates.php", "T of Foo"}, nil},
		{"template T in class method is not a link", place{"src/Domain/Templates.php", "T $in"}, nil},
		{"template T in function is not a link", place{"src/Domain/Templates.php", "T $x"}, nil},
		{"shape key matching class is not a link", place{"src/Domain/Usage.php", "Foo: Bar"}, nil},
		{"optional shape key matching class is not a link", place{"src/Domain/Usage.php", "Foo?: Bar"}, nil},
		{"virtual @method name is not a symbol", place{"src/Domain/Usage.php", "virtualGet(Bar"}, nil},
		{"virtual @method without return type is not a symbol", place{"src/Domain/Usage.php", "virtualNoRet(Foo"}, nil},
		{"URL in @see is skipped", place{"src/Domain/Usage.php", "Foo\n * @see Foo::bar"}, nil},
		{"builtin int is not a link", place{"src/Domain/Usage.php", "int|list"}, nil},
		{"pseudo-type list is not a link", place{"src/Domain/Usage.php", "list|positive"}, nil},
		{"pseudo-type positive-int is not a link", place{"src/Domain/Usage.php", "positive-int|"}, nil},
		{"int<min, max> bound min is not a link", place{"src/Domain/Usage.php", "min, max"}, nil},
		{"@phpstan-type Alias is not a link", place{"src/Domain/Usage.php", "Alias $localAlias"}, nil},
		{"regular // comment is not a docblock", place{"src/Domain/Usage.php", "Foo $notADocblock"}, nil},
		{"disconnected docblock is not attached", place{"src/Domain/Usage.php", "Foo $disconnected"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, shownDefinition(t, ix, root, tt.at))
		})
	}
}
