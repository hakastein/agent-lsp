<?php

namespace Domain;

/**
 * Prose mentioning Foo and Bar::bar() is not a link.
 *
 * @property Foo $propMain
 * @property-read Foo $propRead
 * @property-write Bar $propWrite
 * @method Foo virtualGet(Bar $in) mentions Foo in description
 * @method static Bar virtualStatic(Foo $arg = null)
 * @method virtualNoRet(Foo $arg)
 * @method T virtualGeneric<T of Foo>(T $in)
 * @mixin Foo
 * @extends Collection<int, Foo>
 * @implements Contract
 * @use HelperTrait
 * @template-extends Collection<int, Bar>
 * @template-implements Contract
 * @template-use HelperTrait
 * @phpstan-type Alias array{id: int}
 * @see Foo description mentioning Bar
 * @uses Bar
 * @see https://example.com/Foo
 * @see Foo::bar()
 * @see Foo::QUX
 * @see helperFunc()
 * Кириллица и {@link Foo} и {@see Foo::$baz} и {@link https://example.com/Bar label}
 */
class Usage extends Collection implements Contract
{
    use HelperTrait;

    /**
     * @param Foo $a prose Foo
     * @param Foo[] $listArr
     * @param array<string, Foo> $map
     * @param array{a: Foo} $shape
     * @param array{Foo: Bar, Foo?: Bar} $shapeKeySameAsClass
     * @param array{
     *     item: Foo,
     *     constKey: Foo::QUX,
     * } $multilineShape
     * @param list<Foo> $typedList
     * @param class-string<Foo> $clsStr
     * @param callable(Foo): Bar $cb
     * @param callable(Foo $x, Bar &$y): (Foo|Bar) $cbParams
     * @param \Closure(Foo): Bar $cl
     * @param array<int, covariant Foo> $cov
     * @param ($a is Foo ? Bar : Collection) $cond
     * @param (Foo&Bar)|null $dnf
     * @param ?Foo $nullable
     * @param Foo::QUX $constVal
     * @param Foo::class $classConst
     * @phpstan-param Foo $stanParam
     * @param int|list|positive-int|non-empty-string|array-key|numeric|scalar|mixed|resource $builtins
     * @param int<min, max> $range
     * @param Alias $localAlias
     * @return Foo
     * @psalm-return Bar
     * @throws CustomError
     * @deprecated Use Foo directly
     */
    public function work($a, $listArr, $map, $shape, $shapeKeySameAsClass, $multilineShape, $typedList, $clsStr, $cb, $cl, $dnf, $nullable, $constVal, $classConst, $stanParam, $builtins, $range, $localAlias)
    {
        // @param Foo $notADocblock
        /* @var Foo $alsoNotADocblock */
        /** @var Foo $disconnected */

        $x = null;
        /** @var Foo $inlineVar */
        $inlineVar = $x;
        return $inlineVar;
    }
}
