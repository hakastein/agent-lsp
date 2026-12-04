<?php

namespace App;

use Store\Sorter;

function run(callable $cb): void
{
}

/**
 * @param callable $cb
 */
function runDoc($cb): void
{
}

/**
 * @param callable(int, string): bool $cb
 */
function runSig($cb): void
{
}

function runClosure(\Closure $cb): void
{
}

function takeString(string $s): void
{
}

function wire(Sorter $s, array $items, array $args): void
{
    helper()->amount();

    try {
        $s->sort($items);
    } catch (\Exception $e) {
        $e->getMessage();
    }

    try {
        $s->sort($items);
    } catch (\RuntimeException|\LogicException $u) {
        $u->getMessage();
    }

    array_map('fmt', $items);
    run('fmt');
    runDoc('fmt');
    runSig('fmt');
    run(cb: 'fmt');
    run(CB: 'fmt');
    new Sorter('fmt');
    run(...$args, 'fmt');
    runClosure('fmt');
    takeString('fmt');

    call_user_func([Sorter::class, 'ping']);
    call_user_func('Store\Sorter::ping');
    call_user_func(['Store\Sorter', 'ping']);
    call_user_func([$s, 'cmp']);
    takeString('ping');
    takeString('Store\Sorter@ping');

    method_exists($s, 'cmp');
    $local = new Sorter('fmt');
    method_exists($local, 'cmp');
    property_exists(Sorter::class, 'tag');

    $m = 'ping';
    $n = 'n';
    $s->$m();
    Sorter::$m();
    Sorter::{$n};
}
