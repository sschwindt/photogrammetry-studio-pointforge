package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

const workflowODMImage = "opendronemap/odm:3.6.2"
const captureStampLayout = "20060102_150405"

var multispectralFilename = regexp.MustCompile(`(?i)^(.+)_MS_(G|R|RE|NIR)\.tiff?$`)
var multispectralBands = []string{"G", "R", "RE", "NIR"}

type workflowOptions struct {
	Kind                   string   `json:"kind"`
	Input                  string   `json:"input"`
	CloudPath              string   `json:"cloudPath,omitempty"`
	CaptureStamp           string   `json:"captureStamp,omitempty"`
	RadiometricCalibration string   `json:"radiometricCalibration,omitempty"`
	ConfidenceDimension    string   `json:"confidenceDimension,omitempty"`
	MinConfidence          *float64 `json:"minConfidence,omitempty"`
	PDALPath               string   `json:"pdalPath,omitempty"`
}

type workflowInventory struct {
	PhotoCount   int      `json:"photoCount"`
	CaptureCount int      `json:"captureCount"`
	SkippedCount int      `json:"skippedCount"`
	IgnoredFiles int      `json:"ignoredFiles"`
	RenamedFiles int      `json:"renamedFiles"`
	CaptureStamp string   `json:"captureStamp"`
	Examples     []string `json:"examples"`
	Warnings     []string `json:"warnings"`
	images       []templateInputImage
}

type spectralCapture struct {
	bands     map[string]string
	ambiguous bool
}

func validateWorkflowKind(kind, input string) error {
	if kind != "rgb" && kind != "multispectral" {
		return errors.New("choose the RGB or multispectral workflow template")
	}
	if input != "photos" && input != "pointCloud" {
		return errors.New("choose photos or an existing LAS or LAZ point cloud")
	}
	return nil
}

func workflowCloudPath(path string) (string, error) {
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".las" && ext != ".laz" {
		return "", errors.New("select an existing LAS or LAZ point cloud")
	}
	return existingPath(path, false)
}

func (cfg *jobConfig) configureWorkflow() error {
	t := cfg.Template
	if err := validateWorkflowKind(t.Kind, t.Input); err != nil {
		return err
	}
	if t.CaptureStamp != "" && t.CaptureStamp != "undated" {
		if _, err := time.Parse(captureStampLayout, t.CaptureStamp); err != nil {
			return errors.New("enter the capture timestamp as YYYYMMDD_HHMMSS")
		}
	}
	if t.MinConfidence != nil && (math.IsNaN(*t.MinConfidence) || math.IsInf(*t.MinConfidence, 0) || *t.MinConfidence < 0) {
		return errors.New("the quality cutoff must be finite and at least zero")
	}
	t.PDALPath = strings.TrimSpace(t.PDALPath)
	if t.PDALPath != "" && !filepath.IsAbs(t.PDALPath) {
		return errors.New("enter the absolute path to the PDAL executable")
	}
	if t.PDALPath != "" {
		if _, err := findWorkflowPDAL(t.PDALPath); err != nil {
			return fmt.Errorf("PDAL executable: %w", err)
		}
	}
	cfg.Workflow, cfg.Quality, cfg.ODMImage = "aerial", "high", workflowODMImage
	cfg.GPU = false
	cfg.RerunFrom = ""
	if cfg.Name == "" {
		cfg.Name = "RGB_EXPORT"
		if t.Kind == "multispectral" {
			cfg.Name = "MS_EXPORT"
		}
	}
	if t.Input == "pointCloud" {
		path, err := workflowCloudPath(t.CloudPath)
		if err != nil {
			return err
		}
		t.CloudPath = path
		cfg.ImageDir, cfg.GeoFile, cfg.GCPFile = "", "", ""
		if t.ConfidenceDimension == "" {
			t.ConfidenceDimension = "Confidence"
		}
		return nil
	}
	cfg.Split, cfg.SplitOverlap = 0, 0
	t.CloudPath = ""
	if t.MinConfidence != nil && (*t.MinConfidence != math.Trunc(*t.MinConfidence) || *t.MinConfidence > 255) {
		return errors.New("minimum supporting views must be a whole number from 0 to 255")
	}
	t.ConfidenceDimension = "UserData"
	if t.Kind == "rgb" {
		t.RadiometricCalibration = ""
		return nil
	}
	if t.RadiometricCalibration == "" {
		t.RadiometricCalibration = "camera+sun"
	}
	if !slices.Contains([]string{"camera+sun", "camera", "none"}, t.RadiometricCalibration) {
		return errors.New("choose a supported multispectral radiometric calibration mode")
	}
	return nil
}

func inspectWorkflowPhotos(ctx context.Context, kind, directory string) (workflowInventory, error) {
	root, err := existingPath(directory, true)
	if err != nil {
		return workflowInventory{}, fmt.Errorf("image directory: %w", err)
	}
	result := workflowInventory{CaptureStamp: "undated", Examples: []string{}, Warnings: []string{}}
	var captures [][]string
	spectral := make(map[string]*spectralCapture)
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if kind == "rgb" {
			extension := strings.ToLower(filepath.Ext(path))
			if extension == ".jpg" || extension == ".jpeg" {
				captures = append(captures, []string{relative})
			} else {
				result.IgnoredFiles++
			}
			return nil
		}
		match := multispectralFilename.FindStringSubmatch(entry.Name())
		if match == nil {
			result.IgnoredFiles++
			return nil
		}
		key := filepath.Join(filepath.Dir(relative), match[1])
		group := spectral[key]
		if group == nil {
			group = &spectralCapture{bands: make(map[string]string, 4)}
			spectral[key] = group
		}
		band := strings.ToUpper(match[2])
		if _, duplicate := group.bands[band]; duplicate {
			group.ambiguous = true
		}
		group.bands[band] = relative
		return nil
	})
	if err != nil {
		return workflowInventory{}, err
	}
	keys := make([]string, 0, len(spectral))
	for key := range spectral {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var spectralLabels []string
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return workflowInventory{}, err
		}
		paths, labels, err := spectralCaptureFiles(root, spectral[key], spectralLabels)
		if err != nil {
			result.SkippedCount++
			if len(result.Warnings) < 8 {
				result.Warnings = append(result.Warnings, filepath.ToSlash(key)+" skipped: "+err.Error())
			}
			continue
		}
		spectralLabels = labels
		captures = append(captures, paths)
	}
	result.CaptureCount = len(captures)
	result.images, result.RenamedFiles = assignWorkflowImageNames(captures, kind)
	result.PhotoCount = len(result.images)
	if result.CaptureCount < 3 {
		result.Warnings = append(result.Warnings, "At least three eligible captures are needed for aerial reconstruction.")
	}
	var earliest time.Time
	for i, photo := range result.images {
		if err := ctx.Err(); err != nil {
			return workflowInventory{}, err
		}
		if i < 8 {
			result.Examples = append(result.Examples, photo.Relative)
		}
		when := photoCaptureTime(filepath.Join(root, filepath.FromSlash(photo.Relative)))
		if !when.IsZero() && (earliest.IsZero() || when.Before(earliest)) {
			earliest = when
		}
	}
	if !earliest.IsZero() {
		result.CaptureStamp = earliest.Format(captureStampLayout)
	}
	return result, nil
}

func spectralCaptureFiles(root string, capture *spectralCapture, expectedLabels []string) ([]string, []string, error) {
	if capture.ambiguous {
		return nil, nil, errors.New("duplicate band files")
	}
	var missing []string
	for _, band := range multispectralBands {
		if capture.bands[band] == "" {
			missing = append(missing, band)
		}
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("missing %s", strings.Join(missing, ", "))
	}
	paths := make([]string, 0, len(multispectralBands))
	labels := make([]string, 0, len(multispectralBands))
	for i, band := range multispectralBands {
		relative := capture.bands[band]
		file, err := os.Open(filepath.Join(root, relative))
		if err != nil {
			return nil, nil, fmt.Errorf("open %s: %w", filepath.Base(relative), err)
		}
		label, err := readSpectralPhoto(file)
		file.Close()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", filepath.Base(relative), err)
		}
		if canonicalSpectralBand(label) != band {
			return nil, nil, fmt.Errorf("%s has XMP band %q, expected %s", filepath.Base(relative), label, band)
		}
		// ODM groups bands by their original names, including case. Mixing
		// aliases across captures would invent extra, incomplete bands in ODM.
		if len(expectedLabels) > 0 && label != expectedLabels[i] {
			return nil, nil, fmt.Errorf("%s uses XMP band name %q; the other captures use %q", filepath.Base(relative), label, expectedLabels[i])
		}
		paths = append(paths, relative)
		labels = append(labels, label)
	}
	return paths, labels, nil
}

func assignWorkflowImageNames(captures [][]string, kind string) ([]templateInputImage, int) {
	names := make([][]string, len(captures))
	counts := make(map[string]int)
	for group, capture := range captures {
		for i, path := range capture {
			name := filepath.Base(path)
			if kind == "multispectral" {
				matches := multispectralFilename.FindStringSubmatch(name)
				name = matches[1] + "_MS_" + multispectralBands[i] + ".tif"
			}
			names[group] = append(names[group], name)
			counts[strings.ToLower(name)]++
		}
	}
	renamed := 0
	result := make([]templateInputImage, 0, len(counts))
	assigned := make(map[string]bool)
	for group, capture := range captures {
		prefix := ""
		for _, name := range names[group] {
			if counts[strings.ToLower(name)] > 1 {
				digest := sha256.Sum256([]byte(filepath.ToSlash(capture[0])))
				prefix = fmt.Sprintf("pf_%x_", digest[:8])
				break
			}
		}
		if prefix != "" {
			for {
				conflict := false
				for _, name := range names[group] {
					key := strings.ToLower(prefix + name)
					conflict = conflict || counts[key] > 0 || assigned[key]
				}
				if !conflict {
					break
				}
				prefix = "_" + prefix
			}
		}
		for i, path := range capture {
			name := prefix + names[group][i]
			if name != filepath.Base(path) {
				renamed++
			}
			assigned[strings.ToLower(name)] = true
			result = append(result, templateInputImage{Relative: filepath.ToSlash(path), Name: name})
		}
	}
	return result, renamed
}

func workflowOutputName(name, stamp, extension string) string {
	var safe strings.Builder
	for index, r := range name {
		if index > 120 {
			break
		}
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			r = '_'
		}
		safe.WriteRune(r)
	}
	stem := strings.Trim(safe.String(), ". ")
	if stem == "" {
		stem = "point-cloud"
	}
	return stem + "_" + stamp + "." + extension
}

func writeWorkflowImageMap(path string, images []templateInputImage) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".image-map-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writer := csv.NewWriter(file)
	err = writer.Write([]string{"Source relative path", "Reconstruction image name"})
	for _, image := range images {
		if err != nil {
			break
		}
		err = writer.Write([]string{image.Relative, image.Name})
	}
	writer.Flush()
	if err == nil {
		err = writer.Error()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func runTemplateWorkflow(ctx context.Context, j job, log io.Writer) ([]ReconstructionArtifact, error) {
	options := j.Config.Template
	cloud, stamp := options.CloudPath, options.CaptureStamp
	var artifacts []ReconstructionArtifact
	if options.Input == "photos" {
		inventory, err := inspectWorkflowPhotos(ctx, options.Kind, j.Config.ImageDir)
		if err != nil {
			return artifacts, err
		}
		fmt.Fprintf(log, "Selected %d images in %d captures. Skipped %d invalid captures and ignored %d other files.\n",
			inventory.PhotoCount, inventory.CaptureCount, inventory.SkippedCount, inventory.IgnoredFiles)
		for _, warning := range inventory.Warnings {
			fmt.Fprintln(log, warning)
		}
		if inventory.CaptureCount < 3 {
			return artifacts, errors.New("select a folder with at least three eligible captures")
		}
		cfg := j.Config.ReconstructionConfig
		cfg.ProjectDir = j.Directory
		prepared, err := prepareTemplateODM(ctx, cfg, inventory.images, options.RadiometricCalibration)
		if err != nil {
			return artifacts, err
		}
		if stamp == "" {
			stamp = inventory.CaptureStamp
		}
		inventoryPath := filepath.Join(j.Directory, "image-inventory.json")
		if err := writeJSONFile(inventoryPath, inventory); err != nil {
			return artifacts, err
		}
		mapPath := filepath.Join(j.Directory, "image-filenames.csv")
		if err := writeWorkflowImageMap(mapPath, inventory.images); err != nil {
			return artifacts, err
		}
		artifacts = []ReconstructionArtifact{
			{Name: "Workflow image inventory", Path: inventoryPath, Kind: "report"},
			{Name: "Source and reconstruction filenames", Path: mapPath, Kind: "report"},
		}
		results, err := prepared.run(ctx, inventory.images, log)
		artifacts = append(artifacts, results...)
		if err != nil {
			return artifacts, err
		}
		for _, artifact := range results {
			if filepath.Base(artifact.Path) == "odm_georeferenced_model.laz" {
				cloud = artifact.Path
				break
			}
		}
		if cloud == "" {
			return artifacts, errors.New("the reconstructed LAZ point cloud is missing")
		}
	}
	if stamp == "" {
		stamp = "undated"
	}
	format := "laz"
	if options.Kind == "multispectral" {
		format = "txt"
	}
	path := filepath.Join(j.Directory, workflowOutputName(j.Name, stamp, format))
	exported, err := runWorkflowExport(ctx, workflowExportOptions{
		Source: cloud, Destination: path, Format: format, ConfidenceDimension: options.ConfidenceDimension,
		MinConfidence: options.MinConfidence, PDALPath: options.PDALPath, ODMImage: workflowODMImage,
	}, log)
	return append(artifacts, exported...), err
}
