package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type backgroundGroup struct {
	Folder    string   `json:"folder"`
	Reference string   `json:"reference"`
	Tolerance int      `json:"tolerance"`
	Exclude   []string `json:"exclude,omitempty"`
}

type maskPreviewRequest struct {
	Image     string `json:"image"`
	Reference string `json:"reference"`
	Tolerance int    `json:"tolerance"`
}

func pathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func (cfg *jobConfig) checkBackgroundGroups() error {
	if len(cfg.BackgroundGroups) > 256 {
		return errors.New("use at most 256 camera-position groups in one job")
	}
	folders := make(map[string]bool)
	for i := range cfg.BackgroundGroups {
		group := &cfg.BackgroundGroups[i]
		label := fmt.Sprintf("camera group %d", i+1)
		if !filepath.IsLocal(group.Folder) {
			return fmt.Errorf("%s: supply a folder relative to the images directory, or . for the root", label)
		}
		group.Folder = filepath.Clean(group.Folder)
		folder := filepath.Join(cfg.ImageDir, group.Folder)
		path, err := existingPath(folder, true)
		if err != nil || pathKey(path) != pathKey(folder) {
			return fmt.Errorf("%s: the folder must exist directly in the image tree", label)
		}
		key := pathKey(group.Folder)
		if folders[key] {
			return fmt.Errorf("%s: a background is already set for %s", label, group.Folder)
		}
		folders[key] = true
		if !filepath.IsAbs(group.Reference) {
			if !filepath.IsLocal(group.Reference) {
				return fmt.Errorf("%s: supply a background image path", label)
			}
			group.Reference = filepath.Join(folder, group.Reference)
		}
		group.Reference, err = existingPath(group.Reference, false)
		if err != nil || !isMaskInput(group.Reference) {
			return fmt.Errorf("%s: background must be an existing JPEG or PNG", label)
		}
		if group.Tolerance < 1 || group.Tolerance > 255 {
			return fmt.Errorf("%s: background tolerance must be from 1 to 255", label)
		}
		for i, name := range group.Exclude {
			name = strings.TrimSpace(name)
			if name == "" || !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
				return fmt.Errorf("%s: excluded images must be filenames within the group", label)
			}
			group.Exclude[i] = name
		}
	}
	return nil
}

func isMaskInput(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png":
		return true
	default:
		return false
	}
}

func loadMaskImage(path string) (image.Image, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	config, _, err := image.DecodeConfig(file)
	if err != nil {
		return nil, err
	}
	const maxPixels int64 = 80_000_000
	if config.Width < 1 || config.Height < 1 || int64(config.Width) > maxPixels/int64(config.Height) {
		return nil, errors.New("background masking supports images up to 80 megapixels")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(file)
	return img, err
}

func foreground(pixel, reference color.Color, threshold int64) bool {
	r0, g0, b0, _ := pixel.RGBA()
	r1, g1, b1, _ := reference.RGBA()
	dr, dg, db := int64(r0)-int64(r1), int64(g0)-int64(g1), int64(b0)-int64(b1)
	return dr*dr+dg*dg+db*db > threshold
}

func backgroundMask(ctx context.Context, pic, ref image.Image, tolerance int) (*image.Gray, error) {
	bounds := pic.Bounds()
	if bounds.Size() != ref.Bounds().Size() {
		return nil, errors.New("image and background have different dimensions")
	}
	mask := image.NewGray(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	threshold := 3 * int64(tolerance*257) * int64(tolerance*257)
	offset := ref.Bounds().Min
	for y := range bounds.Dy() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := range bounds.Dx() {
			if foreground(pic.At(bounds.Min.X+x, bounds.Min.Y+y), ref.At(offset.X+x, offset.Y+y), threshold) {
				mask.Pix[y*mask.Stride+x] = 255
			}
		}
	}
	return mask, nil
}

func buildBackgroundMasks(ctx context.Context, cfg jobConfig, jobDir string, log io.Writer) (string, string, error) {
	dir := filepath.Join(jobDir, "background-masks")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", "", err
	}
	list := filepath.Join(jobDir, "foreground-images.txt")
	file, err := os.CreateTemp(jobDir, ".foreground-*.tmp")
	if err != nil {
		return "", "", err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	writer := bufio.NewWriter(file)
	groups := make(map[string]backgroundGroup, len(cfg.BackgroundGroups))
	refs := make(map[string]fs.FileInfo, len(cfg.BackgroundGroups))
	for _, group := range cfg.BackgroundGroups {
		groups[pathKey(group.Folder)] = group
		info, err := os.Stat(group.Reference)
		if err != nil {
			return "", "", err
		}
		refs[pathKey(group.Reference)] = info
	}
	fmt.Fprintln(log, "Generating full-resolution foreground masks from camera-position backgrounds.")
	var reference image.Image
	var currentReference string
	count, fresh := 0, 0
	err = filepath.WalkDir(cfg.ImageDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.Type().IsRegular() || !isMaskInput(path) {
			return nil
		}
		if _, isReference := refs[pathKey(path)]; isReference {
			return nil
		}
		relative, err := filepath.Rel(cfg.ImageDir, path)
		if err != nil {
			return err
		}
		group, exists := groups[pathKey(filepath.Dir(relative))]
		if !exists {
			return fmt.Errorf("no camera-position background set for %s", relative)
		}
		for _, name := range group.Exclude {
			if pathKey(name) == pathKey(entry.Name()) {
				return nil
			}
		}
		if strings.ContainsAny(relative, "\r\n") || strings.TrimSpace(relative) != relative {
			return fmt.Errorf("COLMAP image-list filenames must fit on one line without leading or trailing spaces: %q", relative)
		}
		source, err := entry.Info()
		if err != nil {
			return err
		}
		output := filepath.Join(dir, relative+".png")
		refInfo := refs[pathKey(group.Reference)]
		outputInfo, statErr := os.Stat(output)
		if statErr != nil || outputInfo.Size() == 0 || outputInfo.ModTime().Before(source.ModTime()) || outputInfo.ModTime().Before(refInfo.ModTime()) {
			if currentReference != group.Reference {
				reference, err = loadMaskImage(group.Reference)
				if err != nil {
					return fmt.Errorf("read background %s: %w", group.Reference, err)
				}
				currentReference = group.Reference
			}
			img, err := loadMaskImage(path)
			if err != nil {
				return fmt.Errorf("read %s: %w", relative, err)
			}
			mask, err := backgroundMask(ctx, img, reference, group.Tolerance)
			if err != nil {
				return fmt.Errorf("mask %s: %w", relative, err)
			}
			if err := saveMask(output, mask); err != nil {
				return err
			}
			fresh++
		}
		count++
		if count%25 == 0 {
			fmt.Fprintf(log, "Prepared %d foreground images (%d new masks).\n", count, fresh)
		}
		_, err = fmt.Fprintln(writer, filepath.ToSlash(relative))
		return err
	})
	if err != nil {
		return "", "", err
	}
	if count < 3 {
		return "", "", errors.New("at least three foreground pictures must remain after exclusions")
	}
	if err := writer.Flush(); err != nil {
		return "", "", err
	}
	if err := file.Close(); err != nil {
		return "", "", err
	}
	if err := os.Rename(file.Name(), list); err != nil {
		return "", "", err
	}
	fmt.Fprintf(log, "Prepared %d foreground images (%d new masks).\n", count, fresh)
	return dir, list, nil
}

func saveMask(path string, mask image.Image) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".mask-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	encodeErr := encoder.Encode(file, mask)
	closeErr := file.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func previewMask(ctx context.Context, req maskPreviewRequest) (image.Image, error) {
	if req.Tolerance < 1 || req.Tolerance > 255 {
		return nil, errors.New("background tolerance must be from 1 to 255")
	}
	for _, path := range []string{req.Image, req.Reference} {
		if _, err := existingPath(path, false); err != nil {
			return nil, err
		}
		if !isMaskInput(path) {
			return nil, errors.New("choose two JPEG or PNG images")
		}
	}
	pic, err := loadMaskImage(req.Image)
	if err != nil {
		return nil, err
	}
	ref, err := loadMaskImage(req.Reference)
	if err != nil {
		return nil, err
	}
	a, b := pic.Bounds(), ref.Bounds()
	if a.Size() != b.Size() {
		return nil, errors.New("image and background have different dimensions")
	}
	step := max(1, (max(a.Dx(), a.Dy())+899)/900)
	preview := image.NewNRGBA(image.Rect(0, 0, (a.Dx()+step-1)/step, (a.Dy()+step-1)/step))
	threshold := 3 * int64(req.Tolerance*257) * int64(req.Tolerance*257)
	for y := range preview.Bounds().Dy() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := range preview.Bounds().Dx() {
			original := pic.At(a.Min.X+x*step, a.Min.Y+y*step)
			if !foreground(original, ref.At(b.Min.X+x*step, b.Min.Y+y*step), threshold) {
				r, g, blue, _ := original.RGBA()
				original = color.NRGBA{R: uint8(r>>10) + 145, G: uint8(g >> 10), B: uint8(blue>>10) + 75, A: 255}
			}
			preview.Set(x, y, original)
		}
	}
	return preview, nil
}
