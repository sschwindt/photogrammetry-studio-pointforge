package main

import (
	"io/fs"
	"syscall"
)

func platformTemplatePhotoStamp(path string, info fs.FileInfo) (templatePhotoStamp, error) {
	stamp := photoStampFromInfo(info)
	stat := info.Sys().(*syscall.Stat_t)
	stamp.Device, stamp.FileID, stamp.Changed = uint64(stat.Dev), stat.Ino, stat.Ctimespec.Nano()
	if stamp.FileID != 0 && stamp.Changed != 0 {
		return stamp, nil
	}
	file, err := safeTemplatePhotoPath(path, info)
	if err != nil {
		return templatePhotoStamp{}, err
	}
	defer file.Close()
	return hashTemplatePhoto(file, stamp)
}
