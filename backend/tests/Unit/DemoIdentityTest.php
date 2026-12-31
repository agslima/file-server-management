<?php

declare(strict_types=1);

use App\Http\Controllers\AuthController;
use App\Http\Middleware\RequireCallerIdentity;
use App\Support\DemoIdentity;
use Illuminate\Config\Repository;
use Illuminate\Container\Container;
use Illuminate\Http\JsonResponse;
use Illuminate\Http\Request;
use PHPUnit\Framework\TestCase;

final class DemoIdentityTest extends TestCase
{
    public function test_demo_requires_explicit_development_profile_and_boolean_opt_in(): void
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

    public function test_secure_request_rejects_shared_and_missing_credentials(): void
    {
        $previous = Container::getInstance();
        $app = new Container;
        Container::setInstance($app);
        try {
            foreach (['stage', 'prod', '', 'unknown'] as $profile) {
                $app->instance('config', new Repository(['services' => ['fileengine' => [
                    'profile' => $profile, 'demo_auth' => true, 'bearer_token' => 'shared-fixture',
                ]]]));
                $auth = new AuthController;
                self::assertSame(403, $auth->login(Request::create('/login', 'POST', [
                    'email' => 'test@example.com', 'password' => 'fixture',
                ]))->getStatusCode());
                $middleware = new RequireCallerIdentity;
                foreach (['' => 401, 'Bearer shared-fixture' => 401, 'Bearer a,b' => 401, 'Bearer caller-fixture' => 200] as $header => $status) {
                    $request = Request::create('/folders', 'POST', [], [], [], ['HTTP_AUTHORIZATION' => $header]);
                    $response = $middleware->handle($request, static fn () => new JsonResponse(['ok' => true]));
                    self::assertSame($status, $response->getStatusCode());
                }
            }
        } finally {
            Container::setInstance($previous);
        }
    }
}
