<?php

namespace Store;

class Money
{
    public int $cents = 0;

    public function amount(): int
    {
        return $this->cents;
    }

    public function plus(Money $other): static
    {
        return $this;
    }
}
