<?php

namespace Shop\Anon;

interface AnonContract
{
    public function act(int $x): int;
}

class AnonBase
{
    public const TAG = 'b';

    public string $label = 'base';

    public function run(int $a): int
    {
        return $a;
    }
}

function makeAnons(AnonBase $b, AnonContract $c): array
{
    $o1 = new class extends AnonBase {
        public const TAG = 'a';

        public string $label = 'anon';

        public function run(int $anonA): int
        {
            return parent::run(a: $anonA) + $this->run(anonA: 1);
        }

        public function clash(): void
        {
        }
    };
    $o2 = new class implements AnonContract {
        public function act(int $anonX): int
        {
            return $anonX;
        }
    };
    $b->run(a: 2);
    $c->act(x: 3);
    return [$o1, $o2];
}
