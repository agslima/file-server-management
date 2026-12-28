package storage

import (
	"context"
	"errors"
)

var ErrStageCapacity = errors.New("staging quota exceeded")

type StageLimits struct {
	TenantBytes int64 `json:"tenant_bytes"`
	VolumeBytes int64 `json:"volume_bytes"`
	TenantCount int64 `json:"tenant_count"`
	VolumeCount int64 `json:"volume_count"`
}

func DefaultStageLimits() StageLimits {
	return StageLimits{TenantBytes: 100 << 20, VolumeBytes: 1 << 30, TenantCount: 1024, VolumeCount: 10000}
}

type StageUsage struct {
	Limits        StageLimits `json:"limits"`
	TenantBytes   int64       `json:"tenant_bytes"`
	TenantCount   int64       `json:"tenant_count"`
	ReservedBytes int64       `json:"reserved_bytes"`
	Reservations  int64       `json:"reservations"`
	OldestSeconds int64       `json:"oldest_seconds"`
	VolumeBytes   int64       `json:"volume_bytes"`
	VolumeCount   int64       `json:"volume_count"`
}

type StageInventory interface {
	StageUsage(context.Context, string) (StageUsage, error)
}
