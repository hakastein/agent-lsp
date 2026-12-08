<?php

namespace Shop;

final class Inner
{
    public string $label = 'in';
}

final class Outer
{
    public string $name = 'n';
    public Inner $inner;

    public function caption(): string
    {
        $this->inner = new Inner();
        return "$this->name->x {$this->inner->label}";
    }

    public function indexed(): string
    {
        return "$this->name[0]";
    }
}

function interpTail(): string
{
    $o = new Outer();
    return "$o->name->x";
}
