<?php

namespace Consumer;

use Domain\Foo as AliasedFoo;
use Domain\Sub;
use function Domain\helperFunc as aliasedHelper;

/**
 * @param AliasedFoo $aliased
 * @param \Domain\Foo $fqn
 * @param Sub\Item $subItem
 * @see AliasedFoo::bar()
 * @see aliasedHelper()
 * @see strlen()
 */
function consume($aliased, $fqn, $subItem): void
{
}

/** @var AliasedFoo $topLevel */
$topLevel = null;
