package main

import (
	"io/fs"
	"syscall"
	"unsafe"
)

var getFileInformationByHandleEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFileInformationByHandleEx")

func platformTemplatePhotoStamp(path string, info fs.FileInfo) (templatePhotoStamp, error) {
	file, err := safeTemplatePhotoPath(path, info)
	if err != nil {
		return templatePhotoStamp{}, err
	}
	defer file.Close()
	stamp := photoStampFromInfo(info)
	var identity syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &identity); err != nil {
		return hashTemplatePhoto(file, stamp)
	}
	stamp.Device = uint64(identity.VolumeSerialNumber)
	stamp.FileID = uint64(identity.FileIndexHigh)<<32 | uint64(identity.FileIndexLow)
	// FILE_BASIC_INFO.ChangeTime, unlike LastWriteTime, changes when an
	// application's writes restore the old LastWriteTime afterward.
	var basic struct {
		CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
		FileAttributes, Reserved                                uint32
	}
	const fileBasicInfo = 0
	result, _, _ := getFileInformationByHandleEx.Call(file.Fd(), fileBasicInfo, uintptr(unsafe.Pointer(&basic)), unsafe.Sizeof(basic))
	if result != 0 {
		stamp.Changed = basic.ChangeTime
	}
	if stamp.FileID != 0 && stamp.Changed != 0 {
		return stamp, nil
	}
	return hashTemplatePhoto(file, stamp)
}
