package s3

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestExistsDistinguishesDenialFromAbsence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bucket/missing" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	client := s3.New(s3.Options{Region: "us-east-1", Credentials: aws.AnonymousCredentials{}, BaseEndpoint: aws.String(server.URL), UsePathStyle: true})
	st := S3Storage{client: client, bucket: "bucket"}
	if found, err := st.Exists(t.Context(), "missing"); found || err != nil {
		t.Fatalf("missing: %v %v", found, err)
	}
	if found, err := st.Exists(t.Context(), "denied"); found || err == nil {
		t.Fatalf("denied: %v %v", found, err)
	}
}
