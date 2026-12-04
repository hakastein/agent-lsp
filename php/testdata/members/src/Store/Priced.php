<?php

namespace Store;

interface Priced
{
    const CURRENCY = 'EUR';

    public function price(): int;
}
