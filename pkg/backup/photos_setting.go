package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// PhotosFile is the file in the state directory that turns photo copying on. Its content is the
// absolute path of the folder photos are copied into. Photos are copied by every backup run while it
// exists, which includes every run of the hourly job: its launcher passes no flags.
const PhotosFile = "backup-photos"

// PhotosPath is PhotosFile's path in stateDir.
func PhotosPath(stateDir string) string { return filepath.Join(stateDir, PhotosFile) }

// PhotosDir returns the folder photos are copied into, or "" when the setting file does not exist.
// It errors when the file is empty or does not hold an absolute path.
func PhotosDir(stateDir string) (string, error) {
	data, err := os.ReadFile(PhotosPath(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read photos setting: %w", err)
	}
	dir := strings.TrimSpace(string(data))
	if dir == "" || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("photos setting %s does not hold an absolute path", PhotosPath(stateDir))
	}
	return dir, nil
}

// SetPhotosDir turns photo copying on, into dir.
func SetPhotosDir(stateDir, dir string) error {
	if err := os.WriteFile(PhotosPath(stateDir), []byte(dir+"\n"), 0o600); err != nil {
		return fmt.Errorf("write photos setting: %w", err)
	}
	return nil
}

// RemovePhotosSetting turns photo copying off. It deletes no photo, and is not an error when the
// setting is already off.
func RemovePhotosSetting(stateDir string) error {
	if err := os.Remove(PhotosPath(stateDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove photos setting: %w", err)
	}
	return nil
}

// CopyPhotosTo makes Run copy photos into dir; "" (the default) copies none.
func (b *Backup) CopyPhotosTo(dir string) { b.photosDir = dir }
