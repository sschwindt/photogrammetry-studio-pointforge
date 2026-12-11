package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

type calibratedMask struct {
	name  string
	photo string
	path  string
}

func colmapMaskNames(ctx context.Context, model string) ([]string, error) {
	input, err := os.Open(filepath.Join(model, "images.bin"))
	if err != nil {
		return nil, err
	}
	defer input.Close()
	names, err := writeCOLMAPMaskModel(ctx, input, io.Discard, "")
	if err == nil && len(names) == 0 {
		err = errors.New("no registered views for dense foreground masks")
	}
	return names, err
}

func verifyCalibratedMasks(ctx context.Context, masks []calibratedMask) error {
	for _, entry := range masks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := verifyCalibratedMask(entry.photo, entry.path); err != nil {
			return fmt.Errorf("invalid calibrated foreground mask for %q: %w", entry.name, err)
		}
	}
	return nil
}

func calibratedPhotoSize(path string) (image.Config, error) {
	photo, err := os.Open(path)
	if err != nil {
		return image.Config{}, err
	}
	defer photo.Close()
	dimensions, _, err := image.DecodeConfig(photo)
	return dimensions, err
}

func verifyCalibratedMask(photoPath, maskPath string) error {
	dimensions, err := calibratedPhotoSize(photoPath)
	if err != nil {
		return err
	}
	mask, err := os.Open(maskPath)
	if err != nil {
		return err
	}
	defer mask.Close()
	config, err := png.DecodeConfig(mask)
	if err != nil {
		return err
	}
	if dimensions.Width != config.Width || dimensions.Height != config.Height {
		return fmt.Errorf("mask is %dx%d but its calibrated image is %dx%d", config.Width, config.Height, dimensions.Width, dimensions.Height)
	}
	if _, err := mask.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err = png.Decode(mask)
	return err
}

func (r colmapRun) calibratedMaskStage(stage string, dependent []string, masks []calibratedMask, run func() error) error {
	outputs := make([]string, 0, len(masks))
	for _, mask := range masks {
		outputs = append(outputs, mask.path)
	}
	return r.checkedStage(stage, dependent, outputs, func() error {
		return verifyCalibratedMasks(r.Context, masks)
	}, run)
}

func (r colmapRun) undistortMasks(model, masks, workspace string, options []string) ([]string, error) {
	if err := os.MkdirAll(workspace, 0755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(r.root, "mask-model-")
	if err != nil {
		return nil, err
	}
	if filepath.Dir(staging) == r.root {
		defer os.RemoveAll(staging)
	}
	// COLMAP cameras, 3D points, rigs and frames refer to images by ID.
	// A temporary model can address the matching PNGs by changing only the
	// image names, preserving the projection used by the normal dense run.
	for _, file := range []string{"cameras.bin", "points3D.bin", "rigs.bin", "frames.bin"} {
		source := filepath.Join(model, file)
		info, err := os.Stat(source)
		if errors.Is(err, os.ErrNotExist) && (file == "rigs.bin" || file == "frames.bin") {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid COLMAP model file %s", source)
		}
		if err := stageCOLMAPModelFile(source, filepath.Join(staging, file)); err != nil {
			return nil, fmt.Errorf("stage temporary mask model %s: %w", file, err)
		}
	}

	input, err := os.Open(filepath.Join(model, "images.bin"))
	if err != nil {
		return nil, err
	}
	defer input.Close()
	output, err := os.Create(filepath.Join(staging, "images.bin"))
	if err != nil {
		return nil, err
	}
	names, writeErr := writeCOLMAPMaskModel(r.Context, input, output, masks)
	closeErr := output.Close()
	if writeErr != nil {
		return nil, fmt.Errorf("prepare undistortion model for masks: %w", writeErr)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	for _, name := range names {
		if err := removeEngineFile(filepath.Join(workspace, "images", name)); err != nil {
			return nil, err
		}
	}
	args := append(append([]string{}, options...), "--image_path", masks, "--input_path", staging, "--output_path", workspace)
	if err := r.run("Undistort foreground masks", "image_undistorter", args...); err != nil {
		return nil, err
	}
	for _, name := range names {
		file := filepath.Join(workspace, "images", name)
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, fmt.Errorf("COLMAP did not produce the undistorted foreground mask %q", name)
		}
	}
	return names, nil
}

func stageCOLMAPModelFile(source, destination string) error {
	if err := os.Link(source, destination); err == nil {
		return nil
	}
	// Removable drives and some Windows sandbox or network locations do not
	// allow hard links. Copy only the model record, never the source photos.
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(output, input)
	return errors.Join(copyErr, output.Close())
}

// COLMAP's binary images format starts with a count. Each image has a uint32
// ID, seven float64 pose values, a uint32 camera ID, its zero-terminated name,
// and a uint64 observation count followed by 24 bytes per observation.
func writeCOLMAPMaskModel(ctx context.Context, input io.Reader, output io.Writer, maskDir string) ([]string, error) {
	from := bufio.NewReader(input)
	to := bufio.NewWriter(output)
	var count uint64
	if err := binary.Read(from, binary.LittleEndian, &count); err != nil {
		return nil, err
	}
	if err := binary.Write(to, binary.LittleEndian, count); err != nil {
		return nil, err
	}
	var maskNames []string
	const poseRecordBytes = 2*4 + 7*8
	const observationBytes = 24
	for index := uint64(0); index < count; index++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := io.CopyN(to, from, poseRecordBytes); err != nil {
			return nil, err
		}
		name, err := from.ReadString(0)
		if err != nil {
			return nil, err
		}
		name = strings.TrimSuffix(name, "\x00") + ".png"
		relative := filepath.FromSlash(name)
		if !filepath.IsLocal(relative) {
			return nil, fmt.Errorf("invalid image name in the COLMAP model: %q", name)
		}
		maskNames = append(maskNames, relative)
		if maskDir != "" {
			if _, err := engineInputPath(filepath.Join(maskDir, relative), false); err != nil {
				return nil, fmt.Errorf("no foreground mask for %q: %w", name, err)
			}
		}
		if _, err := to.WriteString(name + "\x00"); err != nil {
			return nil, err
		}
		var observations uint64
		if err := binary.Read(from, binary.LittleEndian, &observations); err != nil {
			return nil, err
		}
		if observations > math.MaxInt64/observationBytes {
			return nil, errors.New("invalid COLMAP observation count")
		}
		if err := binary.Write(to, binary.LittleEndian, observations); err != nil {
			return nil, err
		}
		if _, err := io.CopyN(to, from, int64(observations)*observationBytes); err != nil {
			return nil, err
		}
	}
	return maskNames, to.Flush()
}
