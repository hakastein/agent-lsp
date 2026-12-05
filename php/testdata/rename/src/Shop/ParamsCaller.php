<?php

namespace Shop\Caller;

use Shop\Params\PricingPolicy;
use function Shop\Params\computeFee as fee;

trait GreetTrait
{
    public function greet(string $who): string
    {
        return $who;
    }
}

class Greeter
{
    use GreetTrait {
        greet as sayHi;
    }
}

function callAcrossFiles(PricingPolicy $p, Greeter $g): void
{
    fee(units: 7, rate: 2);
    $p->quote(amount: 42, tax: 3);
    $g->sayHi(who: 'world');
}
