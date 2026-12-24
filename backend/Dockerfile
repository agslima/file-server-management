FROM php:8.6-fpm

# System deps
RUN apt-get update && apt-get install -y --no-install-recommends \
    git unzip libzip-dev libpng-dev libonig-dev \
    && docker-php-ext-install zip pdo pdo_mysql gd mbstring \
    && rm -rf /var/lib/apt/lists/*

# Composer
COPY --from=composer:2 /usr/bin/composer /usr/bin/composer

WORKDIR /var/www

COPY . .

RUN composer install --no-interaction --prefer-dist --optimize-autoloader

RUN mkdir -p storage bootstrap/cache \
    && chown -R www-data:www-data storage bootstrap/cache vendor/composer vendor/autoload.php

USER www-data

# Development-only entrypoint: php -S is for local/demo use and is not production-grade.
# The CLI server checks request size before Laravel can handle raw chunks.
CMD ["php", "-d", "post_max_size=20M", "-S", "0.0.0.0:8081", "api.php"]
