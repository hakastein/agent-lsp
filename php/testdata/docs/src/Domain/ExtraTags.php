<?php

namespace Domain;

/**
 * @phpstan-type AliasBody array{item: Foo, alt: Bar}
 * @psalm-type PsalmAlias = Bar
 * @phpstan-type GenericAlias<G of Foo> array{v: G, b: Bar}
 * @phpstan-import-type Imported from Bar as LocalImported
 * @psalm-import-type OtherImported from Foo
 * @phpstan-require-extends Foo
 * @psalm-require-implements Contract
 * @phpstan-sealed Foo|Bar
 * @psalm-inheritors Foo
 * @phan-inherits Collection<int, Bar>
 * @see SOME_CONST
 * @see \Domain\SOME_CONST
 * @see JSON_THROW_ON_ERROR
 */
class ExtraTags extends Collection
{
    /**
     * @phpstan-assert Foo $a
     * @phpstan-assert-if-true !Bar $a
     * @phpstan-assert-if-false =Foo $a->prop
     * @psalm-assert !=Bar $a
     * @phpstan-self-out Box<Foo>
     * @psalm-this-out Box<Bar>
     * @phan-real-return Foo
     * @return mixed @see helperFunc()
     * @param $error_type[optional]
     * @param &$ref[required]
     * @param ...$rest[optional]
     * @param LocalImported $imp
     */
    public function check($a, $error_type = null, &$ref = null, ...$rest)
    {
        $single = /** @param Foo $c */ function ($c) {
            return $c;
        };
        $closure = /**
         * @template T
         * @param T $z
         */ function ($z) {
            /** @var T $inner */
            $inner = $z;
            return $inner;
        };
        $arrow = /**
         * @template T
         * @param T $z
         * @return Bar
         */ fn ($z) => $z;

        $fake = "/** @see Foo"; /* plain */ helperFunc();
        return [$single, $closure, $arrow, $fake];
    }
}

/** @param Bar $a1 @param Foo $b1 */
function sameLineTags($a1, $b1): void
{
    $b1->bar();
}

/**
 * @return ($x is int|string ? Foo : Bar)
 */
function condUnionBuiltin($x)
{
    return $x;
}

/**
 * @return ($x is Foo|Bar ? Collection : Contract)
 */
function condUnionClass($x)
{
    return $x;
}

/**
 * @return ($x is not Foo&Bar ? Collection : Contract)
 */
function condNotIntersection($x)
{
    return $x;
}
