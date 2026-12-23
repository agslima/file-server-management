<?php

declare(strict_types=1);

namespace Tests\Unit;

use Illuminate\Foundation\Testing\TestCase;
use Illuminate\Http\Client\Request;
use Illuminate\Support\Facades\Http;

final class ApiRoutingTest extends TestCase
{
    public function testApiUsesUnprefixedJsonRoutes(): void
    {
        $this->get('/healthz')->assertOk()->assertExactJson(['status' => 'ok']);
        $this->postJson('/login', [])->assertUnprocessable();
        $this->get('/api/healthz')->assertNotFound()->assertExactJson(['message' => 'Not Found']);
        $this->get('/objects/move')->assertStatus(405);
        $this->get('/sanctum/csrf-cookie')->assertNotFound();
        $this->put('/storage/example')->assertNotFound();
    }

    public function testMutationsForwardOnlyCallerCredentials(): void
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

        $caller = ['Authorization' => 'Bearer caller'];
        $this->postJson('/objects/move', ['sourcePath' => '/a', 'destinationPath' => '/b'], $caller)->assertOk();
        $this->postJson('/objects/delete', ['path' => '/b'], $caller)->assertNoContent();
        $this->postJson('/objects/restore', ['path' => '/a'])->assertUnauthorized();
        $this->getJson('/tasks/example', $caller)->assertOk();

        Http::assertSentInOrder([
            fn (Request $r) => $r->hasHeader('Authorization', 'Bearer caller') && $r['source_path'] === '/a',
            fn (Request $r) => $r->hasHeader('Authorization', 'Bearer caller') && $r['path'] === '/b',
            fn (Request $r) => !$r->hasHeader('Authorization'),
            fn (Request $r) => $r->hasHeader('Authorization', 'Bearer service'),
        ]);
    }
}
