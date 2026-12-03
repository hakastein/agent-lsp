<?php

use Shop\Cart;

$x = new Cart();
$x->add('top-level');
(new Cart())->add('top-level-new');
$arrow = fn () => $x->add('top-level-arrow');
$closure = function () use ($x) {
    $x->add('top-level-closure');
};
$nested = fn () => fn () => $x->add('top-level-nested');
$own = function () {
    $x = new Cart();
    $x->add('closure-own');
};

function body(): void
{
    $x = new Cart();
    $x->add('function-body');
    (new Cart())->add('function-new');
    $arrow = fn () => $x->add('function-arrow');
    $closure = function () use ($x) {
        $x->add('function-closure');
    };
}

function nested(): void
{
    $x = new Cart();
    $arrows = fn () => fn () => $x->add('nested-arrows');
    $mixed = fn () => function () use ($x) {
        $x->add('closure-in-arrow');
    };
}

class Till
{
    public function ring(): void
    {
        $x = new Cart();
        $x->add('method-body');
        new class {
            public int $p {
                get => $x->add('method-anon-hook');
            }
        };
    }
}

function anonHook(): void
{
    $x = new Cart();
    $y = new Cart();
    $c = new class {
        public int $p {
            get => $x->add('anon-hook-outer');
            set(int $v) {
                $y = 5;
            }
        }
    };
    $y->add('after-anon-hook');
}

function anonArg(): void
{
    $x = new Cart();
    new class($x) {};
    $x->add('after-anon-arg');
}

function localClass(): void
{
    $x = new Cart();
    class Local
    {
        public int $a {
            set(int $v) {
                $z = new Cart();
            }
        }
        public int $b {
            get => $z->add('other-hook');
        }
        public int $c {
            get => $x->add('local-class-hook');
        }
    }
}

class Promoted
{
    public function __construct(
        public int $a {
            set(int $v) {
                $z = new Cart();
                $y = 5;
            }
        },
        public int $b = 0 { get => $z->add('ctor-other-hook'); },
        public int $c { get => $x->add('ctor-hook-outer'); },
    ) {
        $x = new Cart();
        $x->add('ctor-body');
        $y = new Cart();
        $y->add('ctor-body-after-hook-write');
        $z->add('ctor-from-hook');
    }
}
