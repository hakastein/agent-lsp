<?php

namespace Shop;

final class Checkout
{
    /** @var \Cart */
    protected $Cart;

    public function Cart(): \Cart
    {
        return $this->Cart;
    }
}
