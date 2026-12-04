package php_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentlsp "github.com/hakastein/agent-lsp"
	"github.com/hakastein/agent-lsp/php"
)

// shownRefs is References(at) as the tests compare it: each list shown as declarations are.
type shownRefs struct {
	uses, impls []string
}

func references(t *testing.T, ix *php.Index, root string, at place) shownRefs {
	t.Helper()
	refs, err := ix.References(at.position(t, root))
	require.NoError(t, err)
	show := func(ls []agentlsp.Location) []string {
		var out []string
		for _, l := range ls {
			out = append(out, shown(t, root, agentlsp.Declaration{Location: l}))
		}
		return out
	}
	return shownRefs{show(refs.Uses), show(refs.Implementations)}
}

// Members resolve through the receiver: $this, self, static and parent, typed properties and parameters, PHPDoc
// types, return types of methods and functions along a chain (also those of the stubs), catch variables, property
// hooks, callbacks and method_exists/property_exists; a member is found in the class, its traits, its parents and
// its interfaces.
func TestMemberDefinition(t *testing.T) {
	cache(t)
	root := newRoot(t, "members")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		want []string
	}{
		{"method of a trait on $this", place{"src/Store/Book.php", "discount();"},
			[]string{"root src/Store/Discounted.php:7:21 discount"}},
		{"parent", place{"src/Store/Book.php", "price() - "}, []string{"root src/Store/Item.php:19:21 price"}},
		{"variable of a static return type", place{"src/Store/Book.php", "price();"},
			[]string{"root src/Store/Book.php:13:21 price"}},
		{"inherited static property on self", place{"src/Store/Book.php", "count++"},
			[]string{"root src/Store/Item.php:7:24 count"}},
		{"promoted constructor property", place{"src/Store/Book.php", "place->label"},
			[]string{"root src/Store/Book.php:9:48 place"}},
		{"property of a promoted property's type", place{"src/Store/Book.php", "label . self"},
			[]string{"root src/Store/Shelf.php:7:20 label"}},
		{"constant of an interface on self", place{"src/Store/Book.php", "CURRENCY ."},
			[]string{"root src/Store/Priced.php:7:11 CURRENCY"}},
		{"property of a property typed by @var", place{"src/Store/Book.php", "label;"},
			[]string{"root src/Store/Shelf.php:7:20 label"}},
		{"method of a typed parameter's method's return type", place{"src/sell.php", "plus(new Money())->"},
			[]string{"root src/Store/Money.php:14:21 plus"}},
		{"method after a static return type", place{"src/sell.php", "amount();\n    $guess"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"method of an interface", place{"src/sell.php", "price();\n}\n\nfunction pick"},
			[]string{"root src/Store/Priced.php:9:21 price"}},
		{"method of a union type", place{"src/sell.php", "price();\n}\n\n/**"},
			[]string{"root src/Store/Item.php:19:21 price", "root src/Store/Priced.php:9:21 price"}},
		{"parameter typed by @param", place{"src/sell.php", "discount();"},
			[]string{"root src/Store/Discounted.php:7:21 discount"}},
		{"variable typed by @var", place{"src/sell.php", "amount();\n    $method"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"chain through the stubs", place{"src/sell.php", "format('Y')"},
			[]string{"std date/date_c.php:692:21 format"}},
		{"property at its declaration", place{"src/Store/Money.php", "cents = 0"},
			[]string{"root src/Store/Money.php:7:17 cents"}},
		{"method on function return type from @return", place{"src/callbacks.php", "amount();"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"method on catch variable from stubs", place{"src/callbacks.php", "getMessage();\n    }\n\n    try"},
			[]string{"std Core/Core_c.php:347:27 getMessage"}},
		{"method on union catch variable", place{"src/callbacks.php", "getMessage();\n    }\n\n    array_map"},
			[]string{"std Core/Core_c.php:347:27 getMessage"}},
		{"$this property in a property hook", place{"src/Store/Hooked.php", "code;"},
			[]string{"root src/Store/Hooked.php:7:20 code"}},
		{"$this property in a promoted property hook", place{"src/Store/Hooked.php", "rack;"},
			[]string{"root src/Store/Hooked.php:12:23 rack"}},
		{"function callback in stubs", place{"src/callbacks.php", "fmt', $items"},
			[]string{"root src/global.php:3:10 fmt"}},
		{"class part of static string callback", place{"src/callbacks.php", `Store\Sorter::ping'`},
			[]string{"root src/Store/Sorter.php:5:7 Sorter"}},
		{"method part of static string callback", place{"src/callbacks.php", "ping');\n    call_user_func(['Store"},
			[]string{"root src/Store/Sorter.php:26:28 ping"}},
		{"method_exists", place{"src/callbacks.php", "cmp');\n    $local"},
			[]string{"root src/Store/Sorter.php:21:21 cmp"}},
		{"property_exists on ::class", place{"src/callbacks.php", "tag');"},
			[]string{"root src/Store/Sorter.php:9:20 tag"}},
		{"untyped parameter", place{"src/sell.php", "price();\n    call_user_func"}, nil},
		{"class with __call", place{"src/sell.php", "price();\n    serialize"}, nil},
		{"variable whose write reads it", place{"src/sell.php", "amount();\n}\n\nfunction stamp"}, nil},
		{"string argument to string parameter", place{"src/callbacks.php", "ping');\n    takeString"}, nil},
		{"framework X@m string", place{"src/callbacks.php", `Store\Sorter@ping`}, nil},
		{"callback after spread", place{"src/callbacks.php", "fmt');\n    runClosure"}, nil},
		{"Closure parameter does not accept string", place{"src/callbacks.php", "fmt');\n    takeString"}, nil},
		{"wrong case named argument", place{"src/callbacks.php", "fmt');\n    new Sorter"}, nil},
		{"dynamic method call $s->$m()", place{"src/callbacks.php", "m();\n    Sorter::$m"}, nil},
		{"dynamic static call Sorter::$m()", place{"src/callbacks.php", "m();\n    Sorter::{$n}"}, nil},
		{"dynamic class const Sorter::{$n}", place{"src/callbacks.php", "n};"}, nil},
		{"trait insteadof picks winning trait", place{"src/traits.php", "foo();\n        $this->bfoo"},
			[]string{"root src/traits.php:7:21 foo"}},
		{"trait alias resolves to aliased trait method", place{"src/traits.php", "bfoo();"},
			[]string{"root src/traits.php:18:21 foo"}},
		{"trait visibility-only adaptation keeps original name", place{"src/traits.php", "bar();"},
			[]string{"root src/traits.php:11:21 bar"}},
		{"abstract trait method does not override inherited concrete method", place{"src/traits.php", "hello();"},
			[]string{"root src/traits.php:64:21 hello"}},
		{"self return type in trait resolves to using class", place{"src/traits.php", "own();\n    (clone"},
			[]string{"root src/traits.php:103:21 own"}},
		{"self return type in trait on subclass resolves to using class", place{"src/traits.php", "own();\n    $d->meStatic"},
			[]string{"root src/traits.php:103:21 own"}},
		{"static return type in trait on subclass resolves to receiver class", place{"src/traits.php", "own();\n}"},
			[]string{"root src/traits.php:133:21 own"}},
		{"clone expression keeps receiver type", place{"src/traits.php", "own();\n    $copy"},
			[]string{"root src/traits.php:103:21 own"}},
		{"variable assigned clone keeps receiver type", place{"src/traits.php", "own();\n\n    Suit"},
			[]string{"root src/traits.php:103:21 own"}},
		{"enum case direct method call", place{"src/traits.php", "label();\n    $s"},
			[]string{"root src/traits.php:112:21 label"}},
		{"enum case assigned to variable", place{"src/traits.php", "label();\n    Suit::from"},
			[]string{"root src/traits.php:112:21 label"}},
		{"backed enum static from() chain via BackedEnum stub", place{"src/traits.php", "label();\n}"},
			[]string{"root src/traits.php:112:21 label"}},
		{"first catch block typed variable", place{"src/flow.php", "aCode();"},
			[]string{"root src/flow.php:10:21 aCode"}},
		{"second catch block with same variable name", place{"src/flow.php", "bCode();"},
			[]string{"root src/flow.php:18:21 bCode"}},
		{"variable passed as argument keeps new type", place{"src/flow.php", "amount();\n\n    /** @var Money $docM"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"variable with @var passed as argument keeps type", place{"src/flow.php", "amount();\n\n    /** @var Money $z"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"inline @var before plain usage of untyped parameter", place{"src/flow.php", "amount();\n\n    foreach"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"inline @var before plain usage inside foreach", place{"src/flow.php", "money();"},
			[]string{"root src/Store/Item.php:14:21 money"}},
		{"variadic callable first arg", place{"src/flow.php", "fn2',"},
			[]string{"root src/global.php:14:10 fn2"}},
		{"variadic callable second arg", place{"src/flow.php", "fn3')"},
			[]string{"root src/global.php:18:10 fn3"}},
		{"pass to stub by-value strlen keeps type", place{"src/flow.php", "amount();\n\n    $b"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"pass to stub by-ref sort drops type", place{"src/flow.php", "amount();\n\n    $c"}, nil},
		{"pass to method by-ref drops type", place{"src/flow.php", "amount();\n\n    $d"}, nil},
		{"pass to method by-value keeps type", place{"src/flow.php", "amount();\n\n    $u"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"pass to undefined function drops type", place{"src/flow.php", "amount();\n\n    $e"}, nil},
		{"pass to constructor by-ref drops type", place{"src/flow.php", "amount();\n\n    $f"}, nil},
		{"pass to class without constructor keeps type", place{"src/flow.php", "amount();\n\n    $v"},
			[]string{"root src/Store/Money.php:9:21 amount"}},
		{"pass to variadic by-ref drops type", place{"src/flow.php", "amount();\n\n    $n"}, nil},
		{"pass to named by-ref param drops type", place{"src/flow.php", "amount();\n\n    takeRef($paramRef"}, nil},
		{"typed parameter passed to by-ref drops type", place{"src/flow.php", "amount();\n\n    $sp"}, nil},
		{"self-guarded $x->ping($x) by-value resolves without loop", place{"src/flow.php", "ok();\n\n    $spr"},
			[]string{"root src/flow.php:59:21 ok"}},
		{"self-guarded $x->pingRef($x) by-ref drops type without loop", place{"src/flow.php", "ok();\n}"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, shownDefinition(t, ix, root, tt.at))
		})
	}
}

// References of a member hold the resolved accesses, callbacks and method_exists/property_exists uses;
// implementations and overrides of a class-like or a member are a list of their own.
func TestMemberReferences(t *testing.T) {
	cache(t)
	root := newRoot(t, "members")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		want shownRefs
	}{
		{"method of an interface", place{"src/Store/Priced.php", "price(): int"}, shownRefs{
			uses:  []string{"root src/sell.php:24:21 price", "root src/sell.php:29:18 price"},
			impls: []string{"root src/Store/Book.php:13:21 price", "root src/Store/Item.php:19:21 price"}}},
		{"overridden method", place{"src/Store/Item.php", "price(): int"}, shownRefs{
			uses:  []string{"root src/Store/Book.php:15:24 price", "root src/sell.php:29:18 price"},
			impls: []string{"root src/Store/Book.php:13:21 price"}}},
		{"overriding method, also on a typed parameter passed as an argument", place{"src/Store/Book.php", "price(): int"},
			shownRefs{uses: []string{"root src/Store/Book.php:21:16 price", "root src/sell.php:19:19 price"}}},
		{"property", place{"src/Store/Shelf.php", "label = ''"}, shownRefs{
			uses: []string{
				"root src/Store/Book.php:24:30 label",
				"root src/Store/Book.php:24:69 label",
				"root src/Store/Hooked.php:20:29 label",
			}}},
		{"method on a native static return type", place{"src/Store/Book.php", "title(): string"},
			shownRefs{uses: []string{"root src/Store/Book.php:22:25 title"}}},
		{"class", place{"src/Store/Item.php", "Item implements"}, shownRefs{
			uses: []string{"root src/Store/Book.php:5:20 Item", `root src/sell.php:6:5 Store\Item`,
				"root src/sell.php:27:15 Item"},
			impls: []string{"root src/Store/Book.php:5:7 Book"}}},
		{"trait", place{"src/Store/Discounted.php", "Discounted"}, shownRefs{
			uses:  []string{"root src/Store/Book.php:7:9 Discounted"},
			impls: []string{"root src/Store/Book.php:5:7 Book"}}},
		{"interface", place{"src/Store/Priced.php", "Priced"}, shownRefs{
			uses: []string{"root src/Store/Item.php:5:32 Priced", `root src/sell.php:9:5 Store\Priced`,
				"root src/sell.php:22:16 Priced", "root src/sell.php:27:20 Priced"},
			impls: []string{"root src/Store/Book.php:5:7 Book", "root src/Store/Item.php:5:16 Item"}}},
		{"function used via callbacks", place{"src/global.php", "fmt(string"}, shownRefs{
			uses: []string{
				"root src/callbacks.php:49:16 fmt",
				"root src/callbacks.php:50:10 fmt",
				"root src/callbacks.php:51:13 fmt",
				"root src/callbacks.php:52:13 fmt",
				"root src/callbacks.php:53:14 fmt",
				"root src/callbacks.php:55:17 fmt",
				"root src/callbacks.php:68:26 fmt",
			}}},
		{"method used via array callbacks and method_exists", place{"src/Store/Sorter.php", "cmp(int"}, shownRefs{
			uses: []string{
				"root src/Store/Sorter.php:17:32 cmp",
				"root src/callbacks.php:63:26 cmp",
				"root src/callbacks.php:67:24 cmp",
				"root src/callbacks.php:69:28 cmp",
			}}},
		{"static method used via callbacks only, ignoring strings", place{"src/Store/Sorter.php", "ping(): void"}, shownRefs{
			uses: []string{
				"root src/callbacks.php:60:37 ping",
				"root src/callbacks.php:61:35 ping",
				"root src/callbacks.php:62:38 ping",
			}}},
		{"class uses include string callback class part", place{"src/Store/Sorter.php", "Sorter\n"}, shownRefs{
			uses: []string{
				`root src/callbacks.php:5:5 Store\Sorter`,
				"root src/callbacks.php:33:15 Sorter",
				"root src/callbacks.php:55:9 Sorter",
				"root src/callbacks.php:60:21 Sorter",
				`root src/callbacks.php:61:21 Store\Sorter`,
				`root src/callbacks.php:62:22 Store\Sorter`,
				"root src/callbacks.php:68:18 Sorter",
				"root src/callbacks.php:70:21 Sorter",
				"root src/callbacks.php:75:5 Sorter",
				"root src/callbacks.php:76:5 Sorter",
			}}},
		{"property used via property_exists", place{"src/Store/Sorter.php", "tag = ''"}, shownRefs{
			uses: []string{"root src/callbacks.php:70:37 tag"}}},
		{"dynamic member names do not match method m", place{"src/Store/Sorter.php", "m(): void"}, shownRefs{}},
		{"dynamic member names do not match const n", place{"src/Store/Sorter.php", "n = 'x'"}, shownRefs{}},
		{"trait insteadof winner includes call", place{"src/traits.php", "foo(): void\n    {\n    }\n\n    public function bar"}, shownRefs{
			uses: []string{"root src/traits.php:33:16 foo"}}},
		{"trait aliased method includes alias call only", place{"src/traits.php", "foo(): void\n    {\n    }\n}\n\nclass Adapted"}, shownRefs{
			uses: []string{"root src/traits.php:34:16 bfoo"}}},
		{"interface method implemented via trait", place{"src/traits.php", "greet(): string;"}, shownRefs{
			impls: []string{"root src/traits.php:46:21 greet"}}},
		{"base method overridden via trait", place{"src/traits.php", "greet(): string\n    {\n        return 'base';"}, shownRefs{
			impls: []string{"root src/traits.php:46:21 greet"}}},
		{"base method ignores abstract trait method in implementations", place{"src/traits.php", "hello(): string\n    {\n        return 'base-hello';"}, shownRefs{
			uses: []string{"root src/traits.php:82:23 hello"}}},
		{"variadic callable references fn2", place{"src/global.php", "fn2(): void"}, shownRefs{
			uses: []string{"root src/flow.php:107:15 fn2"}}},
		{"variadic callable references fn3", place{"src/global.php", "fn3(): void"}, shownRefs{
			uses: []string{"root src/flow.php:107:22 fn3"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, references(t, ix, root, tt.at))
		})
	}
}

// Properties and promoted constructor parameters are symbols; property names compare case-sensitively.
func TestPropertySymbolsAndOutline(t *testing.T) {
	cache(t)
	root := newRoot(t, "members")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		want []string
	}{
		{"Money::cents", []string{"property Money::cents: root src/Store/Money.php:7:17 cents"}},
		{"Money::Cents", nil},
		{"Book::place", []string{"property Book::place: root src/Store/Book.php:9:48 place"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			syms, err := ix.Symbols(tt.name)
			require.NoError(t, err)
			assert.Equal(t, tt.want, shownSymbols(t, root, syms))
		})
	}

	t.Run("outline includes properties and promoted parameters", func(t *testing.T) {
		syms, err := ix.Outline(filepath.Join(root, "src", "Store", "Book.php"))
		require.NoError(t, err)
		assert.Equal(t, []string{
			"class Book: root src/Store/Book.php:5:7 Book",
			"method Book::__construct: root src/Store/Book.php:9:21 __construct",
			"property Book::place: root src/Store/Book.php:9:48 place",
			"method Book::price: root src/Store/Book.php:13:21 price",
			"method Book::title: root src/Store/Book.php:18:21 title",
		}, shownSymbols(t, root, syms))
	})
}
