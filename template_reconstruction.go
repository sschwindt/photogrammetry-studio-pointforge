package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

type templateInputImage struct {
	Relative string
	Name     string
}

type templateODMInput struct {
	manifest    string
	imageCount  int
	radiometric string
}

type preparedTemplateODM struct {
	config   ReconstructionConfig
	input    templateODMInput
	snapshot string
}

const (
	templateODMImageRoot = "/pointforge-input"
	templateODMManifest  = "/pointforge-inputs.list"
)

// The standard ODM image already provides Python. Run the staging inside the
// container to keep the application independent of a host Python installation
// and create symlinks on an in-memory Linux filesystem even on Docker Desktop.
const templateODMEntrypoint = `
if [ -x /code/scripts/docker-entrypoint.sh ]; then
    exec /code/scripts/docker-entrypoint.sh python3 "$@"
fi
exec python3 "$@"
`

const templateODMStageImages = `
import os
import sys

source_root = b"/pointforge-input"
image_root = b"/datasets/project/images"

def fields(stream):
    remaining = b""
    for block in iter(lambda: stream.read(65536), b""):
        parts = (remaining + block).split(b"\0")
        remaining = parts.pop()
        yield from parts
    if remaining:
        raise ValueError("Incomplete image manifest")

with open("/pointforge-inputs.list", "rb") as stream:
    entries = iter(fields(stream))
    for relative in entries:
        name = next(entries, b"")
        if not relative or relative.startswith(b"/") or b".." in relative.split(b"/"):
            raise ValueError("Invalid source image path")
        if not name or name in (b".", b"..") or b"/" in name:
            raise ValueError("Invalid staged image name")
        source = os.path.realpath(os.path.join(source_root, relative))
        if not source.startswith(source_root + b"/") or not os.path.isfile(source):
            raise FileNotFoundError("Cannot read selected photo: " + os.fsdecode(relative))
        os.symlink(source, os.path.join(image_root, name))

os.execv(sys.executable, [sys.executable, "/code/run.py", *sys.argv[1:]])
`

func prepareTemplateODM(ctx context.Context, cfg ReconstructionConfig, files []templateInputImage, radiometric string) (preparedTemplateODM, error) {
	cfg, err := prepareReconstruction(cfg)
	if err != nil {
		return preparedTemplateODM{}, err
	}
	if cfg.Workflow != "aerial" || len(files) < 3 {
		return preparedTemplateODM{}, errors.New("select at least three eligible aerial photographs")
	}
	switch radiometric {
	case "", "none", "camera", "camera+sun":
	default:
		return preparedTemplateODM{}, errors.New("select a valid radiometric calibration mode")
	}
	if err := os.MkdirAll(cfg.ProjectDir, 0755); err != nil {
		return preparedTemplateODM{}, err
	}
	if cfg.ProjectDir, err = filepath.EvalSymlinks(cfg.ProjectDir); err != nil {
		return preparedTemplateODM{}, err
	}
	if pathWithin(cfg.ImageDir, cfg.ProjectDir) {
		return preparedTemplateODM{}, errors.New("select a project directory outside the source image directory")
	}
	snapshot, err := templatePhotoSnapshot(ctx, cfg.ImageDir, files)
	if err != nil {
		return preparedTemplateODM{}, err
	}
	saved, err := checkTemplatePhotoSnapshot(cfg.ProjectDir, snapshot)
	if err != nil {
		return preparedTemplateODM{}, err
	}
	manifest, err := writeTemplateODMManifest(ctx, cfg.ProjectDir, files)
	if err != nil {
		return preparedTemplateODM{}, err
	}
	cfg, err = remapTemplateODMControls(ctx, cfg, files)
	if err != nil {
		return preparedTemplateODM{}, err
	}
	if !saved {
		if err := saveTemplatePhotoSnapshot(cfg.ProjectDir, snapshot); err != nil {
			return preparedTemplateODM{}, err
		}
	}
	return preparedTemplateODM{
		config: cfg, snapshot: snapshot,
		input: templateODMInput{manifest: manifest, imageCount: len(files), radiometric: radiometric},
	}, nil
}

func (prepared preparedTemplateODM) run(ctx context.Context, files []templateInputImage, log io.Writer) ([]ReconstructionArtifact, error) {
	if log == nil {
		log = io.Discard
	}
	cfg := prepared.config
	if cfg.GeoFile != "" || cfg.GCPFile != "" {
		fmt.Fprintln(log, "Mapped the supplied ODM photo references to the selected inventory.")
	}
	artifacts, err := runODMWithInput(ctx, cfg, &prepared.input, log)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(artifacts) > 0 {
		current, stampErr := templatePhotoSnapshot(ctx, cfg.ImageDir, files)
		if stampErr != nil {
			return nil, errors.Join(err, fmt.Errorf("verify source photos after reconstruction: %w", stampErr))
		}
		if current != prepared.snapshot {
			return nil, errors.Join(err, errors.New("source photos changed during reconstruction; create a new template job to use the current files"))
		}
	}
	if cfg.Orthophoto && prepared.input.radiometric != "" {
		for i, artifact := range artifacts {
			if filepath.Base(artifact.Path) != "odm_orthophoto.tif" {
				continue
			}
			fmt.Fprintln(log, "Checking spectral bands in the reconstructed orthophoto.")
			if bandErr := inspectSpectralOrthophoto(ctx, artifact.Path, cfg.ODMImage, log); bandErr != nil {
				// These may be valid even when the orthophoto is incomplete.
				artifacts = append(artifacts[:i], artifacts[i+1:]...)
				return artifacts, errors.Join(err, fmt.Errorf("multispectral orthophoto: %w", bandErr))
			}
			break
		}
	}
	return artifacts, err
}

func writeTemplateODMManifest(ctx context.Context, project string, files []templateInputImage) (string, error) {
	path := filepath.Join(project, "template-inputs.list")
	temp, err := os.CreateTemp(project, ".template-inputs-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	digest := sha256.New()
	writer := bufio.NewWriter(io.MultiWriter(temp, digest))
	names := make(map[string]bool, len(files))
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !filepath.IsLocal(file.Relative) || filepath.ToSlash(filepath.Clean(file.Relative)) != filepath.ToSlash(file.Relative) ||
			strings.ContainsRune(file.Relative, 0) || file.Relative == "." {
			return "", fmt.Errorf("invalid source photo path %q", file.Relative)
		}
		if !filepath.IsLocal(file.Name) || filepath.Base(file.Name) != file.Name ||
			file.Name == "." || strings.ContainsAny(file.Name, "\\/\u0000\r\n") {
			return "", fmt.Errorf("invalid staged photo name %q", file.Name)
		}
		key := strings.ToLower(file.Name)
		if names[key] {
			return "", fmt.Errorf("duplicate staged photo name %q", file.Name)
		}
		names[key] = true
		if _, err := fmt.Fprintf(writer, "%s\x00%s\x00", filepath.ToSlash(file.Relative), file.Name); err != nil {
			return "", err
		}
	}
	if err := writer.Flush(); err != nil {
		return "", err
	}
	return path, persistTemplateODMInput(temp, path, digest.Sum(nil))
}

func persistTemplateODMInput(temp *os.File, destination string, checksum []byte) error {
	if err := temp.Close(); err != nil {
		return err
	}
	existing, err := os.Open(destination)
	if err == nil {
		previous := sha256.New()
		_, readErr := io.Copy(previous, existing)
		closeErr := existing.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return err
		}
		if !bytes.Equal(previous.Sum(nil), checksum) {
			return errors.New("the photo inventory or reference file has changed since this job started; create a new template job to use the current files")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(temp.Name(), destination)
}

type templatePhotoNames struct {
	relative map[string]string
	basename map[string]string
	staged   map[string]string
}

func newTemplatePhotoNames(files []templateInputImage) templatePhotoNames {
	names := templatePhotoNames{
		relative: make(map[string]string, len(files)),
		basename: make(map[string]string, len(files)),
		staged:   make(map[string]string, len(files)),
	}
	for _, file := range files {
		relative := strings.ToLower(filepath.ToSlash(file.Relative))
		basename := path.Base(relative)
		setTemplatePhotoName(names.relative, relative, file.Name)
		setTemplatePhotoName(names.basename, basename, file.Name)
		names.staged[strings.ToLower(file.Name)] = file.Name
	}
	return names
}

func setTemplatePhotoName(names map[string]string, key, staged string) {
	if _, exists := names[key]; exists {
		names[key] = ""
	} else {
		names[key] = staged
	}
}

func (names templatePhotoNames) resolve(original string) (string, error) {
	raw := strings.ToLower(strings.ReplaceAll(original, "\\", "/"))
	key := path.Clean(raw)
	staged, present := names.relative[key]
	if !strings.Contains(raw, "/") {
		staged, present = names.basename[key]
		if !present {
			staged, present = names.staged[key]
		}
	}
	if !present {
		return "", fmt.Errorf("photo %q is outside the selected template inventory", original)
	}
	if staged == "" {
		return "", fmt.Errorf("photo %q is ambiguous; use its path relative to the selected image folder", original)
	}
	if strings.IndexFunc(staged, unicode.IsSpace) >= 0 {
		return "", fmt.Errorf("photo %q stages as %q; ODM reference filenames cannot contain whitespace", original, staged)
	}
	return staged, nil
}

func remapTemplateODMControls(ctx context.Context, cfg ReconstructionConfig, files []templateInputImage) (ReconstructionConfig, error) {
	names := newTemplatePhotoNames(files)
	var err error
	if cfg.GeoFile != "" {
		cfg.GeoFile, err = remapTemplateODMControl(ctx, names, cfg.GeoFile, filepath.Join(cfg.ProjectDir, "template-camera-positions.txt"), 0, 3)
		if err != nil {
			return cfg, err
		}
	}
	if cfg.GCPFile != "" {
		cfg.GCPFile, err = remapTemplateODMControl(ctx, names, cfg.GCPFile, filepath.Join(cfg.ProjectDir, "template-ground-control.txt"), 5, 6)
		if err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

func remapTemplateODMControl(ctx context.Context, names templatePhotoNames, source, destination string, nameColumn, minimumColumns int) (string, error) {
	file, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer file.Close()
	temp, err := os.CreateTemp(filepath.Dir(destination), ".template-control-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	digest := sha256.New()
	writer := bufio.NewWriter(io.MultiWriter(temp, digest))
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	hasProjection, records, line := false, 0, 0
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line++
		text := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\uFEFF"))
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if !hasProjection {
			hasProjection = true
		} else {
			fields := strings.Fields(text)
			if len(fields) < minimumColumns {
				return "", fmt.Errorf("%s line %d needs at least %d columns", filepath.Base(source), line, minimumColumns)
			}
			fields[nameColumn], err = names.resolve(fields[nameColumn])
			if err != nil {
				return "", fmt.Errorf("%s line %d: %w", filepath.Base(source), line, err)
			}
			text = strings.Join(fields, " ")
			records++
		}
		if _, err := fmt.Fprintln(writer, text); err != nil {
			return "", err
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if records == 0 {
		return "", fmt.Errorf("%s needs an ODM projection header and at least one photo reference", filepath.Base(source))
	}
	if err := writer.Flush(); err != nil {
		return "", err
	}
	return destination, persistTemplateODMInput(temp, destination, digest.Sum(nil))
}
