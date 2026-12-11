package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func photoCaptureTime(path string) time.Time {
	file, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer file.Close()
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return jpegCaptureTime(file)
	case ".tif", ".tiff":
		return tiffCaptureTime(file)
	default:
		return time.Time{}
	}
}

func jpegCaptureTime(file io.Reader) time.Time {
	reader := bufio.NewReader(io.LimitReader(file, 1<<20))
	var marker [2]byte
	if _, err := io.ReadFull(reader, marker[:]); err != nil || marker != [2]byte{0xff, 0xd8} {
		return time.Time{}
	}
	for {
		prefix, err := reader.ReadByte()
		if err != nil || prefix != 0xff {
			return time.Time{}
		}
		kind, err := reader.ReadByte()
		for err == nil && kind == 0xff {
			kind, err = reader.ReadByte()
		}
		if err != nil || kind == 0xda || kind == 0xd9 {
			return time.Time{}
		}
		if kind == 0x01 || kind >= 0xd0 && kind <= 0xd7 {
			continue
		}
		if _, err := io.ReadFull(reader, marker[:]); err != nil {
			return time.Time{}
		}
		length := int(binary.BigEndian.Uint16(marker[:])) - 2
		if length < 0 {
			return time.Time{}
		}
		if kind != 0xe1 {
			if _, err := reader.Discard(length); err != nil {
				return time.Time{}
			}
			continue
		}
		app1 := make([]byte, length)
		if _, err := io.ReadFull(reader, app1); err != nil {
			return time.Time{}
		}
		if bytes.HasPrefix(app1, []byte("Exif\x00\x00")) {
			if capture := tiffCaptureTime(bytes.NewReader(app1[6:])); !capture.IsZero() {
				return capture
			}
		}
	}
}

type exifDirectory struct {
	original time.Time
	modified time.Time
	nested   uint32
}

func tiffCaptureTime(input io.ReaderAt) time.Time {
	var header [8]byte
	if _, err := input.ReadAt(header[:], 0); err != nil {
		return time.Time{}
	}
	var order binary.ByteOrder
	switch string(header[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return time.Time{}
	}
	if order.Uint16(header[2:4]) != 42 {
		return time.Time{}
	}
	root := loadExifDirectory(input, order, order.Uint32(header[4:]))
	if root.nested != 0 {
		if exif := loadExifDirectory(input, order, root.nested); !exif.original.IsZero() {
			return exif.original
		}
	}
	if !root.original.IsZero() {
		return root.original
	}
	return root.modified
}

func loadExifDirectory(input io.ReaderAt, order binary.ByteOrder, offset uint32) exifDirectory {
	var out exifDirectory
	if offset < 8 {
		return out
	}
	var countBytes [2]byte
	if _, err := input.ReadAt(countBytes[:], int64(offset)); err != nil {
		return out
	}
	count := int(order.Uint16(countBytes[:]))
	if count > 4096 {
		return out
	}
	entries := make([]byte, count*12)
	if _, err := input.ReadAt(entries, int64(offset)+2); err != nil {
		return out
	}
	for start := 0; start < len(entries); start += 12 {
		entry := entries[start : start+12]
		tag := order.Uint16(entry[:2])
		typ := order.Uint16(entry[2:4])
		n := order.Uint32(entry[4:8])
		value := order.Uint32(entry[8:12])
		if tag == 0x8769 && typ == 4 && n == 1 {
			out.nested = value
		}
		if (tag != 0x0132 && tag != 0x9003) || typ != 2 || n < 19 || n > 64 {
			continue
		}
		var date [64]byte
		if _, err := input.ReadAt(date[:n], int64(value)); err != nil {
			continue
		}
		when, err := time.Parse("2006:01:02 15:04:05", strings.TrimRight(string(date[:n]), "\x00 "))
		if err != nil {
			continue
		}
		if tag == 0x9003 {
			out.original = when
		} else {
			out.modified = when
		}
	}
	return out
}
