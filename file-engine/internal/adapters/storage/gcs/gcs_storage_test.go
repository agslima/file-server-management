package gcs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

func newGCSFixture(t *testing.T, prefix string, handler http.HandlerFunc) *GCSStorage {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := storage.NewClient(t.Context(), option.WithEndpoint(server.URL+"/storage/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	client.SetRetry(storage.WithPolicy(storage.RetryNever))
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return &GCSStorage{client: client, bucket: "bucket", prefix: prefix}
}

func requireHTTPError(t *testing.T, err error, status int) {
	t.Helper()
	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != status {
		t.Fatalf("error = %v, want HTTP %d", err, status)
	}
}

func TestNewConfiguration(t *testing.T) {
	if got, err := New(t.Context(), Config{}); got != nil || err == nil {
		t.Fatalf("empty bucket: storage=%v, error=%v", got, err)
	}
	t.Run("client configuration failure", func(t *testing.T) {
		t.Setenv("STORAGE_EMULATOR_HOST", "http://invalid%host")
		if got, err := New(t.Context(), Config{Bucket: "bucket"}); got != nil || err == nil {
			t.Fatalf("invalid endpoint: storage=%v, error=%v", got, err)
		}
	})
	t.Run("emulator avoids cloud credentials", func(t *testing.T) {
		server := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(server.Close)
		t.Setenv("STORAGE_EMULATOR_HOST", server.URL)
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "missing.json"))
		got, err := New(t.Context(), Config{Bucket: "bucket", Prefix: "/namespace/"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = got.client.Close() })
		if got.bucket != "bucket" || got.prefix != "namespace" || got.client == nil {
			t.Fatalf("unexpected configuration: %+v", got)
		}
	})
}

func TestObjectKeys(t *testing.T) {
	for _, tc := range []struct {
		input, want string
	}{
		{input: "", want: ""},
		{input: "/", want: ""},
		{input: `  \tenants\acme\docs\file.txt  `, want: "tenants/acme/docs/file.txt"},
		{input: "/tenants/acme/docs/../file.txt", want: "tenants/acme/file.txt"},
		{input: "../../file.txt", want: "file.txt"},
	} {
		for _, prefix := range []string{"", "namespace"} {
			want := tc.want
			if prefix != "" {
				want = prefix + "/" + want
			}
			if got := (&GCSStorage{prefix: prefix}).key(tc.input); got != want {
				t.Errorf("prefix=%q path=%q: key=%q, want %q", prefix, tc.input, got, want)
			}
		}
	}
}

func uploadContent(r *http.Request) ([]byte, error) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return nil, fmt.Errorf("parse upload content type: %w", err)
	}
	if mediaType != "multipart/related" {
		return nil, fmt.Errorf("expected multipart upload, got %q", mediaType)
	}
	parts := multipart.NewReader(r.Body, params["boundary"])
	metadata, err := parts.NextPart()
	if err != nil {
		return nil, err
	}
	var attrs struct{ Name string }
	if err := json.NewDecoder(metadata).Decode(&attrs); err != nil {
		return nil, err
	}
	if attrs.Name != r.URL.Query().Get("name") {
		return nil, errors.New("upload metadata name differs from object name")
	}
	content, err := parts.NextPart()
	if err != nil {
		return nil, err
	}
	return io.ReadAll(content)
}

func TestUploadCompletionAndErrors(t *testing.T) {
	for _, folder := range []bool{false, true} {
		for _, denied := range []bool{false, true} {
			t.Run(fmt.Sprintf("folder=%v/denied=%v", folder, denied), func(t *testing.T) {
				var requests atomic.Int32
				st := newGCSFixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if r.Method != http.MethodPost || r.URL.Query().Get("uploadType") != "multipart" {
						t.Errorf("unexpected upload request: %s %s", r.Method, r.URL)
					}
					content, err := uploadContent(r)
					want := "payload"
					if folder {
						want = ""
					}
					if err != nil || string(content) != want {
						t.Errorf("upload content=%q, error=%v, want %q", content, err, want)
					}
					if !strings.HasPrefix(r.URL.Query().Get("name"), "namespace/") {
						t.Error("upload escaped configured namespace")
					}
					if !folder && r.URL.Query().Get("name") != "namespace/docs/file" {
						t.Errorf("unexpected upload destination: %q", r.URL.Query().Get("name"))
					}
					if denied {
						http.Error(w, "denied", http.StatusForbidden)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{}`)
				})
				var err error
				if folder {
					err = st.CreateFolder(t.Context(), "/docs/")
				} else {
					err = st.AtomicWrite(t.Context(), "/docs/file", strings.NewReader("payload"))
				}
				if denied {
					requireHTTPError(t, err, http.StatusForbidden)
				} else if err != nil {
					t.Fatal(err)
				}
				if requests.Load() != 1 {
					t.Fatalf("upload requests=%d, want 1", requests.Load())
				}
			})
		}
	}
}

func TestAtomicWriteSourceFailureDoesNotPublishPartialObject(t *testing.T) {
	var uploads atomic.Int32
	st := newGCSFixture(t, "namespace", func(w http.ResponseWriter, _ *http.Request) {
		uploads.Add(1)
		http.Error(w, "unexpected publication", http.StatusForbidden)
	})
	cause := errors.New("source read failed")
	source := io.MultiReader(strings.NewReader("partial payload"), iotest.ErrReader(cause))
	if err := st.AtomicWrite(t.Context(), "/file", source); !errors.Is(err, cause) {
		t.Fatalf("error=%v, want source failure", err)
	}
	if uploads.Load() != 0 {
		t.Fatal("failed source was uploaded instead of canceled")
	}
}

func TestMoveCopiesBeforeDeletingAndPreservesSourceOnCopyFailure(t *testing.T) {
	for _, tc := range []struct {
		name               string
		copyErr, deleteErr bool
	}{
		{name: "success"},
		{name: "copy denied", copyErr: true},
		{name: "delete denied", deleteErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := make(chan string, 4)
			st := newGCSFixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
				requests <- r.Method + " " + r.URL.Path
				if r.Method == http.MethodPost {
					if tc.copyErr {
						http.Error(w, "copy denied", http.StatusForbidden)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"done":true,"totalBytesRewritten":"7","objectSize":"7","resource":{"name":"namespace/destination"}}`)
					return
				}
				if tc.deleteErr {
					http.Error(w, "delete denied", http.StatusForbidden)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})
			err := st.Move(t.Context(), "/source", "/destination")
			if tc.copyErr || tc.deleteErr {
				requireHTTPError(t, err, http.StatusForbidden)
			} else if err != nil {
				t.Fatal(err)
			}
			want := []string{"POST /storage/v1/b/bucket/o/namespace/source/rewriteTo/b/bucket/o/namespace/destination"}
			if !tc.copyErr {
				want = append(want, "DELETE /storage/v1/b/bucket/o/namespace/source")
			}
			var got []string
			for len(requests) > 0 {
				got = append(got, <-requests)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("requests=%q, want %q", got, want)
			}
		})
	}
}

func TestDeleteAndExistsResponses(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusForbidden} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var gets, deletes atomic.Int32
			st := newGCSFixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					gets.Add(1)
				case http.MethodDelete:
					deletes.Add(1)
				default:
					t.Errorf("unexpected object request method: %s", r.Method)
				}
				if r.URL.Path != "/storage/v1/b/bucket/o/namespace/file" {
					t.Errorf("unexpected object path: %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{}`)
			})
			found, err := st.Exists(t.Context(), "/file")
			switch status {
			case http.StatusOK:
				if !found || err != nil {
					t.Fatalf("exists=%v, error=%v", found, err)
				}
			case http.StatusNotFound:
				if found || err != nil {
					t.Fatalf("missing object: exists=%v, error=%v", found, err)
				}
			default:
				if found {
					t.Fatal("denied object reported as existing")
				}
				requireHTTPError(t, err, status)
			}
			if gets.Load() != 1 || deletes.Load() != 0 {
				t.Fatal("Exists did not issue exactly one metadata GET")
			}
			err = st.Delete(t.Context(), "/file")
			if status == http.StatusOK {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				requireHTTPError(t, err, status)
			}
			if deletes.Load() != 1 || gets.Load() != 1 {
				t.Fatal("Delete did not issue exactly one DELETE")
			}
		})
	}
}

func TestListPaginationOrderingAndMetadata(t *testing.T) {
	var pages atomic.Int32
	st := newGCSFixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		if r.Method != http.MethodGet || r.URL.Query().Get("prefix") != "namespace/docs/" {
			t.Errorf("unexpected list request: %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("pageToken") {
		case "":
			_, _ = io.WriteString(w, `{"items":[{"name":"namespace/docs/z","size":"3"},{"name":"namespace/docs/","size":"0"}],"nextPageToken":"second"}`)
		case "second":
			_, _ = io.WriteString(w, `{"items":[{"name":"namespace/docs/a","size":"7","updated":"2026-01-02T03:04:05Z","timeCreated":"2026-01-01T03:04:05Z","md5Hash":"AQIDBA=="},{"name":"namespace/docs/nonempty/","size":"1"}]}`)
		default:
			t.Errorf("unexpected page token: %s", r.URL.Query().Get("pageToken"))
			_, _ = io.WriteString(w, `{}`)
		}
	})
	got, err := st.List(t.Context(), "/docs")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || pages.Load() != 2 {
		t.Fatalf("objects=%+v, pages=%d", got, pages.Load())
	}
	if paths := []string{got[0].Path, got[1].Path, got[2].Path}; !reflect.DeepEqual(paths, []string{"/docs/a", "/docs/nonempty/", "/docs/z"}) {
		t.Fatalf("unsorted or incorrect object paths: %q", paths)
	}
	created := time.Date(2026, 1, 1, 3, 4, 5, 0, time.UTC)
	if first := got[0]; first.Size != 7 || first.IsDir || first.Checksum != "01020304" || !first.CreatedAt.Equal(created) || !first.ModifiedAt.Equal(created.Add(24*time.Hour)) {
		t.Fatalf("incorrect metadata: %+v", first)
	}
}

func TestListRootAndErrors(t *testing.T) {
	for _, prefix := range []string{"", "namespace"} {
		t.Run("prefix="+prefix, func(t *testing.T) {
			st := newGCSFixture(t, prefix, func(w http.ResponseWriter, r *http.Request) {
				wantPrefix := ""
				if prefix != "" {
					wantPrefix = prefix + "/"
				}
				if r.URL.Query().Get("prefix") != wantPrefix {
					t.Errorf("prefix=%q, want %q", r.URL.Query().Get("prefix"), wantPrefix)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"items":[{"name":"`+wantPrefix+`file","size":"1"}]}`)
			})
			got, err := st.List(t.Context(), "")
			if err != nil || len(got) != 1 || got[0].Path != "/file" {
				t.Fatalf("objects=%+v, error=%v", got, err)
			}
		})
	}
	t.Run("empty result", func(t *testing.T) {
		st := newGCSFixture(t, "", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{}`)
		})
		got, err := st.List(t.Context(), "/empty/")
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("objects=%+v, error=%v", got, err)
		}
	})
	t.Run("permission denied", func(t *testing.T) {
		st := newGCSFixture(t, "", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "denied", http.StatusForbidden)
		})
		got, err := st.List(t.Context(), "/docs")
		if got != nil {
			t.Fatalf("failed list returned objects: %+v", got)
		}
		requireHTTPError(t, err, http.StatusForbidden)
	})
}

func TestOpenReturnsContentAndNilReaderOnErrors(t *testing.T) {
	st := newGCSFixture(t, "namespace", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bucket/namespace/denied" {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/bucket/namespace/file" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "content")
	})
	r, err := st.Open(t.Context(), "/file")
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(r)
	closeErr := r.Close()
	if err != nil || closeErr != nil || string(content) != "content" {
		t.Fatalf("content=%q, read error=%v, close error=%v", content, err, closeErr)
	}
	if r, err := st.Open(t.Context(), "/missing"); r != nil || !errors.Is(err, storage.ErrObjectNotExist) {
		t.Fatalf("missing reader=%v, error=%v", r, err)
	}
	r, err = st.Open(t.Context(), "/denied")
	if r != nil {
		t.Fatal("denied download returned a reader")
	}
	requireHTTPError(t, err, http.StatusForbidden)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r, err := st.Open(ctx, "/file"); r != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled reader=%v, error=%v", r, err)
	}
}
