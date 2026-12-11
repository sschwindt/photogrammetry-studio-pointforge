import {api, busy, byId, choiceField, displayNumber, icon, notice, numberField, pathField} from './fields.js';

const templates = {
  rgb: {
    label: 'RGB survey',
    description: 'Align RGB photos and export a colored LAZ point cloud.',
    project: 'RGB_EXPORT',
    format: 'LAZ',
    icon: 'aerial',
    scripts: ['importing_rgb_photos.py', 'rgb_conf_and_laz_export.py'],
    sourceNotes: [
      'Collects JPG and JPEG photos from the chosen folder and its subfolders. TIFF images are excluded.',
      'The script saves keypoints and depth maps and requests camera calibration, orientation, accuracy, and antenna data from XMP. Check the survey reference metadata before processing.',
    ],
  },
  multispectral: {
    label: 'DJI Mavic 3M multispectral',
    description: 'Group four bands per capture and export the point cloud as XYZ text.',
    project: 'MS_EXPORT',
    format: 'TXT',
    icon: 'layers',
    scripts: ['importing_multispektral_sun_refl.py', 'multispektral_conf_and_txt_export.py'],
    sourceNotes: [
      'Supply the original single-band TIFFs ending in _MS_G, _MS_R, _MS_RE, and _MS_NIR. The four files need the same capture prefix, the same folder, and matching embedded XMP band names.',
      'The source workflow normalizes band sensitivity, defaults to sun-sensor calibration, and leaves panel calibration off. This wizard uses the available ODM radiometric modes. Handle panel targets and panel CSV calibration in a separate processing step when required.',
      'Export an orthophoto to retain the separate raster bands at the selected calibration setting. The TXT file carries the available point attributes.',
    ],
  },
};

const steps = [
  {label: 'Template', action: 'Continue'},
  {label: 'Inputs', action: 'Check inputs'},
  {label: 'Processing', action: 'Review workflow'},
  {label: 'Review', action: 'Queue workflow'},
];

export function templateLabel(kind) {
  return templates[kind]?.label ?? 'Workflow template';
}

function chooseTemplate() {
  return `<fieldset class="template-options">
    <legend class="sr-only">Workflow template</legend>
    ${Object.entries(templates).map(([kind, template]) => `<label class="mode template-option">
      <input type="radio" name="kind" value="${kind}">
      <span class="mode-icon">${icon(template.icon)}</span>
      <span><strong>${template.label}</strong><small>${template.description}</small></span>
      <span class="radio-indicator" aria-hidden="true"></span>
    </label>`).join('')}
  </fieldset>`;
}

function chooseInputs(template) {
  return `<fieldset class="template-options">
    <legend class="field-label">Starting point</legend>
    <div class="check-row">
      <label class="check-field"><input type="radio" name="input" value="photos"> Survey photographs</label>
      <label class="check-field"><input type="radio" name="input" value="pointCloud"> Existing LAS or LAZ</label>
    </div>
  </fieldset>
  <div data-template-input="photos">
    ${pathField('template-photos', 'imageDir', 'Survey image folder', 'directory', 'Select a local folder', template.sourceNotes[0])}
  </div>
  <div data-template-input="pointCloud">
    ${pathField('template-cloud', 'cloudPath', 'Existing point cloud', 'file', 'Select a LAS or LAZ file', 'The export uses the coordinates and point attributes already present in this file.')}
  </div>
  <div class="field">
    <label for="template-name">Project name</label>
    <input id="template-name" name="name" maxlength="100" required>
  </div>
  ${pathField('template-workspace-folder', 'projectRoot', 'Workspace folder', 'directory', 'Use the default workspace', 'Pointforge writes the outputs to a new project folder here.')}
  <div class="field">
    <label for="template-stamp">Capture timestamp <span class="field-help">optional</span></label>
    <input id="template-stamp" name="captureStamp" maxlength="15" pattern="[0-9]{8}_[0-9]{6}" placeholder="YYYYMMDD_HHMMSS">
    <small class="field-help">Leave blank to use the earliest available capture timestamp or “undated” when it is unavailable.</small>
  </div>`;
}

function chooseProcessing(config) {
  const isPhotos = config.input === 'photos';
  const isMultispectral = config.kind === 'multispectral';
  const filter = isPhotos ? 'Filter by supporting views' : 'Filter by a confidence field';
  return `${isPhotos ? `<section class="template-settings" aria-label="Reconstruction settings">
    <p class="notice">The photo workflow aligns cameras and builds a high quality dense cloud with point colors. OpenDroneMap keeps intermediate files for resuming the job.</p>
    ${pathField('template-geo', 'geoFile', 'Photo positions file', 'file', 'Optional ODM camera locations file', 'Use photo geotags, a positions file, or ground control to locate the survey. Check the coordinate system and units.')}
    ${pathField('template-control', 'gcpFile', 'Ground control file', 'file', 'Optional ODM ground control file', 'In either reference file, use paths relative to the image folder if photo names repeat.')}
    ${numberField('template-threads', 'threads', 'Worker threads', 'min="1" step="1" placeholder="Engine default"')}
    ${isMultispectral ? choiceField('template-radiometry', 'radiometricCalibration', 'Radiometric calibration', [
      ['camera+sun', 'Camera and sun-sensor metadata'],
      ['camera', 'Camera metadata'],
      ['none', 'Disabled'],
    ]) : ''}
    <label class="check-field"><input type="checkbox" name="orthophoto"> Export ${isMultispectral ? 'the multispectral' : 'an RGB'} orthophoto</label>
  </section>` : ''}
  <section class="template-settings" aria-label="Point filtering and export">
    <label class="check-field"><input type="checkbox" name="filterConfidence"> ${filter}</label>
    <div id="template-filter-options" class="template-settings">
      ${isPhotos ? '' : `<div class="field"><label for="template-confidence-dimension">Point dimension</label>
        <input id="template-confidence-dimension" name="confidenceDimension" required>
        <small class="field-help">Enter the name of the confidence field stored in the LAS or LAZ, such as Confidence.</small>
      </div>`}
      ${numberField('template-cutoff', 'minConfidence', isPhotos ? 'Minimum supporting views' : 'Minimum confidence', isPhotos ? 'min="0" max="255" step="1" required' : 'min="0" step="any" required', isPhotos
        ? 'OpenMVS counts the views supporting each point. A minimum of 2 drops points supported by fewer than two views.'
        : 'Pointforge retains points at or above this value. The script comments specify dropping 0 and 1, while the code also passes 2 as the upper limit. Use 3 to drop 2 as well for integer confidence counts.')}
    </div>
    ${pathField('template-pdal', 'pdalPath', 'PDAL executable', 'file', 'Use automatic engine discovery', 'Set this path if Pointforge needs a specific PDAL installation for the export.')}
  </section>`;
}

function reviewMarkup() {
  return `<dl id="template-review-values" class="template-review"></dl>
    <p class="notice">Pointforge queues the selected stages and writes a new export. You can follow processing under Jobs.</p>`;
}

function addDefinition(list, title, value) {
  const term = document.createElement('dt');
  term.textContent = title;
  const detail = document.createElement('dd');
  detail.textContent = String(value);
  list.append(term, detail);
}

function addListItems(list, values) {
  for (const value of values) {
    const item = document.createElement('li');
    item.textContent = value;
    list.append(item);
  }
}

export function setupWorkflowTemplates(onCreated) {
  const workspace = byId('template-workspace');
  workspace.innerHTML = `<ol id="template-steps" class="template-steps" aria-label="Workflow steps">
    ${steps.map(({label}, index) => `<li><span class="template-step-number">${index + 1}</span><span>${label}</span></li>`).join('')}
  </ol>
  <div class="template-layout">
    <form id="workflow-template-form" class="panel template-form" autocomplete="off">
      <header class="panel-header">
        <div><h2 id="template-step-heading" tabindex="-1"></h2><p id="template-step-description"></p></div>
      </header>
      <div class="panel-body template-fields">
        <div id="template-step-fields" class="template-fields"></div>
        <p id="template-error" class="notice notice-error" role="alert" hidden></p>
      </div>
      <footer class="panel-footer">
        <button type="button" class="button" id="template-back">Back</button>
        <button type="submit" class="button button-primary" id="template-next"></button>
      </footer>
    </form>
    <aside id="template-guidance" class="panel">
      <header class="panel-header"><h2 id="template-guidance-heading">Script notes</h2></header>
      <div class="panel-body template-guide-body">
        <ul id="template-notes"></ul>
        <details class="additional" id="template-original-scripts">
          <summary>Source scripts ${icon('down')}</summary>
          <ul id="template-scripts"></ul>
          <p>The source scripts use high accuracy, generic preselection, limits of 40,000 keypoints and 4,000 tie points, and no reference preselection. Their high depth setting uses a downscale of 2 and mild filtering. Pointforge applies its engine’s high quality settings.</p>
        </details>
        <section id="template-inspection" hidden aria-labelledby="template-inspection-title">
          <h3 id="template-inspection-title">Input inventory</h3>
          <dl id="template-inspection-values" class="template-review"></dl>
          <details class="additional" id="template-inspection-more">
            <summary>Example files ${icon('down')}</summary>
            <ul id="template-inspection-examples"></ul>
          </details>
          <ul id="template-inspection-warnings" class="notice template-warnings" hidden></ul>
        </section>
      </div>
    </aside>
  </div>`;

  const form = byId('workflow-template-form');
  const fields = byId('template-step-fields');
  const heading = byId('template-step-heading');
  const description = byId('template-step-description');
  const back = byId('template-back');
  const next = byId('template-next');
  const error = byId('template-error');
  const progress = [...byId('template-steps').children];
  const values = {
    kind: 'rgb',
    input: 'photos',
    name: templates.rgb.project,
    radiometricCalibration: 'camera+sun',
    confidenceDimension: 'Confidence',
  };
  const processing = {
    photos: {filterConfidence: true, minConfidence: '2', orthophoto: {rgb: false, multispectral: true}},
    pointCloud: {filterConfidence: true, minConfidence: '2'},
  };
  let step = 0;
  let inventory;

  function renderGuidance() {
    const template = templates[values.kind];
    const notes = byId('template-notes');
    notes.replaceChildren();
    addListItems(notes, values.input === 'photos' || step === 0 ? template.sourceNotes : [
      'Use an existing LAS or LAZ to run the export stage independently.',
      'For confidence filtering, select a field already present on the points. The wizard preserves the source cloud and writes a separate result.',
    ]);
    const scripts = byId('template-scripts');
    scripts.replaceChildren();
    addListItems(scripts, template.scripts);
    const inspection = byId('template-inspection');
    inspection.hidden = !inventory || step === 0;
    if (inspection.hidden) return;
    const report = byId('template-inspection-values');
    const examples = byId('template-inspection-examples');
    const warnings = byId('template-inspection-warnings');
    report.replaceChildren();
    examples.replaceChildren();
    warnings.replaceChildren();
    if (values.input === 'photos') {
      addDefinition(report, 'Eligible photos', displayNumber.format(inventory.photoCount || 0));
      if (values.kind === 'multispectral') {
        addDefinition(report, 'Complete captures', displayNumber.format(inventory.captureCount || 0));
      }
      addDefinition(report, values.kind === 'multispectral' ? 'Skipped captures' : 'Skipped photos', displayNumber.format(inventory.skippedCount || 0));
      if (inventory.ignoredFiles > 0) addDefinition(report, 'Other files ignored', displayNumber.format(inventory.ignoredFiles));
      if (inventory.renamedFiles > 0) addDefinition(report, 'Staged names normalized', displayNumber.format(inventory.renamedFiles));
    } else {
      addDefinition(report, 'Source', 'Existing point cloud');
    }
    addDefinition(report, 'Capture timestamp', values.captureStamp || inventory.captureStamp || 'undated');
    byId('template-inspection-more').hidden = !inventory.examples?.length;
    if (inventory.examples?.length) addListItems(examples, inventory.examples);
    warnings.hidden = !inventory.warnings?.length;
    if (inventory.warnings?.length) addListItems(warnings, inventory.warnings);
  }

  function getValue(name) {
    const perInput = processing[values.input];
    if (name === 'filterConfidence' || name === 'minConfidence') return perInput[name];
    if (name === 'orthophoto') return processing.photos.orthophoto[values.kind];
    return values[name];
  }

  function syncConditionalFields() {
    for (const area of fields.querySelectorAll('[data-template-input], #template-filter-options')) {
      const active = area.dataset.templateInput
        ? values.input === area.dataset.templateInput
        : processing[values.input].filterConfidence;
      area.hidden = !active;
      for (const control of area.querySelectorAll('input, button, select')) control.disabled = !active;
    }
    if (step === 1) {
      byId('template-photos').required = values.input === 'photos';
      byId('template-cloud').required = values.input === 'pointCloud';
    }
  }

  function renderReview() {
    const template = templates[values.kind];
    const settings = processing[values.input];
    const review = byId('template-review-values');
    const isPhotos = values.input === 'photos';
    const radiometry = {none: 'Disabled', camera: 'Camera metadata', 'camera+sun': 'Camera and sun-sensor metadata'};
    addDefinition(review, 'Workflow', template.label);
    addDefinition(review, 'Project', values.name);
    addDefinition(review, 'Input', isPhotos ? values.imageDir : values.cloudPath);
    addDefinition(review, 'Workspace', values.projectRoot || 'Default workspace');
    addDefinition(review, 'Export format', template.format === 'TXT' ? 'TXT with XYZ and available point attributes' : 'LAZ');
    addDefinition(review, 'Filename timestamp', values.captureStamp || inventory?.captureStamp || 'undated');
    if (isPhotos) {
      addDefinition(review, 'Reconstruction', 'High quality');
      if (values.geoFile) addDefinition(review, 'Photo positions', values.geoFile);
      if (values.gcpFile) addDefinition(review, 'Ground control', values.gcpFile);
      if (values.kind === 'multispectral') addDefinition(review, 'Radiometric calibration', radiometry[values.radiometricCalibration]);
      if (processing.photos.orthophoto[values.kind]) addDefinition(review, 'Additional output', 'Orthophoto');
    }
    if (settings.filterConfidence) {
      addDefinition(review, 'Point filter', isPhotos ? `At least ${settings.minConfidence} supporting views` : `${values.confidenceDimension} ≥ ${settings.minConfidence}`);
    }
  }

  function render(focus = false) {
    const template = templates[values.kind];
    const screens = [
      {title: 'Choose a workflow', text: 'Select the export and image type that fit your survey.', markup: chooseTemplate},
      {title: 'Supply the inputs', text: template.label, markup: () => chooseInputs(template)},
      {title: 'Set processing options', text: template.label, markup: () => chooseProcessing(values)},
      {title: 'Review the workflow', text: template.label, markup: reviewMarkup},
    ];
    const screen = screens[step];
    fields.innerHTML = screen.markup();
    heading.textContent = screen.title;
    description.textContent = screen.text;
    notice(error);
    back.hidden = step === 0;
    next.textContent = steps[step].action;
    progress.forEach((entry, index) => {
      entry.classList.toggle('complete', index < step);
      if (index === step) entry.setAttribute('aria-current', 'step');
      else entry.removeAttribute('aria-current');
    });
    for (const field of fields.querySelectorAll('[name]')) {
      const value = getValue(field.name);
      if (field.type === 'checkbox') field.checked = Boolean(value);
      else if (field.type === 'radio') field.checked = field.value === value;
      else field.value = value ?? '';
    }
    syncConditionalFields();
    if (step === 3) renderReview();
    renderGuidance();
    if (focus) heading.focus();
  }

  form.addEventListener('input', event => {
    const {name, type, value, checked} = event.target;
    if (!name || (type === 'radio' && !checked)) return;
    notice(error);
    if (name === 'kind') {
      if (Object.values(templates).some(template => template.project === values.name)) values.name = templates[value].project;
      values.kind = value;
      inventory = undefined;
      renderGuidance();
    } else if (name === 'orthophoto') {
      processing.photos.orthophoto[values.kind] = checked;
    } else if (name === 'filterConfidence' || name === 'minConfidence') {
      processing[values.input][name] = type === 'checkbox' ? checked : value;
      syncConditionalFields();
    } else {
      values[name] = value;
      if (name === 'input' || name === 'imageDir' || name === 'cloudPath') {
        inventory = undefined;
        if (name === 'input') syncConditionalFields();
        renderGuidance();
      }
    }
  });

  back.addEventListener('click', () => {
    step -= 1;
    render(true);
  });

  function submitBody() {
    const isPhotos = values.input === 'photos';
    const settings = processing[values.input];
    const template = {kind: values.kind, input: values.input};
    const body = {name: values.name.trim(), workflow: 'aerial', template};
    const stamp = values.captureStamp?.trim();
    if (stamp) template.captureStamp = stamp;
    if (values.projectRoot?.trim()) body.projectRoot = values.projectRoot.trim();
    if (values.pdalPath?.trim()) template.pdalPath = values.pdalPath.trim();
    if (isPhotos) {
      body.imageDir = values.imageDir.trim();
      body.orthophoto = processing.photos.orthophoto[values.kind];
      if (values.geoFile?.trim()) body.geoFile = values.geoFile.trim();
      if (values.gcpFile?.trim()) body.gcpFile = values.gcpFile.trim();
      if (values.threads) body.threads = Number(values.threads);
      if (values.kind === 'multispectral') template.radiometricCalibration = values.radiometricCalibration;
    } else {
      template.cloudPath = values.cloudPath.trim();
      if (settings.filterConfidence) template.confidenceDimension = values.confidenceDimension.trim();
    }
    if (settings.filterConfidence) template.minConfidence = Number(settings.minConfidence);
    return body;
  }

  form.addEventListener('submit', event => {
    event.preventDefault();
    busy(next, async () => {
      notice(error);
      back.disabled = true;
      fields.inert = true;
      try {
        if (step === 1) {
          const isPhotos = values.input === 'photos';
          const source = (isPhotos ? values.imageDir : values.cloudPath)?.trim();
          if (!values.name.trim()) throw new Error('Enter a project name.');
          if (!source) throw new Error(isPhotos ? 'Select the survey image folder.' : 'Select a LAS or LAZ point cloud.');
          next.textContent = 'Checking inputs…';
          inventory = await api('templates/inspect', {
            kind: values.kind,
            input: values.input,
            ...(isPhotos ? {imageDir: source} : {cloudPath: source}),
          });
          renderGuidance();
          if (isPhotos && values.kind === 'multispectral' && inventory.captureCount < 3) {
            throw new Error('Supply at least three complete four-band captures.');
          }
          if (isPhotos && values.kind === 'rgb' && inventory.photoCount < 3) {
            throw new Error('Supply at least three JPG or JPEG photos.');
          }
        }
        if (step === 2 && values.input === 'pointCloud' && processing.pointCloud.filterConfidence && !values.confidenceDimension.trim()) {
          throw new Error('Enter the confidence field name.');
        }
        if (step === 3) {
          next.textContent = 'Queuing workflow…';
          onCreated(await api('jobs', submitBody()));
          step = 0;
          inventory = undefined;
          render();
        } else {
          step += 1;
          render(true);
        }
      } catch (requestError) {
        notice(error, requestError.message);
        next.textContent = steps[step].action;
      } finally {
        back.disabled = false;
        fields.inert = false;
      }
    });
  });

  render();
  return {
    engineOptions() {
      return {pdalPath: values.pdalPath?.trim() || ''};
    },
  };
}
