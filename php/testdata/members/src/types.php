<?php

// B3: callback candidates rejected when parameter accepts plain string / array outside callable.
function b3Func(): void
{
}

class B3Target
{
    public static function run(): void
    {
    }
}

function acceptStrOrCall(callable|string $cb): void
{
}

function acceptArrOrCall(callable|array $cb): void
{
}

function acceptRoute(array|string|callable|null $action): void
{
}

/** @param callable-string $cb */
function acceptCallStr(string $cb): void
{
}

/** @param callable(): void $cb */
function acceptCallSig($cb): void
{
}

function testB3(): void
{
    acceptStrOrCall('b3Func');
    acceptStrOrCall([B3Target::class, 'run']);
    acceptArrOrCall('b3Func');
    acceptArrOrCall([B3Target::class, 'run']);
    acceptRoute('b3Func');
    acceptRoute([B3Target::class, 'run']);
    acceptCallStr('b3Func');
    acceptCallStr([B3Target::class, 'run']);
    acceptCallSig('b3Func');
    acceptCallSig([B3Target::class, 'run']);
}

// B4: PHPDoc classes are used only when every class is compatible with the native type.
class DocBase
{
    public function baseOnly(): void
    {
    }

    /** @return static */
    public function docStaticOnSelf(): self
    {
        return $this;
    }

    /** @return DocSub */
    public function docConcreteOnStatic(): static
    {
        return $this;
    }
}

class DocSub extends DocBase
{
    public function subOnly(): void
    {
    }
}

class DocSub2 extends DocBase
{
    public function sub2Only(): void
    {
    }
}

class DocOther
{
    public function otherOnly(): void
    {
    }
}

/** @return DocSub */
function docGoodReturn(): DocBase
{
    return new DocSub();
}

/** @return DocOther */
function docBadReturn(): DocBase
{
    return new DocBase();
}

/** @return DocOther */
function docScalarReturn(): string
{
    return '';
}

/** @return DocSub */
function docMixedReturn(): mixed
{
    return new DocSub();
}

/** @return DocSub|DocOther */
function docPartialBadReturn(): DocBase
{
    return new DocBase();
}

class DocPropHolder
{
    /** @var DocSub */
    public DocBase $goodProp;

    /** @var DocOther */
    public DocBase $badProp;

    /** @var DocOther */
    public string $badScalarProp;
}

/**
 * @param DocSub $good
 * @param DocOther $bad
 * @param DocOther $str
 */
function testB4(DocBase $good, DocBase $bad, string $str, DocSub $sub, DocSub2 $sub2, DocPropHolder $h): void
{
    docGoodReturn()->subOnly();
    docBadReturn()->otherOnly();
    docBadReturn()->baseOnly();
    docScalarReturn()->otherOnly();
    docMixedReturn()->subOnly();
    docPartialBadReturn()->subOnly();
    docPartialBadReturn()->baseOnly();
    $sub->docStaticOnSelf()->subOnly();
    $sub2->docConcreteOnStatic()->subOnly();
    $sub2->docConcreteOnStatic()->sub2Only();
    $h->goodProp->subOnly();
    $h->badProp->otherOnly();
    $h->badProp->baseOnly();
    $h->badScalarProp->otherOnly();
    $good->subOnly();
    $bad->otherOnly();
    $bad->baseOnly();
    $str->otherOnly();
}

// B5: catch and inline @var do not apply to variables bound by reference in the scope.
class RefErr extends \Exception
{
    public function refCode(): int
    {
        return 1;
    }
}

class RefBox
{
    public function ping(): void
    {
    }
}

function testB5(array $list, $okVar): void
{
    $alias = &$eRef;
    try {
    } catch (RefErr $eRef) {
        $eRef->refCode();
    }

    global $gErr;
    try {
    } catch (RefErr $gErr) {
        $gErr->refCode();
    }

    static $stBox;
    /** @var RefBox $stBox */
    $stBox->ping();

    $uBox = null;
    $f = function () use (&$uBox) {};
    /** @var RefBox $uBox */
    $uBox->ping();

    foreach ($list as &$feBox) {
        /** @var RefBox $feBox */
        $feBox->ping();
    }

    /** @var RefBox $okVar */
    $okVar->ping();
}

// B6: parameter declared by reference is unknown inside its own function.
function testB6Ref(RefBox &$refParam): void
{
    $refParam->ping();
}

function testB6Val(RefBox $valParam): void
{
    $valParam->ping(); // b6-val
}
