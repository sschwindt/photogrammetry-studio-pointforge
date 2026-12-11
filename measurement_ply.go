package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxMeasurementVertices = 4_000_000
	maxMeasurementFaces    = 8_000_000
)

type measurementPLYType uint8

const (
	plyInt8 measurementPLYType = iota + 1
	plyUint8
	plyInt16
	plyUint16
	plyInt32
	plyUint32
	plyFloat32
	plyFloat64
)

type measurementPLYProperty struct {
	name      string
	valueType measurementPLYType
	countType measurementPLYType
}

type measurementPLYElement struct {
	name       string
	count      int
	properties []measurementPLYProperty
}

type measurementPLYReader struct {
	data  *bufio.Reader
	order binary.ByteOrder
	ascii *bufio.Scanner
	buf   [8]byte
}

func readMeasurementPLY(ctx context.Context, path string) (measurementMesh, error) {
	if err := ctx.Err(); err != nil {
		return measurementMesh{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return measurementMesh{}, err
	}
	defer f.Close()
	reader := measurementPLYReader{data: bufio.NewReaderSize(f, 32768)}
	elements, err := reader.header(maxMeasurementFaces)
	if err != nil {
		return measurementMesh{}, err
	}
	var vertexCount, faceCount int
	for _, element := range elements {
		switch element.name {
		case "vertex":
			vertexCount = element.count
		case "face":
			faceCount = element.count
		}
	}
	if vertexCount < 3 || faceCount == 0 {
		return measurementMesh{}, fmt.Errorf("use a surface PLY with vertices and triangle faces")
	}
	if vertexCount > maxMeasurementVertices || faceCount > maxMeasurementFaces {
		return measurementMesh{}, fmt.Errorf("measurement supports at most %d vertices and %d faces; simplify the mesh first", maxMeasurementVertices, maxMeasurementFaces)
	}
	mesh := measurementMesh{vertices: make([]meshPoint, vertexCount), faces: make([]meshTriangle, faceCount)}
	for _, element := range elements {
		if err := reader.element(ctx, element, &mesh); err != nil {
			return measurementMesh{}, err
		}
	}
	return mesh, nil
}

func (r *measurementPLYReader) header(maxRows int) ([]measurementPLYElement, error) {
	first, err := r.data.ReadSlice('\n')
	if err != nil || strings.TrimSpace(string(first)) != "ply" {
		return nil, fmt.Errorf("mesh must be a PLY file")
	}
	fmtLine, err := r.data.ReadSlice('\n')
	format := strings.Fields(string(fmtLine))
	if err != nil || len(format) != 3 || format[0] != "format" || format[2] != "1.0" {
		return nil, fmt.Errorf("expected PLY version 1.0 format")
	}
	switch format[1] {
	case "ascii":
		r.ascii = bufio.NewScanner(r.data)
		r.ascii.Split(bufio.ScanWords)
	case "binary_little_endian":
		r.order = binary.LittleEndian
	case "binary_big_endian":
		r.order = binary.BigEndian
	default:
		return nil, fmt.Errorf("unsupported PLY data format %q", format[1])
	}
	var elements []measurementPLYElement
	names := make(map[string]bool)
	headerSize := 0
	for {
		line, err := r.data.ReadSlice('\n')
		headerSize += len(line)
		if err != nil || headerSize > 262144 {
			return nil, fmt.Errorf("PLY header is truncated or exceeds 256 KiB")
		}
		fields := strings.Fields(string(line))
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "end_header":
			return elements, nil
		case "comment", "obj_info":
		case "element":
			if len(fields) != 3 || names[fields[1]] {
				return nil, fmt.Errorf("invalid or duplicate PLY element declaration")
			}
			count, err := strconv.Atoi(fields[2])
			if err != nil || count < 0 || count > maxRows {
				return nil, fmt.Errorf("PLY element %q exceeds the %d-row limit or has an invalid count", fields[1], maxRows)
			}
			names[fields[1]] = true
			elements = append(elements, measurementPLYElement{name: fields[1], count: count})
		case "property":
			if len(elements) == 0 {
				return nil, fmt.Errorf("PLY property declared before any element")
			}
			property, err := readMeasurementPLYProperty(fields)
			if err != nil {
				return nil, err
			}
			i := len(elements) - 1
			elements[i].properties = append(elements[i].properties, property)
		default:
			return nil, fmt.Errorf("unexpected PLY header entry %q", fields[0])
		}
	}
}

func readMeasurementPLYProperty(fields []string) (measurementPLYProperty, error) {
	var p measurementPLYProperty
	switch {
	case len(fields) == 3:
		p = measurementPLYProperty{name: fields[2], valueType: measurementPLYNumberType(fields[1])}
	case len(fields) == 5 && fields[1] == "list":
		p = measurementPLYProperty{name: fields[4], valueType: measurementPLYNumberType(fields[3]), countType: measurementPLYNumberType(fields[2])}
		if p.countType == 0 || p.countType > plyUint32 {
			return p, fmt.Errorf("PLY list %q uses an unsupported count type", p.name)
		}
	default:
		return p, fmt.Errorf("invalid PLY property declaration")
	}
	if p.valueType == 0 {
		return p, fmt.Errorf("PLY property %q uses an unsupported value type", p.name)
	}
	return p, nil
}

func measurementPLYNumberType(name string) measurementPLYType {
	switch name {
	case "char", "int8":
		return plyInt8
	case "uchar", "uint8":
		return plyUint8
	case "short", "int16":
		return plyInt16
	case "ushort", "uint16":
		return plyUint16
	case "int", "int32":
		return plyInt32
	case "uint", "uint32":
		return plyUint32
	case "float", "float32":
		return plyFloat32
	case "double", "float64":
		return plyFloat64
	default:
		return 0
	}
}

func (r *measurementPLYReader) element(ctx context.Context, element measurementPLYElement, mesh *measurementMesh) error {
	axes := [3]int{-1, -1, -1}
	faceList := -1
	for i, p := range element.properties {
		if element.name == "vertex" && p.countType == 0 {
			switch p.name {
			case "x":
				axes[0] = i
			case "y":
				axes[1] = i
			case "z":
				axes[2] = i
			}
		}
		if element.name == "face" && p.countType != 0 && (p.name == "vertex_indices" || p.name == "vertex_index") {
			faceList = i
		}
	}
	if element.name == "vertex" && (axes[0] < 0 || axes[1] < 0 || axes[2] < 0) {
		return fmt.Errorf("PLY vertex element is missing x, y or z coordinates")
	}
	if element.name == "face" && faceList < 0 {
		return fmt.Errorf("PLY face element is missing a vertex indices list")
	}
	for row := 0; row < element.count; row++ {
		if err := meshContext(ctx, row); err != nil {
			return err
		}
		for i, prop := range element.properties {
			valueType := prop.valueType
			if prop.countType != 0 {
				valueType = prop.countType
			}
			value, err := r.number(valueType)
			if err != nil {
				return fmt.Errorf("PLY %s row %d property %s: %w", element.name, row+1, prop.name, err)
			}
			if prop.countType != 0 {
				if value < 0 || value > 1024 || value != math.Trunc(value) {
					return fmt.Errorf("invalid PLY list length at %s row %d", element.name, row+1)
				}
				if i == faceList && value != 3 {
					return fmt.Errorf("face %d has %g vertices; export a triangulated PLY", row+1, value)
				}
				for j := 0; j < int(value); j++ {
					entry, err := r.number(prop.valueType)
					if err != nil {
						return fmt.Errorf("read %s row %d list values: %w", element.name, row+1, err)
					}
					if i == faceList {
						if entry < 0 || entry >= float64(len(mesh.vertices)) || entry != math.Trunc(entry) {
							return fmt.Errorf("face %d references an invalid vertex", row+1)
						}
						mesh.faces[row][j] = uint32(entry)
					}
				}
				continue
			}
			for axis, column := range axes {
				if i == column {
					if !measurementFinite(value) {
						return fmt.Errorf("PLY vertex %d has a nonfinite coordinate", row+1)
					}
					mesh.vertices[row][axis] = value
				}
			}
		}
	}
	return nil
}

func (r *measurementPLYReader) number(typ measurementPLYType) (float64, error) {
	if r.ascii != nil {
		if !r.ascii.Scan() {
			if err := r.ascii.Err(); err != nil {
				return 0, err
			}
			return 0, io.ErrUnexpectedEOF
		}
		return strconv.ParseFloat(r.ascii.Text(), 64)
	}
	sizes := [...]int{0, 1, 1, 2, 2, 4, 4, 4, 8}
	data := r.buf[:sizes[typ]]
	if _, err := io.ReadFull(r.data, data); err != nil {
		return 0, err
	}
	switch typ {
	case plyInt8:
		return float64(int8(data[0])), nil
	case plyUint8:
		return float64(data[0]), nil
	case plyInt16:
		return float64(int16(r.order.Uint16(data))), nil
	case plyUint16:
		return float64(r.order.Uint16(data)), nil
	case plyInt32:
		return float64(int32(r.order.Uint32(data))), nil
	case plyUint32:
		return float64(r.order.Uint32(data)), nil
	case plyFloat32:
		return float64(math.Float32frombits(r.order.Uint32(data))), nil
	case plyFloat64:
		return math.Float64frombits(r.order.Uint64(data)), nil
	default:
		return 0, fmt.Errorf("unsupported PLY number type")
	}
}

func (mesh *measurementMesh) writeCalibrated(ctx context.Context, output string, scale float64) error {
	file, err := os.CreateTemp(filepath.Dir(output), ".measured-*.ply")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	indices := make([]uint32, len(mesh.vertices))
	for i, f := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return err
		}
		for _, v := range f {
			indices[v] = 1
		}
	}
	var count uint32
	for i := range indices {
		if indices[i] != 0 {
			count++
			indices[i] = count
		}
	}
	buf := bufio.NewWriterSize(file, 64*1024)
	_, err = fmt.Fprintf(buf, "ply\nformat binary_little_endian 1.0\ncomment coordinates in millimetres\nelement vertex %d\nproperty double x\nproperty double y\nproperty double z\nelement face %d\nproperty list uchar int vertex_indices\nend_header\n", count, len(mesh.faces))
	if err != nil {
		return err
	}
	var coordinates [24]byte
	for i, vertex := range mesh.vertices {
		if err := meshContext(ctx, i); err != nil {
			return err
		}
		if indices[i] == 0 {
			continue
		}
		for k, value := range vertex {
			mm := value * scale
			if !measurementFinite(mm) {
				return fmt.Errorf("scaled coordinates are outside the numeric range")
			}
			binary.LittleEndian.PutUint64(coordinates[k*8:], math.Float64bits(mm))
		}
		if _, err := buf.Write(coordinates[:]); err != nil {
			return err
		}
	}
	data := [13]byte{3}
	for i, f := range mesh.faces {
		if err := meshContext(ctx, i); err != nil {
			return err
		}
		for j, v := range f {
			binary.LittleEndian.PutUint32(data[1+j*4:], indices[v]-1)
		}
		if _, err := buf.Write(data[:]); err != nil {
			return err
		}
	}
	if err := buf.Flush(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(file.Name(), output)
}
