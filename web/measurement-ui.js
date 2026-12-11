import {api, busy, byId, checkbox, choiceField, displayNumber, notice, numberField, pathField} from './fields.js';

const slab = (label, name) => `<label class="field"><span class="field-label">${label}</span><input type="number" name="${name}" min="0" step="any" required></label>`;

export function setupMeasurements(onUpdate) {
  byId('measurement-workspace').innerHTML = `
    <form class="panel" id="measurement-form" autocomplete="off">
      <header class="panel-header"><div><h2>Mesh and scale</h2><p>Measure a closed PLY triangle mesh.</p></div><svg class="icon panel-header-icon" aria-hidden="true"><use href="#i-ruler"/></svg></header>
      <div class="panel-body form-body">
        <div class="field"><label for="measurement-job">Object project</label><select id="measurement-job" required></select></div>
        <div class="field"><label for="measurement-artifact">Mesh from project</label><select id="measurement-artifact"></select></div>
        ${pathField('measure-mesh', 'meshPath', 'External PLY mesh', 'file', 'Optional path to a different mesh', 'An external file overrides the selected project mesh.')}
        <fieldset class="subpanel">
          <legend>Scale bars</legend>
          <small class="field-help">Use three or more independently known lengths. Enter the endpoint distance in model units and the physical length in millimeters.</small>
          <div class="scale-rows" id="scale-rows"></div>
          <div><button type="button" class="button button-small" id="add-scale-bar">Add scale bar</button></div>
          ${numberField('scale-tolerance', 'scaleToleranceMm', 'Scale RMSE tolerance (mm)', 'min="0.01" step="any" value="3"')}
        </fieldset>
        <fieldset class="subpanel">
          <legend>Crop and clean</legend>
          ${choiceField('measure-cut', 'cutAxis', 'Cut at sediment mark', [['', 'No cut'], ['x', 'Plane perpendicular to X'], ['y', 'Plane perpendicular to Y'], ['z', 'Plane perpendicular to Z'], ['normal', 'Plane with a custom normal']])}
          <div id="cut-fields" class="option-section" hidden>
            <div class="field-row">
              ${numberField('cut-coordinate', 'cutCoordinate', 'Plane offset (model units)', 'step="any"')}
              ${choiceField('cut-keep', 'cutKeep', 'Keep side', [['below', 'Below plane'], ['above', 'Above plane']])}
            </div>
            <div id="cut-normal" class="normal-fields" hidden>
              ${numberField('cut-normal-x', 'cutNormalX', 'Normal X', 'step="any" value="0"')}
              ${numberField('cut-normal-y', 'cutNormalY', 'Normal Y', 'step="any" value="0"')}
              ${numberField('cut-normal-z', 'cutNormalZ', 'Normal Z', 'step="any" value="1"')}
            </div>
            <small class="field-help">Plane offsets are in the original model coordinates. A cut seals the loops it produces.</small>
          </div>
          ${checkbox('keepLargestComponent', 'Keep only the largest connected component')}
        </fieldset>
        <fieldset class="subpanel">
          <legend>Porosity inputs</legend>
          <div class="field-row">
            ${numberField('solid-volume', 'solidVolumeCm3', 'Solid volume (cm³)', 'min="0" step="any" placeholder="Optional"')}
            ${numberField('lance-volume', 'lanceVolumeCm3', 'Enclosed lance volume (cm³)', 'min="0" step="any" placeholder="Optional"')}
          </div>
          <small class="field-help">Use the separately measured dried solids. Enter only the lance volume enclosed by the cropped mesh.</small>
          ${checkbox('freezeCorrection', 'Apply Seitz freeze-core correction')}
        </fieldset>
        <p id="measurement-error" class="notice notice-error" role="alert" hidden></p>
      </div>
      <div class="panel-footer form-footer"><button type="submit" id="measure-button" class="button button-primary">Calculate measurement</button></div>
    </form>
    <section class="panel">
      <header class="panel-header"><div><h2>Measurement results</h2><p id="measurement-project-name">No object project selected</p></div></header>
      <div class="panel-body measurement-history" id="measurement-results" aria-live="polite"></div>
    </section>`;

  const form = byId('measurement-form');
  const submit = byId('measure-button');
  const chooseJob = byId('measurement-job');
  const chooseMesh = byId('measurement-artifact');
  const resultBox = byId('measurement-results');
  const errorBox = byId('measurement-error');
  const cutAxis = byId('measure-cut');
  const solidVolume = byId('solid-volume');
  const freeze = form.elements.freezeCorrection;
  let jobs = [];
  let measuring = false;
  let projectId = '';
  let resultsKey = '';

  function addScaleBar(distance = null) {
    const row = document.createElement('div');
    row.className = 'scale-row';
    row.innerHTML = `${slab('Model distance', 'modelDistance')}${slab('Known length (mm)', 'knownMm')}
      <button type="button" class="button button-small" aria-label="Remove scale bar">Remove</button>`;
    const distanceInput = row.querySelector('[name=modelDistance]');
    if (distance !== null) distanceInput.value = String(distance);
    row.querySelector('button').addEventListener('click', () => {
      if (row.parentElement.childElementCount > 1) row.remove();
      else row.querySelectorAll('input').forEach(input => { input.value = ''; });
    });
    byId('scale-rows').append(row);
    return row;
  }
  addScaleBar();
  byId('add-scale-bar').addEventListener('click', () => addScaleBar().querySelector('input').focus());

  function selectedJob() { return jobs.find(job => job.id === chooseJob.value); }

  function renderMeshes(job) {
    const selection = chooseMesh.value;
    const options = [new Option('Select a triangle mesh', '')];
    (job?.artifacts || []).forEach((artifact, index) => {
      const filename = artifact.name || artifact.path || '';
      const mesh = /mesh/i.test(artifact.kind || '') || /mesh|poisson|calibrated/i.test(filename);
      if (mesh && /\.ply$/i.test(artifact.path || filename)) options.push(new Option(filename, String(index)));
    });
    const key = options.map(option => `${option.value} ${option.text}`).join('\n');
    if (chooseMesh.dataset.key !== key) {
      chooseMesh.dataset.key = key;
      chooseMesh.replaceChildren(...options);
      if (selection && options.some(option => option.value === selection)) chooseMesh.value = selection;
      else if (options.length > 1) chooseMesh.selectedIndex = 1;
    }
  }

  function renderResults(job, freshResult) {
    byId('measurement-project-name').textContent = job?.name || 'No object project selected';
    const history = job?.measurements || [];
    const records = freshResult ? [...history, freshResult] : history;
    const key = JSON.stringify([job?.id, records]);
    if (key === resultsKey) return;
    resultsKey = key;
    if (!records.length) {
      resultBox.innerHTML = '<p class="empty">Calibration, area, volume and porosity results appear here.</p>';
      return;
    }
    resultBox.replaceChildren(...[...records].reverse().map(renderMeasurement));
  }

  function selectJob() {
    if (chooseJob.value !== projectId) {
      projectId = chooseJob.value;
      form.reset();
      chooseJob.value = projectId;
      chooseMesh.value = '';
      chooseMesh.dataset.key = '';
      byId('scale-rows').replaceChildren();
      addScaleBar();
      updateCutFields();
      updateFreezeCorrection();
      notice(errorBox);
    }
    const job = selectedJob();
    renderMeshes(job);
    renderResults(job);
    const active = ['queued', 'running', 'canceling'].includes(job?.status);
    submit.disabled = measuring || !job || active;
    submit.title = active ? 'Wait for reconstruction to finish or select an idle project.' : '';
  }

  chooseJob.addEventListener('change', selectJob);

  function updateCutFields() {
    byId('cut-fields').hidden = !cutAxis.value;
    byId('cut-coordinate').required = Boolean(cutAxis.value);
    byId('cut-normal').hidden = cutAxis.value !== 'normal';
  }
  cutAxis.addEventListener('change', updateCutFields);

  function updateFreezeCorrection() {
    freeze.disabled = !(Number(solidVolume.value) > 0);
    if (freeze.disabled) freeze.checked = false;
  }
  updateFreezeCorrection();
  solidVolume.addEventListener('input', updateFreezeCorrection);

  form.addEventListener('submit', event => {
    event.preventDefault();
    busy(submit, async () => {
      const job = selectedJob();
      if (!job) return;
      notice(errorBox);
      const fields = new FormData(form);
      const meshPath = fields.get('meshPath').trim();
      if (!meshPath && chooseMesh.value === '') {
        notice(errorBox, 'Select a project mesh or enter the path of a PLY triangle mesh.');
        return;
      }
      const request = {
        meshPath,
        keepLargestComponent: fields.has('keepLargestComponent'),
        freezeCorrection: fields.has('freezeCorrection'),
        scaleToleranceMm: Number(fields.get('scaleToleranceMm')),
        scaleBars: [...byId('scale-rows').children].map(bar => ({
          modelDistance: Number(bar.querySelector('[name=modelDistance]').value),
          knownMm: Number(bar.querySelector('[name=knownMm]').value),
        })),
      };
      if (!meshPath) request.artifact = Number(chooseMesh.value);
      for (const field of ['solidVolumeCm3', 'lanceVolumeCm3']) {
        if (fields.get(field) !== '') request[field] = Number(fields.get(field));
      }
      if (cutAxis.value) {
        request.cut = {
          axis: cutAxis.value === 'normal' ? '' : cutAxis.value,
          coordinate: Number(fields.get('cutCoordinate')),
          keep: fields.get('cutKeep'),
        };
        if (cutAxis.value === 'normal') request.cut.normal = ['X', 'Y', 'Z'].map(axis => Number(fields.get(`cutNormal${axis}`)));
      }
      measuring = true;
      try {
        const result = await api(`jobs/${encodeURIComponent(job.id)}/measure`, request);
        if (selectedJob()?.id === job.id) renderResults(job, result);
        await onUpdate(job.id);
      } catch (requestError) {
        if (selectedJob()?.id === job.id) notice(errorBox, requestError.message);
      }
      finally { measuring = false; }
    })?.finally(selectJob);
  });

  function updateJobs(allJobs) {
    jobs = allJobs.filter(job => job.config?.workflow === 'object');
    const key = jobs.map(job => `${job.id} ${job.name}`).join('\n');
    if (chooseJob.dataset.key !== key) {
      chooseJob.dataset.key = key;
      const old = chooseJob.value;
      chooseJob.replaceChildren(new Option(jobs.length ? 'Select an object project' : 'No object projects available', ''),
        ...jobs.map(job => new Option(job.name, job.id)));
      if (jobs.some(job => job.id === old)) chooseJob.value = old;
      else if (jobs.length === 1) chooseJob.value = jobs[0].id;
    }
    selectJob();
  }

  function chooseProject(jobId) {
    if (chooseJob.value !== jobId) {
      chooseJob.value = jobId;
      chooseJob.dispatchEvent(new Event('change'));
    }
  }

  return {
    updateJobs,
    useDistance(jobId, distance) {
      chooseProject(jobId);
      const field = [...byId('scale-rows').querySelectorAll('[name=modelDistance]')].find(input => !input.value);
      if (field) {
        field.value = String(distance);
        field.closest('.scale-row').querySelector('[name=knownMm]').focus();
      } else addScaleBar(distance).querySelector('[name=knownMm]').focus();
    },
    useCut(jobId, axis, offset) {
      chooseProject(jobId);
      cutAxis.value = axis;
      updateCutFields();
      const input = byId('cut-coordinate');
      input.value = String(offset);
      input.focus();
    },
  };
}

function renderMeasurement(record) {
  const result = record.result || record;
  const article = document.createElement('article');
  const heading = document.createElement('h3');
  const date = record.createdAt && new Date(record.createdAt);
  heading.textContent = date && !Number.isNaN(date.valueOf()) ? date.toLocaleString() : 'Measurement';
  article.append(heading);
  const list = document.createElement('dl');
  list.className = 'metrics';
  const measures = [
    ['Scale', result.mmPerUnit, 'mm/unit'], ['Scale RMSE', result.scaleRmseMm, 'mm'],
    ['Surface area', result.areaCm2, 'cm²'], ['Mesh volume', result.volumeCm3, 'cm³'],
    ['Bulk volume', result.bulkVolumeCm3, 'cm³'], ['Corrected bulk volume', result.correctedBulkVolumeCm3, 'cm³'],
    ['Porosity', result.porosityPercent, '%'], ['Removed components', result.removedComponents, ''],
  ];
  for (const [label, value, unit] of measures) {
    if (!Number.isFinite(value)) continue;
    const item = document.createElement('div');
    item.className = 'metric';
    const term = document.createElement('dt');
    const data = document.createElement('dd');
    term.textContent = label;
    data.textContent = `${displayNumber.format(value)}${unit ? ` ${unit}` : ''}`;
    item.append(term, data);
    list.append(item);
  }
  article.append(list);

  const messages = [...(result.warnings || [])];
  if (result.porosityFormula) messages.unshift(result.porosityFormula);
  for (const message of messages) {
    const paragraph = document.createElement('p');
    paragraph.className = 'notice';
    paragraph.textContent = message;
    article.append(paragraph);
  }
  if (result.scaleBars?.length) {
    const table = document.createElement('table');
    table.innerHTML = '<thead><tr><th scope="col">Known (mm)</th><th scope="col">Fitted (mm)</th><th scope="col">Residual (mm)</th></tr></thead><tbody></tbody>';
    for (const bar of result.scaleBars) {
      const row = table.tBodies[0].insertRow();
      for (const key of ['knownMm', 'fittedMm', 'residualMm']) row.insertCell().textContent = Number.isFinite(bar[key]) ? displayNumber.format(bar[key]) : '—';
    }
    article.append(table);
  }
  return article;
}
