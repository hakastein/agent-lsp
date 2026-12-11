<?php

namespace Shop;

class StaticBox
{
    public static string $sku = 'static-other';
}

class OtherBox
{
    public function __construct(public string $sku = '')
    {
    }
}

class Order
{
    /**
     * @param string $sku
     */
    public function __construct(
        public string $sku,
        private int $qty = 1,
    ) {
        $copy = $sku;
        $arrow = fn() => $sku;
        $shadow = fn($sku) => $sku;
        $closure = function () use ($sku) {
            return $sku;
        };
        $isolated = function () {
            $sku = 'inner';
            return $sku;
        };
        $anon = new class($sku) {
            public function inside(): string
            {
                $sku = 'anon';
                return $sku;
            }
        };
        $otherStatic = StaticBox::$sku;
        $this->sku = $copy;
    }

    public function getSku(): string
    {
        return $this->sku;
    }
}

class SubOrder extends Order
{
}

class CustomSubOrder extends Order
{
    public function __construct(string $s)
    {
        parent::__construct(sku: $s);
    }
}

class ConflictOrder
{
    public function __construct(public string $code)
    {
        $taken = 'x';
        $this->code = $taken;
    }
}

class DynamicOrder
{
    public function __construct(public string $item)
    {
        extract(['a' => 1]);
        $this->item = $item;
    }
}

class CompactOrder
{
    public function __construct(public string $badge)
    {
        compact('badge');
    }
}

function useOrders(): void
{
    $o = new Order(sku: 'A1', qty: 2);
    $o->sku;
    $sub = new SubOrder(sku: 'B2');
    $sub->sku;
    new OtherBox(sku: 'C3');
    property_exists($o, 'sku');
}

#[\Attribute]
class Tag
{
    public function __construct(public string $label)
    {
    }
}

#[Tag(label: 'v1')]
class Tagged
{
    public function read(Tag $t): string
    {
        return $t->label;
    }
}
