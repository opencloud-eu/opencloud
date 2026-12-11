// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package fakes3 is an S3 server in memory for tests, with the requests the S3 blobstore
// sends: put, get, head, delete, copy and list of objects in path style. It checks no
// signatures.
package fakes3

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Server is a fake S3 server.
type Server struct {
	*httptest.Server
	mu      sync.Mutex
	objects map[string][]byte
}

// New starts a fake S3 server. Close it when done.
func New() *Server {
	s := &Server{objects: map[string][]byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// Keys lists the keys of all objects in the bucket, sorted.
func (s *Server) Keys(bucket string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := []string{}
	for k := range s.objects {
		if b, key, ok := strings.Cut(k, "/"); ok && b == bucket {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// Object returns the content of an object.
func (s *Server) Object(bucket, key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[bucket+"/"+key]
	return b, ok
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	full := bucket + "/" + key
	switch {
	case key == "" && r.Method == http.MethodGet && r.URL.Query().Has("location"):
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`)
	case key == "" && r.Method == http.MethodGet:
		s.list(w, r, bucket)
	case key == "" && (r.Method == http.MethodHead || r.Method == http.MethodPut):
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut && r.Header.Get("x-amz-copy-source") != "":
		s.copy(w, r, full)
	case r.Method == http.MethodPut:
		s.put(w, r, full)
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		s.get(w, r, full)
	case r.Method == http.MethodDelete:
		s.mu.Lock()
		delete(s.objects, full)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "not implemented by fakes3", http.StatusNotImplemented)
	}
}

func notFound(w http.ResponseWriter, key string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusNotFound)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message><Key>%s</Key></Error>`, key)
}

func etag(b []byte) string {
	return fmt.Sprintf(`"%x"`, len(b))
}

func (s *Server) put(w http.ResponseWriter, r *http.Request, full string) {
	body, err := readBody(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.objects[full] = body
	s.mu.Unlock()
	w.Header().Set("ETag", etag(body))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) copy(w http.ResponseWriter, r *http.Request, full string) {
	src, err := url.PathUnescape(strings.TrimPrefix(r.Header.Get("x-amz-copy-source"), "/"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	src, _, _ = strings.Cut(src, "?")
	s.mu.Lock()
	b, ok := s.objects[src]
	if ok {
		s.objects[full] = append([]byte(nil), b...)
	}
	s.mu.Unlock()
	if !ok {
		notFound(w, src)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><CopyObjectResult><LastModified>%s</LastModified><ETag>%s</ETag></CopyObjectResult>`,
		time.Now().UTC().Format(time.RFC3339), etag(b))
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, full string) {
	s.mu.Lock()
	b, ok := s.objects[full]
	s.mu.Unlock()
	if !ok {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		notFound(w, full)
		return
	}
	w.Header().Set("ETag", etag(b))
	w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Accept-Ranges", "bytes")
	start, end := 0, len(b)
	if rg := r.Header.Get("Range"); rg != "" && len(b) > 0 {
		from, to, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
		if from == "" {
			n, _ := strconv.Atoi(to)
			start = max(len(b)-n, 0)
		} else {
			start, _ = strconv.Atoi(from)
			if to != "" {
				e, _ := strconv.Atoi(to)
				end = min(e+1, len(b))
			}
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(b)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	}
	if r.Method == http.MethodGet {
		_, _ = w.Write(b[start:end])
	}
}

type listResult struct {
	XMLName     xml.Name `xml:"ListBucketResult"`
	Name        string
	Prefix      string
	KeyCount    int
	MaxKeys     int
	IsTruncated bool
	Contents    []listEntry
}

type listEntry struct {
	Key          string
	LastModified string
	ETag         string
	Size         int
	StorageClass string
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, bucket string) {
	prefix := r.URL.Query().Get("prefix")
	res := listResult{Name: bucket, Prefix: prefix, MaxKeys: 1000}
	s.mu.Lock()
	for k, b := range s.objects {
		bk, key, _ := strings.Cut(k, "/")
		if bk != bucket || !strings.HasPrefix(key, prefix) {
			continue
		}
		res.Contents = append(res.Contents, listEntry{Key: key, LastModified: time.Now().UTC().Format(time.RFC3339), ETag: etag(b), Size: len(b), StorageClass: "STANDARD"})
	}
	s.mu.Unlock()
	sort.Slice(res.Contents, func(i, j int) bool { return res.Contents[i].Key < res.Contents[j].Key })
	res.KeyCount = len(res.Contents)
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(res)
}

// readBody returns the payload of a put, decoding the chunks of a streaming upload
func readBody(r *http.Request) ([]byte, error) {
	if !strings.HasPrefix(r.Header.Get("x-amz-content-sha256"), "STREAMING-") &&
		!strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
		return io.ReadAll(r.Body)
	}
	var out bytes.Buffer
	br := bufio.NewReader(r.Body)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("fakes3: reading chunk header: %w", err)
		}
		sizeHex, _, _ := strings.Cut(strings.TrimRight(line, "\r\n"), ";")
		size, err := strconv.ParseInt(sizeHex, 16, 64)
		if err != nil {
			return nil, fmt.Errorf("fakes3: chunk size %q: %w", sizeHex, err)
		}
		if size == 0 {
			// trailers and the final line are of no interest
			_, _ = io.Copy(io.Discard, br)
			return out.Bytes(), nil
		}
		if _, err := io.CopyN(&out, br, size); err != nil {
			return nil, fmt.Errorf("fakes3: chunk data: %w", err)
		}
		if _, err := br.Discard(2); err != nil {
			return nil, fmt.Errorf("fakes3: chunk end: %w", err)
		}
	}
}
