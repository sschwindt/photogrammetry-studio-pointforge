import {api, busy, byId, checkbox, choiceField, icon, notice, numberField, pathField} from './fields.js';

const qualityOptions = [['standard', 'Standard'], ['draft', 'Draft'], ['high', 'High']];

function advanced(title, fields) {
  return `<details class="additional"><summary>${title}${icon('down')}</summary><div class="option-section">${fields}</div></details>`;
}

const aerial = `
  ${choiceField('drone-quality', 'quality', 'Reconstruction quality', qualityOptions)}
  <div class="field"><span class="field-label">Additional outputs</span>
    <div class="check-row">
      ${checkbox('orthophoto', 'Orthophoto', true)}${checkbox('dtm', 'Ground model')}${checkbox('mesh', '3D mesh')}${checkbox('copc', 'COPC point cloud')}
    </div>
    <small class="field-help">Each survey produces a point cloud and a digital surface model (DSM).</small>
  </div>
  ${advanced('Georeferencing and large surveys', `
    ${pathField('gcp-file', 'gcpFile', 'Ground control file', 'file', 'Optional ODM GCP text file')}
    ${pathField('geo-file', 'geoFile', 'Camera positions file', 'file', 'Optional ODM geolocation text file', 'By default, uses GPS metadata in the photographs.')}
    <div class="field-row">
      ${numberField('dem-resolution', 'demResolution', 'DEM pixel size (cm)', 'min="0.01" step="any" placeholder="Engine default"')}
      ${numberField('ortho-resolution', 'orthoResolution', 'Ortho pixel size (cm)', 'min="0.01" step="any" placeholder="Engine default"')}
    </div>
    <div class="field-row">
      ${numberField('drone-split', 'split', 'Images per split', 'min="1" step="1" placeholder="No split"')}
      ${numberField('drone-overlap', 'splitOverlap', 'Split overlap (m)', 'min="0" step="any" placeholder="Engine default"')}
    </div>
    <small class="field-help">Splitting geographically tagged surveys caps the nominal images per submodel. Full 3D meshes require an unsplit survey.</small>`)}
  ${advanced('Engine settings', `
    ${checkbox('gpu', 'Use ODM GPU image')}
    <small id="odm-platform-help" class="field-help" hidden>OpenDroneMap uses the CPU on macOS.</small>
    <div class="field"><label for="odm-image">Docker image</label><input id="odm-image" name="odmImage" placeholder="opendronemap/odm:latest"></div>
    ${numberField('drone-threads', 'threads', 'CPU threads', 'min="1" step="1" placeholder="Engine default"')}`)}
`;

const object = `
  <div class="field-row">
    ${choiceField('object-quality', 'quality', 'Reconstruction quality', qualityOptions)}
    ${choiceField('object-matcher', 'matcher', 'Matching', [['exhaustive', 'All photo pairs'], ['sequential', 'Neighboring photos']])}
  </div>
  <div class="field"><span class="field-label">Outputs</span>
    ${choiceField('dense-engine', 'denseEngine', 'Dense reconstruction engine', [['colmap', 'COLMAP (GPU)'], ['openmvs', 'OpenMVS (CPU)']])}
    <div class="check-row">
      ${checkbox('dense', 'Dense point cloud', true)}${checkbox('mesh', '3D mesh', true)}${checkbox('texture', 'Texture mesh')}
    </div><small id="object-output-help" class="field-help">The COLMAP dense engine requires a compatible GPU build.</small>
  </div>
  ${advanced('Camera groups and masks', `
    ${choiceField('camera-mode', 'cameraMode', 'Camera intrinsics', [['auto', 'Detect from image metadata'], ['folder', 'One camera per folder']])}
    ${pathField('object-masks', 'maskDir', 'Existing mask folder', 'directory', 'Optional COLMAP masks', 'Mirror the image paths and append .png, for example camera_low/photo.jpg.png. White pixels are retained.')}
    <div class="field"><span class="field-label">Generate turntable masks</span><small class="field-help">Add a group for each camera-position folder. Use an empty image from the same camera position and lighting. Preview the mask before processing.</small></div>
    <div id="background-groups" class="option-section"></div>
    <button type="button" id="add-background" class="button">Add camera group</button>`)}
  ${advanced('Engine settings', `
    ${checkbox('gpu', 'Use GPU in COLMAP', true)}
    ${pathField('colmap-path', 'colmapPath', 'COLMAP executable', 'file', 'Optional path to COLMAP')}
    ${pathField('openmvs-path', 'openmvsPath', 'OpenMVS installation', 'directory', 'Optional path to the OpenMVS folder')}
    ${numberField('object-threads', 'threads', 'CPU threads', 'min="1" step="1" placeholder="Engine default"')}`)}
`;

export function setupReconstructionForm(onCreated) {
  const form = byId('job-form');
  const submit = byId('run-button');
  const error = byId('form-error');
  let backgroundID = 0;
  byId('workflow-fields').innerHTML = `
    <fieldset class="workflow-options option-section" id="aerial-options">${aerial}</fieldset>
    <fieldset class="workflow-options option-section" id="object-options" hidden disabled>${object}</fieldset>`;

  const choices = [...document.querySelectorAll('[name=workflow]')];
  const rememberedChoice = choices.find(control => control.value === localStorage.getItem('pointforge.workflow'));
  if (rememberedChoice) rememberedChoice.checked = true;
  for (const id of ['odm-image', 'colmap-path', 'openmvs-path']) {
    const input = byId(id);
    const key = `pointforge.${id}`;
    input.value = localStorage.getItem(key) || '';
    input.addEventListener('input', () => localStorage.setItem(key, input.value));
  }
  let workflow = 'aerial';
  function updateWorkflow() {
    workflow = document.querySelector('[name=workflow]:checked').value;
    localStorage.setItem('pointforge.workflow', workflow);
    const aerialMode = workflow === 'aerial';
    byId('aerial-options').hidden = !aerialMode;
    byId('aerial-options').disabled = !aerialMode;
    byId('object-options').hidden = aerialMode;
    byId('object-options').disabled = aerialMode;
    byId('pipeline-name').textContent = aerialMode ? 'OpenDroneMap' : 'COLMAP';
    byId('job-name').placeholder = aerialMode ? 'e.g. River reach survey' : 'e.g. Sediment core 03';
    notice(error);
  }
  choices.forEach(control => control.addEventListener('change', updateWorkflow));
  updateWorkflow();

  const aerialOptions = byId('aerial-options');
  const aerialMesh = aerialOptions.querySelector('[name=mesh]');
  const aerialGPU = aerialOptions.querySelector('[name=gpu]');
  let odmDefault = 'opendronemap/odm:latest';
  function showODMDefault() { byId('odm-image').placeholder = aerialGPU.checked ? 'opendronemap/odm:gpu' : odmDefault; }
  aerialGPU.addEventListener('change', showODMDefault);
  const split = byId('drone-split');
  split.addEventListener('input', () => {
    aerialMesh.disabled = Number(split.value) > 0;
    if (aerialMesh.disabled) aerialMesh.checked = false;
  });

  const objectOptions = byId('object-options');
  const dense = objectOptions.querySelector('[name=dense]');
  const mesh = objectOptions.querySelector('[name=mesh]');
  const texture = objectOptions.querySelector('[name=texture]');
  const objectGPU = objectOptions.querySelector('[name=gpu]');
  const denseEngine = byId('dense-engine');
  const preferredEngine = localStorage.getItem('pointforge.denseEngine');
  if (preferredEngine === 'openmvs') denseEngine.value = 'openmvs';
  let colmapCPU = false;
  let macOS = false;
  let openMVSReady = false;
  function updateObjectOutputs() {
    const useOpenMVS = denseEngine.value === 'openmvs';
    objectGPU.disabled = macOS || colmapCPU;
    if (objectGPU.disabled) objectGPU.checked = false;
    dense.disabled = !useOpenMVS && objectGPU.disabled;
    if (dense.disabled || (!useOpenMVS && !objectGPU.checked)) dense.checked = false;
    mesh.disabled = !dense.checked;
    if (mesh.disabled) mesh.checked = false;
    texture.disabled = !mesh.checked;
    if (texture.disabled) texture.checked = false;
    byId('object-output-help').textContent = useOpenMVS
      ? openMVSReady
        ? 'OpenMVS builds the dense cloud and mesh on the CPU.'
        : 'Install OpenMVS and select its folder under Engine settings for CPU reconstruction.'
      : 'The COLMAP dense engine requires a compatible GPU build.';
  }
  denseEngine.addEventListener('change', () => {
    localStorage.setItem('pointforge.denseEngine', denseEngine.value);
    updateObjectOutputs();
  });
  dense.addEventListener('change', () => {
    if (dense.checked && denseEngine.value === 'colmap') objectGPU.checked = true;
    updateObjectOutputs();
  });
  mesh.addEventListener('change', updateObjectOutputs);
  objectGPU.addEventListener('change', updateObjectOutputs);
  updateObjectOutputs();

  function addBackground() {
    const id = `background-${++backgroundID}`;
    const fieldset = document.createElement('fieldset');
    fieldset.className = 'subpanel background-group';
    fieldset.innerHTML = `<legend>Camera-position group</legend>
      <div class="field"><label for="${id}-folder">Image subfolder</label><input id="${id}-folder" data-group="folder" placeholder="e.g. camera_low (or . for the root)"></div>
      ${pathField(`${id}-reference`, 'reference', 'Empty background photograph', 'file', 'Path to background image')}
      ${numberField(`${id}-tolerance`, 'tolerance', 'Mask tolerance', 'min="1" max="255" step="1" value="28"', 'Start around 22 to 35 for the sediment-core setup.')}
      <div class="field"><label for="${id}-exclude">Other files to omit</label><textarea id="${id}-exclude" rows="2" placeholder="e.g. label.jpg, test.jpg"></textarea></div>
      <details class="additional"><summary>Preview a mask${icon('down')}</summary><div class="option-section">
        ${pathField(`${id}-example`, 'example', 'Sample photograph', 'file', 'An object photo from this group')}
        <button type="button" class="button" data-preview>Generate preview</button>
        <p class="notice notice-error" role="alert" data-error hidden></p>
        <img alt="Background mask preview with excluded pixels highlighted" class="mask-result" hidden>
      </div></details>
      <button type="button" class="button button-small" data-remove>Remove group</button>`;
    const image = fieldset.querySelector('img');
    let previewURL = '';
    const releasePreview = () => { if (previewURL) URL.revokeObjectURL(previewURL); };
    fieldset.querySelector('[data-remove]').addEventListener('click', () => { releasePreview(); fieldset.remove(); });
    const preview = fieldset.querySelector('[data-preview]');
    preview.addEventListener('click', () => busy(preview, async () => {
      const errorBox = fieldset.querySelector('[data-error]');
      notice(errorBox);
      image.hidden = true;
      try {
        const blob = await api('mask-preview', {
          image: byId(`${id}-example`).value.trim(),
          reference: byId(`${id}-reference`).value.trim(),
          tolerance: Number(byId(`${id}-tolerance`).value),
        });
        if (!fieldset.isConnected) return;
        releasePreview();
        previewURL = URL.createObjectURL(blob);
        image.src = previewURL;
        image.hidden = false;
      } catch (requestError) { notice(errorBox, requestError.message); }
    }));
    byId('background-groups').append(fieldset);
    byId(`${id}-folder`).focus();
  }

  byId('add-background').addEventListener('click', addBackground);
  const groupData = () => [...document.querySelectorAll('.background-group')].map(group => ({
    folder: group.querySelector('[data-group=folder]').value.trim(),
    reference: group.querySelector('[name=reference]').value.trim(),
    tolerance: Number(group.querySelector('[name=tolerance]').value),
    exclude: group.querySelector('textarea').value.split(/[\r\n,]+/).map(entry => entry.trim()).filter(Boolean),
  }));

  form.addEventListener('submit', event => {
    event.preventDefault();
    busy(submit, async () => {
      notice(error);
      const scope = workflow === 'aerial' ? aerialOptions : objectOptions;
      const config = {
        name: byId('job-name').value.trim(),
        workflow,
        imageDir: byId('image-dir').value.trim(),
        projectRoot: byId('output-dir').value.trim(),
      };
      for (const input of scope.querySelectorAll(':is(input, select)[name]')) {
        if (input.closest('.background-group') || input.disabled) continue;
        if (input.type === 'checkbox') config[input.name] = input.checked;
        else if (input.value.trim()) config[input.name] = input.type === 'number' ? Number(input.value) : input.value.trim();
      }
      if (workflow === 'object') {
        config.backgroundGroups = groupData();
        if (config.dense) config.denseEngine = denseEngine.value;
      }
      try { onCreated(await api('jobs', config)); }
      catch (requestError) { notice(error, requestError.message); }
    });
  });

  form.addEventListener('invalid', event => {
    let panel = event.target.closest('details');
    while (panel) {
      panel.open = true;
      panel = panel.parentElement.closest('details');
    }
  }, true);
  return {
    defaults(status) {
      if (status.workspace) byId('output-dir').placeholder = status.workspace;
      if (status.defaults?.odmImage) odmDefault = status.defaults.odmImage;
      colmapCPU = status.engines?.colmap?.endsWith(' (CPU)') ?? false;
      openMVSReady = /^ready\b/i.test(status.engines?.openmvs || '');
      macOS = status.platform === 'darwin';
      if (macOS) {
        denseEngine.value = 'openmvs';
        denseEngine.disabled = true;
        aerialGPU.checked = false;
        aerialGPU.disabled = true;
        byId('odm-platform-help').hidden = false;
      } else if (colmapCPU && openMVSReady && !localStorage.getItem('pointforge.denseEngine')) {
        denseEngine.value = 'openmvs';
      }
      updateObjectOutputs();
      showODMDefault();
    },
    engineOptions() {
      const odmImage = byId('odm-image').value.trim() || (aerialGPU.checked ? 'opendronemap/odm:gpu' : '');
      return {odmImage, colmapPath: byId('colmap-path').value.trim(), openmvsPath: byId('openmvs-path').value.trim()};
    },
    showError(message) { notice(error, message); },
  };
}
