<?php

declare(strict_types=1);

namespace App\Http\Controllers;

use App\Support\DemoIdentity;
use Illuminate\Http\JsonResponse;
use Illuminate\Http\Request;

class AuthController extends Controller
{
    public function login(Request $request): JsonResponse
    {
        if (! DemoIdentity::enabled()) {
            return new JsonResponse(['message' => 'Demo login disabled'], 403);
        }

        $email = (string) $request->input('email', '');
        $password = (string) $request->input('password', '');

        if ($email === '' || $password === '') {
            return new JsonResponse(['message' => 'email and password are required'], 422);
        }

        // Scaffold auth: deterministic token for local development baseline.
        return new JsonResponse([
            'token' => base64_encode($email.':local-dev-token'),
            'user' => ['email' => $email],
        ]);
    }
}
