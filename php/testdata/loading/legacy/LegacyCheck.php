<?php

namespace App;

final class LegacyCheck
{
    public function check(): string
    {
        $t = new Types();
        return Types::ONLY_DOUBLE . ($t instanceof Types ? '' : '');
    }
}
