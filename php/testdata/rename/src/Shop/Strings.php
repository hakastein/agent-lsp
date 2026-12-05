<?php

namespace Shop;

function checkStrings(object $o): void
{
    defined('GLOBAL_FLAG');
    defined('Shop\\SCOPED_FLAG');
    defined('Shop\\Cart::DEFAULT_QTY');
    constant('GLOBAL_FLAG');
    constant('Shop\\Cart::DEFAULT_QTY');
    class_exists('Shop\\Cart');
    class_exists(class: 'Shop\\Cart');
    interface_exists('Shop\\Contracts\\Priced');
    trait_exists('Shop\\Traits\\Auditable');
    enum_exists('Shop\\Suit');
    function_exists('Shop\\Util\\formatPrice');
    is_a($o, 'Shop\\Cart');
    is_a('Shop\\SpecialCart', 'Shop\\Cart', true);
    is_a('Shop\\SpecialCart', 'Shop\\Cart');
    is_subclass_of('Shop\\SpecialCart', 'Shop\\Cart');
    is_subclass_of('Shop\\SpecialCart', 'Shop\\Cart', false);
    strlen('Shop\\Cart');
}
