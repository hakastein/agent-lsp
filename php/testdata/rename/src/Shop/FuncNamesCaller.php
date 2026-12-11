<?php

namespace Shop\FuncNamesCaller;

use function globalImported;
use function globalAliased as ga;
use function \globalLeadSlash;
use function \globalLeadSlash as gls;
use function Shop\FuncNames\onlyQualified as ro;
use function Shop\FuncNames\importedUnqual;
use function Shop\FuncNames\{groupImported, groupAliased as gga, Sub\subGrouped as sg};
use Shop\FuncNames\{function mixedGroup};

function callFromOtherNs(): int
{
    $a = ro();
    $b = importedUnqual();
    $c = globalImported() + ga() + globalLeadSlash() + gls();
    $d = \Shop\FuncNames\groupImported() + gga() + \Shop\FuncNames\mixedGroup() + sg();
    return $a + $b + $c + $d;
}
