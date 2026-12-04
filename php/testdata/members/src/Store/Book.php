<?php

namespace Store;

class Book extends Item
{
    use Discounted;

    public function __construct(private Shelf $place)
    {
    }

    public function price(): int
    {
        return parent::price() - $this->discount();
    }

    public function title(): string
    {
        $copy = static::create();
        $copy->price();
        $copy->touch()->title();
        self::$count++;
        return $this->place->label . self::CURRENCY . $this->shelf->label;
    }
}
