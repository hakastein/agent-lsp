<?php

namespace Shop\Util;

const TAX_RATE = 20;

define('Shop\\SCOPED_FLAG', 2);

function formatPrice(int $cents): string
{
    return (string) $cents;
}

function takenName(): void
{
}

function callGlobalFallback(): int
{
    strlen('x');
    return globalHelper() + GLOBAL_FLAG;
}
