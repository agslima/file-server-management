package di

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	adaptersecurity "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/app/tasks"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/config"
	"github.com/agslima/file-server-management/file-engine/internal/handlers"
	"github.com/agslima/file-server-management/file-engine/internal/identity"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/server"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
	storagefactory "github.com/agslima/file-server-management/file-engine/internal/storage/factory"
)

type Container struct {
	Config *config.Config
	Logger *logger.Logger
}

type Servers struct {
	GRPC *server.GRPCServer
	HTTP *server.HTTPServer
}

func BuildContainer(cfg *config.Config, logg *logger.Logger) *Container {
	return &Container{Config: cfg, Logger: logg}
}

func (c *Container) Servers() *Servers {
	scanner, err := buildRequiredUploadScanner()
	if err != nil {
		c.Logger.Fatalf("upload scanner configuration: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{Addr: c.Config.RedisAddr})
	q := redisq.NewRedisQueue(rdb)
	var pgPool *pgxpool.Pool

	// Storage backend (same as worker)
	st, err := storagefactory.NewFromConfig(context.Background(), storagefactory.Config{
		Backend:           c.Config.StorageBackend,
		LocalBase:         c.Config.FileBaseRoot,
		S3Bucket:          c.Config.S3Bucket,
		S3Region:          c.Config.S3Region,
		S3Prefix:          c.Config.S3Prefix,
		S3Endpoint:        c.Config.S3Endpoint,
		S3AccessKeyID:     getenv("AWS_ACCESS_KEY_ID"),
		S3SecretAccessKey: getenv("AWS_SECRET_ACCESS_KEY"),
		S3SessionToken:    getenv("AWS_SESSION_TOKEN"),
		GCSBucket:         c.Config.GCSBucket,
		GCSPrefix:         c.Config.GCSPrefix,
	})
	if err != nil {
		c.Logger.Fatalf("storage init: %v", err)
	}

	var aclStore auth.ACLStore
	if c.Config.PostgresDSN != "" {
		pool, err := pgxpool.New(context.Background(), c.Config.PostgresDSN)
		if err != nil {
			c.Logger.Fatalf("pg pool: %v", err)
		}
		pgPool = pool
		aclStore = auth.NewPostgresACLStore(pool)
	} else {
		aclStore = auth.NewInMemoryACLStore()
	}

	verifier, err := auth.NewJWTVerifierWithOIDC(c.Config.JWTSecret, c.Config.JWTPublicKeyPEM, c.Config.JWTIssuer, c.Config.JWTAudience, c.Config.JWTJWKSURL, c.Config.JWTActorIDClaim)
	if err != nil {
		c.Logger.Fatalf("jwt verifier: %v", err)
	}

	tenantResolver := buildTenantResolver(pgPool)
	auditor := tasks.NewDualLayerAuditEmitter(c.Logger, pgPool, getenv("AUDIT_IMMUTABLE_SINK_PATH"))

	limits, err := stageLimits()
	if err != nil {
		c.Logger.Fatalf("upload staging: %v", err)
	}
	if local, ok := st.(interface{ ConfigureStageLimits(storage.StageLimits) }); ok {
		local.ConfigureStageLimits(limits)
	}
	objSvc := services.NewObjectService(st)
	uploadSvc := services.NewUploadServiceWithLogger(st, scanner, services.UploadPolicy{
		StageLimits:        limits,
		MaxObjectSizeBytes: envInt64("UPLOAD_MAX_OBJECT_SIZE_BYTES", 10*1024*1024),
		TenantQuotaBytes:   envInt64("UPLOAD_TENANT_QUOTA_BYTES", 100*1024*1024),
		TenantObjectLimit:  envInt64("UPLOAD_TENANT_OBJECT_LIMIT", 0),
		RequestTimeout:     time.Duration(envInt64("UPLOAD_REQUEST_TIMEOUT_MS", 30000)) * time.Millisecond,
		RequireCleanScan:   true,
	}, c.Logger)
	c.configureUploadGovernance(uploadSvc)
	uploadSvc.ConfigurePublicationRecovery()

	grpcHandler := handlers.NewGRPCHandler(q, objSvc, uploadSvc, aclStore, tenantResolver, c.Logger, auditor)

	grpcSrv := server.NewGRPCServer(c.Config.GRPCAddr, c.Logger, verifier, aclStore, grpcHandler)
	httpSrv := server.NewHTTPServer(c.Config.HTTPAddr, c.Config.GRPCAddr, c.Logger, server.HTTPAuthorization{
		Verifier: verifier, ACLStore: aclStore, Tenants: tenantResolver,
	}, st, uploadSvc)
	httpSrv.Identity = identity.NewStore(pgPool)
	httpSrv.UploadAuditor = auditor
	httpSrv.DownloadAuditor = auditor
	httpSrv.AddReadyCheck("storage", func(ctx context.Context) error {
		_, err := st.List(ctx, "/")
		return err
	})
	httpSrv.AddReadyCheck("queue", func(ctx context.Context) error {
		return rdb.Ping(ctx).Err()
	})
	if pgPool != nil {
		httpSrv.AddReadyCheck("postgres", pgPool.Ping)
		httpSrv.AddReadyCheck("tenant-membership-schema", func(ctx context.Context) error {
			var tablePresent bool
			if err := pgPool.QueryRow(ctx, "SELECT to_regclass('public.user_tenants') IS NOT NULL").Scan(&tablePresent); err != nil {
				return err
			}
			if !tablePresent {
				return errors.New("tenant membership schema not ready")
			}
			return nil
		})
	}

	return &Servers{GRPC: grpcSrv, HTTP: httpSrv}
}

func (c *Container) configureUploadGovernance(uploadSvc *services.UploadService) {
	if policyPath := strings.TrimSpace(getenv("GOVERNANCE_POLICY_FILE")); policyPath != "" {
		govPolicy, err := services.LoadGovernancePolicyFromFile(policyPath)
		if err != nil {
			c.Logger.Fatalf("governance policy: %v", err)
		}
		if err := uploadSvc.SetGovernancePolicy(govPolicy); err != nil {
			c.Logger.Fatalf("apply governance policy: %v", err)
		}
	}
	if sourcePath := strings.TrimSpace(getenv("GOVERNANCE_POLICY_SOURCE")); sourcePath != "" {
		env, err := services.LoadGovernancePolicyFromSource(sourcePath, strings.TrimSpace(getenv("GOVERNANCE_POLICY_SOURCE_HMAC_KEY")))
		if err != nil {
			c.Logger.Fatalf("governance policy source: %v", err)
		}
		uploadSvc.SetGovernanceSource(env.Policy, env.Version)
		interval := time.Duration(envInt64("GOVERNANCE_DRIFT_CHECK_INTERVAL_SECONDS", 60)) * time.Second
		go c.monitorGovernanceDrift(uploadSvc, interval, env.Version)
	}
}

func (c *Container) monitorGovernanceDrift(uploadSvc *services.UploadService, interval time.Duration, version string) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		if uploadSvc.CheckGovernanceDrift("system") {
			c.Logger.Warnf("governance drift detected against source version=%s", version)
		}
	}
}

// buildRequiredUploadScanner rejects attempts to disable scanning before the
// API initializes its storage or starts accepting requests.
func buildRequiredUploadScanner() (ports.MalwareScanner, error) {
	value := strings.TrimSpace(getenv("UPLOAD_REQUIRE_CLEAN_SCAN"))
	if value != "" && !strings.EqualFold(value, "true") {
		return nil, errors.New("UPLOAD_REQUIRE_CLEAN_SCAN must be true; scan enforcement cannot be disabled")
	}
	return adaptersecurity.BuildMalwareScannerFromEnv()
}

func buildTenantResolver(pool *pgxpool.Pool) auth.TenantResolver {
	if pool != nil {
		return auth.NewPostgresTenantResolver(pool)
	}

	raw := strings.TrimSpace(getenv("TENANT_MEMBERSHIPS"))
	// format: "alice=acme,beta;bob=beta"
	seed := map[string][]string{}
	for entry := range strings.SplitSeq(raw, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) != 2 {
			continue
		}
		user := strings.TrimSpace(parts[0])
		if user == "" {
			continue
		}
		// Preserve last-entry precedence even if the final list is empty.
		delete(seed, user)
		for tenant := range strings.SplitSeq(parts[1], ",") {
			if tenant = strings.TrimSpace(tenant); tenant != "" {
				seed[user] = append(seed[user], tenant)
			}
		}
	}
	if len(seed) == 0 {
		return nil
	}
	return auth.NewInMemoryTenantResolver(seed)
}

func getenv(k string) string {
	return os.Getenv(k)
}

func stageLimits() (storage.StageLimits, error) {
	limits := storage.DefaultStageLimits()
	for _, field := range []struct {
		name  string
		value *int64
	}{
		{"UPLOAD_STAGE_TENANT_BYTES", &limits.TenantBytes},
		{"UPLOAD_STAGE_VOLUME_BYTES", &limits.VolumeBytes},
		{"UPLOAD_STAGE_TENANT_COUNT", &limits.TenantCount},
		{"UPLOAD_STAGE_VOLUME_COUNT", &limits.VolumeCount},
	} {
		if raw, ok := os.LookupEnv(field.name); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
			if err != nil || n <= 0 {
				return limits, fmt.Errorf("%s must be a positive integer", field.name)
			}
			*field.value = n
		}
	}
	return limits, nil
}

func envInt64(k string, d int64) int64 {
	v := strings.TrimSpace(getenv(k))
	if v == "" {
		return d
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return d
	}
	return n
}
