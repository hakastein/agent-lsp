<?php

namespace Store;

class Hooked
{
    public string $code = '' {
        get => $this->code;
    }

    public function __construct(
        public Shelf $rack {
            get => $this->rack;
        },
    ) {
    }

    public function rackLabel(): string
    {
        return $this->rack->label;
    }
}
