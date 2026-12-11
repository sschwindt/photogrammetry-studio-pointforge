package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

func (r colmapRun) denseOpenMVS(cfg ReconstructionConfig, tools openMVSBinary, size, model string, artifacts []ReconstructionArtifact) ([]ReconstructionArtifact, error) {
	// Keep every OpenMVS invocation in the same working directory. Image
	// references inside the scene/project are resolved relative to it.
	root := filepath.Join(r.root, "openmvs")
	photos := filepath.Join(root, "undistorted")
	images := filepath.Join(photos, "images")
	options, err := r.undistortDensePhotos(cfg, size, model, photos, "openmvs-undistortion")
	if err != nil {
		return artifacts, err
	}
	maskArgs := []string{}
	if cfg.MaskDir != "" {
		maskWorkspace := filepath.Join(root, "warped-masks")
		names, err := colmapMaskNames(r.Context, model)
		if err != nil {
			return artifacts, err
		}
		sidecars, err := openMVSMaskPaths(images, names)
		if err != nil {
			return artifacts, err
		}
		dependent := []string{"openmvs-import", "openmvs-dense", "openmvs-mesh", "openmvs-texture"}
		if err := r.calibratedMaskStage("openmvs-verified-mask-undistortion", dependent, sidecars, func() error {
			if err := removeOpenMVSDepthCache(root); err != nil {
				return err
			}
			if _, err := r.undistortMasks(model, cfg.MaskDir, maskWorkspace, options); err != nil {
				return err
			}
			return writeOpenMVSMasks(r.Context, filepath.Join(maskWorkspace, "images"), sidecars)
		}); err != nil {
			return artifacts, err
		}
		maskArgs = []string{"--ignore-mask-label", "0"}
	}
	run := func(title, tool string, args ...string) error {
		args = append([]string{"--working-folder", root, "--max-threads", r.threads}, args...)
		cmd := tools.command(r.Context, tool, args...)
		cmd.Dir = root
		return engineCommand(r.Context, r.log, title, cmd)
	}
	if runtime.GOOS == "windows" {
		fmt.Fprintf(r.log, "OpenMVS writes detailed tool logs under %s\n", root)
	}
	scene := filepath.Join(root, "scene.mvs")
	if err := r.openMVSOutputStage("openmvs-import", []string{scene}, func() error {
		return verifyOpenMVSFile(scene)
	}, func() error {
		return run("Import aligned cameras into OpenMVS", "InterfaceCOLMAP",
			"--input-file", photos, "--output-file", scene, "--image-folder", images)
	}); err != nil {
		return artifacts, err
	}
	denseScene := filepath.Join(root, "dense.mvs")
	cloud := filepath.Join(root, "dense.ply")
	if err := r.openMVSOutputStage("openmvs-dense", []string{denseScene, cloud}, func() error {
		return errors.Join(verifyOpenMVSFile(denseScene), verifyPLYOutput(r.Context, cloud, "vertex"))
	}, func() error {
		help, err := tools.help(r.Context, "DensifyPointCloud")
		if err != nil {
			return err
		}
		if len(maskArgs) > 0 && !strings.Contains(help, "--ignore-mask-label") {
			return errors.New("this OpenMVS build cannot use foreground masks during dense reconstruction")
		}
		args := []string{
			"--input-file", scene, "--output-file", denseScene,
			// A compressed native archive embeds the dense points and their
			// view observations. The separate public PLY has fixed-width
			// vertex records and remains usable in the sample preview.
			"--archive-type", "2",
			"--resolution-level", "0", "--max-resolution", openMVSResolution(cfg.Quality),
			"--tower-mode", "0", "--estimate-roi", "0", "--crop-to-roi", "false",
		}
		if strings.Contains(help, "--normalize-coordinates") {
			args = append(args, "--normalize-coordinates", "0")
		}
		args = append(openMVSCPUArgs(args, help), maskArgs...)
		return run("Compute and fuse depth maps on CPU", "DensifyPointCloud", args...)
	}); err != nil {
		return artifacts, err
	}
	artifacts = appendEngineArtifact(artifacts, engineArtifact(root, "Dense point cloud", "point-cloud", "dense.ply"))
	if !cfg.Mesh {
		return artifacts, nil
	}
	surface := filepath.Join(root, "surface.ply")
	if err := r.openMVSOutputStage("openmvs-mesh", []string{surface}, func() error {
		return verifyPLYOutput(r.Context, surface, "face")
	}, func() error {
		help, err := tools.help(r.Context, "ReconstructMesh")
		if err != nil {
			return err
		}
		// Avoid cropping away control geometry. Fill small holes without
		// smoothing away specimen surface detail. Measurements still check
		// topology and require a closed, consistently oriented surface.
		args := []string{
			"--input-file", denseScene, "--output-file", filepath.Join(root, "surface.mvs"),
			"--archive-type", "2", "--export-type", "ply",
			"--crop-to-roi", "false", "--close-holes", "100", "--smooth", "0",
		}
		return run("Build OpenMVS surface mesh", "ReconstructMesh", openMVSCPUArgs(args, help)...)
	}); err != nil {
		return artifacts, err
	}
	artifacts = appendEngineArtifact(artifacts, engineArtifact(root, "OpenMVS surface mesh", "mesh", "surface.ply"))
	if !cfg.Texture {
		return artifacts, nil
	}
	textured := filepath.Join(root, "textured.glb")
	var textureImages []string
	if err := r.openMVSOutputStage("openmvs-texture", []string{textured}, func() error {
		var err error
		textureImages, err = openMVSTextureImages(textured)
		return err
	}, func() error {
		help, err := tools.help(r.Context, "TextureMesh")
		if err != nil {
			return err
		}
		if !strings.Contains(help, "glb") || (len(maskArgs) > 0 && !strings.Contains(help, "--ignore-mask-label")) {
			return errors.New("this OpenMVS build does not provide the requested textured mesh export; use OpenMVS 2.4 or newer")
		}
		args := []string{
			"--input-file", scene, "--mesh-file", surface, "--output-file", filepath.Join(root, "textured.mvs"), "--export-type", "glb",
		}
		if strings.Contains(help, "--max-texture-size") {
			args = append(args, "--max-texture-size", "4096")
		}
		args = append(openMVSCPUArgs(args, help), maskArgs...)
		return run("Texture surface mesh on CPU", "TextureMesh", args...)
	}); err != nil {
		return artifacts, err
	}
	artifacts = appendEngineArtifact(artifacts, engineArtifact(root, "Textured surface (GLB)", "texture", "textured.glb"))
	for _, image := range textureImages {
		artifacts = appendEngineArtifact(artifacts, engineArtifact(root, "Texture image "+image, "texture", image))
	}
	return artifacts, nil
}

func (r colmapRun) openMVSOutputStage(stage string, outputs []string, validate, run func() error) error {
	stages := []string{"openmvs-import", "openmvs-dense", "openmvs-mesh", "openmvs-texture"}
	return r.checkedStage(stage, stages[slices.Index(stages, stage)+1:], outputs, validate, run)
}

func openMVSResolution(quality string) string {
	switch quality {
	case "draft":
		return "800"
	case "high":
		return "3200"
	default:
		return "1600"
	}
}

func openMVSCPUArgs(args []string, help string) []string {
	// CUDA-free builds do not recognize this option. On CUDA-capable
	// builds -2 explicitly selects the CPU implementation.
	if strings.Contains(help, "--cuda-device") {
		args = append(args, "--cuda-device", "-2")
	}
	return args
}

func verifyOpenMVSFile(path string) error {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("OpenMVS did not write %s; review the processing log", filepath.Base(path))
	}
	return nil
}

func openMVSTextureImages(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	var header [20]byte
	_, err = io.ReadFull(file, header[:])
	jsonSize := int64(binary.LittleEndian.Uint32(header[12:16]))
	if err != nil || string(header[:4]) != "glTF" || binary.LittleEndian.Uint32(header[4:8]) != 2 ||
		int64(binary.LittleEndian.Uint32(header[8:12])) != info.Size() || string(header[16:20]) != "JSON" ||
		jsonSize < 2 || jsonSize > min(info.Size()-20, 16<<20) {
		return nil, errors.New("OpenMVS did not write a valid textured GLB")
	}
	var manifest struct {
		Images []struct {
			URI        string `json:"uri"`
			BufferView *int   `json:"bufferView"`
		} `json:"images"`
	}
	if err := json.NewDecoder(io.LimitReader(file, jsonSize)).Decode(&manifest); err != nil || len(manifest.Images) == 0 {
		return nil, errors.New("OpenMVS GLB contains no texture images")
	}
	var files []string
	seen := make(map[string]bool, len(manifest.Images))
	for _, image := range manifest.Images {
		if image.URI == "" && image.BufferView != nil && *image.BufferView >= 0 {
			continue
		}
		name, err := url.PathUnescape(image.URI)
		if err != nil || !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, "/\\:?#") {
			return nil, errors.New("OpenMVS GLB references an invalid texture image path")
		}
		if !seen[name] {
			if err := verifyOpenMVSFile(filepath.Join(filepath.Dir(path), name)); err != nil {
				return nil, fmt.Errorf("OpenMVS GLB is missing texture image %s", name)
			}
			files = append(files, name)
			seen[name] = true
		}
	}
	return files, nil
}

func openMVSMaskPaths(imageDir string, maskNames []string) ([]calibratedMask, error) {
	// OpenMVS uses <photo-stem>.mask.png in the same directory as the
	// calibrated photo. Keep camera groups separate, and detect conflicting
	// extensions within one group before writing any masks.
	key := func(relative string) string {
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			return strings.ToLower(relative)
		}
		return relative
	}
	photos := make(map[string]bool, len(maskNames))
	for _, name := range maskNames {
		if !filepath.IsLocal(name) || !strings.HasSuffix(name, ".png") {
			return nil, fmt.Errorf("invalid warped foreground mask path %q", name)
		}
		photos[key(strings.TrimSuffix(name, ".png"))] = true
	}
	targets := make(map[string]bool, len(maskNames))
	sidecars := make([]calibratedMask, 0, len(maskNames))
	for _, name := range maskNames {
		photo := strings.TrimSuffix(name, ".png")
		target := strings.TrimSuffix(photo, filepath.Ext(photo)) + ".mask.png"
		if targets[key(target)] || photos[key(target)] {
			return nil, fmt.Errorf("OpenMVS foreground masks conflict at %q; give photos distinct base names within each camera group", target)
		}
		targets[key(target)] = true
		sidecars = append(sidecars, calibratedMask{name: name, photo: filepath.Join(imageDir, photo), path: filepath.Join(imageDir, target)})
	}
	return sidecars, nil
}

func writeOpenMVSMasks(ctx context.Context, warpedDir string, sidecars []calibratedMask) error {
	for _, mask := range sidecars {
		if err := ctx.Err(); err != nil {
			return err
		}
		warped := filepath.Join(warpedDir, mask.name)
		if err := writeOpenMVSMask(ctx, warped, mask.photo, mask.path); err != nil {
			return fmt.Errorf("prepare OpenMVS mask for %q: %w", mask.name, err)
		}
	}
	return nil
}

var openMVSDepthCacheFile = regexp.MustCompile(`^depth[0-9]+\.(?:dmap|geo\.dmap|adjusted(?:\.fast)?\.cmap)$`)

func removeOpenMVSDepthCache(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() && openMVSDepthCacheFile.MatchString(entry.Name()) {
			if err := removeEngineFile(filepath.Join(root, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeOpenMVSMask(ctx context.Context, maskPath, photoPath, target string) error {
	dimensions, err := calibratedPhotoSize(photoPath)
	if err != nil {
		return err
	}
	warped, err := loadMaskImage(maskPath)
	if err != nil {
		return err
	}
	bounds := warped.Bounds()
	if dimensions.Width != bounds.Dx() || dimensions.Height != bounds.Dy() {
		return fmt.Errorf("foreground mask is %dx%d but its calibrated image is %dx%d", bounds.Dx(), bounds.Dy(), dimensions.Width, dimensions.Height)
	}
	mask := image.NewGray(image.Rect(0, 0, dimensions.Width, dimensions.Height))
	for y := range dimensions.Height {
		if err := ctx.Err(); err != nil {
			return err
		}
		for x := range dimensions.Width {
			// COLMAP interpolates when warping. Restore the binary
			// foreground labels before OpenMVS evaluates the mask.
			if color.GrayModel.Convert(warped.At(bounds.Min.X+x, bounds.Min.Y+y)).(color.Gray).Y >= 128 {
				mask.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	return saveMask(target, mask)
}
