<?php

declare(strict_types=1);

use App\Support\DemoIdentity;
use PHPUnit\Framework\TestCase;

final class DemoIdentityTest extends TestCase
{
    public function testDemoRequiresExplicitDevelopmentProfileAndBooleanOptIn(): void
    {
        foreach (['dev', 'test', 'stage', 'prod', '', 'unknown', null] as $profile) {
            foreach ([true, false, 'true', 1, null] as $enabled) {
                self::assertSame(
                    in_array($profile, ['dev', 'test'], true) && $enabled === true,
                    DemoIdentity::permits($profile, $enabled)
                );
            }
        }
    }
}
