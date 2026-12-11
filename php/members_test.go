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
		// C6: parent:: and self:: with static return type
		{"C6 parent::create() static return binds to calling class", place{"src/visibility.php", "childOwn();\n        self::"},
			[]string{"root src/visibility.php:14:21 childOwn"}},
		{"C6 self::create() static return binds to calling class", place{"src/visibility.php", "childOwn();\n    }"},
			[]string{"root src/visibility.php:14:21 childOwn"}},
		// B2: private member visibility across extends and traits
		{"B2 private parent property inaccessible in child", place{"src/visibility.php", "secret;\n        $this->hidden"}, nil},
		{"B2 private parent method inaccessible in child", place{"src/visibility.php", "hidden();\n        self::KEY"}, nil},
		{"B2 private parent const inaccessible in child", place{"src/visibility.php", "KEY;\n        parent::hidden"}, nil},
		{"B2 parent:: private method inaccessible in child", place{"src/visibility.php", "hidden();\n    }\n}\n\nclass PrivOtherChild"}, nil},
		{"B2 private parent property visible inside declaring class", place{"src/visibility.php", "secret;\n        $c->hidden"},
			[]string{"root src/visibility.php:55:21 secret"}},
		{"B2 private parent method visible inside declaring class", place{"src/visibility.php", "hidden();\n    }\n}\n\nclass PrivChild"},
			[]string{"root src/visibility.php:58:22 hidden"}},
		{"B2 private grandparent method skips mid private when inside grandparent", place{"src/visibility.php", "hop();\n    }\n}\n\nclass PrivMid"},
			[]string{"root src/visibility.php:28:22 hop"}},
		{"B2 private ancestor methods inaccessible in leaf", place{"src/visibility.php", "hop();\n    }\n}\n\nclass PrivParent"}, nil},
		{"B2 private trait method visible in using class", place{"src/visibility.php", "inside();\n        $sub->inside"},
			[]string{"root src/visibility.php:89:22 inside"}},
		{"B2 private trait method on child visible inside using class", place{"src/visibility.php", "inside();\n    }\n}\n\nclass PrivTraitSub"},
			[]string{"root src/visibility.php:89:22 inside"}},
		{"B2 private trait method of parent inaccessible in subclass", place{"src/visibility.php", "inside();\n    }\n}\n\n// QA 1"}, nil},
		// QA 3: own abstract method beats interface method
		{"QA3 own abstract method beats interface method", place{"src/visibility.php", "release();\n    }\n}\n\nclass ArrayLock"},
			[]string{"root src/visibility.php:145:30 release"}},
		// B3: callable union with string / array
		{"B3 callable|string rejects string callback", place{"src/types.php", "b3Func');\n    acceptStrOrCall(["}, nil},
		{"B3 callable|string accepts array callback", place{"src/types.php", "run']);\n    acceptArrOrCall('"},
			[]string{"root src/types.php:10:28 run"}},
		{"B3 callable|array accepts string callback", place{"src/types.php", "b3Func');\n    acceptArrOrCall(["},
			[]string{"root src/types.php:4:10 b3Func"}},
		{"B3 callable|array rejects array callback", place{"src/types.php", "run']);\n    acceptRoute('"}, nil},
		{"B3 array|string|callable|null rejects string callback", place{"src/types.php", "b3Func');\n    acceptRoute(["}, nil},
		{"B3 array|string|callable|null rejects array callback", place{"src/types.php", "run']);\n    acceptCallStr('"}, nil},
		{"B3 callable-string on string accepts string callback", place{"src/types.php", "b3Func');\n    acceptCallStr(["},
			[]string{"root src/types.php:4:10 b3Func"}},
		{"B3 callable-string on string rejects array callback", place{"src/types.php", "run']);\n    acceptCallSig('"}, nil},
		{"B3 callable() accepts string callback", place{"src/types.php", "b3Func');\n    acceptCallSig(["},
			[]string{"root src/types.php:4:10 b3Func"}},
		{"B3 callable() accepts array callback", place{"src/types.php", "run']);\n}\n\n// B4"},
			[]string{"root src/types.php:10:28 run"}},
		// B4: PHPDoc compatibility with native type
		{"B4 compatible @return subtype wins over native base", place{"src/types.php", "subOnly();\n    docBadReturn"},
			[]string{"root src/types.php:73:21 subOnly"}},
		{"B4 incompatible @return class ignored for doc method", place{"src/types.php", "otherOnly();\n    docBadReturn()->baseOnly"}, nil},
		{"B4 incompatible @return falls back to native base", place{"src/types.php", "baseOnly();\n    docScalarReturn"},
			[]string{"root src/types.php:54:21 baseOnly"}},
		{"B4 @return class incompatible with native string", place{"src/types.php", "otherOnly();\n    docMixedReturn"}, nil},
		{"B4 @return class compatible with native mixed", place{"src/types.php", "subOnly();\n    docPartialBadReturn()->subOnly"},
			[]string{"root src/types.php:73:21 subOnly"}},
		{"B4 partially incompatible @return union falls back to native", place{"src/types.php", "subOnly();\n    docPartialBadReturn()->baseOnly"}, nil},
		{"B4 partially incompatible @return union keeps native base", place{"src/types.php", "baseOnly();\n    $sub->docStaticOnSelf"},
			[]string{"root src/types.php:54:21 baseOnly"}},
		{"B4 @return static compatible with native self", place{"src/types.php", "subOnly();\n    $sub2->docConcreteOnStatic()->subOnly"},
			[]string{"root src/types.php:73:21 subOnly"}},
		{"B4 @return concrete class incompatible with native static", place{"src/types.php", "subOnly();\n    $sub2->docConcreteOnStatic()->sub2Only"}, nil},
		{"B4 @return concrete class on static falls back to static", place{"src/types.php", "sub2Only();\n    $h->goodProp"},
			[]string{"root src/types.php:80:21 sub2Only"}},
		{"B4 compatible @var subtype on property", place{"src/types.php", "subOnly();\n    $h->badProp"},
			[]string{"root src/types.php:73:21 subOnly"}},
		{"B4 incompatible @var on property rejected", place{"src/types.php", "otherOnly();\n    $h->badProp->baseOnly"}, nil},
		{"B4 incompatible @var on property falls back to native", place{"src/types.php", "baseOnly();\n    $h->badScalarProp"},
			[]string{"root src/types.php:54:21 baseOnly"}},
		{"B4 @var class incompatible with native string property", place{"src/types.php", "otherOnly();\n    $good->subOnly"}, nil},
		{"B4 compatible @param subtype", place{"src/types.php", "subOnly();\n    $bad->otherOnly"},
			[]string{"root src/types.php:73:21 subOnly"}},
		{"B4 incompatible @param rejected", place{"src/types.php", "otherOnly();\n    $bad->baseOnly"}, nil},
		{"B4 incompatible @param falls back to native", place{"src/types.php", "baseOnly();\n    $str->otherOnly"},
			[]string{"root src/types.php:54:21 baseOnly"}},
		{"B4 @param class incompatible with native string", place{"src/types.php", "otherOnly();\n}\n\n// B5"}, nil},
		// B5: catch and inline @var disabled by reference bindings
		{"B5 catch disabled when variable bound by &", place{"src/types.php", "refCode();\n    }\n\n    global"}, nil},
		{"B5 catch disabled when variable is global", place{"src/types.php", "refCode();\n    }\n\n    static"}, nil},
		{"B5 inline @var disabled when variable is static", place{"src/types.php", "ping();\n\n    $uBox"}, nil},
		{"B5 inline @var disabled when variable captured by use (&)", place{"src/types.php", "ping();\n\n    foreach"}, nil},
		{"B5 inline @var disabled when foreach binds by &", place{"src/types.php", "ping();\n    }\n\n    /** @var RefBox $okVar"}, nil},
		{"B5 inline @var works without reference", place{"src/types.php", "ping();\n}\n\n// B6"},
			[]string{"root src/types.php:172:21 ping"}},
		// B6: parameter declared by reference is unknown inside its own function
		{"B6 by-ref parameter unknown inside function", place{"src/types.php", "ping();\n}\n\nfunction testB6Val"}, nil},
		{"B6 by-value parameter known inside function", place{"src/types.php", "ping(); // b6-val"},
			[]string{"root src/types.php:172:21 ping"}},
		// B1: $this in closures and arrow functions
		{"B1 closure with @param-closure-this resolves target method", place{"src/closures.php", "targetOnly();\n            $this->hostOnly"},
			[]string{"root src/closures.php:6:21 targetOnly"}},
		{"B1 closure with @param-closure-this does not see host method", place{"src/closures.php", "hostOnly();\n        });\n        withTarget(fn"}, nil},
		{"B1 arrow fn with @param-closure-this resolves target method", place{"src/closures.php", "targetOnly());\n        MacroCollection"},
			[]string{"root src/closures.php:6:21 targetOnly"}},
		{"B1 closure with @param-closure-this static resolves callee class", place{"src/closures.php", "colOnly();\n            $this->shared"},
			[]string{"root src/closures.php:32:21 colOnly"}},
		{"B1 closure with @param-closure-this static picks callee shared over host", place{"src/closures.php", "shared();\n        });\n        call_user_func"},
			[]string{"root src/closures.php:36:21 shared"}},
		{"B1 closure passed to resolved callee without tag keeps host $this", place{"src/closures.php", "hostOnly();\n        });\n        call_user_func(fn"},
			[]string{"root src/closures.php:43:21 hostOnly"}},
		{"B1 arrow fn passed to resolved callee without tag keeps host $this", place{"src/closures.php", "hostOnly());\n        unknownRunner"},
			[]string{"root src/closures.php:43:21 hostOnly"}},
		{"B1 closure passed to unresolved callee keeps host $this", place{"src/closures.php", "hostOnly();\n        });\n        $saved"},
			[]string{"root src/closures.php:43:21 hostOnly"}},
		{"B1 closure saved in variable keeps host $this", place{"src/closures.php", "hostOnly();\n        };\n        call_user_func(static"},
			[]string{"root src/closures.php:43:21 hostOnly"}},
		{"B1 static closure has unknown $this", place{"src/closures.php", "hostOnly();\n        });\n        withTarget(static"}, nil},
		{"B1 static closure ignores @param-closure-this", place{"src/closures.php", "targetOnly();\n        });\n        call_user_func(static fn"}, nil},
		{"B1 static arrow fn has unknown $this", place{"src/closures.php", "hostOnly());\n        \\Closure::bind"}, nil},
		{"B1 Closure::bind to ClosureTarget does not see host method", place{"src/closures.php", "hostOnly(); // closure-bind\n"}, nil},
		{"B1 closure->bindTo to ClosureTarget does not see host method", place{"src/closures.php", "hostOnly(); // closure-bindto"}, nil},
		{"B1 closure->call on ClosureTarget does not see host method", place{"src/closures.php", "hostOnly(); // closure-call"}, nil},
		{"B1 Closure::fromCallable keeps host $this", place{"src/closures.php", "hostOnly(); // closure-fromcallable"},
			[]string{"root src/closures.php:43:21 hostOnly"}},
		{"B1 top-level closure with @param-closure-this static resolves", place{"src/closures.php", "colOnly();\n    });\n}"},
			[]string{"root src/closures.php:32:21 colOnly"}},
		// B2: private member of enclosing parent class beats child's private member
		{"B2 parent private method beats child private method inside parent scope", place{"src/visibility.php", "mine(); // parent-scope"},
			[]string{"root src/visibility.php:163:22 mine"}},
		{"B2 child private method resolves inside child scope", place{"src/visibility.php", "mine(); // child-scope"},
			[]string{"root src/visibility.php:175:22 mine"}},
		{"B2 Sub::s() inside parent resolves to Sub not parent private", place{"src/visibility.php", "s(); // static-class-call"},
			[]string{"root src/visibility.php:207:28 s"}},
		{"B2 Sub::$sx inside parent resolves to Sub not parent private", place{"src/visibility.php", "sx; // static-class-prop"},
			[]string{"root src/visibility.php:205:24 sx"}},
		{"B2 $o::s() inside parent resolves to Sub not parent private", place{"src/visibility.php", "s(); // static-obj-call"},
			[]string{"root src/visibility.php:207:28 s"}},
		{"B2 $o->s() inside parent binds to parent private method", place{"src/visibility.php", "s(); // object-call"},
			[]string{"root src/visibility.php:190:29 s"}},
		// B4: native iterable / callable and intersection A&B vs union A|B
		{"B4 @return ArrayIterator compatible with native iterable", place{"src/types.php", "count(); // b4-iter-good"},
			[]string{"std SPL/SPL.php:1961:21 count"}},
		{"B4 @return non-Traversable incompatible with native iterable", place{"src/types.php", "otherOnly(); // b4-iter-bad"}, nil},
		{"B4 @return Closure compatible with native callable", place{"src/types.php", "bindTo(null); // b4-call-closure"},
			[]string{"std Core/Core_c.php:692:21 bindTo"}},
		{"B4 @return invokable class compatible with native callable", place{"src/types.php", "invokeOnly(); // b4-call-invokable"},
			[]string{"root src/types.php:227:21 invokeOnly"}},
		{"B4 @return non-invokable incompatible with native callable", place{"src/types.php", "otherOnly(); // b4-call-bad"}, nil},
		{"B4 @return implementing only one side of A&B rejected", place{"src/types.php", "onlyAExtra(); // b4-inter-bad-extra"}, nil},
		{"B4 @return rejected on A&B falls back to InterA", place{"src/types.php", "aPart(); // b4-inter-bad-a"},
			[]string{"root src/types.php:264:21 aPart"}},
		{"B4 @return rejected on A&B falls back to InterB", place{"src/types.php", "bPart(); // b4-inter-bad-b"},
			[]string{"root src/types.php:269:21 bPart"}},
		{"B4 @return implementing both sides of A&B accepted", place{"src/types.php", "bothExtra(); // b4-inter-good"},
			[]string{"root src/types.php:293:21 bothExtra"}},
		{"B4 @return implementing one side of A|B accepted", place{"src/types.php", "onlyAExtra(); // b4-union-good"},
			[]string{"root src/types.php:278:21 onlyAExtra"}},
		// B7: ambiguous declarations
		{"B7 function with differing return types gives unknown receiver (A)", place{"src/dup_b.php", "aOnly();\n    dupDiff()->bOnly"}, nil},
		{"B7 function with differing return types gives unknown receiver (B)", place{"src/dup_b.php", "bOnly();\n    dupSame"}, nil},
		{"B7 function with identical return types resolves", place{"src/dup_b.php", "aOnly();\n    dupUntyped"},
			[]string{"root src/dup_a.php:6:21 aOnly"}},
		{"B7 function typed in one file and untyped in another gives unknown", place{"src/dup_b.php", "aOnly();\n    $dh->aOnly"}, nil},
		{"B7 class with differing hierarchy gives unknown receiver (A)", place{"src/dup_b.php", "aOnly();\n    $dh->bOnly"}, nil},
		{"B7 class with differing hierarchy gives unknown receiver (B)", place{"src/dup_b.php", "bOnly();\n    $sh->aOnly"}, nil},
		{"B7 class with identical hierarchy resolves", place{"src/dup_b.php", "aOnly();\n}"},
			[]string{"root src/dup_a.php:6:21 aOnly"}},
		// #49: inline @var before foreach by value
		{"inline @var before foreach by value resolves loop variable", place{"src/foreach_var.php", "target(); // before-foreach"},
			[]string{"root src/foreach_var.php:7:21 target"}},
		{"inline @var inside foreach body resolves loop variable", place{"src/foreach_var.php", "target(); // inside-foreach"},
			[]string{"root src/foreach_var.php:7:21 target"}},
		{"inline @var before foreach by reference is ignored", place{"src/foreach_var.php", "target(); // ref-foreach"}, nil},
		{"inline @var before foreach cleared by write in body", place{"src/foreach_var.php", "target(); // after-overwrite"}, nil},
		{"inline @var before foreach does not type key variable", place{"src/foreach_var.php", "target(); // key-foreach"}, nil},
		{"inline @var before foreach does not type destructured variable", place{"src/foreach_var.php", "target(); // list-foreach"}, nil},
		// #53: private member visibility outside declaring scope, method_exists/property_exists and @param-closure-this
		{"#53 private property outside class is empty", place{"src/private_scope.php", "mark; // outside-prop"}, nil},
		{"#53 private method outside class is empty", place{"src/private_scope.php", "mark(); // outside-method"}, nil},
		{"#53 private static method outside class is empty", place{"src/private_scope.php", "secret(); // outside-static"}, nil},
		{"#53 private trait method outside using class is empty", place{"src/private_scope.php", "traitSecret(); // outside-trait-method"}, nil},
		{"#53 private property on another instance inside class resolves", place{"src/private_scope.php", "mark; // inside-other-prop"},
			[]string{"root src/private_scope.php:19:21 mark"}},
		{"#53 private method on another instance inside class resolves", place{"src/private_scope.php", "mark(); // inside-other-method"},
			[]string{"root src/private_scope.php:22:22 mark"}},
		{"#53 private trait method inside using class resolves", place{"src/private_scope.php", "traitSecret(); // inside-trait-user"},
			[]string{"root src/private_scope.php:10:22 traitSecret"}},
		{"#53 private method callback outside class is empty", place{"src/private_scope.php", "mark'], []); // outside-callback"}, nil},
		{"#53 method_exists outside class resolves own private method", place{"src/private_scope.php", "mark'); // outside-method-exists"},
			[]string{"root src/private_scope.php:22:22 mark"}},
		{"#53 property_exists outside class resolves own private property", place{"src/private_scope.php", "mark'); // outside-prop-exists"},
			[]string{"root src/private_scope.php:19:21 mark"}},
		{"#53 method_exists on child for parent private is empty even inside parent", place{"src/private_scope.php", "parentPrivate'); // method-exists-inherited-from-parent"}, nil},
		{"#53 method_exists on child object inside parent resolves parent private", place{"src/private_scope.php", "parentPrivate'); // method-exists-obj-inside"},
			[]string{"root src/private_scope.php:26:22 parentPrivate"}},
		{"#53 method_exists on child object outside class resolves parent private", place{"src/private_scope.php", "parentPrivate'); // method-exists-obj-outside"},
			[]string{"root src/private_scope.php:26:22 parentPrivate"}},
		{"#53 method_exists on child object resolves parent trait private method", place{"src/private_scope.php", "traitSecret'); // method-exists-obj-trait-outside"},
			[]string{"root src/private_scope.php:10:22 traitSecret"}},
		{"#53 method_exists on child ::class for parent trait private method is empty", place{"src/private_scope.php", "traitSecret'); // method-exists-class-trait-outside"}, nil},
		{"#53 property_exists on child for parent private is empty even inside parent", place{"src/private_scope.php", "parentProp'); // prop-exists-inherited-from-parent"}, nil},
		{"#53 property_exists on child object inside parent resolves parent private", place{"src/private_scope.php", "parentProp'); // prop-exists-obj-inside"},
			[]string{"root src/private_scope.php:20:21 parentProp"}},
		{"#53 PHPDoc @see outside class resolves own private method", place{"src/private_scope.php", "mark() doc-see-private"},
			[]string{"root src/private_scope.php:22:22 mark"}},
		{"#53 property_exists on child object outside class is empty", place{"src/private_scope.php", "parentProp'); // prop-exists-obj-outside"}, nil},
		{"#53 private property on $this inside @param-closure-this closure is empty", place{"src/private_scope.php", "mark; // closure-this-prop"}, nil},
		{"#53 private method on $this inside @param-closure-this closure is empty", place{"src/private_scope.php", "mark(); // closure-this-method"}, nil},
		{"#53 private property on other object inside @param-closure-this closure is empty", place{"src/private_scope.php", "mark; // closure-other-prop"}, nil},
		{"#53 private method on other object inside @param-closure-this closure is empty", place{"src/private_scope.php", "mark(); // closure-other-method"}, nil},
		{"#53 private property on other object inside closure->call() is empty", place{"src/private_scope.php", "mark; // closure-call-other-prop"}, nil},
		{"#53 private property on other object inside closure->bindTo(..., Parcel::class) resolves", place{"src/private_scope.php", "mark; // closure-bindto-other-prop"},
			[]string{"root src/private_scope.php:19:21 mark"}},
		{"#53 private property on other object inside arrow->call() is empty", place{"src/private_scope.php", "mark)->call($x); // arrow-call-other-prop"}, nil},
		// #74: closure rebinding (Closure::bind, ->bindTo, ->call, saved closures, @param-closure-this)
		{"#74 $this in Closure::bind resolves target", place{"src/rebind.php", "targetOnly(); // rebind-bind-this"},
			[]string{"root src/closures.php:6:21 targetOnly"}},
		{"#74 $this in ->bindTo resolves target", place{"src/rebind.php", "targetOnly(); // rebind-bindto-this"},
			[]string{"root src/closures.php:6:21 targetOnly"}},
		{"#74 $this in ->call resolves target", place{"src/rebind.php", "targetOnly(); // rebind-call-this"},
			[]string{"root src/closures.php:6:21 targetOnly"}},
		{"#74 self::N in Closure::bind(null, B::class) resolves B::N", place{"src/rebind.php", "N; // rebind-bind-self"},
			[]string{"root src/rebind.php:12:18 N"}},
		{"#74 self::N in ->bindTo(new B) keeps outer scope A::N", place{"src/rebind.php", "N; // rebind-bindto-keep-self"},
			[]string{"root src/rebind.php:33:18 N"}},
		{"#74 static::N in ->bindTo(new C) resolves C::N", place{"src/rebind.php", "N; // rebind-bindto-static"},
			[]string{"root src/rebind.php:23:18 N"}},
		{"#74 self::N in ->call(new B) resolves B::N", place{"src/rebind.php", "N; // rebind-call-self"},
			[]string{"root src/rebind.php:12:18 N"}},
		{"#74 self::N in nested closure inherits bound scope B::N", place{"src/rebind.php", "N; // rebind-nested-self"},
			[]string{"root src/rebind.php:12:18 N"}},
		{"#74 self::N in Closure::bind with string variable scope is empty", place{"src/rebind.php", "N; // rebind-var-scope"}, nil},
		{"#74 self::N in Closure::bind with null scope is empty", place{"src/rebind.php", "N; // rebind-null-scope"}, nil},
		{"#74 self::N in Closure::bind with named args resolves B::N", place{"src/rebind.php", "N; // rebind-named-scope"},
			[]string{"root src/rebind.php:12:18 N"}},
		{"#74 self::N in variable only rebound to B resolves B::N", place{"src/rebind.php", "N; // rebind-var-only"},
			[]string{"root src/rebind.php:12:18 N"}},
		{"#74 self::N in variable rebound to B and called lexically resolves A::N and B::N", place{"src/rebind.php", "N; // rebind-var-both"},
			[]string{"root src/rebind.php:33:18 N", "root src/rebind.php:12:18 N"}},
		{"#74 self::N in variable with two writes and ->call is empty (first)", place{"src/rebind.php", "N; // rebind-two-writes-1"}, nil},
		{"#74 self::N in variable with two writes and ->call is empty (second)", place{"src/rebind.php", "N; // rebind-two-writes-2"}, nil},
		{"#74 private B::$secret in ->call(new B) resolves", place{"src/rebind.php", "secret; // rebind-call-b-secret"},
			[]string{"root src/rebind.php:13:21 secret"}},
		{"#74 private A::$secret in ->call(new B) inside A is empty", place{"src/rebind.php", "secret; // rebind-call-a-secret-in-b"}, nil},
		{"#74 private A::$secret in ->call($unknown) inside A is empty", place{"src/rebind.php", "secret; // rebind-call-a-secret-unknown"}, nil},
		{"#74 private A::$secret in saved closure without rebind resolves", place{"src/rebind.php", "secret; // rebind-saved-a-secret"},
			[]string{"root src/rebind.php:34:21 secret"}},
		{"#74 private A::$secret via $this in saved closure without rebind resolves", place{"src/rebind.php", "secret; // rebind-saved-this-secret"},
			[]string{"root src/rebind.php:34:21 secret"}},
		{"#74 private A::$secret in closure passed to unresolved callee resolves", place{"src/rebind.php", "secret; // rebind-unresolved-a-secret"},
			[]string{"root src/rebind.php:34:21 secret"}},
		{"#74 private $this->secret in @param-closure-this closure is empty", place{"src/rebind.php", "secret; // rebind-tag-this-secret"}, nil},
		{"#74 self::N in @param-closure-this closure is empty", place{"src/rebind.php", "N; // rebind-tag-self"}, nil},
		{"#74 static::N in @param-closure-this closure resolves tag type B::N", place{"src/rebind.php", "N; // rebind-tag-static"},
			[]string{"root src/rebind.php:12:18 N"}},
		{"#74 self::N in static closure without rebind resolves A::N", place{"src/rebind.php", "N; // rebind-static-fn-self"},
			[]string{"root src/rebind.php:33:18 N"}},
		{"#74 parent::m() in Closure::bind(null, C::class) resolves B::m", place{"src/rebind.php", "m(); // rebind-parent-m"},
			[]string{"root src/rebind.php:15:28 m"}},
		{"#74 self::N in ->call($b) with subtype C resolves declared class B::N", place{"src/rebind.php", "N; // rebind-call-b-var-self"},
			[]string{"root src/rebind.php:12:18 N"}},
		{"#74 private B::$secret in ->call($b) with subtype C resolves B::$secret", place{"src/rebind.php", "secret; // rebind-call-b-var-secret"},
			[]string{"root src/rebind.php:13:21 secret"}},
		{"#74 self::N in nested Closure::bind(null, static::class) resolves outer $this C::N", place{"src/rebind.php", "N; // rebind-nested-static-class"},
			[]string{"root src/rebind.php:23:18 N"}},
		{"#74 self::N in Closure::bind(...)->call(...) chained rebind is empty", place{"src/rebind.php", "N; // rebind-chain-bind-call"}, nil},
		{"#74 self::N in $g = $fn->bindTo(...); $g->call(...) chained rebind is empty", place{"src/rebind.php", "N; // rebind-chain-var-call"}, nil},
		{"#74 self::N in variable rebound inside arrow function is empty", place{"src/rebind.php", "N; // rebind-arrow-rebind"}, nil},
		{"#74 self::N in variable read inside arrow function unions outer and bound scope", place{"src/rebind.php", "N; // rebind-arrow-read"},
			[]string{"root src/rebind.php:33:18 N", "root src/rebind.php:12:18 N"}},
		{"#74 self::N in variable captured by use ($u) and rebound inside closure is empty", place{"src/rebind.php", "N; // rebind-use-val"}, nil},
		{"#74 self::N in variable captured by use (&$u) and rebound inside closure is empty", place{"src/rebind.php", "N; // rebind-use-ref"}, nil},
		{"#74 self::N in rebound variable passed to by-ref parameter is empty", place{"src/rebind.php", "N; // rebind-byref-swap"}, nil},
		{"#74 static::N in nested static arrow inside rebound closure inherits outer static C::N", place{"src/rebind.php", "N)(); // rebind-nested-static-arrow"},
			[]string{"root src/rebind.php:23:18 N"}},
		{"#74 self::N in nested static closure inside rebound closure inherits outer scope B::N", place{"src/rebind.php", "N; // rebind-nested-static-fn-self"},
			[]string{"root src/rebind.php:12:18 N"}},
		{"#74 static::N in nested static closure inside rebound closure inherits outer static C::N", place{"src/rebind.php", "N; // rebind-nested-static-fn-static"},
			[]string{"root src/rebind.php:23:18 N"}},
		{"#74 static::N in nested static arrow without rebinding resolves A::N", place{"src/rebind.php", "N)(); // rebind-nested-static-plain"},
			[]string{"root src/rebind.php:33:18 N"}},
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
		{"trait insteadof winner includes call and adaptation", place{"src/traits.php", "foo(): void\n    {\n    }\n\n    public function bar"}, shownRefs{
			uses: []string{"root src/traits.php:26:13 foo", "root src/traits.php:33:16 foo"}}},
		{"trait aliased method includes alias call and adaptation", place{"src/traits.php", "foo(): void\n    {\n    }\n}\n\nclass Adapted"}, shownRefs{
			uses: []string{"root src/traits.php:27:13 foo", "root src/traits.php:34:16 bfoo"}}},
		{"interface method implemented via trait", place{"src/traits.php", "greet(): string;"}, shownRefs{
			impls: []string{"root src/traits.php:46:21 greet"}}},
		{"base method overridden via trait", place{"src/traits.php", "greet(): string\n    {\n        return 'base';"}, shownRefs{
			impls: []string{"root src/traits.php:46:21 greet"}}},
		{"base method ignores abstract trait method in implementations", place{"src/traits.php", "hello(): string\n    {\n        return 'base-hello';"}, shownRefs{
			uses: []string{"root src/traits.php:82:23 hello"}}},
		{"private method in nested trait includes override in using class only",
			place{"src/traits.php", "nestedPriv(): void\n    {\n    }\n}\n\ntrait NestedPrivOuter"}, shownRefs{
				impls: []string{"root src/traits.php:160:22 nestedPriv"}}},
		{"variadic callable references fn2", place{"src/global.php", "fn2(): void"}, shownRefs{
			uses: []string{"root src/flow.php:107:15 fn2"}}},
		{"variadic callable references fn3", place{"src/global.php", "fn3(): void"}, shownRefs{
			uses: []string{"root src/flow.php:107:22 fn3"}}},
		// B2: private parent method not overridden by child private method and only used inside declaring class
		{"B2 private parent method references exclude child access and private redeclaration",
			place{"src/visibility.php", "hidden(): void\n    {\n    }\n\n    public function probe"}, shownRefs{
				uses: []string{"root src/visibility.php:65:13 hidden"}}},
		{"B2 parent private method includes $sub->mine() from parent scope",
			place{"src/visibility.php", "mine(): void\n    {\n    }\n\n    public function callBoth"}, shownRefs{
				uses: []string{"root src/visibility.php:169:15 mine"}}},
		{"B2 child private method excludes $sub->mine() from parent scope",
			place{"src/visibility.php", "mine(): void\n    {\n    }\n\n    public function callOwn"}, shownRefs{
				uses: []string{"root src/visibility.php:181:16 mine"}}},
		{"B2 parent private static method includes only $o->s() not Sub::s() or $o::s()",
			place{"src/visibility.php", "s(): void\n    {\n    }\n\n    public function callStatic"}, shownRefs{
				uses: []string{"root src/visibility.php:199:13 s"}}},
		{"B2 child public static method includes Sub::s() and $o::s() not $o->s()",
			place{"src/visibility.php", "s(): void\n    {\n    }\n}"}, shownRefs{
				uses: []string{
					"root src/visibility.php:196:26 s",
					"root src/visibility.php:198:13 s",
				}}},
		{"B2 parent private static property excludes Sub::$sx",
			place{"src/visibility.php", "sx = 1;"}, shownRefs{}},
		{"B2 child public static property includes Sub::$sx from parent scope",
			place{"src/visibility.php", "sx = 2;"}, shownRefs{
				uses: []string{"root src/visibility.php:197:27 sx"}}},
		// B3: References on b3Func and B3Target::run only include allowed callback forms
		{"B3 function callback uses exclude callable|string and array|string|callable",
			place{"src/types.php", "b3Func(): void"}, shownRefs{
				uses: []string{
					"root src/types.php:41:22 b3Func",
					"root src/types.php:45:20 b3Func",
					"root src/types.php:47:20 b3Func",
				}}},
		{"B3 method callback uses exclude callable|array, route union and callable-string",
			place{"src/types.php", "run(): void"}, shownRefs{
				uses: []string{
					"root src/types.php:40:40 run",
					"root src/types.php:48:38 run",
				}}},
		// B1: closure $this uses land on @param-closure-this target and exclude static/saved/unresolved closures
		{"B1 @param-closure-this static routes shared() to MacroCollection not ClosureHost",
			place{"src/closures.php", "shared(): void\n    {\n    }\n}\n\nclass ClosureHost"}, shownRefs{
				uses: []string{"root src/closures.php:60:20 shared"}}},
		{"B1 ClosureHost::shared has no false uses from MacroCollection::macro",
			place{"src/closures.php", "shared(): void\n    {\n    }\n\n    public function run"}, shownRefs{}},
		{"B1 ClosureHost::hostOnly includes unbound, saved, unresolved and fromCallable closures",
			place{"src/closures.php", "hostOnly(): void"}, shownRefs{
				uses: []string{
					"root src/closures.php:63:20 hostOnly",
					"root src/closures.php:65:40 hostOnly",
					"root src/closures.php:67:20 hostOnly",
					"root src/closures.php:70:20 hostOnly",
					"root src/closures.php:89:20 hostOnly",
				}}},
		// QA 1: interface method implemented by inherited concrete method of parent class
		{"QA1 interface method implemented via inherited base method",
			place{"src/visibility.php", "isDeleted(): bool;"}, shownRefs{
				impls: []string{"root src/visibility.php:121:21 isDeleted"}}},
		// QA 2: interface implementations exclude abstract class method and sub-interface redeclaration
		{"QA2 interface implementations exclude abstract method and child interface",
			place{"src/visibility.php", "release(): void;\n}\n\ninterface SubLockContract"}, shownRefs{
				impls: []string{"root src/visibility.php:155:21 release"}}},
		// QA 3: abstract class method references include $this->release() use and concrete override
		{"QA3 abstract class method includes own $this call and concrete implementation",
			place{"src/visibility.php", "release(): void;\n\n    public function block"}, shownRefs{
				uses:  []string{"root src/visibility.php:149:16 release"},
				impls: []string{"root src/visibility.php:155:21 release"}}},
		// #49: Link::target references include @var before foreach and inside foreach, excluding ref/overwrite/key/list
		{"inline @var before foreach enters References",
			place{"src/foreach_var.php", "target(): void"}, shownRefs{
				uses: []string{
					"root src/foreach_var.php:16:16 target",
					"root src/foreach_var.php:24:16 target",
				}}},
		// #53: private property and method references exclude outside accesses, callbacks and rebound closures
		{"#53 private property references include inside, Parcel-scoped bindTo and property_exists only",
			place{"src/private_scope.php", "mark = 'stored'"}, shownRefs{
				uses: []string{
					"root src/private_scope.php:45:22 mark",
					"root src/private_scope.php:65:26 mark",
					"root src/private_scope.php:84:31 mark",
				}}},
		{"#53 private method references include inside, method_exists and PHPDoc only",
			place{"src/private_scope.php", "mark(): void"}, shownRefs{
				uses: []string{
					"root src/private_scope.php:46:17 mark",
					"root src/private_scope.php:83:29 mark",
					"root src/private_scope.php:92:17 mark",
				}}},
		{"#53 private parent method references include object-form method_exists on child only",
			place{"src/private_scope.php", "parentPrivate(): void"}, shownRefs{
				uses: []string{
					"root src/private_scope.php:49:43 parentPrivate",
					"root src/private_scope.php:85:39 parentPrivate",
				}}},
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

// Inside a class body, $this/self/static/same-class receivers read that class's declaration from the access's file
// even when another file declares the same class with a different hierarchy; accesses from outside still see the
// ambiguity.
func TestDuplicateClassScope(t *testing.T) {
	cache(t)
	root := newRoot(t, "dupclass")
	ix, _ := open(t, root)

	tests := []struct {
		name string
		at   place
		want []string
	}{
		{"$this inherited method resolves via local class declaration", place{"src/Order.php", "touch();"},
			[]string{"root src/Model.php:5:21 touch"}},
		{"$this private method resolves via local class declaration", place{"src/Order.php", "archive();"},
			[]string{"root src/Order.php:15:22 archive"}},
		{"self:: class const resolves via local class declaration", place{"src/Order.php", "STATUS_CLOSED;\n"},
			[]string{"root src/Order.php:5:18 STATUS_CLOSED"}},
		{"external class const access remains empty with differing duplicate", place{"src/Other.php", "STATUS_CLOSED;"}, nil},
		{"same-file duplicate declarations with differing hierarchy remain ambiguous", place{"src/BranchDouble.php", "ping(); // branch-a"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, shownDefinition(t, ix, root, tt.at))
		})
	}
	t.Run("references on private method include $this call", func(t *testing.T) {
		assert.Equal(t, shownRefs{uses: []string{"root src/Order.php:10:16 archive"}},
			references(t, ix, root, place{"src/Order.php", "archive(): void"}))
	})
}
