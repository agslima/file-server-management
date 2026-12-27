package s3

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestAppendListPage(t *testing.T) {
	st := S3Storage{prefix: "root"}
	modified := time.Unix(123, 0).UTC()
	out := st.appendListPage(nil, &s3.ListObjectsV2Output{
		CommonPrefixes: []types.CommonPrefix{{}, {Prefix: aws.String("root/docs/")}},
		Contents: []types.Object{
			{},
			{Key: aws.String("root/docs/"), Size: aws.Int64(0)},
			{Key: aws.String("root/empty"), Size: aws.Int64(0)},
		},
	})
	out = st.appendListPage(out, &s3.ListObjectsV2Output{
		Contents: []types.Object{{
			Key: aws.String("root/report"), Size: aws.Int64(7), LastModified: &modified,
			Owner: &types.Owner{DisplayName: aws.String("owner")}, ETag: aws.String(`"abc"`),
		}},
	})
	if len(out) != 3 || out[0].Path != "/docs" || !out[0].IsDir || out[1].Path != "/empty" || out[1].IsDir {
		t.Fatalf("unexpected listing: %+v", out)
	}
	file := out[2]
	if file.Path != "/report" || file.Size != 7 || file.Owner != "owner" || file.Checksum != "abc" ||
		!file.ModifiedAt.Equal(modified) || !file.CreatedAt.Equal(modified) {
		t.Fatalf("unexpected file metadata: %+v", file)
	}
}
