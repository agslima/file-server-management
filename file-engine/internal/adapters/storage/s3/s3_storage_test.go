package s3

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

func newS3Fixture(t *testing.T, prefix string, handler http.HandlerFunc) *S3Storage {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := awss3.New(awss3.Options{
		Region: "us-east-1", Credentials: aws.AnonymousCredentials{},
		BaseEndpoint: aws.String(server.URL), UsePathStyle: true, RetryMaxAttempts: 1,
	})
	return &S3Storage{client: client, bucket: "bucket", prefix: prefix}
}

func requireS3Denied(t *testing.T, err error) {
	t.Helper()
	var apiErr interface{ ErrorCode() string }
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "AccessDenied" {
		t.Fatalf("error=%v, want AccessDenied", err)
	}
}

func TestNewConfiguration(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_RETRY_MODE", "standard")
	if got, err := New(t.Context(), Config{}); got != nil || err == nil {
		t.Fatalf("empty bucket: storage=%v, error=%v", got, err)
	}
	for _, cfg := range []Config{
		{Bucket: "bucket"},
		{Bucket: "bucket", Region: "us-east-1", Prefix: "/namespace/", Endpoint: "https://s3.fixture.invalid", AccessKeyID: "fixture-id", SecretAccessKey: "fixture-secret", SessionToken: "fixture-token"},
	} {
		got, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got.bucket != cfg.Bucket || got.prefix != strings.Trim(cfg.Prefix, "/") {
			t.Fatalf("configuration not retained: %+v", got)
		}
		if cfg.Endpoint != "" {
			opts := got.client.Options()
			if aws.ToString(opts.BaseEndpoint) != cfg.Endpoint || !opts.UsePathStyle || opts.Region != cfg.Region {
				t.Fatalf("unexpected SDK options: %+v", opts)
			}
			creds, err := opts.Credentials.Retrieve(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if creds.AccessKeyID != cfg.AccessKeyID || creds.SecretAccessKey != cfg.SecretAccessKey || creds.SessionToken != cfg.SessionToken {
				t.Fatal("static credentials not passed to SDK")
			}
		}
	}
	t.Setenv("AWS_RETRY_MODE", "invalid-retry-mode")
	if got, err := New(t.Context(), Config{Bucket: "bucket"}); got != nil || err == nil {
		t.Fatalf("invalid AWS config: storage=%v, error=%v", got, err)
	}
}

func TestObjectKeys(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"", ""},
		{"/", ""},
		{`  \tenant\docs\file.txt  `, "tenant/docs/file.txt"},
		{"/tenant/docs/../file.txt", "tenant/file.txt"},
		{"../../file.txt", "file.txt"},
	} {
		for _, prefix := range []string{"", "namespace"} {
			want := tc.want
			if prefix != "" {
				want = prefix + "/" + want
			}
			if got := (&S3Storage{prefix: prefix}).key(tc.input); got != want {
				t.Errorf("prefix=%q path=%q: key=%q, want %q", prefix, tc.input, got, want)
			}
		}
	}
}

func TestWriteFolderAndDeleteRequests(t *testing.T) {
	for _, tc := range []struct {
		name, method, body string
		call               func(*S3Storage) error
	}{
		{"write", http.MethodPut, "payload", func(s *S3Storage) error {
			return s.AtomicWrite(t.Context(), "/docs/file", strings.NewReader("payload"))
		}},
		{"folder", http.MethodPut, "", func(s *S3Storage) error { return s.CreateFolder(t.Context(), "/docs/file/") }},
		{"delete", http.MethodDelete, "", func(s *S3Storage) error { return s.Delete(t.Context(), "/docs/file") }},
	} {
		for _, denied := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/success", true: "/denied"}[denied], func(t *testing.T) {
				calls := make(chan struct{}, 1)
				s := newS3Fixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
					calls <- struct{}{}
					if r.Method != tc.method || r.URL.Path != "/bucket/namespace/docs/file" {
						t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != tc.body {
						t.Errorf("body=%q, error=%v; want %q", body, err, tc.body)
					}
					if denied {
						w.WriteHeader(http.StatusForbidden)
						_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
					}
				})
				err := tc.call(s)
				if denied {
					requireS3Denied(t, err)
				} else if err != nil {
					t.Fatal(err)
				}
				if len(calls) != 1 {
					t.Fatalf("requests=%d, want 1", len(calls))
				}
			})
		}
	}
}

func TestMoveCopiesBeforeDeleting(t *testing.T) {
	for _, deniedMethod := range []string{"", http.MethodPut, http.MethodDelete} {
		t.Run("denied="+deniedMethod, func(t *testing.T) {
			calls := make(chan string, 3)
			s := newS3Fixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
				calls <- r.Method + " " + r.URL.Path
				if r.Method == http.MethodPut {
					if got := r.Header.Get("X-Amz-Copy-Source"); got != "bucket/namespace/source%20file" {
						t.Errorf("copy source=%q", got)
					}
					if got := r.Header.Get("X-Amz-Metadata-Directive"); got != "COPY" {
						t.Errorf("metadata directive=%q", got)
					}
				}
				if r.Method == deniedMethod {
					w.WriteHeader(http.StatusForbidden)
					_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
					return
				}
				if r.Method == http.MethodPut {
					_, _ = io.WriteString(w, "<CopyObjectResult><ETag>\"abc\"</ETag></CopyObjectResult>")
				}
			})
			err := s.Move(t.Context(), "source file", "dest")
			if deniedMethod != "" {
				requireS3Denied(t, err)
			} else if err != nil {
				t.Fatal(err)
			}
			close(calls)
			var got []string
			for call := range calls {
				got = append(got, call)
			}
			want := []string{"PUT /bucket/namespace/dest"}
			if deniedMethod != http.MethodPut {
				want = append(want, "DELETE /bucket/namespace/source file")
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("requests=%v, want %v", got, want)
			}
		})
	}
}

func TestOpenAndExists(t *testing.T) {
	s := newS3Fixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bucket/namespace/file" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
			return
		}
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "stored bytes")
		} else if r.Method != http.MethodHead {
			t.Errorf("unexpected method: %s", r.Method)
		}
	})
	found, err := s.Exists(t.Context(), "file")
	if err != nil || !found {
		t.Fatalf("exists=%v, error=%v", found, err)
	}
	reader, err := s.Open(t.Context(), "file")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	body, err := io.ReadAll(reader)
	if err != nil || string(body) != "stored bytes" {
		t.Fatalf("read=%q, error=%v", body, err)
	}
	deniedReader, err := s.Open(t.Context(), "denied")
	requireS3Denied(t, err)
	if deniedReader != nil {
		t.Fatal("failed open returned a reader")
	}
}

func TestListPaginationAndFailure(t *testing.T) {
	for _, prefix := range []string{"", "namespace"} {
		for _, denied := range []bool{false, true} {
			t.Run(prefix+map[bool]string{false: "/success", true: "/second page denied"}[denied], func(t *testing.T) {
				calls := make(chan string, 3)
				s := newS3Fixture(t, prefix, func(w http.ResponseWriter, r *http.Request) {
					query := r.URL.Query()
					token := query.Get("continuation-token")
					calls <- token
					wantPrefix := ""
					if prefix != "" {
						wantPrefix = prefix + "/"
					}
					if r.Method != http.MethodGet || r.URL.Path != "/bucket" || query.Get("prefix") != wantPrefix || query.Get("delimiter") != "/" || query.Get("fetch-owner") != "true" || query.Get("list-type") != "2" {
						t.Errorf("unexpected list request: %s %s", r.Method, r.URL)
					}
					switch {
					case token == "":
						_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>page-2</NextContinuationToken><Contents><Key>"+wantPrefix+"z.txt</Key><Size>4</Size></Contents></ListBucketResult>")
					case denied:
						w.WriteHeader(http.StatusForbidden)
						_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
					default:
						_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated><CommonPrefixes><Prefix>"+wantPrefix+"docs/</Prefix></CommonPrefixes><Contents><Key>"+wantPrefix+"a.txt</Key><Size>2</Size></Contents></ListBucketResult>")
					}
				})
				got, err := s.List(t.Context(), "/")
				if denied {
					requireS3Denied(t, err)
					if got != nil {
						t.Fatalf("partial listing returned on error: %+v", got)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					if len(got) != 3 || got[0].Path != "/a.txt" || got[0].Size != 2 || got[1].Path != "/docs" || !got[1].IsDir || got[2].Path != "/z.txt" || got[2].Size != 4 {
						t.Fatalf("unexpected sorted listing: %+v", got)
					}
				}
				if len(calls) != 2 || <-calls != "" || <-calls != "page-2" {
					t.Fatal("expected exactly two pages with continuation token")
				}
			})
		}
	}
}

func TestListEmptySubfolder(t *testing.T) {
	s := newS3Fixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("prefix"); got != "namespace/docs/" {
			t.Errorf("list prefix=%q, want namespace/docs/", got)
		}
		_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>")
	})
	got, err := s.List(t.Context(), "/docs/")
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty subfolder: listing=%v, error=%v", got, err)
	}
}

func TestCanceledContext(t *testing.T) {
	s := newS3Fixture(t, "", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("canceled request reached server: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := s.AtomicWrite(ctx, "file", strings.NewReader("data"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("write error=%v, want context.Canceled", err)
	}
}
