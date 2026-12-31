<?php

declare(strict_types=1);

namespace App\Http\Middleware;

use App\Support\DemoIdentity;
use Closure;
use Illuminate\Http\JsonResponse;
use Illuminate\Http\Request;
use Symfony\Component\HttpFoundation\Response;

final class RequireCallerIdentity
{
    public function handle(Request $request, Closure $next): Response
    {
        if (! DemoIdentity::enabled()) {
            $headers = $request->headers->all('authorization');
            $header = count($headers) === 1 ? trim($headers[0]) : '';
            if (! preg_match('/^Bearer ([^\s,]+)$/iD', $header, $matches)) {
                return new JsonResponse(['message' => 'Bearer credential required'], 401);
            }
            $shared = config('services.fileengine.bearer_token');
            if (is_string($shared) && $shared !== '' && hash_equals($shared, $matches[1])) {
                return new JsonResponse(['message' => 'Shared credential disabled'], 401);
            }
        }

        // The File Engine verifies signature, issuer, audience and tenant access.
        // Laravel does not derive identity from unverified token claims.
        return $next($request);
    }
}
