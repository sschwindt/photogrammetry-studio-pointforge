export function createPointView(canvas, fitButton, onPick) {
  const context = canvas.getContext('2d');
  let cloud = null;
  let projected = null;
  let sampleCount = 0;
  let frame = 0;
  let drag = null;
  let selection = [];
  let picking = false;
  let yaw = -.48;
  let pitch = .42;
  let zoom = 1;
  let fit = null;

  function draw() {
    frame = 0;
    if (!cloud || canvas.hidden) return;
    const width = canvas.clientWidth;
    const height = canvas.clientHeight;
    if (!width || !height) return;
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    if (canvas.width !== Math.round(width * dpr) || canvas.height !== Math.round(height * dpr)) {
      canvas.width = Math.round(width * dpr);
      canvas.height = Math.round(height * dpr);
    }
    context.setTransform(dpr, 0, 0, dpr, 0, 0);
    context.clearRect(0, 0, width, height);

    const scale = Math.min(width, height) * .81 / fit.extent * zoom;
    const cosYaw = Math.cos(yaw);
    const sinYaw = Math.sin(yaw);
    const cosPitch = Math.cos(pitch);
    const sinPitch = Math.sin(pitch);
    for (let i = 0; i < sampleCount; i++) {
      const offset = i * 3;
      const x = cloud.positions[offset] - fit.center[0];
      const y = cloud.positions[offset + 1] - fit.center[1];
      const z = cloud.positions[offset + 2] - fit.center[2];
      const horizontal = cosYaw * x - sinYaw * y;
      const depth = sinYaw * x + cosYaw * y;
      const px = width / 2 + scale * horizontal;
      const py = height / 2 - scale * (cosPitch * z - sinPitch * depth);
      projected[offset] = px;
      projected[offset + 1] = py;
      projected[offset + 2] = cosPitch * depth + sinPitch * z;
      if (px < 0 || px >= width || py < 0 || py >= height) continue;
      context.fillStyle = cloud.colors[i];
      const size = sampleCount < 3000 ? 2.8 : 1.65;
      context.fillRect(px - size / 2, py - size / 2, size, size);
    }
    if (selection.length === 2) {
      context.beginPath();
      context.moveTo(projected[selection[0] * 3], projected[selection[0] * 3 + 1]);
      context.lineTo(projected[selection[1] * 3], projected[selection[1] * 3 + 1]);
      context.strokeStyle = '#e6f4a6';
      context.lineWidth = 2;
      context.stroke();
    }
    for (const index of selection) {
      context.beginPath();
      context.arc(projected[index * 3], projected[index * 3 + 1], 5, 0, Math.PI * 2);
      context.fillStyle = '#e6f4a6';
      context.fill();
      context.strokeStyle = '#263523';
      context.lineWidth = 1.5;
      context.stroke();
    }
  }

  function schedule() {
    if (!frame) frame = requestAnimationFrame(draw);
  }

  function reset(all = false) {
    if (!cloud) return;
    fit = all ? cloud.allFit : cloud.initialFit;
    yaw = -.48;
    pitch = .42;
    zoom = 1;
    schedule();
  }

  function load(data) {
    const available = Math.floor(data.positions.length / 3);
    const stride = Math.max(1, Math.ceil(available / 24000));
    sampleCount = Math.ceil(available / stride);
    const positions = new Float64Array(sampleCount * 3);
    const lower = [Infinity, Infinity, Infinity];
    const upper = [-Infinity, -Infinity, -Infinity];
    const colors = [];
    const hasColors = data.colors?.length >= available * 3;
    for (let i = 0; i < sampleCount; i++) {
      const source = i * stride * 3;
      for (let axis = 0; axis < 3; axis++) {
        const value = data.positions[source + axis];
        positions[i * 3 + axis] = value;
        lower[axis] = Math.min(lower[axis], value);
        upper[axis] = Math.max(upper[axis], value);
      }
      colors.push(hasColors ? `rgb(${data.colors[source]},${data.colors[source + 1]},${data.colors[source + 2]})` : '#cddfaa');
    }
    const allFit = boundsFit(lower, upper);
    let initialFit = allFit;
    if (sampleCount >= 100) {
      const trim = Math.max(1, Math.floor(sampleCount * .01));
      const samples = new Float64Array(sampleCount);
      const innerLower = [];
      const innerUpper = [];
      for (let axis = 0; axis < 3; axis++) {
        for (let i = 0; i < sampleCount; i++) samples[i] = positions[i * 3 + axis];
        samples.sort();
        innerLower.push(samples[trim]);
        innerUpper.push(samples[sampleCount - trim - 1]);
      }
      if (innerLower.some((value, axis) => innerUpper[axis] > value)) initialFit = boundsFit(innerLower, innerUpper);
    }
    projected = new Float64Array(positions.length);
    cloud = {positions, colors, allFit, initialFit, origin: data.origin || [0, 0, 0]};
    selection = [];
    reset();
    return sampleCount;
  }

  function pick(x, y) {
    let bestIndex = -1;
    let bestDistance = 13 ** 2;
    let bestDepth = Infinity;
    for (let i = 0; i < sampleCount; i++) {
      const offset = i * 3;
      const distance = (x - projected[offset]) ** 2 + (y - projected[offset + 1]) ** 2;
      const depth = projected[offset + 2];
      if (distance < bestDistance || (distance === bestDistance && depth < bestDepth)) {
        bestDistance = distance;
        bestDepth = depth;
        bestIndex = i;
      }
    }
    if (bestIndex < 0) return;
    if (selection.length === 2) selection = [];
    if (selection.includes(bestIndex)) return;
    selection.push(bestIndex);
    let distance = 0;
    if (selection.length === 2) {
      const [a, b] = selection.map(index => index * 3);
      distance = Math.hypot(...[0, 1, 2].map(axis => cloud.positions[a + axis] - cloud.positions[b + axis]));
    }
    const coordinate = [0, 1, 2].map(axis => cloud.positions[bestIndex * 3 + axis] + cloud.origin[axis]);
    onPick(selection.length, distance, coordinate);
    schedule();
  }

  canvas.addEventListener('pointerdown', event => {
    if (!cloud || event.button !== 0) return;
    drag = {x: event.clientX, y: event.clientY, yaw, pitch};
    canvas.setPointerCapture(event.pointerId);
  });
  canvas.addEventListener('pointermove', event => {
    if (!drag) return;
    const dx = event.clientX - drag.x;
    const dy = event.clientY - drag.y;
    if (Math.hypot(dx, dy) < 4 && picking) return;
    yaw = drag.yaw + dx / 150;
    pitch = Math.max(-1.57, Math.min(1.57, drag.pitch + dy / 150));
    schedule();
  });
  canvas.addEventListener('pointerup', event => {
    if (!drag) return;
    if (picking && Math.hypot(event.clientX - drag.x, event.clientY - drag.y) < 4) {
      const bounds = canvas.getBoundingClientRect();
      pick(event.clientX - bounds.left, event.clientY - bounds.top);
    }
    drag = null;
  });
  canvas.addEventListener('pointercancel', () => { drag = null; });
  canvas.addEventListener('wheel', event => {
    if (!cloud) return;
    event.preventDefault();
    zoom = Math.max(.25, Math.min(30, zoom * Math.exp(-event.deltaY * .0014)));
    schedule();
  }, {passive: false});
  canvas.addEventListener('keydown', event => {
    const keys = {
      ArrowLeft: () => { yaw -= .12; }, ArrowRight: () => { yaw += .12; },
      ArrowUp: () => { pitch = Math.max(-1.57, pitch - .12); }, ArrowDown: () => { pitch = Math.min(1.57, pitch + .12); },
      '+': () => { zoom = Math.min(30, zoom * 1.18); }, '-': () => { zoom = Math.max(.25, zoom / 1.18); },
      Home: () => reset(true),
    };
    if (!Object.hasOwn(keys, event.key)) return;
    event.preventDefault();
    keys[event.key]();
    schedule();
  });
  new ResizeObserver(schedule).observe(canvas.parentElement);
  fitButton.addEventListener('click', () => reset(true));

  return {
    load,
    schedule,
    clear() { cloud = null; selection = []; drag = null; },
    clearSelection() { selection = []; onPick(0, 0); schedule(); },
    setPicking(value) { picking = value; },
  };
}

function boundsFit(lower, upper) {
  const center = lower.map((min, axis) => min + (upper[axis] - min) / 2);
  const extent = Math.hypot(...upper.map((max, axis) => max - lower[axis])) || 1;
  return {center, extent};
}
