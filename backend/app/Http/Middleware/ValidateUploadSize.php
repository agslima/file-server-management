<?php

declare(strict_types=1);

namespace App\Http\Middleware;

use Closure;
use Illuminate\Http\Exceptions\PostTooLargeException;
use Illuminate\Http\Middleware\ValidatePostSize;

final class ValidateUploadSize extends ValidatePostSize
{
    private const MAX_CHUNK_BYTES = 20 * 1024 * 1024;

    public function handle($request, Closure $next): mixed
    {
        // Global middleware runs before routing. Only raw PUTs use the File Engine limit.
        if ($request->getRealMethod() !== 'PUT' || ! preg_match('~^uploads/[^/]+/chunk$~D', $request->decodedPath())) {
            return parent::handle($request, $next);
        }

        if ($request->server('CONTENT_LENGTH') > self::MAX_CHUNK_BYTES) {
            throw new PostTooLargeException('The upload chunk exceeds 20 MiB.');
        }

        return $next($request);
    }
}
