<?php

final class Report
{
    public const X = 'x';

    public function title(): string
    {
        return 'report';
    }

    public function register(): void
    {
        function report_title(): string
        {
            $_ = self::X;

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
