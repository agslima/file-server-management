<?php

declare(strict_types=1);

use App\Http\Controllers\FolderController;
use App\Http\Controllers\TaskController;
use App\Http\Controllers\UploadController;
use App\Http\Middleware\ValidateUploadSize;
use App\Services\FileEngineService;
use App\Support\DemoIdentity;
use Illuminate\Foundation\Application;
use Illuminate\Foundation\Configuration\Exceptions;
use Illuminate\Foundation\Configuration\Middleware;
use Illuminate\Foundation\Http\Middleware\ConvertEmptyStringsToNull;
use Illuminate\Foundation\Http\Middleware\TrimStrings;
use Illuminate\Http\Client\Factory;
use Illuminate\Http\Middleware\ValidatePostSize;
use Symfony\Component\HttpKernel\Exception\NotFoundHttpException;

$app = Application::configure(basePath: dirname(__DIR__))
    ->withRouting(api: __DIR__.'/../routes/api.php', apiPrefix: '')
    ->withMiddleware(function (Middleware $middleware): void {
        // Preserve path names and request values exactly as supplied.
        $middleware->remove([TrimStrings::class, ConvertEmptyStringsToNull::class]);
        $middleware->replace(ValidatePostSize::class, ValidateUploadSize::class);
    })
    ->withExceptions(function (Exceptions $exceptions): void {
        $exceptions->shouldRenderJsonWhen(static fn (): bool => true);
        $exceptions->render(static fn (NotFoundHttpException $e) => response()->json(['message' => 'Not Found'], 404));
    })
    ->create();

// Only the original demo endpoints may use the service credential.
// Object mutations must reach the File Engine with the caller's identity.
$app->when([FolderController::class, UploadController::class, TaskController::class])
    ->needs(FileEngineService::class)
    ->give(static fn (Application $app) => new FileEngineService(
        http: $app->make(Factory::class),
        bearerToken: DemoIdentity::enabled() ? config('services.fileengine.bearer_token') : null,
    ));

return $app;
