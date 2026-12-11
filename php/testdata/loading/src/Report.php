<?php

namespace App;

use Acme\Thing;

final class Report
{
    public function module(): string
    {
        $t = new Types();
        $o = Other::TAG;
        $g = Gone::CODE;
        $a = Thing::LABEL;
        $w = Own::VALUE;
        $p = \Legacy_Util_Str::KIND;
        $x = Excluded::VAL;
        return Types::INCOME . $o . $g . $a . $w . $p . $x . ($t instanceof Types ? '' : '');
    }
}
