<?php

class BranchBase
{
    public function ping(): void
    {
    }
}

if (PHP_SAPI === 'cli') {
    class BranchClass extends BranchBase
    {
        public function run(): void
        {
            $this->ping(); // branch-a
        }
    }
} else {
    class BranchClass
    {
        public function run(): void
        {
            $this->ping(); // branch-b
        }
    }
}
