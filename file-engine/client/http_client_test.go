package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAsAPIErrorParsesEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"THROTTLED","reason":"rate_limited","message":"rate limit exceeded","request_id":"req-1","correlation_id":"req-1","retryable":true}}`))
	}))
	defer srv.Close()

	c := NewHTTPClient(srv.URL, "")
	_, err := c.InitiateUpload(context.Background(), "/tenants/acme/docs/a.txt")
	if err == nil {
		t.Fatal("expected error")
	}
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("expected APIError got %T", err)
	}
	if apiErr.Code != "THROTTLED" || !apiErr.Retryable {
		t.Fatalf("unexpected api error: %+v", apiErr)
	}
}

func TestDoWithRetryRetriesTemporaryAPIError(t *testing.T) {
	attempt := 0
	c := NewHTTPClient("http://example", "")
	err := c.DoWithRetry(context.Background(), func(context.Context) error {
		attempt++
		if attempt < 3 {
			return &APIError{StatusCode: http.StatusTooManyRequests, Code: "THROTTLED", Retryable: true}
		}
		return nil
	}, RetryOptions{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	if err != nil {
		t.Fatalf("expected nil err got %v", err)
	}
	if attempt != 3 {
		t.Fatalf("expected 3 attempts got %d", attempt)
	}
}

func TestDoWithRetryStopsOnPermanentError(t *testing.T) {
	attempt := 0
	c := NewHTTPClient("http://example", "")
	err := c.DoWithRetry(context.Background(), func(context.Context) error {
		attempt++
		return &APIError{StatusCode: http.StatusForbidden, Code: "UPLOAD_ERROR", Retryable: false}
	}, RetryOptions{MaxAttempts: 5, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	if err == nil {
		t.Fatal("expected error")
	}
	if _, ok := errors.AsType[*APIError](err); !ok {
		t.Fatalf("expected APIError got %T", err)
	}
	if attempt != 1 {
		t.Fatalf("expected 1 attempt got %d", attempt)
	}
}

func TestCompleteUploadPendingRetirement(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"published_cleanup_pending","operation_id":"upl_1","scan_status":"clean"}`))
	}))
	defer srv.Close()
	result, err := NewHTTPClient(srv.URL, "").CompleteUpload(context.Background(), "upl-1")
	if err != nil || result.Status != "published_cleanup_pending" || result.OperationID != "upl_1" || result.ScanStatus != "clean" {
		t.Fatalf("completion = %+v, %v", result, err)
	}
}
