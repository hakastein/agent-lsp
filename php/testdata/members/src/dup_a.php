<?php

// B7: duplicate declarations across files (first declaration).
class DupA
{
    public function aOnly(): void
    {
    }
}

class DupB
{
    public function bOnly(): void
    {
    }
}

function dupDiff(): DupA
{
    return new DupA();
}

function dupSame(): DupA
{
    return new DupA();
}

function dupUntyped(): DupA
{
    return new DupA();
}

class DupHier extends DupA
{
}

class SameHier extends DupA
{
}
