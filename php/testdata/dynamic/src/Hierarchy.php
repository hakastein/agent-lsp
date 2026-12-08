<?php

interface Animal
{
}

class Dog implements Animal
{
    public function bark(): void
    {
    }
}

class Proxy
{
    public function __call(string $name, array $args): void
    {
    }
}

function callHierarchy(Animal $animal, Dog $dog, Proxy $proxy): void
{
    $dog->bark();
    $animal->bark();
    $proxy->bark();
    method_exists($proxy, 'bark');
}
