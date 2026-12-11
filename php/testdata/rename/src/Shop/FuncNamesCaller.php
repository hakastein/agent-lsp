<?php

namespace Shop\FuncNamesCaller;

use function Shop\FuncNames\onlyQualified as ro;
use function Shop\FuncNames\importedUnqual;

function callFromOtherNs(): int
{
    $a = ro();
    $b = importedUnqual();
    return $a + $b;
}
