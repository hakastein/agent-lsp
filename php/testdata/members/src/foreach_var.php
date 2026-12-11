<?php

namespace Plan;

final class Link
{
    public function target(): void
    {
    }
}

function recalc(array $links): void
{
    /** @var Link $link */
    foreach ($links as $link) {
        $link->target(); // before-foreach
    }
}

function recalcInside(array $links): void
{
    foreach ($links as $link) {
        /** @var Link $link */
        $link->target(); // inside-foreach
    }
}

function recalcRef(array $links): void
{
    /** @var Link $link */
    foreach ($links as &$link) {
        $link->target(); // ref-foreach
    }
}

function recalcOverwrite(array $links): void
{
    /** @var Link $link */
    foreach ($links as $link) {
        $link = 5;
        $link->target(); // after-overwrite
    }
}

function recalcKey(array $links): void
{
    /** @var Link $k */
    foreach ($links as $k => $v) {
        $k->target(); // key-foreach
    }
}

function recalcDestruct(array $pairs): void
{
    /** @var Link $link */
    foreach ($pairs as [$link]) {
        $link->target(); // list-foreach
    }
}
