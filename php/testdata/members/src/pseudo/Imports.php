<?php

namespace Pseudo\UseSite;

use Pseudo\Model\Badge as Resource;
use Pseudo\Model\Gauge as Numeric;
use Pseudo\Model\Holder as Integer;
use Pseudo\Model\Holder as Boolean;
use Pseudo\Model\Holder as Double;
use Pseudo\Model\Holder as Number;
use Pseudo\Model\Holder as Scalar;
use Pseudo\Model\Holder as Noreturn;
use Pseudo\Model\Marker;

function foreachResource(array $rows): void
{
    /** @var Resource $row */
    foreach ($rows as $row) {
        $row->inspect(/*upper*/);
    }

    /** @var resource $low */
    foreach ($rows as $low) {
        $low->inspect(/*lower*/);
    }
}

/** @param Numeric $g */
function paramNumeric($g): void
{
    $g->measure();
}

/**
 * @param Integer $i
 * @param Boolean $b
 * @param Double $d
 * @param Number $n
 * @param Scalar $s
 * @param Noreturn $nr
 * @param Marker $m
 */
function otherPseudoTypes($i, $b, $d, $n, $s, $nr, $m): void
{
    $i->hold(/*integer*/);
    $b->hold(/*boolean*/);
    $d->hold(/*double*/);
    $n->hold(/*number*/);
    $s->hold(/*scalar*/);
    $nr->hold(/*noreturn*/);
    $m->mark();
}

/**
 * @param int $x
 * @param mixed $y
 */
function builtinsNeverOverridden($x, $y): void
{
    $x->hold(/*int*/);
    $y->hold(/*mixed*/);
}

/** @param callable|Scalar $cb */
function callWithImportedScalar($cb): void
{
    $cb();
}

function triggerImportedScalar(): void
{
    callWithImportedScalar('pseudo_cb_fn');
}
