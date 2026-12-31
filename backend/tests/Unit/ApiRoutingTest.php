<?php

declare(strict_types=1);

namespace Tests\Unit;

use Illuminate\Foundation\Testing\TestCase;
use Illuminate\Http\Client\Request;
use Illuminate\Support\Facades\Http;

final class ApiRoutingTest extends TestCase
{
    private const CALLER_AUTHORIZATION = 'Bearer caller';

    protected function setUp(): void
    {
        parent::setUp();
        config([
            'services.fileengine.profile' => 'stage',
            'services.fileengine.demo_auth' => false,
            'services.fileengine.bearer_token' => 'service',
        ]);
    }

    public function test_api_uses_unprefixed_json_routes(): void
    {
        $this->get('/healthz')->assertOk()->assertExactJson(['status' => 'ok']);
        $this->postJson('/login', [])->assertForbidden();
        $this->get('/api/healthz')->assertNotFound()->assertExactJson(['message' => 'Not Found']);
        $this->get('/objects/move')->assertStatus(405);
        $this->get('/sanctum/csrf-cookie')->assertNotFound();
        $this->put('/storage/example')->assertNotFound();
    }

    public function test_demo_login_validation_requires_explicit_opt_in(): void
    {
        config([
            'services.fileengine.profile' => 'test',
            'services.fileengine.demo_auth' => true,
        ]);
        $this->postJson('/login', [])->assertUnprocessable();
    }

    public function test_raw_upload_chunk_can_exceed_post_max_size(): void
    {
        $limit = ini_parse_quantity(ini_get('post_max_size'));
        if ($limit <= 0 || $limit >= 20 * 1024 * 1024) {
            self::markTestSkipped('Run with php -d post_max_size=8M to exercise the chunk exception.');
        }

        config(['services.fileengine.base_url' => 'https://engine.test/v1']);
        $url = 'https://engine.test/v1/uploads/upl-1:chunk?offset=0';
        Http::fake([$url => Http::response([], 202)]);
        Http::preventStrayRequests();

        $chunk = str_repeat("\x00", $limit + 1);
        $server = [
            'CONTENT_TYPE' => 'application/octet-stream',
            'CONTENT_LENGTH' => strlen($chunk),
            'HTTP_AUTHORIZATION' => self::CALLER_AUTHORIZATION,
        ];
        $this->call('PUT', '/uploads/upl-1/chunk?offset=0', [], [], [], $server, $chunk)->assertAccepted();
        Http::assertSent(fn (Request $request) => $request->url() === $url
            && $request->body() === $chunk
            && $request->hasHeader('Authorization', self::CALLER_AUTHORIZATION));

        $this->call('POST', '/uploads/initiate', [], [], [], $server, $chunk)->assertStatus(413);
        $this->call('PUT', '/uploads/upl-1/other', [], [], [], $server, $chunk)->assertStatus(413);
    }

    public function test_chunk_above_file_engine_limit_is_rejected_before_forwarding(): void
    {
        Http::fake();
        $this->call('PUT', '/uploads/upl-1/chunk', [], [], [], [
            'CONTENT_TYPE' => 'application/octet-stream',
            'CONTENT_LENGTH' => 20 * 1024 * 1024 + 1,
        ])->assertStatus(413);
        Http::assertNothingSent();
    }

    public function test_mutations_forward_only_caller_credentials(): void
    {
        config([
            'services.fileengine.base_url' => 'https://engine.test/v1',
            'services.fileengine.admin_base_url' => 'https://admin.test',
            'services.fileengine.bearer_token' => 'service',
        ]);
        Http::fake([
            'https://engine.test/v1/objects:move' => Http::response([], 200),
            'https://engine.test/v1/objects:delete' => Http::response([], 204),
            'https://admin.test/admin/v1/quarantine:restore' => Http::response([], 401),
            'https://engine.test/v1/tasks/*' => Http::response([], 200),
        ]);
        Http::preventStrayRequests();

        $caller = ['Authorization' => self::CALLER_AUTHORIZATION];
        $this->postJson('/objects/move', ['sourcePath' => '/a', 'destinationPath' => '/b'], $caller)->assertOk();
        $this->postJson('/objects/delete', ['path' => '/b'], $caller)->assertNoContent();
        $this->postJson('/objects/restore', ['path' => '/a'])->assertUnauthorized();
        Http::assertSentCount(2);
        $this->postJson('/objects/restore', ['path' => '/a'], $caller)->assertUnauthorized();
        $this->getJson('/tasks/example', $caller)->assertOk();

        Http::assertSentInOrder([
            fn (Request $r) => $r->hasHeader('Authorization', self::CALLER_AUTHORIZATION) && $r['source_path'] === '/a',
            fn (Request $r) => $r->hasHeader('Authorization', self::CALLER_AUTHORIZATION) && $r['path'] === '/b',
            fn (Request $r) => $r->hasHeader('Authorization', self::CALLER_AUTHORIZATION),
            fn (Request $r) => $r->hasHeader('Authorization', self::CALLER_AUTHORIZATION),
        ]);
    }
}
