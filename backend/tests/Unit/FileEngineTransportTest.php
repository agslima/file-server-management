<?php

declare(strict_types=1);

use App\Clients\FileEngineClient;
use Illuminate\Config\Repository;
use Illuminate\Container\Container;
use Illuminate\Http\Client\Factory;
use PHPUnit\Framework\TestCase;

final class FileEngineTransportTest extends TestCase
{
    public function test_transport_policy_across_profiles(): void
    {
        $previous = Container::getInstance();
        $app = new Container;
        Container::setInstance($app);
        try {
            foreach (['dev', 'test', 'stage', 'prod', '', 'unknown'] as $profile) {
                $app->instance('config', new Repository(['services' => ['fileengine' => ['profile' => $profile]]]));
                foreach (['http', 'https'] as $scheme) {
                    $allowed = $scheme === 'https' || in_array($profile, ['dev', 'test'], true);
                    try {
                        $factory = new Factory;
                        $factory->fake(['*' => $factory->response([], 200)]);
                        $client = new FileEngineClient($factory, $scheme.'://engine.internal/v1');
                        self::assertTrue($allowed, 'Insecure upstream accepted for '.$profile);
                        self::assertSame(200, $client->get('/tasks/id')->status());
                        $factory->assertSentCount(1);
                    } catch (InvalidArgumentException $exception) {
                        self::assertFalse($allowed, $exception->getMessage());
                    }
                }
            }
        } finally {
            Container::setInstance($previous);
        }
    }

    public function test_https_requests_verify_certificates_and_reject_redirects(): void
    {
        $previous = Container::getInstance();
        $app = new Container;
        Container::setInstance($app);
        try {
            $app->instance('config', new Repository(['services' => ['fileengine' => [
                'profile' => 'prod', 'ca_bundle' => '/etc/backend/ca.pem',
            ]]]));
            $factory = new Factory;
            $factory->fake(function ($request, array $options) use ($factory) {
                self::assertSame('/etc/backend/ca.pem', $options['verify']);
                self::assertFalse($options['allow_redirects']);
                self::assertSame('Bearer caller', $request->header('Authorization')[0]);

                // Intentional mocked HTTPS-to-HTTP downgrade; the redirect must not be followed.
                return $factory->response([], 302, ['Location' => 'http://other.internal']);
            });
            $response = (new FileEngineClient($factory, 'https://engine.internal/v1', 'caller'))->get('/tasks/id');
            self::assertSame(302, $response->status());
            $factory->assertSentCount(1);
        } finally {
            Container::setInstance($previous);
        }
    }
}
