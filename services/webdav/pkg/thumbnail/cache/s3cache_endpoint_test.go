package cache

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestS3CacheEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, host string
		secure, valid        bool
	}{
		{"https URL", "https://s3.example.com", "s3.example.com", true, true},
		{"http URL", "http://minio:9000", "minio:9000", false, true},
		{"trailing slash", "https://s3.example.com/", "s3.example.com", true, true},
		{"bare host uses HTTPS", "s3.example.com:9000", "s3.example.com:9000", true, true},
		{"path", "https://s3.example.com/bucket", "", false, false},
		{"other scheme", "ftp://s3.example.com", "", false, false},
		{"user info", "https://user@s3.example.com", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewS3Cache(*BuildS3CacheConfig("bucket", "us-east-1", tc.endpoint, "ak", "sk", ""))
			if (c.initErr == nil) != tc.valid {
				t.Fatalf("unexpected validation result: %v", c.initErr)
			}
			if !tc.valid {
				return
			}
			if c.config.Endpoint != tc.host || c.config.Secure != tc.secure {
				t.Fatalf("got endpoint %q, secure %t, want %q, %t", c.config.Endpoint, c.config.Secure, tc.host, tc.secure)
			}
		})
	}
}

// Before the endpoint was parsed, an http:// endpoint failed: the client was
// always created for HTTPS, and minio refuses a scheme that contradicts it.
func TestS3CacheOverHTTP(t *testing.T) {
	var mu sync.Mutex
	var data []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("ETag", `"etag"`)
		w.Header().Set("Last-Modified", "Mon, 26 Oct 2026 12:00:00 GMT")
		switch r.Method {
		case http.MethodPut:
			// without TLS, minio signs the payload as an aws-chunked stream
			body, err := readAWSChunked(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			data = body
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, "preview.jpg", time.Time{}, bytes.NewReader(data))
		case http.MethodHead:
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		default:
			t.Errorf("unexpected S3 method %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c, err := NewThumbnailCache("s3", "", BuildS3CacheConfig("test-bucket", "us-east-1", srv.URL, "ak", "sk", ""))
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("thumbnail-data")
	if err := c.Put("preview.jpg", want); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get("preview.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("round trip returned %q", got)
	}
}

// readAWSChunked decodes a body of "<hex size>;chunk-signature=...\r\n<data>\r\n"
// chunks, ending with a chunk of size 0.
func readAWSChunked(r io.Reader) ([]byte, error) {
	br := bufio.NewReader(r)
	var out []byte
	for {
		header, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		sizeHex, _, _ := strings.Cut(strings.TrimSpace(header), ";")
		size, err := strconv.ParseInt(sizeHex, 16, 64)
		if err != nil {
			return nil, err
		}
		if size == 0 {
			return out, nil
		}
		chunk := make([]byte, size+2) // the data and its trailing \r\n
		if _, err := io.ReadFull(br, chunk); err != nil {
			return nil, err
		}
		out = append(out, chunk[:size]...)
	}
}
