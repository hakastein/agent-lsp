<?php

// Closure rebinding: Closure::bind, ->bindTo, ->call, saved closures, @param-closure-this.

/** @param-closure-this RebindB $cb */
function withRebindB(callable $cb): void
{
}

class RebindB
{
    public const N = 'B';
    private string $secret = 'b-secret';

    public static function m(): string
    {
        return 'B::m';
    }
}

class RebindC extends RebindB
{
    public const N = 'C';

    public static function m(): string
    {
        return 'C::m';
    }
}

class RebindA
{
    public const N = 'A';
    private string $secret = 'a-secret';

    public function run(RebindA $a, RebindB $b, string $cls, object $unknown): void
    {
        \Closure::bind(function () {
            $this->targetOnly(); // rebind-bind-this
        }, new ClosureTarget(), ClosureTarget::class);

        (function () {
            $this->targetOnly(); // rebind-bindto-this
        })->bindTo(new ClosureTarget(), ClosureTarget::class);

        (function () {
            $this->targetOnly(); // rebind-call-this
        })->call(new ClosureTarget());

        \Closure::bind(function () {
            $_ = self::N; // rebind-bind-self
        }, null, RebindB::class);

        (function () {
            $_ = self::N; // rebind-bindto-keep-self
        })->bindTo(new RebindB());

        (function () {
            $_ = static::N; // rebind-bindto-static
        })->bindTo(new RebindC());

        (function () {
            $_ = self::N; // rebind-call-self
        })->call(new RebindB());

        \Closure::bind(function () {
            $inner = function () {
                $_ = self::N; // rebind-nested-self
            };
            $inner();
        }, null, RebindB::class);

        \Closure::bind(function () {
            $_ = self::N; // rebind-var-scope
        }, null, $cls);

        \Closure::bind(function () {
            $_ = self::N; // rebind-null-scope
        }, null, null);

        \Closure::bind(
            closure: function () {
                $_ = self::N; // rebind-named-scope
            },
            newThis: null,
            newScope: 'RebindB',
        );

        $onlyRebound = function () {
            return self::N; // rebind-var-only
        };
        $g1 = $onlyRebound->bindTo(null, RebindB::class);

        $both = function () {
            return self::N; // rebind-var-both
        };
        $g2 = $both->bindTo(null, RebindB::class);
        $both();

        $twoWrites = function () {
            return self::N; // rebind-two-writes-1
        };
        $twoWrites = function () {
            return self::N; // rebind-two-writes-2
        };
        $twoWrites->call($b);

        (function () use ($b) {
            $_ = $b->secret; // rebind-call-b-secret
        })->call(new RebindB());

        (function () use ($a) {
            $_ = $a->secret; // rebind-call-a-secret-in-b
        })->call(new RebindB());

        (function () use ($a) {
            $_ = $a->secret; // rebind-call-a-secret-unknown
        })->call($unknown);

        $savedSecret = function () use ($a) {
            $_ = $a->secret; // rebind-saved-a-secret
            $_ = $this->secret; // rebind-saved-this-secret
        };

        unknownRebindRunner(function () use ($a) {
            $_ = $a->secret; // rebind-unresolved-a-secret
        });

        withRebindB(function () {
            $_ = $this->secret; // rebind-tag-this-secret
            $_ = self::N; // rebind-tag-self
            $_ = static::N; // rebind-tag-static
        });

        $staticFn = static function () {
            $_ = self::N; // rebind-static-fn-self
        };

        \Closure::bind(function () {
            parent::m(); // rebind-parent-m
        }, null, RebindC::class);

        (function () use ($b) {
            $_ = self::N; // rebind-call-b-var-self
            $_ = $b->secret; // rebind-call-b-var-secret
        })->call($b);

        \Closure::bind(function () {
            \Closure::bind(function () {
                $_ = self::N; // rebind-nested-static-class
            }, null, static::class);
        }, new RebindC(), RebindB::class);

        \Closure::bind(function () {
            return self::N; // rebind-chain-bind-call
        }, null, RebindB::class)->call(new RebindC());

        $ch = function () {
            return self::N; // rebind-chain-var-call
        };
        $gCh = $ch->bindTo(null, RebindB::class);
        $gCh->call(new RebindC());

        $ar = function () {
            return self::N; // rebind-arrow-rebind
        };
        $h = $ar->bindTo(null, RebindB::class);
        $h();
        $k = fn () => $ar->call(new RebindC());
        $k();

        $arRead = function () {
            return self::N; // rebind-arrow-read
        };
        $hRead = $arRead->bindTo(null, RebindB::class);
        $hRead();
        $kRead = fn () => $arRead();
        $kRead();

        $u = function () {
            return self::N; // rebind-use-val
        };
        (function () use ($u) {
            $u->call(new RebindC());
        })();

        $uRef = function () {
            return self::N; // rebind-use-ref
        };
        (function () use (&$uRef) {
            $uRef->call(new RebindC());
        })();

        $swapped = function () {
            return self::N; // rebind-byref-swap
        };
        $swapped->bindTo(null, RebindB::class);
        swapRebindClosure($swapped);
        $swapped->call(new RebindC());

        $lateArrow = fn () => (static fn () => static::N)(); // rebind-nested-static-arrow
        $lateArrow->bindTo(new RebindC(), RebindB::class)();

        $lateFn = function () {
            return (static function () {
                $_ = self::N; // rebind-nested-static-fn-self
                return static::N; // rebind-nested-static-fn-static
            })();
        };
        $lateFn->bindTo(new RebindC(), RebindB::class)();

        $plainNestedStatic = fn () => (static fn () => static::N)(); // rebind-nested-static-plain
        $plainNestedStatic();
    }
}

function swapRebindClosure(\Closure &$f): void
{
}
