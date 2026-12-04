<?php

namespace Domain;

/**
 * @template T of Foo
 * @template-covariant U
 */
class Box
{
    /** @var T */
    public $val;

    /**
     * @param T $in
     * @return U
     */
    public function map($in)
    {
        /** @var T $local */
        $local = $in;
        return $local;
    }
}

/**
 * @template T
 * @param T $x
 * @return T
 */
function identity($x)
{
    /** @var T $y */
    $y = $x;
    return $y;
}

/**
 * @param T $real
 */
function usesRealT($real): void
{
}
