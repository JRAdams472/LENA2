package fdcimport

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// ArchiveInfo describes the operator-supplied zip file.
type ArchiveInfo struct {
	Path     string
	SHA256   string // hex digest of the zip file bytes
	Bytes    int64  // compressed zip size
	JSONName string // name of the single member inside
}

// InspectArchive hashes the zip file and validates its shape. Hashing the
// compressed bytes (not the payload) is deliberate: the digest identifies
// the exact operator-supplied artifact for batch identity.
func InspectArchive(path string) (*ArchiveInfo, error) {
	h := sha256.New()
	f, err := os.Open(path) //nolint:gosec // operator-supplied archive path is the tool's input
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	size, err := io.Copy(h, f)
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("hash archive: %w", err)
	}

	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	defer func() { _ = zr.Close() }()
	if len(zr.File) != 1 {
		return nil, fmt.Errorf("expected exactly one file in archive, got %d", len(zr.File))
	}
	return &ArchiveInfo{
		Path:     path,
		SHA256:   hex.EncodeToString(h.Sum(nil)),
		Bytes:    size,
		JSONName: zr.File[0].Name,
	}, nil
}

// OpenJSONStream opens the single JSON member of the archive for streaming.
// The caller must close the returned reader.
func OpenJSONStream(path string) (io.ReadCloser, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		_ = zr.Close()
		return nil, err
	}
	return &zipStream{rc: rc, zr: zr}, nil
}

type zipStream struct {
	rc io.ReadCloser
	zr *zip.ReadCloser
}

func (z *zipStream) Read(p []byte) (int, error) { return z.rc.Read(p) }
func (z *zipStream) Close() error {
	_ = z.rc.Close()
	return z.zr.Close()
}

// StreamRows invokes fn once per top-level array element of an FDC JSON
// document, decoding one element at a time. rowIndex passed to fn is
// 1-based and counts archive position — it is the resume/forensics key.
// Returning an error from fn aborts the stream.
func StreamRows(r io.Reader, fn func(rowIndex int64, raw json.RawMessage) error) error {
	dec := json.NewDecoder(r)
	if _, err := dec.Token(); err != nil {
		return fmt.Errorf("read open token: %w", err)
	}
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("read root key: %w", err)
	}
	if _, ok := tok.(string); !ok {
		return fmt.Errorf("expected root key string, got %v", tok)
	}
	tok, err = dec.Token()
	if err != nil {
		return fmt.Errorf("read array open: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return fmt.Errorf("expected root array, got %v", tok)
	}
	var n int64
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return fmt.Errorf("decode element %d: %w", n+1, err)
		}
		n++
		if err := fn(n, raw); err != nil {
			return err
		}
	}
	return nil
}
