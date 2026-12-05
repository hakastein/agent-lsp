<?php

namespace Shop;

use Acme\Lib\VendorContract;
use Shop\Contracts\{Priced, Named as Label};
use Shop\Traits\Auditable;

enum Suit: string
{
    case Hearts = 'h';
    case Spades = 's';
}

abstract class BaseCart implements Priced
{
    public const CURRENCY = 'EUR';

    public string $note = '';

    private int $secret = 0;

    public function revealBase(): int
    {
        return $this->secret;
    }

    abstract public function price(): int;
}

class Cart extends BaseCart implements Label
{
    use Auditable;

    public const DEFAULT_QTY = 1;

    public string $note = 'cart';

    private int $secret = 1;

    public function __construct(int $init = 0)
    {
        $this->secret = $init;
    }

    public function __toString(): string
    {
        return 'cart';
    }

    public function add(int $qty): void
    {
        $this->bump($qty);
    }

    private function bump(int $qty): void
    {
        $this->secret += $qty;
    }

    public function price(): int
    {
        return self::DEFAULT_QTY;
    }

    public function label(): string
    {
        return 'Cart';
    }

    public function total(): int
    {
        return $this->secret;
    }
}

class MiddleCart extends Cart
{
}

class SpecialCart extends MiddleCart
{
    public function price(): int
    {
        return parent::price() + 1;
    }

    private function bump(int $qty): void
    {
    }
}

class VendorImpl implements VendorContract, \Countable
{
    public function handle(): void
    {
    }

    public function count(): int
    {
        return 0;
    }
}

class SiblingA
{
    public function common(): void
    {
    }
}

class SiblingB
{
    public function common(): void
    {
    }
}
