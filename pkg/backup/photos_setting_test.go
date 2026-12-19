package backup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

func TestPhotosSetting(t *testing.T) {
	s := t.TempDir()
	if d, err := PhotosDir(s); d != "" || err != nil {
		t.Fatalf("absent: got %q, %v", d, err)
	}
	if err := SetPhotosDir(s, "/p"); err != nil {
		t.Fatal(err)
	}
	if d, err := PhotosDir(s); d != "/p" || err != nil {
		t.Fatalf("set: got %q, %v", d, err)
	}
	st, err := os.Stat(PhotosPath(s))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if err := RemovePhotosSetting(s); err != nil {
		t.Fatal(err)
	}
	if d, err := PhotosDir(s); d != "" || err != nil {
		t.Fatalf("removed: got %q, %v", d, err)
	}
	if err := RemovePhotosSetting(s); err != nil {
		t.Errorf("removing an absent setting: %v", err)
	}
	for _, bad := range []string{"relative", "  \n", ""} {
		if err := os.WriteFile(PhotosPath(s), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := PhotosDir(s); err == nil {
			t.Errorf("content %q: want an error", bad)
		}
	}
}

func TestRunCopiesPhotosWhenSet(t *testing.T) {
	fixture := storetest.Build(t)
	// The fixture's image is deliberately absent from disk; make it present.
	img := filepath.Join(fixture, "Message", filepath.FromSlash(storetest.MissingFile))
	if err := os.MkdirAll(filepath.Dir(img), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img, []byte("pixels"), 0o600); err != nil {
		t.Fatal(err)
	}

	off := openTemp(t)
	rep := runOnce(t, off, fixture, nil)
	if rep.PhotosCopied != 0 {
		t.Errorf("setting off: PhotosCopied = %d", rep.PhotosCopied)
	}
	if n := off.count(t, `SELECT photos_copied FROM backup_runs WHERE run_id = ?`, rep.RunID); n != 0 {
		t.Errorf("setting off: photos_copied = %d", n)
	}
	if n := off.count(t, `SELECT count(*) FROM messages WHERE photo_copy_path IS NOT NULL`); n != 0 {
		t.Errorf("setting off: %d rows have a photo copy path", n)
	}

	on := openTemp(t)
	onDir := filepath.Join(t.TempDir(), "pics")
	on.CopyPhotosTo(onDir)
	rep = runOnce(t, on, fixture, nil)
	if rep.PhotosCopied != 1 {
		t.Errorf("setting on: PhotosCopied = %d", rep.PhotosCopied)
	}
	if n := on.count(t, `SELECT photos_copied FROM backup_runs WHERE run_id = ?`, rep.RunID); n != 1 {
		t.Errorf("setting on: photos_copied = %d", n)
	}
	if n := on.count(t, `SELECT count(*) FROM messages WHERE photo_copy_path IS NOT NULL`); n != 1 {
		t.Errorf("setting on: %d rows have a photo copy path, want 1", n)
	}
}
