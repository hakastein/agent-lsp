<?php

// B7: duplicate declarations across files (second declaration) and call sites.
function dupDiff(): DupB
{
    return new DupB();
}

function dupSame(): DupA
{
    return new DupA();
}

function dupUntyped()
{
}

class DupHier extends DupB
{
}

class SameHier extends DupA
{
}

function testB7(DupHier $dh, SameHier $sh): void
{
    dupDiff()->aOnly();
    dupDiff()->bOnly();
    dupSame()->aOnly();
    dupUntyped()->aOnly();
    $dh->aOnly();
    $dh->bOnly();
    $sh->aOnly();
}
