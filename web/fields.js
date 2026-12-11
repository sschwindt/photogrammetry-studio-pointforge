export const byId = id => document.getElementById(id);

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
  const init = body === undefined ? {} : {
    method: 'POST',
    headers: {'Content-Type': 'application/json', 'X-Pointforge': '1'},
    body: JSON.stringify(body),
  };
  const response = await fetch(`/api/${path}`, init);
  if (!response.ok) {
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
