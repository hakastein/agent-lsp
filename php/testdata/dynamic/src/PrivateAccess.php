<?php

/** @param-closure-this Vault $cb */
function withVaultThis(callable $cb): void
{
}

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

trait VaultHelperTrait
{
    public function fromVaultTrait($other): void
    {
        $other->secret(5);
    }
}

trait VaultBaseTrait
{
    public function fromVaultBaseTrait($other): void
    {
        $other->secret(9);
    }
}

class VaultBase
{
    use VaultBaseTrait;
}

class Vault extends VaultBase
{
    use VaultHelperTrait;

    private function secret(int $n = 0): void
    {
    }

    public function inside($other, Vault $typed): void
    {
        $this->secret(0);
        $other->secret(1);
        withVaultThis(function () use ($typed) {
            $typed->secret(6);
        });
        (function () use ($typed) {
            $typed->secret(11);
        })->call($typed);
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
    public function outside($other, Vault $vault): void
    {
        $vault->secret(8);
        $other->secret(3);
        $other->hide(4);
    }
}

function outsideFunc($other, Vault $vault): void
{
    $vault->secret(10);
    $other->secret(4);
    $other->hide(5);
    withVaultThis(function () use ($other) {
        $other->secret(7);
    });
}
