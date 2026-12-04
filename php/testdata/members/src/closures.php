<?php

// B1: $this in closures and arrow functions (@param-closure-this, static, guards).
class ClosureTarget
{
    public function targetOnly(): void
    {
    }

    public function shared(): void
    {
    }
}

/** @param-closure-this ClosureTarget $cb */
function withTarget(callable $cb): void
{
}

trait MacroTrait
{
    /** @param-closure-this static $fn */
    public static function macro(string $name, callable $fn): void
    {
    }
}

class MacroCollection
{
    use MacroTrait;

    public function colOnly(): void
    {
    }

    public function shared(): void
    {
    }
}

class ClosureHost
{
    public function hostOnly(): void
    {
    }

    public function shared(): void
    {
    }

    public function run(): void
    {
        withTarget(function () {
            $this->targetOnly();
            $this->hostOnly();
        });
        withTarget(fn () => $this->targetOnly());
        MacroCollection::macro('x', function () {
            $this->colOnly();
            $this->shared();
        });
        call_user_func(function () {
            $this->hostOnly();
        });
        call_user_func(fn () => $this->hostOnly());
        unknownRunner(function () {
            $this->hostOnly();
        });
        $saved = function () {
            $this->hostOnly();
        };
        call_user_func(static function () {
            $this->hostOnly();
        });
        withTarget(static function () {
            $this->targetOnly();
        });
        call_user_func(static fn () => $this->hostOnly());
        \Closure::bind(function () {
            $this->hostOnly(); // closure-bind
        }, new ClosureTarget(), ClosureTarget::class);
        (function () {
            $this->hostOnly(); // closure-bindto
        })->bindTo(new ClosureTarget(), ClosureTarget::class);
        (function () {
            $this->hostOnly(); // closure-call
        })->call(new ClosureTarget());
        \Closure::fromCallable(function () {
            $this->hostOnly(); // closure-fromcallable
        });
    }
}

function topLevelMacro(): void
{
    MacroCollection::macro('y', function () {
        $this->colOnly();
    });
}
