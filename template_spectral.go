package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"
)

const maxSpectralXMP = 1 << 20

// ODM 3.6.2 removes ASCII spaces when reading band names. Its normalized
// band order identifies these names and short codes for the four DJI bands.
func canonicalSpectralBand(name string) string {
	switch strings.ToUpper(strings.ReplaceAll(name, " ", "")) {
	case "G", "GREEN":
		return "G"
	case "R", "RED":
		return "R"
	case "RE", "REDEDGE":
		return "RE"
	case "N", "NIR":
		return "NIR"
	default:
		return ""
	}
}

func readSpectralPhoto(file *os.File) (string, error) {
	packet, err := readSpectralTIFFXMP(file)
	if err != nil {
		return "", err
	}
	return spectralXMPBand(packet)
}

// DJI writes a primary TIFF IFD with a single sample and an XMP tag (700).
// Range reads keep validation independent of the size of the image data.
func readSpectralTIFFXMP(file io.ReaderAt) ([]byte, error) {
	var header [8]byte
	if _, err := file.ReadAt(header[:], 0); err != nil {
		return nil, errors.New("missing TIFF header")
	}
	var order binary.ByteOrder
	switch string(header[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return nil, errors.New("invalid TIFF byte order")
	}
	if order.Uint16(header[2:4]) != 42 {
		return nil, errors.New("expected an original classic TIFF photo")
	}
	offset := int64(order.Uint32(header[4:]))
	var count [2]byte
	if offset < 8 {
		return nil, errors.New("invalid TIFF image directory offset")
	}
	if _, err := file.ReadAt(count[:], offset); err != nil {
		return nil, errors.New("unreadable TIFF image directory")
	}
	entryCount := int(order.Uint16(count[:]))
	if entryCount > 4096 {
		return nil, errors.New("TIFF image directory exceeds the supported size")
	}
	const entrySize = 12
	directory := make([]byte, entryCount*entrySize+4)
	if _, err := file.ReadAt(directory, offset+2); err != nil {
		return nil, errors.New("unreadable TIFF image directory entries")
	}
	var width, height uint32
	var packet []byte
	for i := 0; i < entryCount; i++ {
		entry := directory[i*entrySize : (i+1)*entrySize]
		tag, kind, n := order.Uint16(entry), order.Uint16(entry[2:]), order.Uint32(entry[4:])
		value := entry[8:]
		switch tag {
		case 256, 257, 277: // ImageWidth, ImageLength, SamplesPerPixel
			if n != 1 || (kind != 3 && kind != 4) {
				return nil, errors.New("invalid TIFF dimensions or sample count")
			}
			number := order.Uint32(value)
			if kind == 3 {
				number = uint32(order.Uint16(value))
			}
			switch tag {
			case 256:
				width = number
			case 257:
				height = number
			case 277:
				if number != 1 {
					return nil, errors.New("expected a single-band TIFF photo")
				}
			}
		case 700: // XMLPacket
			if packet != nil || n <= 4 || n > maxSpectralXMP || (kind != 1 && kind != 2 && kind != 7) {
				return nil, errors.New("invalid or oversized TIFF XMP packet")
			}
			packet = make([]byte, n)
			if _, err := file.ReadAt(packet, int64(order.Uint32(value))); err != nil {
				return nil, errors.New("unreadable TIFF XMP packet")
			}
		}
	}
	if width == 0 || height == 0 {
		return nil, errors.New("missing TIFF image dimensions")
	}
	if packet == nil {
		return nil, errors.New("missing embedded TIFF XMP band metadata")
	}
	return packet, nil
}

func spectralXMPBand(packet []byte) (string, error) {
	const closing = "</x:xmpmeta>"
	start := bytes.Index(packet, []byte("<x:xmpmeta"))
	end := bytes.Index(packet, []byte(closing))
	if start < 0 || end <= start {
		return "", errors.New("missing ODM-readable XMP packet")
	}
	// ODM searches the literal XML qualified names. RawToken keeps the prefix
	// rather than replacing it with a namespace URI as Token would.
	decoder := xml.NewDecoder(bytes.NewReader(packet[start : end+len(closing)]))
	description := []xml.Name{{Space: "x", Local: "xmpmeta"}, {Space: "rdf", Local: "RDF"}, {Space: "rdf", Local: "Description"}}
	var stack []xml.Name
	var value strings.Builder
	var collecting, nested bool
	var label string
	assign := func(text string) error {
		text = strings.ReplaceAll(text, " ", "")
		if canonicalSpectralBand(text) == "" {
			return fmt.Errorf("unsupported XMP BandName %q", text)
		}
		if label != "" && label != text {
			return errors.New("conflicting XMP BandName values")
		}
		label = text
		return nil
	}
	for {
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("malformed XMP XML: %w", err)
		}
		switch current := token.(type) {
		case xml.StartElement:
			if len(stack) >= 64 {
				return "", errors.New("XMP XML nesting exceeds the supported depth")
			}
			stack = append(stack, current.Name)
			if collecting {
				nested = true
			}
			depth := len(stack)
			inDescription := depth >= 3 && slices.Equal(stack[:3], description)
			if depth == 3 && inDescription {
				for _, attribute := range current.Attr {
					if attribute.Name == (xml.Name{Space: "Camera", Local: "BandName"}) {
						if err := assign(attribute.Value); err != nil {
							return "", err
						}
					}
				}
			}
			if depth == 4 && inDescription {
				name := current.Name
				if name.Local == "BandName" && (name.Space == "Camera" || name.Space == "FLIR") {
					collecting, nested = true, false
					value.Reset()
				}
			}
		case xml.CharData:
			if collecting && !nested {
				value.Write(current)
			}
		case xml.EndElement:
			depth := len(stack)
			if depth == 0 || stack[depth-1] != current.Name {
				return "", errors.New("malformed XMP XML closing tag")
			}
			if collecting && depth == 4 {
				if nested {
					return "", errors.New("expected a single XMP BandName value")
				}
				if err := assign(strings.TrimSpace(value.String())); err != nil {
					return "", err
				}
				collecting = false
			}
			stack = stack[:depth-1]
		}
	}
	if len(stack) != 0 {
		return "", errors.New("incomplete XMP XML packet")
	}
	if label == "" {
		return "", errors.New("missing ODM-readable Camera:BandName or FLIR:BandName")
	}
	return label, nil
}

func inspectSpectralOrthophoto(ctx context.Context, path, image string, log io.Writer) error {
	docker, err := findEngineBinary("docker")
	if err != nil {
		return err
	}
	const target = "/pointforge-orthophoto.tif"
	args := []string{"run", "--rm", "--pull", "never", "--network", "none"}
	if runtime.GOOS == "linux" {
		user, err := linuxDockerOptions(ctx, docker)
		if err != nil {
			return err
		}
		args = append(args, user...)
	}
	args = append(args, "--mount", odmBind(path, target, true), "--entrypoint", "/code/SuperBuild/install/bin/gdalinfo", image,
		"--config", "GDAL_PAM_ENABLED", "NO", "-if", "GTiff", "-json", "-nomd", "-nogcp", "-norat", "-noct", target)
	command := dockerCommand(ctx, docker, args...)
	command.Stderr = log
	command.WaitDelay = 5 * time.Second
	payload, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("read orthophoto band metadata with GDAL: %w; see the processing log", err)
	}
	return validateSpectralOrthophoto(payload)
}

func validateSpectralOrthophoto(payload []byte) error {
	var raster struct {
		Driver string `json:"driverShortName"`
		Size   [2]int `json:"size"`
		Bands  []struct {
			Description string `json:"description"`
			Color       string `json:"colorInterpretation"`
		} `json:"bands"`
	}
	if err := json.Unmarshal(payload, &raster); err != nil {
		return fmt.Errorf("parse orthophoto band metadata: %w", err)
	}
	if raster.Driver != "GTiff" || raster.Size[0] <= 0 || raster.Size[1] <= 0 {
		return errors.New("expected a readable TIFF orthophoto")
	}
	seen := make(map[string]bool, len(multispectralBands))
	for _, band := range raster.Bands {
		if band.Color == "Alpha" {
			continue
		}
		label := canonicalSpectralBand(band.Description)
		if label == "" || seen[label] {
			return fmt.Errorf("unexpected or duplicate orthophoto band %q (%s); expected Green, Red, Red Edge and NIR", band.Description, band.Color)
		}
		seen[label] = true
	}
	for _, band := range multispectralBands {
		if !seen[band] {
			return fmt.Errorf("orthophoto is missing the %s spectral band", band)
		}
	}
	return nil
}
