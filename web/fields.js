export const byId = id => document.getElementById(id);

const tokenStorageKey = 'pointforge.launchToken';
const launchNotice = byId('launch-auth-notice');
const launchViews = new Set(['reconstruct', 'templates', 'measure', 'jobs']);
let launchToken = '';

try { launchToken = sessionStorage.getItem(tokenStorageKey) || ''; } catch { /* Storage can be disabled. */ }

function readLaunchFragment() {
  const fragment = new URLSearchParams(location.hash.slice(1));
  if (!fragment.has('pointforge-token')) return;
  const token = fragment.get('pointforge-token');
  const view = fragment.get('view');
  history.replaceState(null, '', location.pathname + location.search + (launchViews.has(view) ? `#${view}` : ''));
  if (/^[0-9a-f]{64}$/.test(token)) {
    launchToken = token;
    try { sessionStorage.setItem(tokenStorageKey, token); } catch { /* The grant still works in this page. */ }
    launchNotice.hidden = true;
  }
}

readLaunchFragment();
window.addEventListener('hashchange', readLaunchFragment);
launchNotice.hidden = Boolean(launchToken);

export const icon = name => `<svg class="icon" aria-hidden="true"><use href="#i-${name}"/></svg>`;

export function pathField(id, name, label, type, placeholder, help = '') {
  return `<div class="field">
    <label for="${id}">${label}</label>
    <div class="path-field"><input id="${id}" name="${name}" placeholder="${placeholder}">
      <button type="button" class="button input-button" data-pick="${id}" data-kind="${type}" data-title="Select ${label.toLowerCase()}" aria-label="Browse for ${label.toLowerCase()}" title="Browse for ${label.toLowerCase()}">${icon('folder')}</button>
    </div>${help ? `<small class="field-help">${help}</small>` : ''}
  </div>`;
}

export function numberField(id, name, label, attributes = '', help = '') {
  return `<div class="field"><label for="${id}">${label}</label>
    <input id="${id}" name="${name}" type="number" ${attributes}>${help ? `<small class="field-help">${help}</small>` : ''}</div>`;
}

export function choiceField(id, name, label, options) {
  return `<div class="field"><label for="${id}">${label}</label><select id="${id}" name="${name}">${options.map(([value, title]) => `<option value="${value}">${title}</option>`).join('')}</select></div>`;
}

export const checkbox = (name, label, checked = false) => `<label class="check-field"><input type="checkbox" name="${name}" ${checked ? 'checked' : ''}>${label}</label>`;

export function notice(element, message = '') {
  element.textContent = message;
  element.hidden = !message;
}

export async function api(path, body) {
  const token = launchToken;
  const headers = token ? {Authorization: `Bearer ${token}`} : {};
  const init = {headers};
  if (body !== undefined) {
    init.method = 'POST';
    headers['Content-Type'] = 'application/json';
    headers['X-Pointforge'] = '1';
    init.body = JSON.stringify(body);
  }
  const response = await fetch(`/api/${path}`, init);
  if (!response.ok) {
    if (response.status === 401 && token === launchToken) launchNotice.hidden = false;
    const text = await response.text();
    let message = text;
    try { message = JSON.parse(text).error || text; } catch { /* Plain-text error. */ }
    throw new Error(message.trim() || `Request failed (${response.status})`);
  }
  const type = response.headers.get('Content-Type') || '';
  if (type.includes('json')) return response.json();
  if (type.startsWith('image/')) return response.blob();
  return response.text();
}

export function busy(element, task) {
  if (element.disabled) return;
  element.disabled = true;
  return Promise.resolve().then(task).finally(() => { element.disabled = false; });
}

export const displayNumber = new Intl.NumberFormat(undefined, {maximumFractionDigits: 6});

function portableBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes < 0) return '';
  if (bytes < 1024) return `${bytes} B`;
  const units = ['KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  const power = Math.min(units.length, Math.floor(Math.log(bytes) / Math.log(1024)));
  return `${Number((bytes / 1024 ** power).toPrecision(3))} ${units[power - 1]}`;
}

export function detailRow(title, detail, cssClass, iconName) {
  const row = document.createElement('div');
  row.className = cssClass;
  if (iconName) row.innerHTML = icon(iconName);
  const name = document.createElement('div');
  name.className = 'row-name';
  const strong = document.createElement('strong');
  strong.textContent = title;
  const meta = document.createElement('small');
  meta.textContent = detail;
  name.append(strong, meta);
  row.append(name);
  return row;
}

export const artifactDetail = artifact => [artifact.path, portableBytes(artifact.size)].filter(Boolean).join(' · ');
