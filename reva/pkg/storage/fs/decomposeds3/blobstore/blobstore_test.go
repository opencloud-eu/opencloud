// SPDX-License-Identifier: Apache-2.0

package blobstore

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSSECHeaders(t *testing.T) {
	source := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(source, []byte("blob"), 0600); err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	for _, tc := range []struct{ name, key string }{{"unset", ""}, {"SSE-C", key}} {
		t.Run(tc.name, func(t *testing.T) {
			opts := Options{DisableMultipart: true, SendContentMd5: true}
			if tc.key != "" {
				if _, err := New("http://s3.example.com", "us-east-1", "bucket", "ak", "sk", tc.key, opts); err == nil {
					t.Fatal("accepted an HTTP endpoint with SSE-C enabled")
				}
			}
			bs, err := New("https://s3.example.com", "us-east-1", "bucket", "ak", "sk", tc.key, opts)
			if err != nil {
				t.Fatal(err)
			}
			methods := map[string]int{}
			// Intercept SDK requests to check Reva's option wiring without a
			// network server or emulating multipart behavior owned by the SDK.
			bs.client, err = minio.New("s3.example.com", &minio.Options{
				Region: "us-east-1", Secure: true,
				Creds: credentials.NewStaticV4("ak", "sk", ""),
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					methods[r.Method]++
					if r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Key") != tc.key {
						t.Errorf("%s request has the wrong customer key", r.Method)
					}
					algorithm := ""
					if tc.key != "" {
						algorithm = "AES256"
					}
					if r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Algorithm") != algorithm {
						t.Errorf("%s request has the wrong encryption algorithm", r.Method)
					}
					if r.Body != nil {
						defer r.Body.Close()
						if _, err := io.Copy(io.Discard, r.Body); err != nil {
							return nil, err
						}
					}
					headers := http.Header{}
					headers.Set("Content-Length", "4")
					headers.Set("ETag", `"etag"`)
					headers.Set("Last-Modified", "Mon, 26 Oct 2026 12:00:00 GMT")
					return &http.Response{StatusCode: http.StatusOK, Header: headers,
						ContentLength: 4, Body: io.NopCloser(strings.NewReader("blob")), Request: r}, nil
				}),
			})
			if err != nil {
				t.Fatal(err)
			}
			n := &node.Node{BaseNode: node.BaseNode{SpaceID: "space"}, BlobID: "blob", Blobsize: 4}
			if err := bs.Upload(n, source, ""); err != nil {
				t.Fatalf("Upload: %v", err)
			}
			if err := bs.UploadFromReader(n, strings.NewReader("blob"), 4); err != nil {
				t.Fatalf("UploadFromReader: %v", err)
			}
			reader, err := bs.Download(n)
			if err != nil {
				t.Fatalf("Download: %v", err)
			}
			defer reader.Close()
			if _, err := io.Copy(io.Discard, reader); err != nil {
				t.Fatal(err)
			}
			if methods[http.MethodPut] != 2 || methods[http.MethodHead] != 1 || methods[http.MethodGet] != 1 {
				t.Fatalf("unexpected requests: %v", methods)
			}
		})
	}
}

func TestListAndDeleteOmitSSECHeaders(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	bs, err := New("https://s3.example.com", "us-east-1", "bucket", "ak", "sk", key, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var deleted bool
	bs.client, err = minio.New("s3.example.com", &minio.Options{
		Region: "us-east-1", Secure: true,
		Creds: credentials.NewStaticV4("ak", "sk", ""),
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			for name := range r.Header {
				if strings.HasPrefix(strings.ToLower(name), "x-amz-server-side-encryption-customer-") {
					t.Errorf("%s unexpectedly sent %s", r.Method, name)
				}
			}
			resp := &http.Response{Request: r, Header: http.Header{}, Body: http.NoBody}
			switch r.Method {
			case http.MethodGet:
				const listing = "<ListBucketResult><Contents><Key>space/blob</Key></Contents></ListBucketResult>"
				resp.StatusCode = http.StatusOK
				resp.Body = io.NopCloser(strings.NewReader(listing))
				resp.ContentLength = int64(len(listing))
			case http.MethodDelete:
				deleted = true
				resp.StatusCode = http.StatusNoContent
			default:
				t.Errorf("unexpected method %s", r.Method)
				resp.StatusCode = http.StatusBadRequest
			}
			return resp, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	blobs, err := bs.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(blobs) != 1 || blobs[0].SpaceID != "space" || blobs[0].BlobID != "blob" {
		t.Fatalf("unexpected listing: %v", blobs)
	}
	if err := bs.Delete(blobs[0]); err != nil {
		t.Fatal(err)
	}
	if !deleted {
		t.Fatal("Delete did not send a DELETE request")
	}
}

// Uploads larger than the part size go through the multipart API of the SDK.
// Every request of it must carry the SSE-C key: S3 needs it to create the
// upload, to store each part and to complete the object.
func TestSSECHeadersMultipart(t *testing.T) {
	const partSize = 5 << 20 // the smallest part size S3 accepts
	data := bytes.Repeat([]byte{1}, partSize+1)
	source := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	bs, err := New("https://s3.example.com", "us-east-1", "bucket", "ak", "sk", key, Options{PartSize: partSize})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	requests := map[string]int{}
	bs.client, err = minio.New("s3.example.com", &minio.Options{
		Region: "us-east-1", Secure: true,
		Creds: credentials.NewStaticV4("ak", "sk", ""),
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			query := r.URL.Query()
			var kind, body string
			switch {
			case r.Method == http.MethodPost && query.Has("uploads"):
				kind = "create"
				body = "<InitiateMultipartUploadResult><Bucket>bucket</Bucket><Key>" + strings.TrimPrefix(r.URL.Path, "/bucket/") + "</Key><UploadId>upload</UploadId></InitiateMultipartUploadResult>"
			case r.Method == http.MethodPut && query.Has("partNumber"):
				kind = "part"
			case r.Method == http.MethodPost && query.Get("uploadId") == "upload":
				kind = "complete"
				body = `<CompleteMultipartUploadResult><Bucket>bucket</Bucket><Key>` + strings.TrimPrefix(r.URL.Path, "/bucket/") + `</Key><ETag>"etag"</ETag></CompleteMultipartUploadResult>`
			default:
				kind = r.Method + " " + r.URL.RawQuery
				t.Errorf("unexpected request %s %s", r.Method, r.URL)
			}
			mu.Lock()
			requests[kind]++
			mu.Unlock()
			if r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Key") != key ||
				r.Header.Get("X-Amz-Server-Side-Encryption-Customer-Algorithm") != "AES256" {
				t.Errorf("%s request misses the SSE-C headers", kind)
			}
			if r.Body != nil {
				defer r.Body.Close()
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					return nil, err
				}
			}
			headers := http.Header{}
			headers.Set("ETag", `"etag"`)
			return &http.Response{StatusCode: http.StatusOK, Header: headers,
				ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	n := &node.Node{BaseNode: node.BaseNode{SpaceID: "space"}, BlobID: "blob", Blobsize: int64(len(data))}
	// a file can be read at an offset, a plain reader only in sequence:
	// the SDK uploads the parts differently for each
	if err := bs.Upload(n, source, ""); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if err := bs.UploadFromReader(n, io.MultiReader(bytes.NewReader(data)), int64(len(data))); err != nil {
		t.Fatalf("UploadFromReader: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests["create"] != 2 || requests["part"] != 4 || requests["complete"] != 2 {
		t.Fatalf("unexpected requests: %v", requests)
	}
}
