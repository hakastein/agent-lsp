<?php

namespace Shop\Params;

use Acme\Lib\VendorParams;

/**
 * @param int $units
 * @phpstan-param positive-int $units
 */
function computeFee(int $units, int $rate = 10): int
{
    return $units * $rate;
}

function packFeeParam(int $packedUnit): array
{
    return compact('packedUnit');
}

/**
 * @param int $seed
 * @param int ...$items
 */
function sumVariadic(int $seed, int ...$items): int
{
    $total = $seed;
    foreach ($items as $it) {
        $total += $it;
    }
    return $total;
}

interface PricingPolicy
{
    /**
     * @param int $amount
     */
    public function quote(int $amount, int $tax = 0): int;

    public function pack(int $head, int ...$rest): array;
}

trait PolicyTrait
{
    /**
     * @param int $amount
     */
    public function quote(int $amount, int $tax = 0): int
    {
        return $amount + $tax;
    }
}

abstract class BasePolicy implements PricingPolicy
{
    use PolicyTrait;

    public function pack(int $head, int ...$rest): array
    {
        return [$head, ...$rest];
    }

    private function secretCalc(int $privVal): int
    {
        return $privVal * 2;
    }

    public function callPriv(): int
    {
        return $this->secretCalc(privVal: 5);
    }
}

class ChildPolicy extends BasePolicy
{
    /**
     * @param int $subtotal
     */
    public function quote(int $subtotal, int $tax = 0, int $bonus = 0): int
    {
        return parent::quote(amount: $subtotal, tax: $tax) + $bonus;
    }

    public function pack(int $head, int ...$tail): array
    {
        return [$head, ...$tail];
    }

    private function secretCalc(int $privVal): int
    {
        return $privVal + 1;
    }
}

class InheritingPolicy extends ChildPolicy
{
}

interface InitContract
{
    public function __construct(int $port);
}

class ServiceA implements InitContract
{
    public function __construct(int $port)
    {
        echo $port;
    }
}

class ServiceB extends ServiceA
{
    public function __construct(int $port)
    {
        parent::__construct(port: $port);
    }
}

class DomainError extends \RuntimeException
{
    public function __construct(string $reason)
    {
        parent::__construct($reason);
    }
}

class VendorRunner implements VendorParams
{
    public function apply(int $limit): void
    {
        echo $limit;
    }
}

class StdArrayBox implements \ArrayAccess
{
    public function offsetExists(mixed $offset): bool { return false; }
    public function offsetGet(mixed $offset): mixed { return null; }
    public function offsetSet(mixed $offset, mixed $value): void {}
    public function offsetUnset(mixed $offset): void {}
}

class ConflictParent
{
    public function merge(int $first, int $second): int
    {
        return $first + $second;
    }
}

class ConflictChild extends ConflictParent
{
    public function merge(int $first, int $other): int
    {
        $bodyTaken = $first + $other;
        return $bodyTaken;
    }
}

interface CompactContract
{
    public function packItem(int $contractItem): array;
}

class CompactImpl implements CompactContract
{
    public function packItem(int $implItem): array
    {
        return compact('implItem');
    }
}

function callParams(PricingPolicy $policy, ChildPolicy $child, InheritingPolicy $inh): void
{
    computeFee(units: 3, rate: 5);
    sumVariadic(seed: 1, items: 99);
    $policy->quote(amount: 100, tax: 20);
    $child->quote(subtotal: 200, tax: 10, bonus: 5);
    $inh->quote(subtotal: 300, bonus: 15);
    $policy?->quote(amount: 50);
    new ServiceA(port: 8080);
    new ServiceB(port: 9090);
    new DomainError(reason: 'bad');
    globalParamFn(gVal: 4);
    class_exists(class: PricingPolicy::class);
}
