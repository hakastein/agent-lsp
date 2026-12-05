<?php

namespace App;

use Shop\Cart as Basket;
use function Shop\Util\formatPrice as fmt;
use const Shop\Util\TAX_RATE as RATE;

/**
 * @param Basket $b
 * @return Basket
 */
function useAliases(Basket $b): Basket
{
    $x = new Basket();
    $c = Basket::class;
    fmt(RATE);
    return $x;
}
