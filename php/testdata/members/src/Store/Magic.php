<?php

namespace Store;

class Magic
{
    public function __call(string $name, array $args): mixed
    {
        return null;
    }
}
