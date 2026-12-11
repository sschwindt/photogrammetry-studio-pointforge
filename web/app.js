import {api, artifactDetail, busy, byId, detailRow, displayNumber, icon, notice} from './fields.js';
import {setupMeasurements} from './measurement-ui.js';
import {createPointView} from './point-view.js';
import {setupReconstructionForm} from './reconstruction-form.js';
import {setupWorkflowTemplates, templateLabel} from './workflow-templates.js';

const views = {reconstruct: 'Reconstruction', templates: 'Workflow Templates', measure: 'Measurements', jobs: 'Jobs'};
const activeStates = new Set(['queued', 'running', 'canceling']);
const resumableStates = new Set(['failed', 'canceled', 'interrupted']);
const statusNames = {queued: 'Queued', running: 'Running', canceling: 'Canceling', succeeded: 'Complete', failed: 'Failed', canceled: 'Canceled', interrupted: 'Interrupted'};
let jobs = [];
let selectedId = localStorage.getItem('pointforge.selectedJob') || '';
let selectedJob = null;
let resultTab = 'preview';
let previewIndex = -1;
let previewKey = '';
let previewJobId = '';
let currentDistance = 0;
let lastCoordinate = null;
let picking = false;
let logKey = '';
let listRequest = null;
let resumeId = '';
let jobsKey = '';

const canvas = byId('cloud-canvas');
const placeholder = byId('preview-placeholder');
const viewer = createPointView(canvas, byId('fit-preview'), distancePicked);
const measurements = setupMeasurements(refreshJob);
const reconstruction = setupReconstructionForm(job => {
  rememberJob(job);
  select(job.id, 'log');
});
const workflowTemplates = setupWorkflowTemplates(job => {
  rememberJob(job);
  select(job.id, 'log');
  location.hash = 'reconstruct';
});

function renderRoute() {
  const hash = location.hash.slice(1);
  const view = Object.hasOwn(views, hash) ? hash : 'reconstruct';
  for (const id of Object.keys(views)) byId(`view-${id}`).hidden = id !== view;
  byId('breadcrumb').textContent = views[view];
  for (const link of document.querySelectorAll('[data-view]')) {
    if (link.dataset.view === view) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }
  if (view === 'reconstruct') viewer.schedule();
  if (view === 'jobs') renderJobs();
}
window.addEventListener('hashchange', renderRoute);
renderRoute();

function badge(element, state) {
  element.textContent = statusNames[state] || state || '';
  element.className = 'status-badge';
  if (Object.hasOwn(statusNames, state)) element.classList.add(state);
  element.hidden = !state;
}

function button(text, onClick) {
  const element = document.createElement('button');
  element.type = 'button';
  element.className = 'button button-small';
  element.textContent = text;
  element.addEventListener('click', onClick);
  return element;
}

function renderJobs() {
  const target = byId('job-list');
  const sorted = [...jobs].sort((a, b) => String(b.createdAt).localeCompare(String(a.createdAt)));
  const key = JSON.stringify(sorted.map(({id, name, createdAt, status}) => [id, name, createdAt, status]));
  if (jobsKey === key) return;
  jobsKey = key;
  if (!sorted.length) {
    target.innerHTML = '<p class="empty">No project jobs yet.</p>';
    return;
  }
  target.replaceChildren(...sorted.map(job => {
    const date = new Date(job.createdAt);
    const time = Number.isNaN(date.valueOf()) ? '' : date.toLocaleString();
    const label = job.config?.template ? templateLabel(job.config.template.kind) : job.config?.workflow === 'aerial' ? 'Drone survey' : 'Object and lab';
    const row = detailRow(job.name, [label, time].filter(Boolean).join(' · '), 'job-list-row');
    const state = document.createElement('span');
    badge(state, job.status);
    row.append(state, button('View job', () => {
      select(job.id, activeStates.has(job.status) || job.status === 'failed' ? 'log' : 'preview');
      location.hash = 'reconstruct';
    }));
    return row;
  }));
}

function statusConnection(connected) {
  byId('connection-state').textContent = connected ? 'Local workspace' : 'Server disconnected';
  document.querySelector('.connection-dot').classList.toggle('offline', !connected);
}

function update(jobList, chooseInitial = false) {
  jobs = jobList || [];
  const active = jobs.filter(job => activeStates.has(job.status)).length;
  const count = byId('active-count');
  count.hidden = !active;
  count.textContent = String(active);
  measurements.updateJobs(jobs);
  if (location.hash === '#jobs') renderJobs();
  if (chooseInitial && jobs.length && !jobs.some(item => item.id === selectedId)) selectedId = [...jobs].sort((a, b) => String(b.createdAt).localeCompare(String(a.createdAt)))[0].id;
  const job = jobs.find(item => item.id === selectedId) || null;
  if (!job) {
    if (selectedJob) select('', 'preview');
    else renderSelected(null);
    return;
  }
  renderSelected(job);
}

function rememberJob(job) {
  update([...jobs.filter(item => item.id !== job.id), job]);
}

async function refreshJobs(showErrors = false) {
  if (listRequest) return listRequest;
  listRequest = (async () => {
    try { update(await api('jobs'), true); statusConnection(true); }
    catch (error) {
      statusConnection(false);
      if (showErrors) {
        jobsKey = '';
        byId('job-list').replaceChildren(detailRow('Could not load jobs', error.message, 'job-list-row', 'alert'));
      }
    } finally { listRequest = null; }
  })();
  return listRequest;
}

async function refreshJob(id = selectedId) {
  if (!id) return;
  const job = await api(`jobs/${encodeURIComponent(id)}`);
  rememberJob(job);
}

function select(id, tab = 'preview') {
  selectedId = id;
  localStorage.setItem('pointforge.selectedJob', id);
  logKey = '';
  byId('job-log').textContent = id ? 'Loading engine output…' : 'Engine output appears here once a job starts.';
  renderSelected(jobs.find(job => job.id === id) || null);
  switchTab(tab);
}

function renderSelected(job) {
  const before = selectedJob;
  selectedJob = job;
  byId('selected-project').textContent = job?.name || 'No project selected';
  badge(byId('job-status'), job?.status);
  byId('job-controls').hidden = !job;
  const active = activeStates.has(job?.status);
  byId('cancel-job').hidden = !active || job.status === 'canceling';
  byId('resume-job').hidden = !job || !resumableStates.has(job.status);
  const stage = job?.stage || job?.progress?.stage;
  const detail = stage || (active ? 'Engine progress appears in the log.' : '');
  byId('job-stage').textContent = job?.error || detail;
  if (job?.id !== before?.id || JSON.stringify(job?.artifacts) !== JSON.stringify(before?.artifacts) || job?.status !== before?.status) renderArtifacts();
  if (resultTab === 'preview') refreshPreview();
  if (resultTab === 'log') refreshLog();
}

function renderArtifacts() {
  const list = byId('artifacts');
  list.replaceChildren();
  const job = selectedJob;
  if (job) {
    const controls = document.createElement('div');
    controls.className = 'inline-actions artifact-actions';
    controls.append(button('Open project folder', event => openPath(event.currentTarget, job.id)));
    list.append(controls);
  }
  if (!job?.artifacts?.length) {
    const empty = document.createElement('p');
    empty.className = 'empty';
    empty.textContent = 'Output files appear here when the engine produces them.';
    list.append(empty);
    return;
  }
  job.artifacts.forEach((artifact, index) => {
    const row = detailRow(artifact.name || artifact.path, artifactDetail(artifact), 'artifact-row', 'file');
    const open = button('Open', event => openPath(event.currentTarget, job.id, index));
    open.setAttribute('aria-label', `Open ${artifact.name || artifact.path}`);
    row.append(open);
    if (isPly(artifact)) {
      const preview = button('Preview', () => {
        previewIndex = index;
        previewJobId = job.id;
        switchTab('preview');
      });
      preview.setAttribute('aria-label', `Preview ${artifact.name || artifact.path}`);
      row.append(preview);
    }
    list.append(row);
  });
}

async function openPath(control, jobId, index) {
  await busy(control, async () => {
    const old = control.parentElement.querySelector('[data-open-error]');
    if (old) old.remove();
    try { await api(`jobs/${encodeURIComponent(jobId)}/open`, index === undefined ? {} : {artifact: index}); }
    catch (error) {
      const alert = document.createElement('span');
      alert.className = 'notice notice-error';
      alert.dataset.openError = 'true';
      alert.setAttribute('role', 'alert');
      alert.textContent = error.message;
      control.parentElement.append(alert);
    }
  });
}

function switchTab(tab) {
  resultTab = tab;
  for (const control of document.querySelectorAll('[data-result]')) {
    const active = control.dataset.result === tab;
    control.setAttribute('aria-selected', String(active));
    control.tabIndex = active ? 0 : -1;
    byId(`result-${control.dataset.result}`).hidden = !active;
  }
  if (tab === 'preview') { refreshPreview(); viewer.schedule(); }
  if (tab === 'log') refreshLog(true);
  if (tab === 'files') renderArtifacts();
}

const tabs = [...document.querySelectorAll('[data-result]')];
tabs.forEach((tab, index) => {
  tab.addEventListener('click', () => switchTab(tab.dataset.result));
  tab.addEventListener('keydown', event => {
    const indices = {ArrowLeft: (index + tabs.length - 1) % tabs.length, ArrowRight: (index + 1) % tabs.length, Home: 0, End: tabs.length - 1};
    const target = tabs[indices[event.key]];
    if (!target) return;
    event.preventDefault();
    switchTab(target.dataset.result);
    target.focus();
  });
});

async function refreshLog(force = false) {
  const job = selectedJob;
  if (!job) return;
  const key = `${job.id}:${job.status}`;
  if (!force && logKey === key && !activeStates.has(job.status)) return;
  logKey = key;
  try {
    const log = await api(`jobs/${encodeURIComponent(job.id)}/log`);
    if (selectedId !== job.id || logKey !== key) return;
    const console = byId('job-log');
    const follow = console.scrollHeight - console.clientHeight - console.scrollTop < 24;
    const message = log || 'Waiting for engine output…';
    if (message !== console.textContent) {
      console.textContent = message;
      if (follow) console.scrollTop = console.scrollHeight;
    }
  } catch (error) {
    if (selectedId === job.id && logKey === key) byId('job-log').textContent = error.message;
  }
}

function isPly(artifact) { return /\.ply$/i.test(artifact.path || artifact.name || ''); }

function defaultPreview(artifacts) {
  const dense = artifacts.findIndex(artifact => isPly(artifact) && /\b(dense|fused)\b/i.test(artifact.name));
  return dense >= 0 ? dense : artifacts.findIndex(isPly);
}

function setPlaceholder(title, description) {
  placeholder.querySelector('strong').textContent = title;
  placeholder.querySelector('span').textContent = description;
  placeholder.hidden = false;
  canvas.hidden = true;
  byId('fit-preview').hidden = true;
  byId('pick-distance').hidden = true;
  byId('preview-note').hidden = true;
  setPicking(false);
  viewer.clear();
}

async function refreshPreview() {
  const job = selectedJob;
  const artifacts = job?.artifacts || [];
  if (previewJobId !== job?.id || !isPly(artifacts[previewIndex] || {})) {
    previewIndex = defaultPreview(artifacts);
    previewJobId = '';
  }
  const artifact = artifacts[previewIndex];
  const key = `${job?.id || ''}:${job?.status || ''}:${artifact?.path || ''}:${artifact?.size || 0}`;
  if (previewKey === key) return;
  previewKey = key;
  if (!job || !artifact) {
    const title = activeStates.has(job?.status) ? 'Reconstruction in progress' : 'No point cloud to display';
    let message = 'Run a reconstruction to inspect its results here.';
    if (artifacts.length) message = 'Preview supports PLY files. Open other point-cloud formats from Output files.';
    else if (activeStates.has(job?.status)) message = 'Check the engine log for progress.';
    else if (job?.status === 'failed') message = 'Check the engine log for the failure details.';
    setPlaceholder(title, message);
    return;
  }
  setPlaceholder('Loading point cloud', 'Reading a bounded sample from the local output.');
  try {
    const data = await api(`jobs/${encodeURIComponent(job.id)}/preview?artifact=${previewIndex}`);
    if (previewKey !== key || job.id !== selectedId) return;
    if (!data.positions?.length) { setPlaceholder('No points in this file', 'Choose another output file.'); return; }
    const count = viewer.load(data);
    placeholder.hidden = true;
    canvas.hidden = false;
    byId('fit-preview').hidden = false;
    byId('pick-distance').hidden = job.config?.workflow !== 'object' || /calibrated|mesh-mm-/i.test(`${artifact.path} ${artifact.name}`);
    const sample = byId('preview-note');
    sample.textContent = `${displayNumber.format(count)} sample points${data.total ? ` of ${displayNumber.format(data.total)}` : ''}`;
    sample.hidden = false;
    viewer.schedule();
  } catch (error) {
    if (previewKey === key && job.id === selectedId) setPlaceholder('Preview unavailable', error.message);
  }
}

function setPicking(value) {
  picking = value;
  byId('pick-distance').setAttribute('aria-pressed', String(value));
  byId('distance-controls').hidden = !value;
  viewer.setPicking(value);
  viewer.clearSelection();
}

function distancePicked(points, distance, coordinate) {
  currentDistance = distance;
  lastCoordinate = coordinate || null;
  const xyz = coordinate?.map(value => displayNumber.format(value)).join(', ');
  byId('distance-note').textContent = points === 2 ?
    `${displayNumber.format(distance)} model units. Last point XYZ (${xyz}).` :
    points === 1 ? `Point XYZ (${xyz}). Select the second point for a distance.` :
      'Select a point for coordinates or two for a distance. Preview picks are approximate.';
  byId('use-distance').hidden = !(points === 2 && distance > 0);
  byId('cut-pick-controls').hidden = !lastCoordinate;
}

byId('pick-distance').addEventListener('click', () => setPicking(!picking));
byId('clear-distance').addEventListener('click', () => viewer.clearSelection());
byId('use-distance').addEventListener('click', () => {
  if (!selectedJob || currentDistance <= 0) return;
  const distance = currentDistance;
  location.hash = 'measure';
  renderRoute();
  measurements.useDistance(selectedJob.id, distance);
});
byId('use-cut-offset').addEventListener('click', () => {
  if (!selectedJob || !lastCoordinate) return;
  const axis = byId('cut-pick-axis').value;
  const offset = lastCoordinate['xyz'.indexOf(axis)];
  location.hash = 'measure';
  renderRoute();
  measurements.useCut(selectedJob.id, axis, offset);
});

byId('refresh-job').addEventListener('click', event => busy(event.currentTarget, async () => {
  previewKey = '';
  try { await refreshJob(); if (resultTab === 'log') await refreshLog(true); }
  catch (error) { byId('job-stage').textContent = error.message; }
}));
byId('refresh-jobs').addEventListener('click', event => busy(event.currentTarget, () => refreshJobs(true)));

byId('cancel-job').addEventListener('click', event => busy(event.currentTarget, async () => {
  const job = selectedJob;
  if (!job) return;
  try { rememberJob(await api(`jobs/${encodeURIComponent(job.id)}/cancel`, {})); }
  catch (error) { byId('job-stage').textContent = error.message; }
}));

async function resume(jobId, stage = '') {
  const job = await api(`jobs/${encodeURIComponent(jobId)}/resume`, stage ? {rerunFrom: stage} : {});
  rememberJob(job);
  select(job.id, 'log');
}

byId('resume-job').addEventListener('click', event => {
  const job = selectedJob;
  if (!job) return;
  if (job.config?.workflow === 'aerial' && job.config?.template?.input !== 'pointCloud') {
    resumeId = job.id;
    byId('odm-stage').value = '';
    notice(byId('resume-error'));
    byId('resume-dialog').showModal();
    return;
  }
  busy(event.currentTarget, async () => {
    try { await resume(job.id); }
    catch (error) { byId('job-stage').textContent = error.message; }
  });
});
byId('resume-close').addEventListener('click', () => byId('resume-dialog').close());
byId('resume-form').addEventListener('submit', event => {
  event.preventDefault();
  busy(byId('resume-submit'), async () => {
    try { await resume(resumeId, byId('odm-stage').value); byId('resume-dialog').close(); }
    catch (error) { notice(byId('resume-error'), error.message); }
  });
});

document.addEventListener('click', event => {
  const control = event.target.closest('[data-pick]');
  if (!control) return;
  const input = byId(control.dataset.pick);
  busy(control, async () => {
    input.setCustomValidity('');
    try {
      const result = await api('pick', {kind: control.dataset.kind || 'directory', title: control.dataset.title || control.getAttribute('aria-label')});
      if (result.path) {
        input.value = result.path;
        input.dispatchEvent(new Event('input', {bubbles: true}));
      }
    } catch (error) {
      if (input.closest('#workflow-template-form')) notice(byId('template-error'), error.message);
      else if (input.closest('#measurement-form')) notice(byId('measurement-error'), error.message);
      else reconstruction.showError(error.message);
    }
    if (input.isConnected) input.focus();
  });
});

async function checkEngines(useSelectedSettings = false) {
  const target = byId('engine-list');
  target.innerHTML = '<p class="empty">Checking locally installed engines…</p>';
  try {
    const status = await api('status', useSelectedSettings
      ? {...reconstruction.engineOptions(), ...workflowTemplates.engineOptions()}
      : undefined);
    const warnings = status.registryWarnings ?? [];
    const warningList = byId('registry-warnings');
    warningList.replaceChildren(...warnings.map(warning => detailRow('Project registry warning', warning, 'job-list-row', 'alert')));
    warningList.hidden = warnings.length === 0;
    const entries = [['OpenDroneMap', status.engines?.odm], ['COLMAP', status.engines?.colmap], ['OpenMVS', status.engines?.openmvs]];
    const checks = [...entries, ['PDAL export', status.engines?.pdal]];
    target.replaceChildren(...checks.filter(([, description]) => description).map(([name, description]) => {
      const ready = /^ready\b/i.test(description);
      const row = document.createElement('div');
      row.className = 'engine-row';
      row.innerHTML = icon(ready ? 'check' : 'alert');
      row.firstElementChild.classList.toggle('warn', !ready);
      const text = document.createElement('div');
      const title = document.createElement('strong');
      const detail = document.createElement('p');
      title.textContent = name;
      detail.textContent = description;
      text.append(title, detail);
      row.append(text);
      return row;
    }));
    const enginesReady = entries.filter(([, description]) => /^ready\b/i.test(description || '')).length;
    byId('engine-dot').className = `engine-dot ${enginesReady === entries.length ? 'ready' : 'unavailable'}`;
    byId('engine-label').textContent = enginesReady === entries.length ? 'Engines ready' : 'Check engines';
    reconstruction.defaults(status);
  } catch (error) {
    target.replaceChildren(detailRow('Engine check failed', error.message, 'engine-row', 'alert'));
  }
}

byId('engine-button').addEventListener('click', () => byId('engine-dialog').showModal());
byId('test-engines').addEventListener('click', event => busy(event.currentTarget, () => checkEngines(true)));

byId('quit-button').addEventListener('click', () => {
  notice(byId('quit-error'));
  byId('quit-dialog').showModal();
});
byId('quit-confirm').addEventListener('click', event => busy(event.currentTarget, async () => {
  notice(byId('quit-error'));
  try {
    await api('quit', {});
    clearInterval(jobPoll);
    statusConnection(false);
    byId('quit-title').textContent = 'Pointforge stopped';
    byId('quit-description').textContent = 'You can close this tab. Launch Pointforge to use it again.';
    byId('quit-close').textContent = 'Done';
    byId('quit-confirm').hidden = true;
    byId('quit-button').disabled = true;
    byId('quit-close').focus();
  } catch (error) {
    notice(byId('quit-error'), error.message);
  }
}));

renderArtifacts();
refreshJobs();
checkEngines(true);
const jobPoll = setInterval(() => { if (!document.hidden) refreshJobs(); }, 2300);
document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshJobs(); });
