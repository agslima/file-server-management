<?php

declare(strict_types=1);

namespace Tests\Unit;

use App\Support\TraceHeaders;
use Illuminate\Http\Request;
use PHPUnit\Framework\TestCase;

final class TraceHeadersTest extends TestCase
{
    public function test_trace_headers_fallback_to_generated_request_id(): void
    {
        $request = Request::create('/folders', 'POST');

        $headers = TraceHeaders::fromRequest($request);

        self::assertArrayHasKey('X-Request-Id', $headers);
        self::assertArrayHasKey('X-Correlation-Id', $headers);
        self::assertSame($headers['X-Request-Id'], $headers['X-Correlation-Id']);
        self::assertArrayNotHasKey('tracestate', $headers);
    }

    public function test_authorization_header_is_excluded_by_default(): void
    {
        $request = Request::create('/folders', 'POST', [], [], [], [
            'HTTP_AUTHORIZATION' => 'Bearer secret-token',
        ]);

        $headers = TraceHeaders::fromRequest($request);

        self::assertArrayNotHasKey('Authorization', $headers);
    }

    public function test_authorization_header_can_be_included_when_requested(): void
    {
        $request = Request::create('/folders', 'POST', [], [], [], [
            'HTTP_AUTHORIZATION' => 'Bearer secret-token',
        ]);

        $headers = TraceHeaders::fromRequest($request, true);

        self::assertSame('Bearer secret-token', $headers['Authorization']);
    }

    public function test_trace_headers_preserve_inbound_tracing_headers(): void
    {
        $request = Request::create('/folders', 'POST', [], [], [], [
            'HTTP_X_REQUEST_ID' => 'req-1',
            'HTTP_X_CORRELATION_ID' => 'corr-1',
            'HTTP_TRACEPARENT' => '00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01',
            'HTTP_TRACESTATE' => 'vendor=value',
            'HTTP_BAGGAGE' => 'tenant=acme',
        ]);

        $headers = TraceHeaders::fromRequest($request);

        self::assertSame('req-1', $headers['X-Request-Id']);
        self::assertSame('corr-1', $headers['X-Correlation-Id']);
        self::assertSame('00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01', $headers['traceparent']);
        self::assertSame('vendor=value', $headers['tracestate']);
        self::assertSame('tenant=acme', $headers['baggage']);
    }
}
