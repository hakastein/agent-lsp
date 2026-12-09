<?php

class Order extends Model
{
    public const STATUS_CLOSED = 3;

    public function close(): int
    {
        $this->touch();
        $this->archive();

        return self::STATUS_CLOSED;
    }

    private function archive(): void
    {
    }
}
