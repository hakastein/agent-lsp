<?php

namespace Store;

trait TA
{
    public function foo(): void
    {
    }

    public function bar(): void
    {
    }
}

trait TB
{
    public function foo(): void
    {
    }
}

class Adapted
{
    use TB, TA {
        TA::foo insteadof TB;
        TB::foo as bfoo;
        TA::bar as protected;
    }

    public function run(): void
    {
        $this->foo();
        $this->bfoo();
        $this->bar();
    }
}

interface Greeter
{
    public function greet(): string;
}

trait TraitGreeter
{
    public function greet(): string
    {
        return 'hi';
    }
}

class Welcome implements Greeter
{
    use TraitGreeter;
}

class BaseSpeaker
{
    public function greet(): string
    {
        return 'base';
    }

    public function hello(): string
    {
        return 'base-hello';
    }
}

trait NeedsHello
{
    abstract public function hello(): string;
}

class ChildSpeaker extends BaseSpeaker
{
    use TraitGreeter;
    use NeedsHello;

    public function talk(): string
    {
        return $this->hello();
    }
}

trait Fluent
{
    public function me(): self
    {
        return $this;
    }

    public function meStatic(): static
    {
        return $this;
    }
}

class Widget
{
    use Fluent;

    public function own(): void
    {
    }
}

enum Suit: string
{
    case Hearts = 'h';

    public function label(): string
    {
        return $this->value;
    }
}

function useTraitsAndEnums(Widget $w): void
{
    $w->me()->own();
    (clone $w)->own();
    $copy = clone $w;
    $copy->own();

    Suit::Hearts->label();
    $s = Suit::Hearts;
    $s->label();
    Suit::from('h')->label();
}

class SubWidget extends Widget
{
    public function own(): void
    {
    }
}

function useSubclassTraitReturn(SubWidget $d): void
{
    $d->me()->own();
    $d->meStatic()->own();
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

class NestedPrivClass
{
    use NestedPrivOuter;

    private function nestedPriv(): void
    {
    }
}

class NestedPrivSub extends NestedPrivClass
{
    private function nestedPriv(): void
    {
    }
}
