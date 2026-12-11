<?php

namespace App;

class Types
{
    public function inspect(): string
    {
        $t = new Types();
        return Types::ONLY_DOUBLE . ($t instanceof Types ? '' : '');
    }
}
