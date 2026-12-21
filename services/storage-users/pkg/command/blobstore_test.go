package command

import (
	"strings"
	"testing"

	"github.com/opencloud-eu/opencloud/services/storage-users/pkg/config"
	"github.com/test-go/testify/require"
)

func TestLocalBlobstoreRoundTrip(t *testing.T) {
	for _, driver := range []string{"ocis", "decomposed"} {
		t.Run(driver, func(t *testing.T) {
			cfg := &config.Config{Driver: driver, Drivers: config.Drivers{Decomposed: config.DecomposedDriver{Root: t.TempDir()}}}
			bs, err := initBlobstore(cfg)
			require.NoError(t, err)
			require.NoError(t, runBlobstoreRoundTrip(bs, 64))
		})
	}
}

func Test_depathify(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		depth int
		want  string
	}{
		{
			name:  "blob id depth 4",
			path:  "61/03/ab/c3/-b08a-4556-9937-2bf3065c1202",
			depth: 4,
			want:  "6103abc3-b08a-4556-9937-2bf3065c1202",
		},
		{
			name:  "space id depth 1",
			path:  "b1/9ec764-5398-458a-8ff1-1925bd906999",
			depth: 1,
			want:  "b19ec764-5398-458a-8ff1-1925bd906999",
		},
		{
			name:  "depth 0 is a no-op",
			path:  "abcd-1234",
			depth: 0,
			want:  "abcd-1234",
		},
		{
			name:  "fewer segments than depth leaves remainder intact",
			path:  "ab/cd",
			depth: 4,
			want:  "abcd",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := depathify(tt.path, tt.depth)
			if got != tt.want {
				t.Errorf("depathify(%q, %d) = %q, want %q", tt.path, tt.depth, got, tt.want)
			}
		})
	}
}

func Test_parseBlobPath(t *testing.T) {
	tests := []struct {
		name        string
		path        string
		wantSpaceID string
		wantBlobID  string
		wantErr     bool
	}{
		{
			// s3ng: <spaceID>/<pathified_blobID>
			name:        "s3ng format",
			path:        "b19ec764-5398-458a-8ff1-1925bd906999/61/03/ab/c3/-b08a-4556-9937-2bf3065c1202",
			wantSpaceID: "b19ec764-5398-458a-8ff1-1925bd906999",
			wantBlobID:  "6103abc3-b08a-4556-9937-2bf3065c1202",
		},
		{
			// ocis: …/spaces/<pathified_spaceID>/blobs/<pathified_blobID>
			name:        "ocis filesystem format",
			path:        "/var/lib/ocis/storage/users/spaces/b1/9ec764-5398-458a-8ff1-1925bd906999/blobs/61/03/ab/c3/-b08a-4556-9937-2bf3065c1202",
			wantSpaceID: "b19ec764-5398-458a-8ff1-1925bd906999",
			wantBlobID:  "6103abc3-b08a-4556-9937-2bf3065c1202",
		},
		{
			name:    "ocis format missing /blobs/ segment",
			path:    "/var/lib/ocis/storage/users/spaces/b1/9ec764-5398-458a-8ff1-1925bd906999/noblobs/61/03/ab/c3",
			wantErr: true,
		},
		{
			name:    "s3ng format missing blob id (no slash after spaceID)",
			path:    "b19ec764-5398-458a-8ff1-1925bd906999",
			wantErr: true,
		},
		{
			name:    "empty path",
			path:    "",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotSpaceID, gotBlobID, err := parseBlobPath(tt.path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseBlobPath(%q) error = %v, wantErr %v", tt.path, err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if gotSpaceID != tt.wantSpaceID {
				t.Errorf("parseBlobPath(%q) spaceID = %q, want %q", tt.path, gotSpaceID, tt.wantSpaceID)
			}
			if gotBlobID != tt.wantBlobID {
				t.Errorf("parseBlobPath(%q) blobID = %q, want %q", tt.path, gotBlobID, tt.wantBlobID)
			}
		})
	}
}

func TestInitBlobstoreValidatesSSEC(t *testing.T) {
	for _, driver := range []string{"s3ng", "decomposeds3"} {
		t.Run(driver, func(t *testing.T) {
			cfg := &config.Config{Driver: driver}
			cfg.Drivers.DecomposedS3 = config.DecomposedS3Driver{Endpoint: "https://localhost:9000", Region: "us-east-1", Bucket: "bucket", AccessKey: "ak", SecretKey: "sk", SSECKey: "invalid-secret!"}
			_, err := initBlobstore(cfg)
			if err == nil || !strings.Contains(err.Error(), "SSE-C") {
				t.Fatalf("CLI ignored invalid SSE-C key: %v", err)
			}
			if strings.Contains(err.Error(), cfg.Drivers.DecomposedS3.SSECKey) {
				t.Fatal("error exposes key")
			}
			cfg.Drivers.DecomposedS3.SSECKey = ""
			if _, err := initBlobstore(cfg); err != nil {
				t.Fatal(err)
			}
		})
	}
}
