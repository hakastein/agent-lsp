<?php

namespace App;

use Shop\Cart;
use Other\ImportedTarget;

class LocalTaken
{
}

class Holder
{
    public function useCart(Cart $c): ImportedTarget
    {
        return new ImportedTarget();
    }
}
