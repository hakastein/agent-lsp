<?php

namespace App;

use Store\Book;
use Store\Money;

class AErr extends \Exception
{
    public function aCode(): int
    {
        return 1;
    }
}

class BErr extends \Exception
{
    public function bCode(): int
    {
        return 2;
    }
}

class BoxPlain
{
    public function open(): void
    {
    }
}

class BoxRef
{
    public function __construct(&$p)
    {
    }
}

class Filler
{
    public function fillRef(&$p): void
    {
    }

    public function fillVal($p): void
    {
    }
}

class SelfPass
{
    public function ping($other): void
    {
    }

    public function pingRef(&$other): void
    {
    }

    public function ok(): void
    {
    }
}

function touchVal($x): void
{
}

function takeRef(&$p): void
{
}

function takeVariadicRef(&...$a): void
{
}

function variadic(callable ...$cbs): void
{
}

function flowCases($z, array $items, Book $book): void
{
    try {
        touchVal($z);
    } catch (AErr $e) {
        $e->aCode();
    } catch (BErr $e) {
        $e->bCode();
    }

    $m = new Money();
    touchVal($m);
    $m->amount();

    /** @var Money $docM */
    $docM = $book->find();
    touchVal($docM);
    $docM->amount();

    /** @var Money $z */
    $z->amount();

    foreach ($items as $item) {
        /** @var Book $item */
        $item->money();
    }

    variadic('fn2', 'fn3');
}

function passGuards(Money $paramRef, Filler $o): void
{
    $a = new Money();
    strlen($a);
    $a->amount();

    $b = new Money();
    sort($b);
    $b->amount();

    $c = new Money();
    $o->fillRef($c);
    $c->amount();

    $d = new Money();
    $o->fillVal($d);
    $d->amount();

    $u = new Money();
    undefinedFn($u);
    $u->amount();

    $e = new Money();
    new BoxRef($e);
    $e->amount();

    $f = new Money();
    new BoxPlain($f);
    $f->amount();

    $v = new Money();
    takeVariadicRef(1, 2, $v);
    $v->amount();

    $n = new Money();
    takeRef(p: $n);
    $n->amount();

    takeRef($paramRef);
    $paramRef->amount();

    $sp = new SelfPass();
    $sp->ping($sp);
    $sp->ok();

    $spr = new SelfPass();
    $spr->pingRef($spr);
    $spr->ok();
}
