# Pointforge

Pointforge is a local photogrammetry workstation for georeferenced drone surveys and close-range specimens, including sediment freeze-cores. Its Go executable serves an embedded browser interface and supervises OpenDroneMap, COLMAP, and OpenMVS processes. The application and its interface run without a host Python installation. The proprietary Metashape installer and APIs served as workflow references.

<!-- pointforge-installation -->

## Run on Debian and Ubuntu

Use the `.deb` package for your architecture. `amd64` means 64-bit Intel or AMD and `arm64` means 64-bit ARM. Run `dpkg --print-architecture` to check.

```sh
sudo apt install "./Pointforge-linux-$(dpkg --print-architecture).deb"
```

Open **Pointforge** from the application menu or run `pointforge` in a terminal. To run without installing a package, extract the corresponding `.tar.gz` and run `./pointforge/pointforge`. The app opens the local browser using `xdg-open`. Install `xdg-utils` for opening the browser and outputs, and `zenity` or `kdialog` for the desktop file chooser. Paths can also be entered directly.

- **Drone survey.** Install Docker Engine for [Debian](https://docs.docker.com/engine/install/debian/) or [Ubuntu](https://docs.docker.com/engine/install/ubuntu/). Verify `docker info` works from the same user account as Pointforge. The CPU image supports amd64 and arm64. For the ODM GPU image, use an amd64 Linux system with NVIDIA hardware and the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html). [OpenDroneMap image tags](https://hub.docker.com/r/opendronemap/odm/tags)
- **Object and lab.** Install the repository package using `sudo apt install colmap` for alignment. Choose **OpenMVS (CPU)** for dense clouds and meshes, or **COLMAP (GPU)** with a compatible COLMAP build. Pointforge can use paths entered under **Engine settings**. [COLMAP for Debian and Ubuntu](https://colmap.github.io/install.html#debian-ubuntu) · [OpenMVS releases](https://github.com/cdcseacave/openMVS/releases)

## Run on macOS

Extract the ZIP for your Mac and open `Pointforge.app` from Finder. Use `Pointforge-macos-arm64.zip` for Apple Silicon and `Pointforge-macos-amd64.zip` for Intel. The app opens its local GUI in the default browser. The packaged binary targets macOS 12 or later. Docker Desktop and Homebrew have their own system requirements. This release has no Apple Developer ID notarization. If macOS prompts when opening the bundle, consult Apple's guidance for opening an app you trust. [Apple Gatekeeper guidance](https://support.apple.com/en-us/102445)

- **Drone survey.** Install and start [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/). Use the CPU OpenDroneMap image. The default image supports Apple Silicon and Intel. For images or projects on an external drive, allow Docker Desktop to share that location. [OpenDroneMap image tags](https://hub.docker.com/r/opendronemap/odm/tags) · [Docker file sharing](https://docs.docker.com/desktop/settings-and-maintenance/settings/#file-sharing)
- **Object and lab.** Install COLMAP and OpenMVS using the instructions below. COLMAP aligns the photos on the CPU and OpenMVS generates the dense cloud, mesh, and optional texture. [COLMAP Homebrew formula](https://formulae.brew.sh/formula/colmap) · [OpenMVS workflow](https://github.com/cdcseacave/openMVS/wiki/usage)

To pass a custom port or workspace, invoke `Pointforge.app/Contents/MacOS/pointforge -port 8785 -workspace /path/to/Pointforge` from a terminal.

### Set up dense freeze-core reconstruction on macOS

1. Run `brew install colmap`. Pointforge checks the standard Homebrew locations from Finder. If a Homebrew bottle is unavailable for your Mac, use the [COLMAP source build instructions](https://colmap.github.io/install.html).
2. On Apple Silicon with macOS 15 or later, download and extract `OpenMVS_macOS_arm64.zip` from the [OpenMVS 2.4.0 release](https://github.com/cdcseacave/openMVS/releases/tag/v2.4.0). On Intel or macOS 12–14, build the command-line tools from the [OpenMVS 2.4.0 source](https://github.com/cdcseacave/openMVS/tree/v2.4.0) using Xcode command line tools, CMake, and [the upstream vcpkg setup](https://github.com/cdcseacave/openMVS/wiki/Building).
3. In Pointforge, choose **Object and lab**. Open **Engine settings** and select the extracted OpenMVS folder or the folder containing its command-line tools. Open **Check engines** and click **Run checks**. Select **Dense point cloud**, **3D mesh**, and optionally **Texture mesh**. **OpenMVS (CPU)** is selected automatically on macOS.
4. Configure camera-position masks and run the reconstruction. Inspect the surface, then use **Measurements** to calibrate the mesh, set the cut, and calculate volume. A PLY mesh can be measured directly if it meets the closure checks.

For an Intel source build, install the build tools with `brew install cmake ninja automake autoconf autoconf-archive libtool`. With `VCPKG_ROOT` set and vcpkg bootstrapped, run the following in the OpenMVS checkout and select `build/bin` in Pointforge. Use `arm64-osx` for an Apple Silicon source build.

```sh
cmake -S . -B build -G Ninja -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_TOOLCHAIN_FILE="$VCPKG_ROOT/scripts/buildsystems/vcpkg.cmake" \
  -DVCPKG_TARGET_TRIPLET=x64-osx -DOpenMVS_USE_CUDA=OFF \
  -DOpenMVS_USE_PYTHON=OFF -DOpenMVS_BUILD_VIEWER=OFF
cmake --build build --parallel
```

## Run on Windows

1. Double-click the downloaded `Pointforge.exe`. Pointforge opens an authorized tab in your default browser.
2. Set up the engine for your workflow. For **Aerial survey**, install Docker with Linux containers, start its daemon, and make `docker` available on PATH. The first job pulls the OpenDroneMap image if needed. For **Object and lab**, extract the [official COLMAP Windows release](https://github.com/colmap/colmap/releases) and select its directory or `colmap.exe`. Select **OpenMVS (CPU)** with the [OpenMVS Windows archive](https://github.com/cdcseacave/openMVS/releases/tag/v2.4.0), or use **COLMAP (GPU)** with compatible hardware and COLMAP binaries.
3. Keep the Pointforge terminal window open while jobs run. To reopen the interface after closing its tab, launch Pointforge again. To run on a different port or keep the project registry on your working drive, launch `Pointforge.exe -port 8785 -workspace D:\Pointforge` from PowerShell.

### Engine compatibility for Pointforge 0.4.1

The Windows package completed a synthetic freeze-core workflow with COLMAP 4.1.0 CPU and OpenMVS 2.4.0 CPU, including dense reconstruction, meshing, texturing, and measurement. COLMAP 3.13.0 rejects the image-size option that Pointforge supplies. The COLMAP 4.2.1 Windows four-thread matcher aborted in testing, and a separate one-thread matcher run completed. The macOS package and full freeze-core workflow on a Mac still need native verification.

## Build from source

Builds require [Go](https://go.dev/dl/) 1.23 or later. The packaged app includes the frontend and runs without Go or Python. Run from this directory.

```powershell
go test ./...
go build -trimpath -o bin/Pointforge.exe .
```

On Linux or macOS, build a local executable with `go build -trimpath -o bin/pointforge .`. To produce the Debian packages, portable Linux archives, and macOS application ZIPs from any supported host, run `go run ./tools/release`. The packages are written to `bin/`.

## Workflow Templates

Open **Workflow Templates** in the sidebar and choose the RGB survey or DJI Mavic 3M multispectral template. Each wizard follows the corresponding import and export workflows used as references for Pointforge. It checks the input inventory, explains the settings, and shows the planned outputs before queuing the workflow.

| Template | Supply | Receive |
|---|---|---|
| RGB survey | A folder of overlapping JPG/JPEG photos, including subfolders | A colored LAZ and export report |
| DJI Mavic 3M multispectral | Original TIFFs with matching `_MS_G`, `_MS_R`, `_MS_RE`, and `_MS_NIR` filenames in each capture folder | An XYZ TXT with available point fields and a column manifest. The wizard also offers a multispectral orthophoto. |

Both templates accept an existing LAS or LAZ if alignment and dense reconstruction are already complete. Photo jobs require Docker and use OpenDroneMap 3.6.2. Exports can use a native PDAL installation or PDAL from the same OpenDroneMap Docker image. Set an explicit PDAL executable in the wizard if it is outside the search path.

### Input and calibration checks

- The RGB template collects JPEGs recursively and excludes TIFFs. The multispectral template requires four original single-band TIFFs with matching embedded XMP names for Green, Red, Red Edge and NIR. Each band needs consistent spelling and capitalization across the capture set. The wizard reports why it skipped incomplete captures, duplicate bands, or incompatible metadata. When requested, the orthophoto must contain all four named spectral bands. A TIFF alpha band can mark covered pixels.
- Pointforge stages selected photos in Docker through read-only links and writes a CSV mapping source paths to reconstruction names. If a camera positions or ground control file refers to a duplicated basename, supply the matching relative path. Keep the source files in place while processing or retrying. Retries check each photo's file identity and timestamps and hash the full photo when the filesystem cannot supply a stable file identity or change timestamp. Create a new job after changing source photos or when resuming an older photo job whose ODM cache predates those checks.
- Use original images with embedded camera metadata. Supply a camera positions file or ground control if EXIF positions are missing or need correction. Check the survey CRS, RTK accuracy, and camera and antenna settings before using georeferenced output. The template retains native ODM intermediates and uses high alignment and dense quality. Its matching and filtering settings follow ODM's algorithms and presets.
- For multispectral photos, the wizard defaults to camera and sun-sensor calibration. Use original irradiance metadata, GPS, and capture times for that correction. ODM may fall back to camera-only calibration when sun-sensor data are missing. For a required reflectance panel or panel CSV, calibrate upstream using the panel workflow. Use the orthophoto for raster band reflectance. The TXT preserves only the attributes present in its source cloud. [OpenDroneMap radiometric calibration](https://docs.opendronemap.org/arguments/radiometric-calibration/)

### Filtering and export checks

- Photo workflows can filter by the number of views supporting each point. OpenDroneMap 3.6.2 records that count in LAS `UserData`. For an imported cloud, enter its actual confidence field, usually `Confidence`. If the field is absent, the export asks you to provide a scored file or turn off filtering. The cutoff keeps values at or above the entered value. Use 2 to remove scores 0 and 1, or 3 if your lab also excludes score 2. [ODM view-count export](https://raw.githubusercontent.com/OpenDroneMap/ODM/v3.6.2/stages/odm_georeferencing.py)
- Original photos and input clouds remain in place. The export report records point counts, the filter, available dimensions, and the coordinate reference system when present. The TXT has whitespace-separated columns in the order listed by the report. Keep this report with the TXT to retain its CRS and column definitions. The output name uses the project name and the earliest capture timestamp from EXIF, with `undated` when no timestamp is available. You can enter a timestamp manually for an existing cloud.

## Aerial survey

1. Select the folder containing the overlapping pictures directly inside it. Use EXIF geotags, an [ODM camera locations file](https://docs.opendronemap.org/geo/), or an [ODM ground control file](https://docs.opendronemap.org/gcp/). For survey-grade output, validate against independent control and check the vertical datum.
2. Set quality and optional output resolution in centimetres per pixel. Pointforge builds a LAZ point cloud and a DSM GeoTIFF. It can also request an orthophoto, a bare-earth DTM, a COPC cloud, and an aerial mesh. Use the engine quality report and open LAZ/COPC and GeoTIFF in a GIS or point-cloud viewer. The in-app point preview reads PLY.
3. Choose a project location on a disk with room for depth maps, intermediate files, and outputs. Aerial inputs are mounted read-only and the application stores paths instead of uploading imagery through the browser. The engine's scratch and result files may take substantial additional space.
4. For large surveys, first benchmark a representative area, then configure the **Split size** in images, **Split overlap** in metres, and a concurrency appropriate for the workstation. ODM splits spatially overlapping submodels and merges the resulting products. Full 3D mesh export is available in unsplit jobs. Read the [ODM large dataset guide](https://docs.opendronemap.org/large/) for resource sizing and distributed Split-Merge. This app manages a single local worker. Multi-terabyte throughput depends on image resolution, overlap, scratch storage, and hardware and has not been benchmarked.

The aerial workflow follows the alignment, dense reconstruction, and elevation products in the [Hydro-Informatics drone tutorial](https://hydro-informatics.com/drone-processing/). Pointforge uses ODM's own reconstruction parameters and coordinate system handling. The default CPU Docker image is `opendronemap/odm:latest`. For repeatable work, set the exact tag or digest you validated in the **Docker image** field. GPU mode also needs Docker GPU support.

## Freeze-core and close-range specimens

1. Put each camera position's photo series in its own folder under a common image root. Choose overlapping views from a single turn of the specimen and enter one blank-background image per camera folder. Use **Exclude filenames** for label shots. A referenced blank frame inside the source folder is excluded automatically. Use JPEG or PNG of the same dimensions for background masking.
2. Start with a background tolerance around 22 to 35 if lighting matches the notes. Pointforge compares the RMS RGB difference with the blank image for each pixel. Review the mask preview on representative images before running. The result is a black-and-white PNG per photo under `background-masks`. Generated masks are used in feature extraction and fusion. You can also prepare refined masks in an image editor and supply a COLMAP mask directory containing paths such as `camera_low/image001.jpg.png`. For manual masks, place only reconstruction photos in the source folders.
3. Run **Object and lab**. Choose exhaustive matching for smaller multi-position capture sets. Choose sequential matching when filename order follows a continuous capture sequence. Camera grouping by folder assumes shared camera intrinsics within each folder. The sparse PLY shows alignment. Choose **OpenMVS (CPU)** or **COLMAP (GPU)** for the dense cloud and surface mesh. If OpenMVS writes texture images alongside its GLB, keep the listed images in the same folder as the GLB and preserve their filenames. COLMAP texturing requires a build that includes `mesh_texturer`.
4. Inspect the surface and locate the sediment cut marker. Use the PLY preview to estimate marker distances and transfer a picked cut coordinate, or enter measurements in raw model units from a mesh editor. Enter three different reference lengths in millimetres. Pointforge fits a single scale from the scale bars and reports residuals against a configurable tolerance, initially 3 mm. Review residuals before using the volume.
5. In **Measurements**, pick the reconstructed PLY or a cleaned triangle PLY from a mesh editor. Select the side of a cut plane to keep and optionally retain the largest component to remove disconnected fragments. The app closes an eligible single planar cut boundary and checks that the result is watertight before measuring area and volume. For attached scale bars, arbitrary trimming, or non-planar holes, edit the original mesh in a mesh editor and import the cleaned PLY. The original model is preserved. The calibrated PLY stores coordinates in millimetres.
6. To calculate porosity, enter the independently measured pure solid volume. The mesh supplies the enclosed volume. If the measured envelope includes a known lance volume, enter it to subtract it from the bulk volume. The uncorrected porosity is `100 × (1 − solid volume / bulk volume)`. The optional freeze-core correction subtracts 9.17% of the difference between the bulk and solid volumes from the bulk volume before calculating porosity. Use it when that model's frozen-core assumptions apply. Pointforge writes the measurement and scale residuals to JSON, plus a CSV summary for the worksheet. [Seitz (2020), equation 3.1](https://d-nb.info/1226156045/34#page=73) · [Negreiros et al. (2023)](https://doi.org/10.1002/rra.4145)

## Jobs and data

- One reconstruction runs at a time. Jobs, logs and outputs survive browser refreshes. Resume interrupted jobs to reuse valid stages. ODM can also restart from a selected engine stage. For changed input photos, reference images, or settings, create a new job.
- Queuing a rerun withdraws its published engine files until the run can publish validated outputs. Wait for in-app file operations to finish before resuming. Desktop tools that opened the project folder directly can still see the engine's working files, which the rerun may replace.
- If the Pointforge process is forcibly closed while Docker is running, the engine can continue writing to disk. The job log includes the Docker container name. Let that container finish or stop it in Docker before resuming the job.
- Closing the browser tab leaves background jobs running. Use **Quit** in the browser when the queue is idle to stop the local application. From a terminal, Ctrl+C requests shutdown and interrupts any active job.
- The default project registry lives under `%APPDATA%\Pointforge` on Windows, `$XDG_CONFIG_HOME/Pointforge` or `~/.config/Pointforge` on Linux, and `~/Library/Application Support/Pointforge` on macOS. Each project folder holds its own intermediate data, engine logs and outputs. Choose another project location during job setup for large runs.
- Pointforge listens on loopback. On a headless machine, run `pointforge -port 8784 -no-browser` and open the full private launch URL printed in the terminal. To connect from another computer, forward the same port with `ssh -L 8784:127.0.0.1:8784 user@host` and keep the fragment on the printed URL. Enter paths as seen by the machine running Pointforge. API clients supply the launch token as `Authorization: Bearer <token>` on every API request and send `X-Pointforge: 1` on POST requests. Keep the launch URL and token private.
- The sample viewer limits the number of PLY points sent to the browser. Use desktop geospatial and mesh tools for full-resolution inspection and precise edits. The core measurement parser accepts triangle PLY up to four million vertices and eight million faces and verifies closure and edge consistency.
- Pointforge is MIT licensed. OpenDroneMap, COLMAP, OpenMVS and Docker are obtained separately and have their own licensing terms. [OpenDroneMap commands](https://docs.opendronemap.org/arguments/) · [COLMAP commands](https://colmap.github.io/cli.html) · [OpenMVS commands](https://github.com/cdcseacave/openMVS/wiki/usage)

## Documentation

In the source checkout, see the [documentation index](docs/index.md) and the [guide to publishing on Read the Docs Community](docs/publishing.md).
