<?php

namespace App\Tests;

use App\Types;

final class ReportTest
{
    public function testTypes(): string
    {
        $t = new Types();
        return Types::INCOME . Types::ONLY_DOUBLE . ($t instanceof Types ? '' : '');
    }
}
