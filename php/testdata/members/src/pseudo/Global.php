<?php

class Numeric
{
    public function globalVal(): void
    {
    }
}

function pseudo_cb_fn(): void
{
}

/** @param Resource $r */
function globalResource($r): void
{
    $r->inspect();
}

/** @param numeric $n */
function globalNumeric($n): void
{
    $n->globalVal();
}

/** @param callable|scalar $cb */
function callWithGlobalScalar($cb): void
{
    $cb();
}

function triggerGlobalScalar(): void
{
    callWithGlobalScalar('pseudo_cb_fn');
}
