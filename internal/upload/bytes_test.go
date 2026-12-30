package upload

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tonyflux/pkp/internal/drive"
)

func TestPutBytesStoresExactBodyWithSTS(t *testing.T) {
	data := []byte("{\"version\":1,\"pikpakUserId\":\"user-真实\"}")
	for _, cname := range []string{"false", "true"} {
		t.Run(cname, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(body, data) || r.ContentLength != int64(len(data)) || r.Method != http.MethodPut || r.URL.Path != "/bucket/object" {
					t.Errorf("PUT %s: length=%d body=%q err=%v", r.URL.Path, r.ContentLength, body, err)
				}
				if !strings.HasPrefix(r.Header.Get("Authorization"), "OSS test:") || r.Header.Get("X-Oss-Security-Token") != "sts-token" {
					t.Errorf("wrong OSS signature or STS token: %v", r.Header)
				}
				w.Header().Set("ETag", `"stored"`)
			}))
			defer server.Close()
			err := PutBytes(context.Background(), drive.OSSCredentials{
				Endpoint: server.URL, Bucket: "bucket", Key: "object", CName: cname,
				AccessKeyID: "test", AccessKeySecret: "secret", SecurityToken: "sts-token",
			}, data)
			if err != nil || requests != 1 {
				t.Fatalf("requests=%d err=%v", requests, err)
			}
		})
	}
}

func TestPutBytesDoesNotForwardCredential(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("redirect received a private upload")
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	grant := drive.OSSCredentials{Endpoint: source.URL, Bucket: "bucket", Key: "login", AccessKeyID: "test", AccessKeySecret: "secret"}
	if err := PutBytes(t.Context(), grant, []byte("credential")); err == nil {
		t.Fatal("redirect reported success")
	}
}

func TestPutBytesPreservesErrorsAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>grant refused</Message></Error>`)
	}))
	defer server.Close()
	grant := drive.OSSCredentials{Endpoint: server.URL, Bucket: "bucket", Key: "object", AccessKeyID: "test", AccessKeySecret: "secret"}
	if err := PutBytes(context.Background(), grant, []byte("data")); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Fatalf("OSS failure lost: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := PutBytes(ctx, grant, []byte("data")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestPutBytesUsesSharedProxy(t *testing.T) {
	stored := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/object" {
			t.Errorf("CName PUT path = %q", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		stored <- string(body)
		w.Header().Set("ETag", `"stored"`)
	}))
	defer server.Close()
	proxy := manualProxy(t)
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	host := net.JoinHostPort("oss.bytes.test", port)
	proxy.Route(host, server.Listener.Addr().String())
	proxy.Route("bucket."+host, server.Listener.Addr().String())
	grant := drive.OSSCredentials{Endpoint: "http://" + host, Bucket: "bucket", Key: "object", CName: "true", AccessKeyID: "test", AccessKeySecret: "secret"}
	if err := PutBytes(context.Background(), grant, []byte("through proxy")); err != nil {
		t.Fatal(err)
	}
	if got := <-stored; got != "through proxy" {
		t.Fatalf("stored %q", got)
	}
	if len(proxy.Seen()) == 0 {
		t.Fatal("upload bypassed proxy")
	}
}
