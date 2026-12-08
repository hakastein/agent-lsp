<?php

namespace Shop;

trait TraitA
{
    public function ping(): void
    {
    }

    public function quiet(): void
    {
    }
}

trait TraitB
{
    public function ping(): void
    {
    }
}

class Adapted
{
    use TraitB, TraitA {
        TraitA::ping insteadof TraitB;
        TraitB::ping as bping;
        TraitA::quiet as protected;
    }

    public function run(): void
    {
        $this->ping();
        $this->bping();
        $this->quiet();
    }
}

class SubAdapted extends Adapted
{
    public function callInheritedAlias(): void
    {
        $this->bping();
    }
}

trait NestedPrivInner
{
    private function nestedPriv(): void
    {
    }
}

trait NestedPrivOuter
{
    use NestedPrivInner;
}

class NestedPrivUser
{
    use NestedPrivOuter;

    private function nestedTaken(): void
    {
    }
}
