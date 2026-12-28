package upload

import (
	"bytes"
	"context"
	"net/http"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/netproxy"
)

func newOSSClient(grant drive.OSSCredentials, client *http.Client) *oss.Client {
	cfg := oss.LoadDefaultConfig().
		WithEndpoint(grant.Endpoint).
		WithCredentialsProvider(credentials.NewStaticCredentialsProvider(grant.AccessKeyID, grant.AccessKeySecret, grant.SecurityToken)).
		// The grant names no region, which the V4 signer needs.
		WithSignatureVersion(oss.SignatureVersionV1).
		WithUseCName(grant.CName == "true").
		WithHttpClient(client)
	return oss.NewClient(cfg)
}

// PutBytes sends a small object under an existing grant, outside the upload queue.
// The caller must confirm that PikPak has finished processing the file.
func PutBytes(ctx context.Context, grant drive.OSSCredentials, data []byte) error {
	// The signed PUT can carry a roaming credential. Never replay it elsewhere.
	client := *netproxy.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	_, err := newOSSClient(grant, &client).PutObject(ctx, &oss.PutObjectRequest{
		Bucket:        oss.Ptr(grant.Bucket),
		Key:           oss.Ptr(grant.Key),
		Body:          bytes.NewReader(data),
		ContentLength: oss.Ptr(int64(len(data))),
	})
	return err
}
