// Package cas defines content-addressed build artifacts shared by the stores and the build cache.
package cas

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"sort"
	"time"
)

// Targets an artifact can be built for. Publish artifacts carry the bridge only.
const (
	TargetPreview = "preview"
	TargetVerify  = "verify"
	TargetPublish = "publish"
	TargetExport  = "export"
)

// ErrNotFound reports a missing artifact.
var ErrNotFound = errors.New("cas: artifact not found")

// Artifact is an immutable, gzip-compressed HTML document addressed by its build key.
type Artifact struct {
	Hash      string
	Target    string
	HTMLGzip  []byte
	Bytes     int // Uncompressed size.
	CreatedAt time.Time
	Pinned    bool
}

// digest hashes fields with length prefixes so no two field lists collide.
func digest(fields ...string) string {
	h := sha256.New()
	var size [8]byte
	for _, field := range fields {
		binary.BigEndian.PutUint64(size[:], uint64(len(field)))
		h.Write(size[:])
		io.WriteString(h, field)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SourceHash identifies a version's source: sorted React files, or the legacy HTML when there are none.
func SourceHash(files map[string]string, code string) string {
	if len(files) == 0 {
		return digest("code", code)
	}
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	fields := make([]string, 0, 1+2*len(paths))
	fields = append(fields, "files")
	for _, path := range paths {
		fields = append(fields, path, files[path])
	}
	return digest(fields...)
}

// BuildKey is sha256(engine ‖ toolchain ‖ target ‖ source) with unambiguous field encoding.
func BuildKey(engine, toolchainID, target, sourceHash string) string {
	return digest("build/v1", engine, toolchainID, target, sourceHash)
}

// Digest exposes the length-prefixed hash for callers that fingerprint other inputs.
func Digest(fields ...string) string { return digest(fields...) }

// New compresses html into an artifact.
func New(hash, target string, html []byte, pinned bool) (Artifact, error) {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return Artifact{}, err
	}
	if _, err := w.Write(html); err != nil {
		return Artifact{}, err
	}
	if err := w.Close(); err != nil {
		return Artifact{}, err
	}
	return Artifact{Hash: hash, Target: target, HTMLGzip: buf.Bytes(), Bytes: len(html),
		CreatedAt: time.Now().UTC(), Pinned: pinned}, nil
}

// HTML decompresses the document.
func (a Artifact) HTML() ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(a.HTMLGzip))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out := make([]byte, 0, a.Bytes)
	buf := bytes.NewBuffer(out)
	if _, err := io.Copy(buf, r); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
