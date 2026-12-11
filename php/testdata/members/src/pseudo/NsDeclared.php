<?php

namespace Pseudo\WithClass;

class Numeric
{
    public function value(): void
    {
    }
}

function nsDeclaredNumeric($raw): void
{
    /** @var numeric $n */
    $n = $raw;
    $n->value();
}

class Scalar
{
}

function cbfn(): void
{
}

/** @param callable|scalar $cb */
function takesScalar($cb): void
{
    $cb();
}

function callTakesScalar(): void
{
    takesScalar('Pseudo\WithClass\cbfn');
}
