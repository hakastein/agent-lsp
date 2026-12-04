<?php

namespace Store;

abstract class Item implements Priced
{
    public static int $count = 0;

    protected Money $money;

    /** @var Shelf */
    public $shelf;

    public function money(): Money
    {
        return $this->money;
    }

    public function price(): int
    {
        return $this->money->amount();
    }

    /** @return static */
    public static function create()
    {
        return new static();
    }

    public function touch(): static
    {
        return $this;
    }
}
