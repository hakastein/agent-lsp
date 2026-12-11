<?php

final class Report
{
    public const X = 'x';

    public function title(): string
    {
        return 'report';
    }

    private function secret(): void
    {
    }

    public function register(Report $other): void
    {
        function report_title(Report $other): string
        {
            $_ = constant('self::X');
            /** @var self $selfVar */
            $selfVar->title(); // doc-self
            $other->secret(); // private-in-func

            class InnerReport
            {
                public function label(): string
                {
                    return $this->label();
                }
            }

            return $this->title();
        }

        call_user_func(function () {
            return $this->title(); // closure
        });

        call_user_func(fn () => $this->title()); // arrow
    }
}
