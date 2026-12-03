<?php

use Shop\Cart;
use Vendor\Lib\Client as LibClient;

(new Cart())->add('apple');
new LibClient();
\Shop\Util\money(2);
Shop\Util\money(3);
echo strlen(PHP_VERSION), hex2bin('00');
new \DateTime();
new Missing();
echo new \Shop\Coupon()->format();
new \ReflectionClass('Shop\Coupon');
new \Shop\Pricing();
