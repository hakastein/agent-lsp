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
