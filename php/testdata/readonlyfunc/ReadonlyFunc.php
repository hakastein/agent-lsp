<?php

namespace Shop\ReadonlyFunc;

use function Shop\ReadonlyFunc\readonly;

function readonly(): int
{
    return 4;
}

function callReadonly(): int
{
    $a = readonly();
    $b = \Shop\ReadonlyFunc\readonly();
    return $a + $b;
}
