<?php

namespace Shop;

/** A discount coupon. */
class Coupon
{
    public const int LIMIT = 100;
    public const ?Amount ZERO = null;

    public private(set) string $code = '' {
        get => $this->code;
        set(string $value) {
            $this->code = $value;
        }
    }

    public int $percent {
        get => $this->percent;
        set(int $value) {
            $this->percent = min($value, self::LIMIT);
        }
    }

    public function __construct(
        public string $tag = '' { get => $this->tag; },
    ) {
    }

    public function format(): string
    {
        return $this->percent . '%';
    }
}
