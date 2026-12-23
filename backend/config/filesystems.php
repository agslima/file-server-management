<?php

declare(strict_types=1);

// Only the File Engine serves and mutates stored objects.
return ['disks' => ['local' => ['driver' => 'local', 'root' => storage_path('app/private'), 'serve' => false]]];
