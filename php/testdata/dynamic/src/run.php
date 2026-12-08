<?php

/**
 * @see Missing::save()
 */
function run(Order $order, User $user, \SplObjectStorage $items, string $cls, string $methodName): void
{
    $order->save();
    $user->save();
    foreach ($items as $work) {
        $work->save();
        $work->SAVE();
        $_ = $work->save;
        $_ = $work->items;
        $_ = $work->Items;
        $work->$methodName();
        call_user_func([$work, 'save']);
        method_exists($work, 'save');
    }
    $_ = $cls::$count;
    $_ = $cls::TAX;
    $_ = $cls::tax;
    $_ = Missing::TAX;
    $cls::save();
}
