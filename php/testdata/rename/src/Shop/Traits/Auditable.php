<?php

namespace Shop\Traits;

trait Auditable
{
    public function audit(): string
    {
        return 'ok';
    }
}
