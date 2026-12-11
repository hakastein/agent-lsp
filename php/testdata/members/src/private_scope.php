<?php

/** @param-closure-this Parcel $cb */
function withParcelThis(callable $cb): void
{
}

trait ParcelTrait
{
    private function traitSecret(): void
    {
    }
}

class Parcel
{
    use ParcelTrait;

    private string $mark = 'stored';
    private string $parentProp = 'p';

    private function mark(): void
    {
    }

    private function parentPrivate(): void
    {
    }

    private static function secret(): void
    {
    }

    public function __get(string $key): string
    {
        return 'magic:' . $key;
    }

    public function __call(string $name, array $args): void
    {
    }

    public function inside(Parcel $other, object $x): void
    {
        $_ = $other->mark; // inside-other-prop
        $other->mark(); // inside-other-method
        $this->traitSecret(); // inside-trait-user
        method_exists(ParcelChild::class, 'parentPrivate'); // method-exists-inherited-from-parent
        method_exists(new ParcelChild(), 'parentPrivate'); // method-exists-obj-inside
        property_exists(ParcelChild::class, 'parentProp'); // prop-exists-inherited-from-parent
        property_exists(new ParcelChild(), 'parentProp'); // prop-exists-obj-inside

        withParcelThis(function () use ($other) {
            $_ = $this->mark; // closure-this-prop
            $this->mark(); // closure-this-method
            $_ = $other->mark; // closure-other-prop
            $other->mark(); // closure-other-method
        });

        (function () use ($other) {
            $_ = $other->mark; // closure-call-other-prop
        })->call($x);

        (function () use ($other) {
            $_ = $other->mark; // closure-bindto-other-prop
        })->bindTo($x, Parcel::class);

        (fn () => $other->mark)->call($x); // arrow-call-other-prop
    }
}

class ParcelChild extends Parcel
{
}

function parcelOutside(Parcel $parcel): void
{
    $_ = $parcel->mark; // outside-prop
    $parcel->mark(); // outside-method
    Parcel::secret(); // outside-static
    $parcel->traitSecret(); // outside-trait-method
    array_map([$parcel, 'mark'], []); // outside-callback
    method_exists($parcel, 'mark'); // outside-method-exists
    property_exists($parcel, 'mark'); // outside-prop-exists
    method_exists(new ParcelChild(), 'parentPrivate'); // method-exists-obj-outside
    method_exists(new ParcelChild(), 'traitSecret'); // method-exists-obj-trait-outside
    method_exists(ParcelChild::class, 'traitSecret'); // method-exists-class-trait-outside
    property_exists(new ParcelChild(), 'parentProp'); // prop-exists-obj-outside
}

/**
 * @see Parcel::mark() doc-see-private
 */
function parcelDoc(): void
{
}
