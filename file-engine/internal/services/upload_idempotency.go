package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// Lengths keep arbitrary actor IDs and client keys unambiguous. Initiation
// and publication have separate namespaces. A different target or completion
// session within a publication scope is a conflict, never a new publication.
func scopedKey(kind, scope, actor, key string) string {
	if key == "" {
		return ""
	}
	h := sha256.New()
	// hash.Hash.Write never returns an error.
	_, _ = fmt.Fprintf(h, "upload:v2:%s:%d:%s%d:%s%d:%s", kind, len(scope), scope, len(actor), actor, len(key), key)
	return hex.EncodeToString(h.Sum(nil))
}

func publicationActor(ctx context.Context) string {
	actor, _ := ctx.Value(publicationActorKey{}).(string)
	return actor
}

type uploadKeys struct {
	current, legacy, session, index string
}

func requestKeys(ctx context.Context, target, key string) uploadKeys {
	if key == "" {
		return uploadKeys{}
	}
	actor := publicationActor(ctx)
	session, _ := ctx.Value(publicationSessionKey{}).(string)
	keys := uploadKeys{
		current: scopedKey("publish", tenantFromPath(target), actor, key),
		legacy:  receiptKey(key, ""),
		session: session,
	}
	if session != "" {
		keys.index = scopedKey("session", session, actor, key)
	}
	return keys
}

// Called under the journal lock both on replay and immediately before intent.
// Legacy receipts remain authoritative in their original scope, even when
// uncertain. Never copy them into a second independently mutable receipt.
func (k uploadKeys) lookup(j storage.Receipts, tenant, actor string) (*publicationReceipt, error) {
	r, err := readReceipt(j, k.current)
	if err != nil || r != nil || k.legacy == "" {
		return r, err
	}
	r, err = readReceipt(j, k.legacy)
	if err != nil || r == nil {
		return nil, err
	}
	if r.Meta.TenantID != tenant || r.Actor != actor {
		return nil, nil
	}
	return r, nil
}

func (s *UploadService) cacheReplayLocked(keys uploadKeys, m UploadMetadata, message string) {
	if keys.current == "" {
		return
	}
	record := idempotencyRecord{Path: m.Path, Meta: m, Session: keys.session, ErrMessage: message}
	s.idempotency[keys.current] = record
	if keys.index != "" {
		s.idempotency[keys.index] = record
	}
}
