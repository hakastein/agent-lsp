<?php

namespace Shop;

class Pricing
{
    public const (Amount&\Countable)|null EMPTY = null;

    public (Amount&\Countable)|null $current = null;

    public function apply((Amount&\Countable)|null $base, string $const): (Amount&\Countable)|null
    {
        echo Coupon::{$const};
        return $base;
    }

    public function reset(): void
    {
    }
}
