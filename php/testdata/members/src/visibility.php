<?php

// C6: parent:: and self:: with static return type use late static binding.
class FactoryBase
{
    public static function create(): static
    {
        return new static();
    }
}

class FactoryChild extends FactoryBase
{
    public function childOwn(): void
    {
    }

    public function build(): void
    {
        parent::create()->childOwn();
        self::create()->childOwn();
    }
}

// B2: private member reached via extends is visible only inside its declaring class; trait private member is visible.
class PrivGrand
{
    private function hop(): void
    {
    }

    public function callGrand(PrivLeaf $leaf): void
    {
        $leaf->hop();
    }
}

class PrivMid extends PrivGrand
{
    private function hop(): void
    {
    }
}

class PrivLeaf extends PrivMid
{
    public function callLeaf(): void
    {
        $this->hop();
    }
}

class PrivParent
{
    private string $secret = '';
    private const KEY = 'k';

    private function hidden(): void
    {
    }

    public function probe(PrivChild $c): void
    {
        $c->secret;
        $c->hidden();
    }
}

class PrivChild extends PrivParent
{
    public function peek(): void
    {
        $this->secret;
        $this->hidden();
        self::KEY;
        parent::hidden();
    }
}

class PrivOtherChild extends PrivParent
{
    private function hidden(): void
    {
    }
}

trait PrivTrait
{
    private function inside(): void
    {
    }
}

class PrivTraitUser
{
    use PrivTrait;

    public function run(PrivTraitSub $sub): void
    {
        $this->inside();
        $sub->inside();
    }
}

class PrivTraitSub extends PrivTraitUser
{
    public function leak(): void
    {
        $this->inside();
    }
}

// QA 1: interface method implemented by a concrete method inherited from a parent class.
interface JobContract
{
    public function isDeleted(): bool;
}

abstract class BaseJob
{
    public function isDeleted(): bool
    {
        return false;
    }
}

class DatabaseJob extends BaseJob implements JobContract
{
}

// QA 2 & 3: abstract class methods and child interface redeclarations are abstract, not implementations;
// abstract class's own abstract method beats interface method.
interface LockContract
{
    public function release(): void;
}

interface SubLockContract extends LockContract
{
    public function release(): void;
}

abstract class BaseLock implements LockContract
{
    abstract public function release(): void;

    public function block(): void
    {
        $this->release();
    }
}

class ArrayLock extends BaseLock
{
    public function release(): void
    {
    }
}

// B2: private member of enclosing parent class wins over child's private member of the same name.
class PrivScopeParent
{
    private function mine(): void
    {
    }

    public function callBoth(PrivScopeChild $sub): void
    {
        $sub->mine(); // parent-scope
    }
}

class PrivScopeChild extends PrivScopeParent
{
    private function mine(): void
    {
    }

    public function callOwn(): void
    {
        $this->mine(); // child-scope
    }
}

// B2 static vs object syntax: inside P, Sub::s() / Sub::$sx / $o::s() go to Sub, while $o->s() goes to P.
class PrivStaticParent
{
    private static int $sx = 1;

    private static function s(): void
    {
    }

    public function callStatic(PrivStaticChild $o): void
    {
        PrivStaticChild::s(); // static-class-call
        PrivStaticChild::$sx; // static-class-prop
        $o::s(); // static-obj-call
        $o->s(); // object-call
    }
}

class PrivStaticChild extends PrivStaticParent
{
    public static int $sx = 2;

    public static function s(): void
    {
    }
}
