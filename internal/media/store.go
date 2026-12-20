package media

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	MaxStoredMediaBytes int64 = 128 << 20 // 128 MiB per artifact
)

var mediaIDPattern = regexp.MustCompile(`^[a-f0-9]{16,64}$`)

// FileMeta describes a managed media artifact saved under ~/.lapwing/media/.
type FileMeta struct {
	ID        string `json:"id"`
	Filename  string `json:"filename"`
	Path      string `json:"path"`
	MimeType  string `json:"mime_type"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

// Store manages short-lived generated media files strictly inside a controlled directory.
type Store struct {
	dir string
}

func NewStore(baseDataDir string) (*Store, error) {
	if strings.TrimSpace(baseDataDir) == "" {
		return nil, errors.New("media store base directory is required")
	}
	dir := filepath.Join(baseDataDir, "media")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create media directory: %w", err)
	}
	_ = os.Chmod(dir, 0700)
	return &Store{dir: dir}, nil
}

func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

func newMediaID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func ExtForMimeType(mimeType, fallbackExt string) string {
	mt := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch mt {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return ".wav"
	case "audio/ogg", "audio/opus":
		return ".ogg"
	case "audio/aac":
		return ".aac"
	case "audio/mp4":
		return ".m4a"
	case "audio/flac":
		return ".flac"
	case "audio/pcm", "audio/l16":
		return ".pcm"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "video/quicktime":
		return ".mov"
	}
	fb := strings.ToLower(strings.TrimSpace(fallbackExt))
	if fb != "" {
		if !strings.HasPrefix(fb, ".") {
			fb = "." + fb
		}
		switch fb {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".mp3", ".wav", ".ogg", ".opus", ".aac", ".m4a", ".flac", ".pcm", ".mp4", ".webm", ".mov":
			return fb
		}
	}
	return ".bin"
}

func MimeTypeForExt(ext string) string {
	switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), ".")) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	case "mp3":
		return "audio/mpeg"
	case "wav":
		return "audio/wav"
	case "ogg", "opus":
		return "audio/ogg"
	case "aac":
		return "audio/aac"
	case "m4a":
		return "audio/mp4"
	case "flac":
		return "audio/flac"
	case "pcm":
		return "audio/pcm"
	case "mp4":
		return "video/mp4"
	case "webm":
		return "video/webm"
	case "mov":
		return "video/quicktime"
	default:
		return "application/octet-stream"
	}
}

func (s *Store) safePath(filename string) (string, error) {
	if s == nil || s.dir == "" {
		return "", errors.New("media store not initialized")
	}
	clean := filepath.Clean(filename)
	if clean == "." || clean == ".." || filepath.Base(clean) != clean {
		return "", errors.New("invalid media filename")
	}
	full := filepath.Join(s.dir, clean)
	rel, err := filepath.Rel(s.dir, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("media path escapes store directory")
	}
	return full, nil
}

func (s *Store) SaveBytes(data []byte, mimeType, fallbackExt string) (*FileMeta, error) {
	if int64(len(data)) > MaxStoredMediaBytes {
		return nil, fmt.Errorf("media exceeds max size (%d bytes)", MaxStoredMediaBytes)
	}
	return s.saveReaderWithLimit(bytes.NewReader(data), mimeType, fallbackExt, MaxStoredMediaBytes)
}

// SaveReader persists a media stream safely to <dir>/<uuid>.<ext>.
func (s *Store) SaveReader(r io.Reader, mimeType, fallbackExt string) (*FileMeta, error) {
	return s.saveReaderWithLimit(r, mimeType, fallbackExt, MaxStoredMediaBytes)
}

func (s *Store) saveReaderWithLimit(r io.Reader, mimeType, fallbackExt string, maxBytes int64) (*FileMeta, error) {
	if s == nil || s.dir == "" {
		return nil, errors.New("media store not initialized")
	}
	id, err := newMediaID()
	if err != nil {
		return nil, err
	}
	ext := ExtForMimeType(mimeType, fallbackExt)
	filename := id + ext
	fullPath, err := s.safePath(filename)
	if err != nil {
		return nil, err
	}
	tmpPath := fullPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return nil, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(r, maxBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return nil, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, closeErr
	}
	if n > maxBytes {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("media exceeds max size (%d bytes)", maxBytes)
	}
	if err := os.Rename(tmpPath, fullPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	// Always normalize stored MIME type from our strict media extension allowlist
	// so attacker/upstream-supplied text/html or image/svg+xml can never execute
	// on the local gateway origin.
	safeMime := MimeTypeForExt(ext)
	return &FileMeta{
		ID:        id,
		Filename:  filename,
		Path:      fullPath,
		MimeType:  safeMime,
		Size:      n,
		CreatedAt: time.Now().Unix(),
	}, nil
}

// Resolve locates a stored media file strictly by its hex media ID (never arbitrary paths).
func (s *Store) Resolve(mediaID string) (*FileMeta, error) {
	if s == nil || s.dir == "" {
		return nil, errors.New("media store not initialized")
	}
	id := strings.ToLower(strings.TrimSpace(mediaID))
	// Strip optional extension if caller passed <id>.<ext>.
	if dot := strings.IndexByte(id, '.'); dot > 0 {
		id = id[:dot]
	}
	if !mediaIDPattern.MatchString(id) {
		return nil, os.ErrNotExist
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	prefix := id + "."
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, prefix) && !strings.HasSuffix(name, ".tmp") {
			full, pathErr := s.safePath(name)
			if pathErr != nil {
				continue
			}
			info, statErr := entry.Info()
			if statErr != nil {
				continue
			}
			ext := filepath.Ext(name)
			return &FileMeta{
				ID:        id,
				Filename:  name,
				Path:      full,
				MimeType:  MimeTypeForExt(ext),
				Size:      info.Size(),
				CreatedAt: info.ModTime().Unix(),
			}, nil
		}
	}
	return nil, os.ErrNotExist
}

// Open opens a stored media file safely by media ID.
func (s *Store) Open(mediaID string) (*os.File, *FileMeta, error) {
	meta, err := s.Resolve(mediaID)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(meta.Path)
	if err != nil {
		return nil, nil, err
	}
	return f, meta, nil
}

// PruneOlderThan removes managed media files older than maxAge.
func (s *Store) PruneOlderThan(maxAge time.Duration) int {
	if s == nil || s.dir == "" || maxAge <= 0 {
		return 0
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if full, pErr := s.safePath(entry.Name()); pErr == nil {
				if os.Remove(full) == nil {
					removed++
				}
			}
		}
	}
	return removed
}
