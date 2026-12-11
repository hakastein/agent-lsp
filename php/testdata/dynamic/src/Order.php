<?php

class Order
{
    public const TAX = 20;
    public static int $count = 0;
    public array $items = [];

    public function register(): void
    {
        function order_save(): void
        {
            $this->save(); // named-func
        }
    }

    public function save(): void
    {
    }
}

class User
{
    public function save(): void
    {
    }
}
