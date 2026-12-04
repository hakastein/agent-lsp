<?php

namespace Consumer;

use Domain\Foo as AliasedFoo;
use Domain\Sub;
use const Domain\SOME_CONST as ALIASED_CONST;
use function Domain\helperFunc as aliasedHelper;

/**
 * @param AliasedFoo $aliased
 * @param \Domain\Foo $fqn
 * @param Sub\Item $subItem
 * @see AliasedFoo::bar()
 * @see aliasedHelper()
 * @see strlen()
 * @see ALIASED_CONST
 * @see JSON_THROW_ON_ERROR
 */
function consume($aliased, $fqn, $subItem): void
{
}

/** @var AliasedFoo $topLevel */
$topLevel = null;
