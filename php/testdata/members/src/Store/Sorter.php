<?php

namespace Store;

class Sorter
{
    public const n = 'x';

    public string $tag = '';

    public function __construct(callable $init)
    {
    }

    public function sort(array $items): array
    {
        usort($items, [$this, 'cmp']);
        return $items;
    }

    public function cmp(int $a, int $b): int
    {
        return $a <=> $b;
    }

    public static function ping(): void
    {
    }

    public static function m(): void
    {
    }
}
