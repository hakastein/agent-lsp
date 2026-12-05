<?php

namespace App;

use Shop\Cart;
use Shop\Contracts\Priced;
use Shop\Suit;
use Shop\Util as U;
use function Shop\Util\formatPrice;
use const Shop\Util\TAX_RATE;

/**
 * @param Cart $c
 * @return Priced
 * @see \Shop\Cart::add()
 * @see Cart::DEFAULT_QTY
 */
function runApp(Cart $c, $unknown): Priced
{
    $c->add(Cart::DEFAULT_QTY);
    $c->price();
    $c->note;
    $c->audit();
    $unknown->add(1);
    $s = Suit::Hearts;
    $cls = \Shop\Cart::class;
    $f1 = formatPrice(TAX_RATE);
    $f2 = U\formatPrice(GLOBAL_FLAG);
    call_user_func('Shop\\Cart::add');
    call_user_func(['Shop\\Cart', 'add']);
    call_user_func([Cart::class, 'add']);
    call_user_func([$c, 'add']);
    call_user_func('Shop\\Util\\formatPrice');
    echo \Shop\SCOPED_FLAG;
    return $c;
}
