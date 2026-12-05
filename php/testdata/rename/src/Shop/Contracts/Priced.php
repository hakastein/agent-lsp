<?php

namespace Shop\Contracts;

interface Priced
{
    public const CURRENCY = 'USD';

    public function price(): int;
}

interface Named
{
    public function label(): string;
}
