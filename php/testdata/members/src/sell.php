<?php

namespace App;

use Store\Book;
use Store\Item;
use Store\Magic;
use Store\Money;
use Store\Priced;

function sell(Book $book, $guess): int
{
    $book->money()->plus(new Money())->amount();
    $guess->price();
    call_user_func([$guess, 'price']);
    $magic = new Magic();
    $magic->price();
    serialize($book);
    return $book->price();
}

function total(Priced $priced): int
{
    return $priced->price();
}

function pick(Item|Priced $any): int
{
    return $any->price();
}

/**
 * @param Book $book
 */
function lend($book): void
{
    $book->discount();
    /** @var Money $cash */
    $cash = $book->find();
    $cash->amount();
    $method = 'title';
    $book->$method();
    $route = 'Store\Book@title';
}

function grow(Money $total): int
{
    $total = $total->plus(new Money());
    return $total->amount();
}

function stamp(): string
{
    return (new \DateTime())->modify('+1 day')->format('Y');
}
