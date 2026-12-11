<?php

namespace Shop\Vars;

$topVar = 10;
$topClosure = function () use ($topVar) {
    return $topVar;
};
$topArrow = fn() => $topVar + 1;
$topOwnedClosure = function (int $cParam) {
    $cLocal = $cParam + 1;
    return $cLocal;
};
$topOwnedArrow = fn(int $aParam) => $aParam * 2;

class Box
{
    public static int $val = 99;
    public int $size = 1;

    public function measure(): int
    {
        return $this->size;
    }

    public function useThis(): int
    {
        return $this->measure();
    }
}

function localFlow(mixed $raw): array
{
    /** @var Box $val */
    $val = $raw;
    $m = $val->measure();
    $interp = "v:$val:{$val}:${val}";
    $byVal = function () use ($val) {
        $inner = fn() => $val;
        return $inner();
    };
    $byRef = function () use (&$val) {
        $val = new Box();
    };
    $arrow = fn() => $val;
    $shadowArrow = fn($val) => $val;
    $isolated = function () {
        $val = 'isolated';
        return $val;
    };
    function nestedLocal(): int
    {
        $val = 5;
        return $val;
    }
    $anon = new class($val) {
        public function run(mixed $val): mixed
        {
            $localAnon = $val;
            return $localAnon;
        }
    };
    $otherStatic = Box::$val;
    return [$byVal, $byRef, $arrow, $shadowArrow, $isolated, $anon, $otherStatic, $m, $interp];
}

function typedLocal(mixed $raw): int
{
    /** @var Box $typed */
    $typed = $raw;
    return $typed->measure();
}

function twoArgParseStr(string $input): array
{
    $out = [];
    parse_str($input, $out);
    return $out;
}

function localWithUnrelatedGlobal(): int
{
    global $sharedGlobal;
    $kept = 1;
    return $kept + (int) $sharedGlobal;
}

function lowercasePseudoSuperglobal(): int
{
    $_session = 1;
    return $_session;
}

function dynamicVarVar(): void
{
    $dynTarget = 'a';
    $$dynTarget = 1;
}

function dynamicBraceVar(): void
{
    $braceTarget = 1;
    ${'x'} = $braceTarget;
}

function dynamicExtract(): void
{
    $extVar = 1;
    extract(['extVar' => 2]);
    echo $extVar;
}

function dynamicEval(): void
{
    $evalVar = 1;
    eval('$evalVar = 2;');
    echo $evalVar;
}

function dynamicInclude(): void
{
    $incVar = 1;
    include 'other.php';
    echo $incVar;
}

function dynamicDefinedVars(): array
{
    $defVar = 1;
    return get_defined_vars();
}

function dynamicParseStr(string $qs): void
{
    $psVar = 1;
    parse_str($qs);
    echo $psVar;
}

function boundGlobal(): int
{
    global $globVar;
    return $globVar;
}

function usesSuperglobal(): mixed
{
    return $_GET['k'];
}

function readsHttpResponseHeader(string $url): string
{
    file_get_contents($url);
    $fn = function () use ($http_response_header) {
        return $http_response_header[0];
    };
    return $fn();
}

function takesHttpResponseHeader(array $http_response_header): array
{
    return $http_response_header;
}

function localConflicts(int $existingParam): int
{
    $srcVar = 1;
    $takenLocal = 2;
    $c = function ($closureParam) use ($srcVar, $existingParam) {
        $closureLocal = $srcVar + $closureParam + $existingParam;
        return $closureLocal;
    };
    return $srcVar + $takenLocal + $c(3);
}

function arrowHijackConflict(int $outerY): callable
{
    return fn(int $arrowX) => fn() => $outerY + $arrowX;
}

function dynamicCompactVar(string $field): array
{
    $cmpVar = 1;
    return compact($field);
}

function dynamicCompactSpread(array $fields): array
{
    $cmpSpread = 1;
    return compact(...$fields);
}

function dynamicCompactArrayItem(string $field): array
{
    $cmpArr = 1;
    return compact(['fixed', $field]);
}

function compactLiteralLocal(): array
{
    $tones = ['red'];
    $free = 1;
    return compact('tones', ['free']);
}

function compactLiteralConflict(): array
{
    $srcCompact = 1;
    return [$srcCompact, compact('keptKey')];
}

