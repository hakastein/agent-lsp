<?php

namespace Shop\FuncNames;

function onlyQualified(): int
{
    return 1;
}

function directUnqual(): int
{
    return 2;
}

function importedUnqual(): int
{
    return 3;
}

function groupImported(): int
{
    return 4;
}

function groupAliased(): int
{
    return 5;
}

function mixedGroup(): int
{
    return 6;
}

function callInNs(): int
{
    $a = \Shop\FuncNames\onlyQualified();
    $b = namespace\onlyQualified();
    $c = directUnqual();
    return $a + $b + $c;
}
