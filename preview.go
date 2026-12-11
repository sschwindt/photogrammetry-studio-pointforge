package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

type pointPreview struct {
	Positions []float64  `json:"positions"`
	Colors    []int      `json:"colors"`
	Origin    [3]float64 `json:"origin"`
	Count     int        `json:"count"`
	Total     int        `json:"total"`
}

func readPreview(ctx context.Context, path string) (pointPreview, error) {
	const maxPreviewPoints = 24_000
	file, err := os.Open(path)
	if err != nil {
		return pointPreview{}, err
	}
	defer file.Close()
	reader := measurementPLYReader{data: bufio.NewReaderSize(file, 32<<10)}
	elements, err := reader.header(math.MaxInt)
	if err != nil {
		return pointPreview{}, err
	}
	if len(elements) == 0 || elements[0].name != "vertex" || elements[0].count < 1 {
		return pointPreview{}, errors.New("expected a PLY whose first data element contains vertices")
	}
	vertex := elements[0]
	columns := [6]int{-1, -1, -1, -1, -1, -1}
	sizes := [...]int64{0, 1, 1, 2, 2, 4, 4, 4, 8}
	var stride int64
	for i, property := range vertex.properties {
		if property.countType != 0 {
			return pointPreview{}, errors.New("PLY preview expects fixed-width vertex properties")
		}
		stride += sizes[property.valueType]
		switch property.name {
		case "x":
			columns[0] = i
		case "y":
			columns[1] = i
		case "z":
			columns[2] = i
		case "red", "r", "diffuse_red":
			columns[3] = i
		case "green", "g", "diffuse_green":
			columns[4] = i
		case "blue", "b", "diffuse_blue":
			columns[5] = i
		}
	}
	if columns[0] < 0 || columns[1] < 0 || columns[2] < 0 || stride > 4096 {
		return pointPreview{}, errors.New("PLY preview needs x, y and z vertex coordinates and records up to 4096 bytes")
	}
	limit := min(vertex.count, maxPreviewPoints)
	preview := pointPreview{
		Positions: make([]float64, 0, limit*3), Colors: []int{}, Total: vertex.count,
	}
	if columns[3] >= 0 && columns[4] >= 0 && columns[5] >= 0 {
		preview.Colors = make([]int, 0, limit*3)
	}
	if reader.order == nil {
		// Text PLY cannot be sampled by byte offset without indexing. Bound the
		// work to a prefix and return the full header count for the UI.
		const maxTextRows = 120_000
		maxRows := min(vertex.count, maxTextRows)
		step := max(1, (maxRows+limit-1)/limit)
		for i := range maxRows {
			if i%256 == 0 && ctx.Err() != nil {
				return pointPreview{}, ctx.Err()
			}
			if err := preview.readVertex(&reader, vertex, columns, i%step == 0); err != nil {
				return pointPreview{}, err
			}
		}
	} else {
		here, err := file.Seek(0, io.SeekCurrent)
		if err != nil {
			return pointPreview{}, err
		}
		start := here - int64(reader.data.Buffered())
		info, err := file.Stat()
		if err != nil {
			return pointPreview{}, err
		}
		if int64(vertex.count) > (info.Size()-start)/stride {
			return pointPreview{}, errors.New("PLY vertex data ends before the declared count")
		}
		// Sample contiguous windows spread over the file. The seek count stays
		// bounded even when the dense cloud contains hundreds of millions of points.
		const blockSize = 64
		blocks := (limit + blockSize - 1) / blockSize
		for block := range blocks {
			if err := ctx.Err(); err != nil {
				return pointPreview{}, err
			}
			rows := min(blockSize, limit-block*blockSize)
			index := int64(block * blockSize)
			if limit < vertex.count {
				excess := int64(vertex.count - limit)
				divisor := int64(max(1, blocks-1))
				index += excess/divisor*int64(block) + excess%divisor*int64(block)/divisor
			}
			section := io.NewSectionReader(file, start+index*stride, int64(rows)*stride)
			reader.data.Reset(section)
			for range rows {
				if err := preview.readVertex(&reader, vertex, columns, true); err != nil {
					return pointPreview{}, err
				}
			}
		}
	}
	if preview.Count == 0 {
		return pointPreview{}, errors.New("the PLY sample contains no finite points")
	}
	return preview, nil
}

func (p *pointPreview) readVertex(reader *measurementPLYReader, vertex measurementPLYElement, columns [6]int, keep bool) error {
	var values [6]float64
	for i, property := range vertex.properties {
		value, err := reader.number(property.valueType)
		if err != nil {
			return fmt.Errorf("read PLY vertex: %w", err)
		}
		if keep {
			for k, column := range columns {
				if column == i {
					values[k] = value
				}
			}
		}
	}
	if !keep {
		return nil
	}
	for _, value := range values[:3] {
		if !measurementFinite(value) {
			return nil
		}
	}
	if p.Count == 0 {
		copy(p.Origin[:], values[:3])
	}
	var centered [3]float64
	for i := range centered {
		centered[i] = values[i] - p.Origin[i]
		if !measurementFinite(centered[i]) {
			return nil
		}
	}
	p.Positions = append(p.Positions, centered[:]...)
	if cap(p.Colors) > 0 {
		for channel, column := range columns[3:] {
			value := values[channel+3]
			switch vertex.properties[column].valueType {
			case plyFloat32, plyFloat64:
				if value >= 0 && value <= 1 {
					value *= 255
				}
			case plyUint16:
				value /= 257
			}
			if !measurementFinite(value) {
				value = 0
			}
			p.Colors = append(p.Colors, int(math.Round(max(0, min(255, value)))))
		}
	}
	p.Count++
	return nil
}
