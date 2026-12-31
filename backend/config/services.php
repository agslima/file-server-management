<?php

declare(strict_types=1);

return [
    'fileengine' => [
        'base_url' => env('FILE_ENGINE_URL', 'http://file-engine:8080/v1'),
        'ca_bundle' => env('FILE_ENGINE_CA_BUNDLE'),
        'admin_base_url' => env('FILE_ENGINE_ADMIN_URL'),
        'profile' => env('ENV_PROFILE', ''),
        'demo_auth' => env('FILE_ENGINE_DEMO_AUTH', false),
        'bearer_token' => env('FILE_ENGINE_BEARER_TOKEN'),
    ],
];
