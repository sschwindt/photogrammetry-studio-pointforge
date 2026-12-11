package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

var plyScalarSizes = [...]int64{0, 1, 1, 2, 2, 4, 4, 4, 8}

func verifyPLYOutput(ctx context.Context, path, required string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	defer file.Close()
	if err := validatePLYPayload(ctx, file, required); err != nil {
		return fmt.Errorf("validate %s: %w", filepath.Base(path), err)
	}
	return nil
}

func validatePLYPayload(ctx context.Context, file *os.File, required string) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("expected a regular PLY file")
	}
	reader := measurementPLYReader{data: bufio.NewReaderSize(file, 64*1024)}
	elements, err := reader.header(math.MaxInt)
	if err != nil {
		return err
	}
	var vertices, faces int
	for _, element := range elements {
		if element.count > 0 && len(element.properties) == 0 {
			return fmt.Errorf("PLY element %q has no properties", element.name)
		}
		switch element.name {
		case "vertex":
			axes := make(map[string]bool)
			for _, prop := range element.properties {
				if prop.countType == 0 {
					axes[prop.name] = true
				}
			}
			if axes["x"] && axes["y"] && axes["z"] {
				vertices = element.count
			}
		case "face":
			for _, prop := range element.properties {
				if isPLYFaceIndices(prop) {
					faces = element.count
					break
				}
			}
		}
	}
	if vertices == 0 || required == "face" && (vertices < 3 || faces == 0) {
		return fmt.Errorf("missing required PLY %s data", required)
	}
	position, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	remaining := info.Size() - position + int64(reader.data.Buffered())
	for _, element := range elements {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := validatePLYElement(ctx, file, &reader, element, &remaining); err != nil {
			return fmt.Errorf("PLY %s data: %w", element.name, err)
		}
	}
	return ctx.Err()
}

func isPLYFaceIndices(prop measurementPLYProperty) bool {
	return prop.countType != 0 && prop.valueType <= plyUint32 &&
		(prop.name == "vertex_indices" || prop.name == "vertex_index")
}

func validatePLYElement(ctx context.Context, file *os.File, reader *measurementPLYReader, element measurementPLYElement, remaining *int64) error {
	var width int64
	fixed := reader.ascii == nil
	for _, prop := range element.properties {
		fixed = fixed && prop.countType == 0
		width += plyScalarSizes[prop.valueType]
	}
	if fixed && width != 0 {
		// Native point clouds can have hundreds of millions of fixed-size
		// records. Check their length without reading every coordinate.
		if int64(element.count) > *remaining/width {
			return io.ErrUnexpectedEOF
		}
		size := int64(element.count) * width
		if _, err := file.Seek(size-int64(reader.data.Buffered()), io.SeekCurrent); err != nil {
			return err
		}
		reader.data.Reset(file)
		*remaining -= size
		return nil
	}
	for row := range element.count {
		if row%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		for _, prop := range element.properties {
			count := int64(1)
			if prop.countType != 0 {
				n, err := reader.number(prop.countType)
				if err != nil {
					return err
				}
				if math.IsNaN(n) || n < 0 || n > math.MaxUint32 || math.Trunc(n) != n ||
					(element.name == "face" && isPLYFaceIndices(prop) && n < 3) {
					return fmt.Errorf("invalid length for list %q", prop.name)
				}
				count = int64(n)
				*remaining -= plyScalarSizes[prop.countType]
			}
			if reader.ascii == nil {
				size := count * plyScalarSizes[prop.valueType]
				if size > *remaining {
					return io.ErrUnexpectedEOF
				}
				// Skip small native face records with the existing buffer.
				// Seek across large lists to keep reads and memory bounded.
				if size <= int64(reader.data.Size()) {
					if _, err := reader.data.Discard(int(size)); err != nil {
						return err
					}
				} else {
					if _, err := file.Seek(size-int64(reader.data.Buffered()), io.SeekCurrent); err != nil {
						return err
					}
					reader.data.Reset(file)
				}
				*remaining -= size
				continue
			}
			for index := range count {
				if index%4096 == 0 {
					if err := ctx.Err(); err != nil {
						return err
					}
				}
				if _, err := reader.number(prop.valueType); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
