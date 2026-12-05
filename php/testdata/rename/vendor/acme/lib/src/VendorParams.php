<?php

namespace Acme\Lib;

interface VendorParams
{
    public function apply(int $limit): void;
}
