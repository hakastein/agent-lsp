<?php

namespace Domain;

class Base
{
    public static function baseMethod(): void
    {
    }
}

class Foo extends Base
{
    public const QUX = 1;

    public static int $baz = 0;

    public function bar(): void
    {
    }
}

class Bar
{
}

class Collection
{
}

interface Contract
{
}

trait HelperTrait
{
}

class CustomError extends \RuntimeException
{
}

class T
{
}

class Alias
{
}

class Min
{
}

class optional
{
}

class required
{
}

const SOME_CONST = 42;

function helperFunc(): void
{
}
