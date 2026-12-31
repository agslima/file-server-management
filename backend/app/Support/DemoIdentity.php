<?php

declare(strict_types=1);

namespace App\Support;

final class DemoIdentity
{
    public static function permits(mixed $profile, mixed $enabled): bool
    {
        return in_array($profile, ['dev', 'test'], true) && $enabled === true;
    }

    public static function enabled(): bool
    {
        return self::permits(config('services.fileengine.profile'), config('services.fileengine.demo_auth'));
    }
}
