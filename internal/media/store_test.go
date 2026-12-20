package media

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestStoreSaveResolveAndTraversalProtection(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	meta, err := store.SaveBytes([]byte("png-data"), "image/png", "")
	if err != nil {
		t.Fatalf("SaveBytes: %v", err)
	}
	if meta.MimeType != "image/png" || meta.Size != 8 {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	got, err := store.Resolve(meta.ID)
	if err != nil {
		t.Fatalf("Resolve(%s): %v", meta.ID, err)
	}
	if got.Path != meta.Path {
		t.Fatalf("path mismatch: got %q want %q", got.Path, meta.Path)
	}

	// Resolving with uppercase ID or extension suffix works cleanly.
	gotWithExt, err := store.Resolve(meta.ID + ".png")
	if err != nil || gotWithExt.ID != meta.ID {
		t.Fatalf("Resolve with extension failed: %+v %v", gotWithExt, err)
	}

	f, openedMeta, err := store.Open(meta.ID)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	raw, _ := io.ReadAll(f)
	_ = f.Close()
	if string(raw) != "png-data" || openedMeta.MimeType != "image/png" {
		t.Fatalf("Open mismatch: %q %+v", string(raw), openedMeta)
	}

	// Ignore leftover .tmp files with matching prefix.
	_ = os.WriteFile(filepath.Join(store.Dir(), "deadbeefdeadbeefdeadbeefdeadbeef.png.tmp"), []byte("partial"), 0600)
	if _, err := store.Resolve("deadbeefdeadbeefdeadbeefdeadbeef"); err == nil {
		t.Fatalf("expected .tmp file ignored by Resolve")
	}

	for _, bad := range []string{"../etc/passwd", "../../secret", "not-a-hex-id", "", "0123456789abcdef/../../x"} {
		if _, err := store.Resolve(bad); err == nil {
			t.Fatalf("expected Resolve(%q) to fail", bad)
		}
	}

	// Prune older than 1 hour keeps fresh file, then backdate mtime and prune.
	if n := store.PruneOlderThan(time.Hour); n != 0 {
		t.Fatalf("expected 0 pruned, got %d", n)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(meta.Path, old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	if n := store.PruneOlderThan(time.Hour); n != 1 {
		t.Fatalf("expected 1 pruned, got %d", n)
	}
	if _, err := store.Resolve(meta.ID); err == nil {
		t.Fatalf("expected pruned file to be gone")
	}
}

func TestStoreSizeLimitAndMimeAllowlist(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	if _, err := store.saveReaderWithLimit(bytes.NewReader(bytes.Repeat([]byte("a"), 20)), "image/png", "", 10); err == nil {
		t.Fatalf("expected saveReaderWithLimit to reject oversized payload")
	}
	// Ensure rejected temp file was cleaned up.
	entries, _ := os.ReadDir(store.Dir())
	if len(entries) != 0 {
		t.Fatalf("expected empty store dir after rejected write, got %d entries", len(entries))
	}

	if ext := ExtForMimeType("audio/wav; charset=binary", ""); ext != ".wav" {
		t.Fatalf("ExtForMimeType audio/wav = %q", ext)
	}
	if ext := ExtForMimeType("video/quicktime", ""); ext != ".mov" {
		t.Fatalf("ExtForMimeType video/quicktime = %q", ext)
	}
	if ext := ExtForMimeType("application/octet-stream", ".exe"); ext != ".bin" {
		t.Fatalf("expected unsafe fallback ext .exe mapped to .bin, got %q", ext)
	}
	if ext := ExtForMimeType("application/octet-stream", "webp"); ext != ".webp" {
		t.Fatalf("expected safe fallback ext webp -> .webp, got %q", ext)
	}

	// Empty base dir fails closed.
	if _, err := NewStore("  "); err == nil {
		t.Fatalf("expected empty baseDir rejected")
	}
}

func TestStoreConcurrentWritesAndReads(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload := bytes.Repeat([]byte{byte('a' + (i % 26))}, 32)
			meta, err := store.SaveBytes(payload, "audio/mpeg", "")
			if err != nil {
				errs <- err
				return
			}
			f, _, err := store.Open(meta.ID)
			if err != nil {
				errs <- err
				return
			}
			got, _ := io.ReadAll(f)
			_ = f.Close()
			if !bytes.Equal(got, payload) {
				errs <- os.ErrInvalid
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent store error: %v", err)
	}
}

func TestStoreSaveReaderAndMimeTypeForExt(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	meta, err := store.SaveReader(bytes.NewReader([]byte("WAV")), "application/octet-stream", "wav")
	if err != nil {
		t.Fatalf("SaveReader: %v", err)
	}
	if meta.MimeType != "audio/wav" || filepath.Ext(meta.Path) != ".wav" || meta.Size != 3 {
		t.Fatalf("SaveReader unexpected meta: %+v", meta)
	}
	if _, err := (*Store)(nil).SaveReader(bytes.NewReader([]byte("x")), "image/png", ""); err == nil {
		t.Fatalf("expected nil store rejected")
	}

	cases := map[string]string{
		"png": "image/png", ".jpg": "image/jpeg", "jpeg": "image/jpeg",
		"webp": "image/webp", "gif": "image/gif", "mp3": "audio/mpeg",
		"wav": "audio/wav", "ogg": "audio/ogg", "opus": "audio/ogg",
		"aac": "audio/aac", "m4a": "audio/mp4", "flac": "audio/flac",
		"pcm": "audio/pcm", "mp4": "video/mp4", "webm": "video/webm",
		"mov": "video/quicktime", "xyz": "application/octet-stream",
	}
	for ext, want := range cases {
		if got := MimeTypeForExt(ext); got != want {
			t.Errorf("MimeTypeForExt(%q) = %q, want %q", ext, got, want)
		}
	}
}
