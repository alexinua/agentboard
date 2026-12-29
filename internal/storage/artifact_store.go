package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrArtifactTooLarge = errors.New("artifact exceeds maximum allowed size")

// ArtifactStore abstracts content-addressed blob persistence (local volume or S3/R2).
type ArtifactStore interface {
	Put(ctx context.Context, projectID uuid.UUID, r io.Reader, maxBytes int64) (storageURI string, sha256Hex string, sizeBytes int64, err error)
	Open(ctx context.Context, storageURI string) (io.ReadCloser, error)
}

// Deleter is optionally implemented by stores that can remove unreferenced blobs
// (used when a personal vault file is deleted).
type Deleter interface {
	Delete(ctx context.Context, storageURI string) error
}

// LocalVolumeStore persists content-addressed blobs under a local directory.
type LocalVolumeStore struct {
	baseDir string
}

func NewLocalVolumeStore(baseDir string) (*LocalVolumeStore, error) {
	abs, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve artifact dir: %w", err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("create artifact dir: %w", err)
	}
	return &LocalVolumeStore{baseDir: abs}, nil
}

func (s *LocalVolumeStore) Put(_ context.Context, projectID uuid.UUID, r io.Reader, maxBytes int64) (string, string, int64, error) {
	if maxBytes <= 0 {
		maxBytes = 50 * 1024 * 1024
	}
	projDir := filepath.Join(s.baseDir, projectID.String())
	if err := os.MkdirAll(projDir, 0o750); err != nil {
		return "", "", 0, fmt.Errorf("create project artifact dir: %w", err)
	}

	tmp, err := os.CreateTemp(projDir, "upload-*")
	if err != nil {
		return "", "", 0, fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(r, maxBytes+1)
	written, err := io.Copy(io.MultiWriter(tmp, hasher), limited)
	if err != nil {
		return "", "", 0, fmt.Errorf("write artifact: %w", err)
	}
	if written > maxBytes {
		return "", "", 0, ErrArtifactTooLarge
	}
	if err := tmp.Close(); err != nil {
		return "", "", 0, fmt.Errorf("close temp file: %w", err)
	}

	sum := hex.EncodeToString(hasher.Sum(nil))
	shardDir := filepath.Join(projDir, sum[:2])
	if err := os.MkdirAll(shardDir, 0o750); err != nil {
		return "", "", 0, fmt.Errorf("create shard dir: %w", err)
	}
	finalPath := filepath.Join(shardDir, sum)
	if _, err := os.Stat(finalPath); errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(tmpPath, finalPath); err != nil {
			return "", "", 0, fmt.Errorf("commit artifact: %w", err)
		}
		cleanup = false
	} else {
		_ = os.Remove(tmpPath)
		cleanup = false
	}

	rel := filepath.ToSlash(filepath.Join(projectID.String(), sum[:2], sum))
	return "local://" + rel, sum, written, nil
}

func (s *LocalVolumeStore) Open(_ context.Context, storageURI string) (io.ReadCloser, error) {
	if !strings.HasPrefix(storageURI, "local://") {
		return nil, fmt.Errorf("unsupported storage uri scheme: %s", storageURI)
	}
	rel := strings.TrimPrefix(storageURI, "local://")
	clean := filepath.Clean(filepath.FromSlash(rel))
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return nil, errors.New("invalid artifact path")
	}
	full := filepath.Join(s.baseDir, clean)
	if !strings.HasPrefix(full, s.baseDir+string(filepath.Separator)) {
		return nil, errors.New("artifact path escapes base directory")
	}
	return os.Open(full)
}

// Delete removes a local blob. Missing files are not an error.
func (s *LocalVolumeStore) Delete(_ context.Context, storageURI string) error {
	if !strings.HasPrefix(storageURI, "local://") {
		return fmt.Errorf("unsupported storage uri scheme: %s", storageURI)
	}
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(storageURI, "local://")))
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return errors.New("invalid artifact path")
	}
	full := filepath.Join(s.baseDir, clean)
	if !strings.HasPrefix(full, s.baseDir+string(filepath.Separator)) {
		return errors.New("artifact path escapes base directory")
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// S3CompatibleStore persists blobs to S3/Cloudflare R2/MinIO using AWS SigV4
// over stdlib net/http (zero heavy SDK dependencies).
type S3CompatibleStore struct {
	endpoint   string
	region     string
	bucket     string
	accessKey  string
	secretKey  string
	httpClient *http.Client
}

func NewS3CompatibleStore(endpoint, region, bucket, accessKey, secretKey string) (*S3CompatibleStore, error) {
	if endpoint == "" || bucket == "" || accessKey == "" || secretKey == "" {
		return nil, errors.New("s3 storage requires endpoint, bucket, access key, and secret key")
	}
	if region == "" {
		region = "auto"
	}
	return &S3CompatibleStore{
		endpoint:   strings.TrimRight(endpoint, "/"),
		region:     region,
		bucket:     bucket,
		accessKey:  accessKey,
		secretKey:  secretKey,
		httpClient: &http.Client{Timeout: 60 * time.Second},
	}, nil
}

func (s *S3CompatibleStore) Put(ctx context.Context, projectID uuid.UUID, r io.Reader, maxBytes int64) (string, string, int64, error) {
	if maxBytes <= 0 {
		maxBytes = 50 * 1024 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return "", "", 0, fmt.Errorf("read artifact payload: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return "", "", 0, ErrArtifactTooLarge
	}
	sumBytes := sha256.Sum256(data)
	sum := hex.EncodeToString(sumBytes[:])
	key := fmt.Sprintf("%s/%s/%s", projectID.String(), sum[:2], sum)
	targetURL := fmt.Sprintf("%s/%s/%s", s.endpoint, s.bucket, key)

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, bytes.NewReader(data))
	if err != nil {
		return "", "", 0, fmt.Errorf("build s3 PUT request: %w", err)
	}
	req.ContentLength = int64(len(data))
	s.signSigV4(req, sum)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", "", 0, fmt.Errorf("s3 PUT failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", "", 0, fmt.Errorf("s3 PUT status %d: %s", resp.StatusCode, string(body))
	}
	return "s3://" + s.bucket + "/" + key, sum, int64(len(data)), nil
}

func (s *S3CompatibleStore) Open(ctx context.Context, storageURI string) (io.ReadCloser, error) {
	prefix := "s3://" + s.bucket + "/"
	if !strings.HasPrefix(storageURI, prefix) {
		return nil, fmt.Errorf("unsupported s3 uri: %s", storageURI)
	}
	key := strings.TrimPrefix(storageURI, prefix)
	targetURL := fmt.Sprintf("%s/%s/%s", s.endpoint, s.bucket, key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build s3 GET request: %w", err)
	}
	emptyHash := sha256.Sum256(nil)
	s.signSigV4(req, hex.EncodeToString(emptyHash[:]))

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("s3 GET failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("s3 GET status %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (s *S3CompatibleStore) signSigV4(req *http.Request, payloadHash string) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	host := req.URL.Host
	req.Header.Set("Host", host)

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := url.Values{}.Encode()
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"

	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalReq))

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(crHash[:]),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+s.secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, s.region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.accessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}
