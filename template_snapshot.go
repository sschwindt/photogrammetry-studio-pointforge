package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const templateSnapshotName = "template-photo-snapshot.txt"

type templatePhotoStamp struct {
	Size     int64
	Modified int64
	Device   uint64
	FileID   uint64
	Changed  int64
	Content  string
}

func templatePhotoSnapshot(ctx context.Context, root string, files []templateInputImage) (string, error) {
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode(root); err != nil {
		return "", err
	}
	for _, image := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !filepath.IsLocal(image.Relative) || image.Relative == "." {
			return "", fmt.Errorf("invalid source photo path %q", image.Relative)
		}
		stamp, err := readTemplatePhotoStamp(filepath.Join(root, filepath.FromSlash(image.Relative)))
		if err != nil {
			return "", fmt.Errorf("check source photo %q: %w", image.Relative, err)
		}
		if err := encoder.Encode(struct {
			Image templateInputImage
			Stamp templatePhotoStamp
		}{image, stamp}); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("v1 %x\n", digest.Sum(nil)), nil
}

func readTemplatePhotoStamp(path string) (templatePhotoStamp, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return templatePhotoStamp{}, err
	}
	if !info.Mode().IsRegular() {
		return templatePhotoStamp{}, errors.New("expected a regular source photo")
	}
	return platformTemplatePhotoStamp(path, info)
}

func photoStampFromInfo(info fs.FileInfo) templatePhotoStamp {
	return templatePhotoStamp{Size: info.Size(), Modified: info.ModTime().UnixNano()}
}

// Filesystems without a durable file ID or change timestamp need a content
// hash to distinguish edits with the same length and modification time.
func hashTemplatePhoto(file *os.File, stamp templatePhotoStamp) (templatePhotoStamp, error) {
	hash := sha256.New()
	written, err := io.Copy(hash, file)
	if err != nil {
		return templatePhotoStamp{}, err
	}
	if written != stamp.Size {
		return templatePhotoStamp{}, errors.New("source photo changed while hashing")
	}
	stamp.Content = fmt.Sprintf("%x", hash.Sum(nil))
	return stamp, nil
}

func checkTemplatePhotoSnapshot(project, snapshot string) (bool, error) {
	saved, err := os.ReadFile(filepath.Join(project, templateSnapshotName))
	if err == nil {
		if string(saved) != snapshot {
			return false, errors.New("source photos changed since this job started; create a new template job to use the current files")
		}
		return true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	// An older ODM cache does not identify which version of its source photos
	// it used. Adopting today's files would certify cached results incorrectly.
	if _, err := os.Lstat(filepath.Join(project, "odm")); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return false, err
		}
		return false, errors.New("this template job's existing ODM cache predates photo verification; create a new template job")
	}
	return false, nil
}

func saveTemplatePhotoSnapshot(project, snapshot string) error {
	temp, err := os.CreateTemp(project, ".template-photo-snapshot-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.WriteString(snapshot); err != nil {
		temp.Close()
		return err
	}
	sum := sha256.Sum256([]byte(snapshot))
	return persistTemplateODMInput(temp, filepath.Join(project, templateSnapshotName), sum[:])
}

func safeTemplatePhotoPath(path string, info fs.FileInfo) (*os.File, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Size() != info.Size() || !actual.ModTime().Equal(info.ModTime()) {
		file.Close()
		return nil, errors.New("source photo changed while reading its file identity")
	}
	return file, nil
}
