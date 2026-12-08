<?php

trait SecretTrait
{
    private function hide(int $n = 0): void
    {
    }

    public function callInTrait($other): void
    {
        $other->hide(1);
    }
}

trait MidTrait
{
    use SecretTrait;
}

class Vault
{
    private function secret(int $n = 0): void
    {
    }

    public function inside($other): void
    {
        $this->secret(0);
        $other->secret(1);
    }
}

class SubVault extends Vault
{
    public function inSub($other): void
    {
        $other->secret(2);
    }
}

class TraitUser
{
    use MidTrait;

    public function inTraitUser($other): void
    {
        $other->hide(2);
    }
}

class SubTraitUser extends TraitUser
{
    public function inSubTraitUser($other): void
    {
        $other->hide(3);
    }
}

class Stranger
{
    public function outside($other): void
    {
        $other->secret(3);
        $other->hide(4);
    }
}

function outsideFunc($other): void
{
    $other->secret(4);
    $other->hide(5);
}
