package config

import (
	"os"
	"reflect"
	"testing"
)

var configEnvKeys = []string{
	"REDIS_ADDR", "FILE_BASE_ROOT", "STORAGE_BACKEND",
	"S3_BUCKET", "S3_REGION", "S3_PREFIX", "S3_ENDPOINT",
	"GCS_BUCKET", "GCS_PREFIX", "LOG_LEVEL", "GRPC_ADDR", "HTTP_ADDR",
	"POSTGRES_DSN", "JWT_SECRET", "JWT_PUBLIC_KEY_PEM", "JWT_JWKS_URL",
	"JWT_ISSUER", "JWT_AUDIENCE", "JWT_ACTOR_ID_CLAIM",
}

func clearConfigEnv(t *testing.T, unset bool) {
	t.Helper()
	for _, key := range configEnvKeys {
		// Setenv registers restoration of the original value, including absence.
		t.Setenv(key, "")
		if unset {
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestLoadFromEnvDefaults(t *testing.T) {
	want := &Config{
		RedisAddr: "localhost:6379", FileBaseRoot: "/mnt/files", StorageBackend: "local",
		LogLevel: "info", GRPCAddr: ":50051", HTTPAddr: ":8080",
		PostgresDSN:     "postgres://fileengine:fileengine@localhost:5432/fileengine?sslmode=disable",
		JWTActorIDClaim: "sub",
	}
	for _, tc := range []struct {
		name  string
		unset bool
	}{{"unset", true}, {"empty", false}} {
		t.Run(tc.name, func(t *testing.T) {
			clearConfigEnv(t, tc.unset)
			if got := LoadFromEnv(); !reflect.DeepEqual(got, want) {
				t.Fatalf("default configuration=%+v, want %+v", got, want)
			}
		})
	}
}

func TestLoadFromEnvOverrides(t *testing.T) {
	clearConfigEnv(t, true)
	for key, value := range map[string]string{
		"REDIS_ADDR": "queue.fixture:6380", "FILE_BASE_ROOT": "/srv/fixture-files", "STORAGE_BACKEND": "s3",
		"S3_BUCKET": "fixture-s3", "S3_REGION": "us-west-2", "S3_PREFIX": "s3-namespace", "S3_ENDPOINT": "https://s3.example.test",
		"GCS_BUCKET": "fixture-gcs", "GCS_PREFIX": "gcs-namespace", "LOG_LEVEL": "debug",
		"GRPC_ADDR": "127.0.0.1:50052", "HTTP_ADDR": "127.0.0.1:8081",
		"POSTGRES_DSN": "postgres://fixture@postgres.fixture:5433/fixture?sslmode=require",
		"JWT_SECRET":   "synthetic-unit-test-secret", "JWT_PUBLIC_KEY_PEM": "synthetic public key text",
		"JWT_JWKS_URL": "https://identity.example.test/jwks", "JWT_ISSUER": "fixture-issuer",
		"JWT_AUDIENCE": "fixture-audience", "JWT_ACTOR_ID_CLAIM": "actor_id",
	} {
		t.Setenv(key, value)
	}
	want := &Config{
		RedisAddr: "queue.fixture:6380", FileBaseRoot: "/srv/fixture-files", StorageBackend: "s3",
		S3Bucket: "fixture-s3", S3Region: "us-west-2", S3Prefix: "s3-namespace", S3Endpoint: "https://s3.example.test",
		GCSBucket: "fixture-gcs", GCSPrefix: "gcs-namespace", LogLevel: "debug",
		GRPCAddr: "127.0.0.1:50052", HTTPAddr: "127.0.0.1:8081",
		PostgresDSN: "postgres://fixture@postgres.fixture:5433/fixture?sslmode=require",
		JWTSecret:   "synthetic-unit-test-secret", JWTPublicKeyPEM: "synthetic public key text",
		JWTJWKSURL: "https://identity.example.test/jwks", JWTIssuer: "fixture-issuer",
		JWTAudience: "fixture-audience", JWTActorIDClaim: "actor_id",
	}
	if got := LoadFromEnv(); !reflect.DeepEqual(got, want) {
		t.Fatal("explicit environment overrides were not mapped to their expected configuration fields")
	}
}

func TestGetEnvPreservesNonemptyValues(t *testing.T) {
	for _, value := range []string{"0", "false", " spaced value "} {
		t.Setenv("FSM_CONFIG_TEST_VALUE", value)
		if got := getEnv("FSM_CONFIG_TEST_VALUE", "fallback"); got != value {
			t.Fatalf("value=%q, want %q", got, value)
		}
	}
}
