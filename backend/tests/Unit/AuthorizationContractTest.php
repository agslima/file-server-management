<?php

declare(strict_types=1);

namespace Tests\Unit;

use Illuminate\Foundation\Testing\TestCase;
use Illuminate\Http\Client\Request;
use Illuminate\Support\Facades\Http;
use PHPUnit\Framework\Attributes\DataProvider;

final class AuthorizationContractTest extends TestCase
{
    private const ACME_OBJECT_PATH = '/tenants/acme/a';

    protected function setUp(): void
    {
        parent::setUp();
        config([
            'services.fileengine.profile' => 'stage',
            'services.fileengine.demo_auth' => false,
        ]);
    }

    public static function denialVectors(): iterable
    {
        $fixture = json_decode(
            file_get_contents(__DIR__.'/../Fixtures/create-folder-denials.json'),
            true,
            flags: JSON_THROW_ON_ERROR,
        );
        if ($fixture['schema_version'] !== 1 || count($fixture['cases']) !== 3) {
            throw new \UnexpectedValueException('Invalid or incomplete denial contract');
        }

        foreach ($fixture['cases'] as $case) {
            yield $case['id'] => [$case];
        }
    }

    #[DataProvider('denialVectors')]
    public function test_folder_preserves_engine_denial_and_caller_identity(array $case): void
    {
        config([
            'services.fileengine.base_url' => 'https://engine.test/v1',
            'services.fileengine.bearer_token' => '',
        ]);
        $authorization = 'Bearer fixture-'.$case['actor'];
        $url = 'https://engine.test/v1/folders';
        Http::fake([$url => Http::response($case['expected_body'], $case['expected_status'])]);
        Http::preventStrayRequests();

        $this->postJson('/folders', [
            'path' => $case['parent_path'],
            'folderName' => $case['folder_name'],
            'requestedBy' => $case['requested_by'],
        ], [
            'Authorization' => $authorization,
            'X-Request-Id' => $case['request_id'],
            'X-Tenant-Id' => 'spoofed-tenant',
            'X-Actor-Id' => 'spoofed-actor',
        ])->assertStatus($case['expected_status'])->assertExactJson($case['expected_body']);

        Http::assertSentCount(1);
        Http::assertSent(fn (Request $request) => $request->url() === $url
            && $request->method() === 'POST'
            && $request->header('Authorization') === [$authorization]
            && $request->hasHeader('X-Request-Id', $case['request_id'])
            && $request->hasHeader('X-Correlation-Id', $case['request_id'])
            && ! $request->hasHeader('X-Tenant-Id')
            && ! $request->hasHeader('X-Actor-Id')
            && $request->data() === [
                'parentPath' => $case['parent_path'],
                'folderName' => $case['folder_name'],
                'requestedBy' => '',
            ]
        );
    }

    public static function mutationRoutes(): iterable
    {
        foreach ([
            ['/objects/move', 'https://engine.test/v1/objects:move', ['sourcePath' => self::ACME_OBJECT_PATH, 'destinationPath' => '/tenants/beta/b']],
            ['/objects/delete', 'https://engine.test/v1/objects:delete', ['path' => self::ACME_OBJECT_PATH]],
            ['/objects/restore', 'https://admin.test/admin/v1/quarantine:restore', ['path' => self::ACME_OBJECT_PATH]],
        ] as [$route, $url, $payload]) {
            yield $route.' missing credentials' => [$route, $url, $payload, null, 401];
            yield $route.' invalid credentials' => [$route, $url, $payload, 'Bearer invalid', 401];
            yield $route.' insufficient role' => [$route, $url, $payload, 'Bearer viewer-fixture', 403];
        }
    }

    #[DataProvider('mutationRoutes')]
    public function test_mutations_never_fall_back_to_service_credentials(
        string $route,
        string $url,
        array $payload,
        ?string $authorization,
        int $status,
    ): void {
        config([
            'services.fileengine.base_url' => 'https://engine.test/v1',
            'services.fileengine.admin_base_url' => 'https://admin.test',
            'services.fileengine.bearer_token' => 'configured-demo-service-fixture',
        ]);

        // Admin routes currently return plain-text HTTP errors. Laravel must
        // preserve the denial status even though its JSON adapter drops text.
        Http::fake([$url => Http::response('denied', $status, ['Content-Type' => 'text/plain'])]);
        Http::preventStrayRequests();
        $headers = $authorization === null ? [] : ['Authorization' => $authorization];
        $response = $this->postJson($route, $payload, $headers)->assertStatus($status);
        if ($authorization === null) {
            $response->assertExactJson(['message' => 'Bearer credential required']);
            Http::assertNothingSent();

            return;
        }
        $response->assertExactJson([]);

        Http::assertSentCount(1);
        Http::assertSent(fn (Request $request) => $request->url() === $url
            && $request->method() === 'POST'
            && $request->header('Authorization') === [$authorization]
        );
    }

    public function test_invalid_mutation_payloads_never_reach_engine(): void
    {
        Http::fake();
        Http::preventStrayRequests();
        foreach (['/objects/move', '/objects/delete', '/objects/restore'] as $route) {
            $this->postJson($route, [], ['Authorization' => 'Bearer caller-fixture'])->assertUnprocessable();
        }
        Http::assertNothingSent();
    }
}
