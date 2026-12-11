<?php

namespace Pseudo\WithoutClass;

class Foo
{
    public function ping(): void
    {
    }
}

/** @param numeric|Foo $x */
function nsAbsentUnion(Foo|int $x): void
{
    $x->ping();
}

/** @param callable|scalar $cb */
function callWithNsScalar($cb): void
{
    $cb();
}

function triggerNsScalar(): void
{
    callWithNsScalar('pseudo_cb_fn');
}
