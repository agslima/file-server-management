package gcs

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"
)

func TestExistsDistinguishesDenialFromAbsence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/missing") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	client, err := storage.NewClient(t.Context(), option.WithEndpoint(server.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	st := GCSStorage{client: client, bucket: "bucket"}
	if found, err := st.Exists(t.Context(), "missing"); found || err != nil {
		t.Fatalf("missing: %v %v", found, err)
	}
	if found, err := st.Exists(t.Context(), "denied"); found || err == nil {
		t.Fatalf("denied: %v %v", found, err)
	}
}
