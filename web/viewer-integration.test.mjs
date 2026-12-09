import assert from "node:assert/strict";
import test from "node:test";

// Exercise the shipped entry module, including event wiring and asynchronous
// image ownership. This is deliberately a small DOM, not another input/frame
// reducer: observable results are WebSocket messages, canvas draws and controls.
class Events {
  listeners = new Map();
  parent = null;
  addEventListener(type, listener, options) {
    const listeners = this.listeners.get(type) ?? [];
    listeners.push({listener, options});
    this.listeners.set(type, listeners);
  }
  fire(type, fields = {}, bubbles = false) {
    const event = {
      type, target: this, currentTarget: null, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      ...fields,
    };
    const promises = [];
    for (let target = this; target !== null; target = bubbles ? target.parent : null) {
      event.currentTarget = target;
      for (const {listener} of target.listeners.get(type) ?? []) {
        const result = listener(event);
        if (result?.then) promises.push(result);
      }
    }
    return {event, done: Promise.all(promises)};
  }
}

class Classes {
  values = new Set();
  add(value) { this.values.add(value); }
  remove(value) { this.values.delete(value); }
  contains(value) { return this.values.has(value); }
  toggle(value, force = !this.values.has(value)) {
    if (force) this.add(value);
    else this.remove(value);
    return force;
  }
}

class Element extends Events {
  style = {};
  classList = new Classes();
  attributes = new Map();
  children = [];
  hidden = false;
  disabled = false;
  textContent = "";
  offsetHeight = 44;
  offsetWidth = 800;
  clientWidth = 960;
  clientHeight = 600;
  scrollLeft = 0;
  scrollTop = 0;
  constructor(document, id = "") { super(); this.document = document; this.id = id; }
  setAttribute(name, value) { this.attributes.set(name, value); }
  getAttribute(name) { return this.attributes.get(name) ?? null; }
  replaceChildren(...children) { this.children = children; }
  contains(element) {
    for (let target = element; target; target = target.parent) if (target === this) return true;
    return false;
  }
  matches() { return false; }
  setPointerCapture() {}
  focus() {
    if (this.document.activeElement === this) return;
    const previous = this.document.activeElement;
    this.document.activeElement = this;
    previous?.fire("blur");
    this.fire("focus");
  }
  getBoundingClientRect() {
    if (this.layoutFromParent) {
      const parent = this.parent.getBoundingClientRect();
      return {left: parent.left + Number.parseFloat(this.style.left) - this.parent.scrollLeft,
        top: parent.top + Number.parseFloat(this.style.top) - this.parent.scrollTop,
        width: Number.parseFloat(this.style.width), height: Number.parseFloat(this.style.height)};
    }
    return this.rect ?? {
      left: 100, top: 70,
      width: Number.parseFloat(this.style.width) || this.offsetWidth,
      height: Number.parseFloat(this.style.height) || this.offsetHeight,
    };
  }
}

class Clock {
  now = 0;
  next = 1;
  timers = new Map();
  schedule(callback, delay = 0, interval = false) {
    const id = this.next++;
    this.timers.set(id, {callback, at: this.now + Math.max(0, delay), interval, delay});
    return id;
  }
  advance(ms) {
    const until = this.now + ms;
    for (;;) {
      let selected = null;
      for (const [id, timer] of this.timers) {
        if (timer.at <= until && (selected === null || timer.at < selected[1].at)) selected = [id, timer];
      }
      if (selected === null) break;
      const [id, timer] = selected;
      this.now = timer.at;
      if (timer.interval) timer.at += timer.delay;
      else this.timers.delete(id);
      timer.callback();
    }
    this.now = until;
  }
}

const settle = async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); };
let instance = 0;

function video(generation, sequence, payload, {
  width = 1280, height = 800, crop = {x: 0, y: 40, width: 1280, height: 720},
} = {}) {
  const bytes = [255, 216, 255, payload];
  const data = new ArrayBuffer(64 + bytes.length);
  const view = new DataView(data);
  view.setUint8(0, 1);
  view.setUint8(1, 1);
  view.setUint16(2, 64, true);
  view.setBigUint64(8, BigInt(generation), true);
  view.setBigUint64(16, BigInt(sequence), true);
  view.setUint32(32, width, true);
  view.setUint32(36, height, true);
  for (const [offset, key] of [[40, "x"], [44, "y"], [48, "width"], [52, "height"]]) {
    view.setUint32(offset, crop[key], true);
  }
  new Uint8Array(data, 64).set(bytes);
  return data;
}

function pcm(generation, sequence, {sampleRate = 48000, channels = 2, sampleFrames = 960} = {}) {
  const data = new ArrayBuffer(64 + sampleFrames * channels * 2);
  const view = new DataView(data);
  view.setUint8(0, 2);
  view.setUint8(1, 1);
  view.setUint16(2, 64, true);
  view.setUint32(4, 5, true);
  view.setBigUint64(8, BigInt(generation), true);
  view.setBigUint64(16, BigInt(sequence), true);
  const durationNS = BigInt(sampleFrames) * 1000000000n / BigInt(sampleRate);
  view.setBigUint64(24, 1234567890123456789n + BigInt(sequence) * durationNS, true);
  view.setUint32(56, sampleFrames, true);
  view.setUint32(60, Number(durationNS), true);
  for (let frame = 0; frame < sampleFrames; frame++) {
    for (let channel = 0; channel < channels; channel++) {
      view.setInt16(64 + (frame * channels + channel) * 2, channel === 0 ? 16384 : -16384, true);
    }
  }
  return data;
}

async function viewer(t, {nativeAudio = false, secureContext = nativeAudio,
  missingWorklet = false, prefixedAudio = false, resumeRequiresRetry = false, audioLoad = null,
  href = "http://127.0.0.1:9999/", storage = new Map(), storageBlocked = false,
  pixelRatio = 1, layoutFromParent = false, viewportRect = null, legacyMarkup = false} = {}) {
  const clock = new Clock();
  const window = new Events();
  window.isSecureContext = secureContext;
  window.devicePixelRatio = pixelRatio;
  const audioContexts = [], audioNodes = [];
  class AudioContext extends Events {
    constructor({sampleRate}) {
      super();
      this.sampleRate = sampleRate;
      this.state = "suspended";
      this.currentTime = 0;
      this.destination = {};
      this.resumeCalls = 0;
      this.closeCalls = 0;
      this.modules = [];
      this.audioWorklet = {addModule: async url => {
        this.modules.push(String(url));
        if (audioLoad !== null) await audioLoad;
      }};
      audioContexts.push(this);
    }
    resume() {
      this.resumeCalls++;
      if (resumeRequiresRetry && this.resumeCalls === 1) {
        return new Promise((resolve, reject) => { this.pendingResume = {resolve, reject}; });
      }
      this.state = "running";
      this.pendingResume?.resolve();
      return Promise.resolve();
    }
    close() {
      this.closeCalls++;
      this.state = "closed";
      this.pendingResume?.reject(new Error("context closed"));
      this.fire("statechange");
      return Promise.resolve();
    }
  }
  class AudioWorkletNode extends Events {
    constructor(context, name, options) {
      super();
      assert.equal(name, "autopaws-audio");
      this.context = context;
      this.options = options;
      this.messages = [];
      this.port = {
        postMessage: (message, transfer) => {
          assert.equal(this.closed, undefined, "a detached audio port received PCM");
          this.messages.push(structuredClone(message, {transfer}));
        },
        close: () => { this.closed = true; },
      };
      audioNodes.push(this);
    }
    connect(destination) { assert.equal(destination, this.context.destination); this.connected = true; }
    disconnect() { this.connected = false; }
    ack(sequence, generation = this.options.processorOptions.generation) {
      this.port.onmessage({data: {type: "ack", generation, sequence}});
    }
  }
  if (nativeAudio) {
    window[prefixedAudio ? "webkitAudioContext" : "AudioContext"] = AudioContext;
    if (!missingWorklet) window.AudioWorkletNode = AudioWorkletNode;
  }
  const document = new Events();
  document.parent = window;
  document.hidden = false;
  document.hasFocus = () => true;
  document.fullscreenElement = null;
  document.fullscreenEnabled = false;
  document.body = new Element(document, "body");
  document.body.parent = document;
  document.documentElement = new Element(document, "html");
  document.activeElement = document.body;
  document.createElement = () => new Element(document);
  const recentIDs = ["versions", "mcp-client-list", "mcp-clients-empty", "macos-mouse"];
  const ids = ["toolbar", "viewport", "screen", "message", "status", "resolution", "ctrl-alt-del", "alt-tab",
    "view-only", "cursor", "scaling", "fullscreen", "toolbar-handle", "capability-list", "capabilities", "fps", "audio",
    ...(legacyMarkup ? [] : recentIDs),
    ...["mode", "reset", "status", "instructions", "apply",
      "offset-x", "offset-y", "width", "height", "span-x", "span-y", "span-width", "span-height"].map(id => `mapping-${id}`)];
  const elements = Object.fromEntries(ids.map(id => [id, new Element(document, id)]));
  for (const element of Object.values(elements)) element.parent = document.body;
  elements.screen.parent = elements.viewport;
  elements.screen.layoutFromParent = layoutFromParent;
  if (viewportRect) {
    elements.viewport.rect = viewportRect;
    elements.viewport.clientWidth = viewportRect.width;
    elements.viewport.clientHeight = viewportRect.height;
  }
  document.getElementById = id => {
    if (legacyMarkup && recentIDs.includes(id)) return null;
    assert.ok(elements[id], `unexpected element ${id}`);
    return elements[id];
  };
  const draws = [];
  const clears = [];
  const dimensions = [];
  let width = 1, height = 1;
  Object.defineProperties(elements.screen, {
    width: {get: () => width, set: value => { width = value; dimensions.push(["width", value]); }},
    height: {get: () => height, set: value => { height = value; dimensions.push(["height", value]); }},
  });
  elements.screen.getContext = () => ({
    clearRect: (...args) => clears.push(args),
    drawImage: (...args) => draws.push(args),
  });
  const cookies = [], historyChanges = [];
  Object.defineProperty(document, "cookie", {set: value => cookies.push(value)});
  const sessionStorage = {
    getItem(key) { if (storageBlocked) throw new Error("storage blocked"); return storage.get(key) ?? null; },
    setItem(key, value) { if (storageBlocked) throw new Error("storage blocked"); storage.set(key, value); },
    removeItem(key) { if (storageBlocked) throw new Error("storage blocked"); storage.delete(key); },
  };
  const pageLocation = new URL(href);
  const history = {replaceState(state, title, url) {
    historyChanges.push({state, title, url});
    pageLocation.href = url;
  }};
  const sockets = [];
  class Socket extends Events {
    static OPEN = 1;
    readyState = 0;
    bufferedAmount = 0;
    sent = [];
    closes = [];
    constructor(url, protocols) {
      super(); this.url = String(url); this.protocols = protocols;
      this.bootstrap = {cookies: [...cookies], href: pageLocation.href, token: storage.get("autopaws_token")};
      sockets.push(this);
    }
    open() { this.readyState = 1; return this.fire("open").done; }
    message(data) { return this.fire("message", {data}).done; }
    send(data) {
      assert.equal(this.readyState, 1, "browser sent after WebSocket stopped accepting writes");
      this.sent.push(JSON.parse(data));
    }
    close(code = 1000, reason = "") {
      if (this.readyState >= 2) return;
      this.closes.push({code, reason});
      this.readyState = 2;
      queueMicrotask(() => { this.readyState = 3; this.fire("close"); });
    }
  }
  const decodes = [];
  const createImageBitmap = blob => new Promise((resolve, reject) => {
    decodes.push({blob, resolve, reject, settled: false});
  });
  const globals = {
    window, document, history, sessionStorage, navigator: {}, location: pageLocation,
    WebSocket: Socket, createImageBitmap, performance: {timeOrigin: 1700000000000, now: () => clock.now},
    setTimeout: (callback, delay) => clock.schedule(callback, delay),
    clearTimeout: id => clock.timers.delete(id),
    setInterval: (callback, delay) => clock.schedule(callback, delay, true),
    clearInterval: id => clock.timers.delete(id),
    innerWidth: 1200, innerHeight: 800, ResizeObserver: undefined,
  };
  const saved = new Map(Object.keys(globals).map(key => [key, Object.getOwnPropertyDescriptor(globalThis, key)]));
  for (const [key, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, key, {value, configurable: true, writable: true});
  }
  t.after(async () => {
    window.fire("pagehide");
    await settle();
    for (const decode of decodes) if (!decode.settled) {
      decode.settled = true;
      decode.reject(new Error("test finished"));
    }
    await settle();
    for (const [key, descriptor] of saved) {
      if (descriptor) Object.defineProperty(globalThis, key, descriptor);
      else delete globalThis[key];
    }
  });
  await import(`./assets/viewer.mjs?integration=${++instance}`);
  assert.equal(sockets.length, 1);
  await sockets[0].open();
  assert.equal(elements["view-only"].getAttribute("aria-pressed"), "true");
  assert.equal(elements["ctrl-alt-del"].disabled, true);
  assert.equal(elements["alt-tab"].disabled, true);
  assert.deepEqual(sockets[0].sent, [], "opening a viewer must not send input");
  const h = {
    clock, window, document, elements, sockets, decodes, draws, clears, dimensions, audioContexts, audioNodes,
    cookies, historyChanges, storage,
    get socket() { return sockets.at(-1); },
    get sent() { return this.socket.sent; },
    async frame(generation, sequence, payload = Number(sequence), options) {
      await this.socket.message(video(generation, sequence, payload, options));
      await settle();
    },
    async config(audio) {
      await this.socket.message(JSON.stringify({type: "config", audio}));
      await settle();
    },
    async mapping(mapping) {
      await this.socket.message(JSON.stringify({type: "config", audio: {status: "unavailable", generation: "0"}, mapping}));
      await settle();
    },
    async pcm(generation, sequence, options) {
      const data = pcm(generation, sequence, options);
      await this.socket.message(data);
      await settle();
      return data;
    },
    async image(index = decodes.length - 1, options = {}) {
      const decode = decodes[index];
      assert.ok(decode && !decode.settled, `decode ${index} must be pending`);
      decode.settled = true;
      const bitmap = {width: 1280, height: 800, closed: false, ...options,
        close() { this.closed = true; }};
      decode.resolve(bitmap);
      await settle();
      return bitmap;
    },
    async badImage(index = decodes.length - 1) {
      decodes[index].settled = true;
      decodes[index].reject(new Error("unreadable JPEG"));
      await settle();
    },
    mouse(type, {target = elements.screen, clientX = 100, clientY = 70, button = 0, buttons = 0, ...fields} = {}) {
      return target.fire(type, {clientX, clientY, button, buttons, ...fields}, true).event;
    },
    key(type, code, repeat = false) { return elements.viewport.fire(type, {code, repeat}, true).event; },
    async click(id) { await elements[id].fire("click", {}, true).done; await settle(); },
    async visible(visible) { document.hidden = !visible; await document.fire("visibilitychange").done; await settle(); },
    async focus(focused) { await window.fire(focused ? "focus" : "blur").done; await settle(); },
    async show(generation = 1, sequence = 1) { await this.frame(generation, sequence); return this.image(); },
  };
  return h;
}

function pointerMapping(revision, options = {}) {
  return {mode: "legacy", revision: String(revision), ready: true,
    frame_generation: "1", after_sequence: "0", ...options};
}

test("viewer keeps KVM in the toolbar and lists each live MCP client", async t => {
  const h = await viewer(t);
  const {versions, "mcp-client-list": clients, "mcp-clients-empty": empty} = h.elements;
  const audio = {status: "unavailable", generation: "0"};
  const config = fields => JSON.stringify({type: "config", audio, ...fields});
  const windowsPath = String.raw`C:\Program  Files\AutoPaws\autopaws-mcp.exe`;
  const connected = [
    {version: "v0.9.2", address: "127.0.0.1:51800", path: "/opt/AutoPaws <test>/autopaws-mcp",
      client_name: "Codex <test>", client_version: "1.2.3"},
    {version: "v0.9.1", address: "[::1]:51801", path: windowsPath, client_name: "Claude"},
    {version: "v0.9.1", address: "192.0.2.10:51802", client_version: "2.3.4"},
  ];
  const shown = () => clients.children.map(item => item.children.map(part => part.textContent));
  assert.equal(versions.hidden, true);
  assert.equal(clients.hidden, true);
  assert.equal(empty.hidden, false);

  await h.socket.message(config({kvm_version: "v0.9.2", mcp_clients: connected}));
  assert.equal(versions.hidden, false);
  assert.equal(versions.textContent, "v0.9.2");
  assert.deepEqual(shown(), [
    ["v0.9.2 · 127.0.0.1:51800", "Host app Codex <test> 1.2.3", "/opt/AutoPaws <test>/autopaws-mcp"],
    ["v0.9.1 · [::1]:51801", "Host app Claude", windowsPath],
    ["v0.9.1 · 192.0.2.10:51802", "Host app version 2.3.4"],
  ]);
  assert.equal(clients.hidden, false);
  assert.equal(empty.hidden, true);
  await h.socket.message(config({kvm_version: "v0.9.2"}));
  assert.equal(versions.textContent, "v0.9.2");
  assert.equal(clients.hidden, true);
  assert.equal(empty.hidden, false);

  await h.socket.message(config({kvm_version: "v0.9.2", mcp_clients: connected}));
  const previous = h.socket;
  previous.close(1006, "reconnect");
  await settle();
  assert.equal(versions.hidden, true);
  assert.equal(versions.textContent, "");
  assert.deepEqual(clients.children, []);
  assert.equal(clients.hidden, true);
  assert.equal(empty.hidden, false);
  h.clock.advance(500);
  await h.socket.open();
  await h.socket.message(config({}));
  await previous.message(config({kvm_version: "v0.9.2", mcp_clients: connected}));
  assert.equal(versions.hidden, true, "an older daemon or stale socket must leave versions hidden");
  assert.deepEqual(clients.children, []);
  await h.socket.message(config({kvm_version: "v0.9.3", mcp_clients: [{version: "v0.9.3", address: "127.0.0.1:51803"}]}));
  assert.equal(versions.textContent, "v0.9.3");
  assert.deepEqual(shown(), [["v0.9.3 · 127.0.0.1:51803"]]);
});

test("version configuration still works when an older page lacks version markup", async t => {
  const h = await viewer(t, {legacyMarkup: true});
  await h.socket.message(JSON.stringify({
    type: "config", mouse_button_mode: "absolute", audio: {status: "unavailable", generation: "0"},
    kvm_version: "v0.9.2", mcp_clients: [{version: "v0.9.1", address: "127.0.0.1:51800"}],
  }));
  assert.deepEqual(h.socket.closes, []);
  await h.show();
  assert.equal(h.draws.length, 1);
});

test("mapping changes discard queued hover, invalidate old decodes and gate goals on fresh configured frames", async t => {
  const h = await viewer(t);
  await h.mapping(pointerMapping(1));
  await h.show();
  await h.click("view-only");
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mousemove", {clientX: 200});
  await h.frame(1, 2);
  await h.mapping(pointerMapping(2, {mode: "extended", ready: false, after_sequence: "2"}));
  assert.deepEqual(h.sent, [
    {type: "mousedown", x: 0, y: 0, buttons: 1, revision: "1", frame_sequence: "1", frame_generation: "1"},
    {type: "release_all"},
  ]);
  await h.image(1);
  assert.equal(h.draws.length, 1, "a decode started before the mapping change cannot draw");
  await h.frame(1, 2);
  assert.equal(h.decodes.length, 2, "a pre-barrier frame must not decode");
  await h.show(1, 3);
  h.mouse("mousedown", {buttons: 1});
  h.clock.advance(100);
  assert.equal(h.sent.length, 2, "unconfigured geometry cannot position or click");
  await h.mapping(pointerMapping(3, {mode: "extended", after_sequence: "3"}));
  await h.show(1, 4);
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mouseup");
  assert.deepEqual(h.sent.slice(-2), [
    {type: "mousedown", x: 0, y: 0, buttons: 1, revision: "3", frame_sequence: "4", frame_generation: "1"},
    {type: "mouseup", x: 0, y: 0, buttons: 0, revision: "3", frame_sequence: "4", frame_generation: "1"},
  ]);
});

test("manual geometry applies signed offsets without enabling target input", async t => {
  const h = await viewer(t);
  await h.mapping(pointerMapping(1));
  await h.show();
  h.elements["mapping-mode"].value = "extended";
  for (const [id, value] of Object.entries({"offset-x": -1920, "offset-y": 200, width: 1920, height: 1080,
    "span-x": -1920, "span-y": 0, "span-width": 3840, "span-height": 1280})) {
    h.elements[`mapping-${id}`].value = String(value);
  }
  await h.click("mapping-apply");
  assert.deepEqual(h.sent, [{type: "mapping_set", mapping: {geometry: {
    offset: {x: -1920, y: 200}, width: 1920, height: 1080,
    span: {x: -1920, y: 0, width: 3840, height: 1280},
  }}}]);
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mouseup");
  h.key("keydown", "KeyA");
  h.key("keyup", "KeyA");
  h.clock.advance(100);
  assert.equal(h.sent.length, 1, "applying geometry must preserve View only");
  await h.click("mapping-reset");
  assert.deepEqual(h.sent.at(-1), {type: "mapping_reset"});
});

test("a new page displays video in view-only mode until input is enabled", async t => {
  const h = await viewer(t);
  await h.show();
  h.mouse("pointerdown", {pointerId: 1});
  assert.equal(h.key("keydown", "KeyA").defaultPrevented, false);
  h.key("keyup", "KeyA");
  h.mouse("mousemove", {clientX: 200});
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mouseup");
  assert.equal(h.mouse("wheel", {deltaY: 1}).defaultPrevented, false);
  await h.click("ctrl-alt-del");
  await h.click("alt-tab");
  h.clock.advance(100);
  assert.equal(h.draws.length, 1);
  assert.deepEqual(h.sent, []);

  await h.click("view-only");
  assert.equal(h.elements["view-only"].getAttribute("aria-pressed"), "false");
  h.key("keydown", "KeyA");
  h.key("keyup", "KeyA");
  assert.deepEqual(h.sent, [{type: "keydown", code: "KeyA"}, {type: "keyup", code: "KeyA"}]);
});

test("macOS mouse can override the daemon button mode in either direction", async t => {
  const h = await viewer(t);
  const toggle = h.elements["macos-mouse"];
  const config = JSON.stringify({type: "config", mouse_button_mode: "absolute",
    audio: {status: "unavailable", generation: "0"}});
  assert.equal(toggle.hidden, true);
  await h.socket.message(config);
  assert.equal(toggle.hidden, false);
  assert.equal(toggle.getAttribute("aria-pressed"), "true");
  await h.click("macos-mouse");
  assert.equal(toggle.getAttribute("aria-pressed"), "false");
  assert.deepEqual(h.sent, [], "changing the viewer preference sends no input");
  await h.click("view-only");
  await h.show();
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mouseup");
  assert.deepEqual(h.sent, [
    {type: "mousedown", x: 0, y: 0, buttons: 1, button_mode: "relative"},
    {type: "mouseup", x: 0, y: 0, buttons: 0, button_mode: "relative"},
  ]);

  h.socket.close(1006, "network lost");
  await settle();
  h.clock.advance(500);
  await h.socket.open();
  await h.socket.message(config);
  assert.equal(toggle.getAttribute("aria-pressed"), "false", "reconnect keeps the page's override");
  await h.click("macos-mouse");
  assert.equal(toggle.getAttribute("aria-pressed"), "true");
  await h.show();
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mouseup");
  assert.deepEqual(h.sent, [
    {type: "mousemove", x: 0, y: 0, buttons: 0},
    {type: "mousedown", x: 0, y: 0, buttons: 1, button_mode: "absolute"},
    {type: "mouseup", x: 0, y: 0, buttons: 0, button_mode: "absolute"},
  ]);
});

test("capture resolution follows decoded source pixels across crop, scaling, format changes and reconnects", async t => {
  const h = await viewer(t);
  assert.equal(h.elements.resolution.textContent, "Capture: —");
  await h.frame(1, 1, 1, {width: 2560, height: 1440, crop: {x: 80, y: 40, width: 2400, height: 1360}});
  assert.equal(h.elements.resolution.textContent, "Capture: —", "metadata alone is not a decoded capture");
  await h.image(0, {width: 2560, height: 1440});
  assert.equal(h.elements.screen.width, 2400);
  assert.equal(h.elements.resolution.textContent, "Capture: 2560×1440");
  await h.click("scaling");
  assert.equal(h.elements.resolution.textContent, "Capture: 2560×1440", "viewer scaling must not change captured dimensions");

  const changed = {width: 1920, height: 1080, crop: {x: 0, y: 0, width: 1920, height: 1080}};
  await h.frame(2, 2, 2, changed);
  assert.equal(h.elements.resolution.textContent, "Capture: —", "a format change invalidates the prior capture");
  await h.badImage();
  assert.equal(h.elements.resolution.textContent, "Capture: —");
  await h.frame(2, 3, 3, changed);
  await h.image(2, {width: 1920, height: 1080});
  assert.equal(h.elements.resolution.textContent, "Capture: 1920×1080");

  h.socket.close(1006, "network lost");
  await settle();
  assert.equal(h.elements.resolution.textContent, "Capture: —");
  h.clock.advance(500);
  await h.socket.open();
  assert.equal(h.elements.resolution.textContent, "Capture: —");
  await h.show();
  assert.equal(h.elements.resolution.textContent, "Capture: 1280×800");
  assert.deepEqual(h.sent, [], "resolution reporting sends no target input");
});

test("new generation releases a held mouse before slow or failed replacement JPEGs", async t => {
  const h = await viewer(t);
  await h.click("view-only");
  await h.show();
  h.mouse("mousedown", {buttons: 1});
  assert.deepEqual(h.sent, [{type: "mousedown", x: 0, y: 0, buttons: 1}]);

  await h.frame(2, 2);
  assert.deepEqual(h.sent.at(-1), {type: "release_all"});
  assert.equal(h.elements.screen.width, 1);
  h.mouse("mouseup", {buttons: 0});
  await h.badImage();
  assert.equal(h.draws.length, 1, "failed replacement must not restore the prior frame");
  assert.match(h.elements.message.textContent, /readable/);
  assert.equal(h.sent.length, 2, "a late physical up cannot reacquire released ownership");

  await h.show(2, 3);
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mouseup", {buttons: 0, clientX: 1059, clientY: 609});
  assert.deepEqual(h.sent.slice(-2), [
    {type: "mousedown", x: 0, y: 0, buttons: 1},
    {type: "mouseup", x: 4095, y: 4095, buttons: 0},
  ]);
});

test("mouseup with temporarily empty layout releases ownership without coordinates", async t => {
  const h = await viewer(t);
  await h.click("view-only");
  await h.show();
  h.key("keydown", "ControlLeft");
  h.mouse("mousedown", {buttons: 1});
  h.elements.screen.rect = {left: 100, top: 70, width: 0, height: 540};
  h.mouse("mouseup");
  assert.deepEqual(h.sent.at(-1), {type: "release_all"});
  h.key("keyup", "ControlLeft");
  assert.equal(h.sent.length, 3, "fallback release also forgets any held key");
});

test("normal mouseup preserves modifiers and every mouse-button mask transition", async t => {
  const h = await viewer(t);
  await h.click("view-only");
  await h.show();
  h.mouse("pointerdown", {pointerId: 3});
  assert.equal(h.document.activeElement, h.elements.viewport);
  h.key("keydown", "ControlLeft");
  h.key("keydown", "ControlLeft", true);
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mousedown", {button: 2, buttons: 3});
  h.mouse("mousedown", {button: 1, buttons: 7});
  h.mouse("mouseup", {button: 1, buttons: 3, target: h.document.body});
  h.mouse("mouseup", {button: 2, buttons: 1, target: h.document.body});
  h.mouse("mouseup", {buttons: 0, target: h.document.body});
  h.key("keyup", "ControlLeft");
  assert.deepEqual(h.sent, [
    {type: "keydown", code: "ControlLeft"},
    {type: "mousedown", x: 0, y: 0, buttons: 1},
    {type: "mousedown", x: 0, y: 0, buttons: 3},
    {type: "mousedown", x: 0, y: 0, buttons: 7},
    {type: "mouseup", x: 0, y: 0, buttons: 3},
    {type: "mouseup", x: 0, y: 0, buttons: 1},
    {type: "mouseup", x: 0, y: 0, buttons: 0},
    {type: "keyup", code: "ControlLeft"},
  ]);
});

test("slow same-generation decoding retains usable coordinates and rejects dimension mismatches", async t => {
  const h = await viewer(t);
  await h.click("view-only");
  await h.show();
  const assignments = h.dimensions.length;
  h.mouse("mousedown", {buttons: 1});
  await h.frame(1, 2);
  h.mouse("mouseup", {clientX: 1059, clientY: 609});
  assert.deepEqual(h.sent.at(-1), {type: "mouseup", x: 4095, y: 4095, buttons: 0});
  const bad = await h.image(1, {width: 800, height: 1280});
  assert.equal(bad.closed, true);
  assert.equal(h.draws.length, 1);
  assert.equal(h.dimensions.length, assignments);
  assert.equal(h.elements.message.hidden, true, "a rejected same-generation frame leaves the good image visible");
  await h.show(1, 3);
  assert.equal(h.draws.length, 2);
  assert.equal(h.dimensions.length, assignments, "same-size draws must not reset canvas backing storage");
});

test("one decode plus one newest pending JPEG survives a continuously arriving stream", async t => {
  const h = await viewer(t);
  await h.frame(1, 1, 1);
  for (let sequence = 2; sequence <= 100; sequence++) await h.frame(1, sequence, sequence);
  assert.equal(h.decodes.length, 1, "incoming frames cannot create concurrent image decoders");
  const first = await h.image(0);
  assert.equal(first.closed, true);
  assert.equal(h.draws.length, 1, "continuous same-generation input must not starve the in-flight decode");
  assert.equal(h.decodes.length, 2);
  assert.deepEqual([...new Uint8Array(await h.decodes[1].blob.arrayBuffer())], [255, 216, 255, 100]);
  await h.image(1);
  assert.equal(h.draws.length, 2);
  await h.frame(0, 101);
  await h.frame(1, 99);
  assert.equal(h.decodes.length, 2, "late generation or sequence must not start decoding");
  assert.deepEqual(h.draws[1].slice(1), [0, 40, 1280, 720, 0, 0, 1280, 720]);
});

test("a newer generation invalidates an in-flight decode before it can draw", async t => {
  const h = await viewer(t);
  await h.show();
  await h.frame(1, 2, 2);
  await h.frame(2, 3, 3);
  await h.frame(1, 4, 4);
  const stale = await h.image(1);
  assert.equal(stale.closed, true);
  assert.equal(h.draws.length, 1);
  assert.equal(h.decodes.length, 3);
  assert.deepEqual([...new Uint8Array(await h.decodes[2].blob.arrayBuffer())], [255, 216, 255, 3]);
  await h.image(2);
  assert.equal(h.draws.length, 2);
  assert.equal(h.elements.screen.width, 1280);
});

test("reconnect ignores old image and delayed Blob work, with no held input replay", async t => {
  const h = await viewer(t);
  await h.click("view-only");
  await h.show();
  h.key("keydown", "ShiftLeft");
  await h.frame(1, 2);
  const oldSocket = h.socket;
  let resolveBuffer;
  const delayed = oldSocket.message({arrayBuffer: () => new Promise(resolve => { resolveBuffer = resolve; })});
  oldSocket.close(1006, "network lost");
  await settle();
  h.clock.advance(499);
  assert.equal(h.sockets.length, 1);
  h.clock.advance(1);
  assert.equal(h.sockets.length, 2);
  await h.socket.open();
  assert.equal(h.elements["view-only"].getAttribute("aria-pressed"), "false", "reconnect preserves the input choice");
  h.key("keyup", "ShiftLeft");
  assert.deepEqual(h.sent, []);
  resolveBuffer(video(99, 99, 99));
  await delayed;
  await h.frame(1, 1, 7);
  const stale = await h.image(1);
  assert.equal(stale.closed, true);
  assert.equal(h.draws.length, 1, "old connection's decoder must not repaint");
  assert.equal(h.decodes.length, 3, "old delayed Blob must not enqueue any decoder");
  assert.deepEqual([...new Uint8Array(await h.decodes[2].blob.arrayBuffer())], [255, 216, 255, 7]);
  await h.image(2);
  assert.equal(h.draws.length, 2);
  assert.equal(h.elements.status.textContent, "Connected");
});

test("an input failure keeps video playing and retries without replaying held input", async t => {
  const h = await viewer(t);
  const mapping = pointerMapping(1);
  const report = inputError => h.socket.message(JSON.stringify({type: "config",
    audio: {status: "unavailable", generation: "0"}, mapping, input_error: inputError}));
  const failure = "No CH340/CH341 serial device found. Reconnect the adapter to the KVM host.";
  await report();
  await h.click("view-only");
  await h.show();
  h.key("keydown", "KeyA");
  h.mouse("mousedown", {buttons: 1});
  h.mouse("mousemove", {clientX: 200, buttons: 1});

  await report(failure);
  const socket = h.socket;
  assert.equal(h.elements.status.textContent, `Keyboard and mouse unavailable. ${failure}`);
  assert.equal(h.elements["ctrl-alt-del"].disabled, true);
  assert.equal(h.elements["mapping-apply"].disabled, true);
  assert.equal(h.elements["mapping-reset"].disabled, true);
  assert.equal(h.key("keydown", "KeyB").defaultPrevented, false);
  assert.equal(h.elements.message.hidden, true);
  await h.show(1, 2);
  assert.equal(h.draws.length, 2);
  assert.deepEqual(socket.closes, []);
  h.clock.advance(999);
  assert.deepEqual(h.sent.map(event => event.type), ["keydown", "mousedown"]);
  await report(failure);
  h.clock.advance(1);
  assert.deepEqual(h.sent.at(-1), {type: "retry_input"});
  h.clock.advance(1000);
  assert.deepEqual(h.sent.slice(-2), [{type: "retry_input"}, {type: "retry_input"}]);

  await report();
  assert.equal(h.elements.status.textContent, "Connected");
  assert.equal(h.elements["ctrl-alt-del"].disabled, false);
  assert.equal(h.elements["mapping-apply"].disabled, false);
  assert.equal(h.elements["mapping-reset"].disabled, false);
  h.key("keyup", "KeyA");
  h.clock.advance(1000);
  assert.equal(h.sent.length, 4, "old input and retry timers stay cleared");
  h.mouse("mousedown", {button: 2, buttons: 3});
  h.mouse("mouseup", {button: 2, buttons: 1});
  h.mouse("mouseup");
  assert.deepEqual(h.sent.slice(4).map(({type, buttons}) => ({type, buttons})), [
    {type: "mousedown", buttons: 2}, {type: "mouseup", buttons: 0},
  ], "a left button held through the outage is not applied alongside a fresh right click");
  h.key("keydown", "KeyA");
  h.key("keyup", "KeyA");
  assert.deepEqual(h.sent.slice(-2), [{type: "keydown", code: "KeyA"}, {type: "keyup", code: "KeyA"}]);

  h.document.fullscreenElement = h.document.documentElement;
  h.elements.toolbar.classList.add("is-hidden");
  await report(failure);
  assert.equal(h.elements.toolbar.classList.contains("is-hidden"), false);
  socket.close(1006, "network lost");
  await settle();
  h.clock.advance(500);
  await h.socket.open();
  h.clock.advance(1800);
  assert.deepEqual(h.sent, [], "a retry timer from the old socket cannot send on its replacement");
  assert.equal(h.elements.toolbar.classList.contains("is-hidden"), true, "fullscreen toolbar resumes auto-hide");
});

test("view-only, focus and visibility gates release only owned state and gate shortcuts", async t => {
  const h = await viewer(t);
  await h.click("view-only");
  await h.show();
  await h.click("ctrl-alt-del");
  await h.click("alt-tab");
  assert.deepEqual(h.sent, [
    {type: "shortcut", keys: ["ControlLeft", "AltLeft", "Delete"]},
    {type: "shortcut", keys: ["AltLeft", "Tab"]},
  ]);
  h.key("keydown", "KeyA");
  await h.click("view-only");
  assert.deepEqual(h.sent.at(-1), {type: "release_all"});
  assert.equal(h.elements["ctrl-alt-del"].disabled, true);
  const passiveCount = h.sent.length;
  assert.equal(h.key("keydown", "KeyB").defaultPrevented, false);
  h.mouse("mousedown", {buttons: 1});
  await h.click("ctrl-alt-del");
  await h.focus(false);
  await h.visible(false);
  await h.focus(true);
  await h.visible(true);
  assert.equal(h.sent.length, passiveCount);
  await h.click("view-only");
  assert.equal(h.elements["ctrl-alt-del"].disabled, false);
  h.key("keyup", "KeyA");
  assert.equal(h.sent.length, passiveCount, "enabling input cannot resurrect released keys");

  h.key("keydown", "KeyC");
  await h.focus(false);
  assert.deepEqual(h.sent.at(-1), {type: "release_all"});
  const blurredCount = h.sent.length;
  await h.click("alt-tab");
  await h.focus(false);
  assert.equal(h.sent.length, blurredCount);
  await h.focus(true);
  h.mouse("mousedown", {buttons: 1});
  await h.visible(false);
  assert.deepEqual(h.sent.at(-1), {type: "release_all"});
  const hiddenCount = h.sent.length;
  await h.click("alt-tab");
  await h.visible(false);
  assert.equal(h.sent.length, hiddenCount);
  await h.visible(true);
  h.mouse("mouseup");
  assert.equal(h.sent.length, hiddenCount);
});

test("local focus loss, pointer cancellation and pagehide release held input once", async t => {
  const h = await viewer(t);
  await h.click("view-only");
  await h.show();
  h.mouse("pointerdown", {pointerId: 1});
  h.key("keydown", "ControlLeft");
  h.elements.cursor.focus();
  assert.deepEqual(h.sent.at(-1), {type: "release_all"});
  h.elements.cursor.focus();
  assert.equal(h.sent.length, 2);
  h.mouse("pointerdown", {pointerId: 2});
  h.mouse("mousedown", {buttons: 1});
  h.mouse("pointercancel", {pointerId: 2});
  h.mouse("pointercancel", {pointerId: 2});
  assert.deepEqual(h.sent.slice(-2), [
    {type: "mousedown", x: 0, y: 0, buttons: 1}, {type: "release_all"},
  ]);
  h.key("keydown", "AltLeft");
  await h.window.fire("pagehide").done;
  await settle();
  assert.deepEqual(h.sent.at(-1), {type: "release_all"});
  assert.deepEqual(h.socket.closes.at(-1), {code: 1000, reason: "Viewer closing"});
  h.clock.advance(10000);
  assert.equal(h.sockets.length, 1, "a page being left must not reconnect");
});

test("discrete input flushes the latest move, wheel is nonpassive, passive mode stays local", async t => {
  const h = await viewer(t);
  await h.click("view-only");
  await h.show();
  assert.equal(h.elements.screen.listeners.get("wheel")[0].options.passive, false);
  h.mouse("mousemove", {clientX: 200});
  h.mouse("mousemove", {clientX: 1059, clientY: 609});
  h.key("keydown", "KeyA");
  assert.deepEqual(h.sent, [
    {type: "mousemove", x: 4095, y: 4095, buttons: 0},
    {type: "keydown", code: "KeyA"},
  ]);
  const wheel = h.mouse("wheel", {deltaY: 1});
  assert.equal(wheel.defaultPrevented, true);
  assert.deepEqual(h.sent.at(-1), {type: "scroll", deltaY: -3});
  assert.equal(h.mouse("contextmenu").defaultPrevented, true);
  await h.click("view-only");
  const count = h.sent.length;
  assert.equal(h.mouse("wheel", {deltaY: -1}).defaultPrevented, false);
  assert.equal(h.mouse("contextmenu").defaultPrevented, false);
  h.clock.advance(100);
  assert.equal(h.sent.length, count);
});

test("page audio routes negotiated PCM and preserves mute across format changes", async t => {
  const h = await viewer(t, {nativeAudio: true, prefixedAudio: true});
  const button = h.elements.audio;
  const generation = 9007199254740993n;
  assert.equal(button.hidden, true);
  await h.config({status: "available", generation: String(generation), sampleRate: 48000, channels: 2});
  assert.equal(button.hidden, false);
  assert.equal(button.getAttribute("aria-pressed"), "false");
  await h.pcm(generation, 0);
  assert.equal(h.audioContexts.length, 0, "configuration/PCM cannot bypass the enable gesture");
  assert.equal(h.decodes.length, 0, "audio must not enter the JPEG decoder");

  await h.click("audio");
  assert.equal(h.audioContexts.length, 1);
  assert.equal(h.audioContexts[0].sampleRate, 48000);
  assert.match(h.audioContexts[0].modules[0], /\/audio-worklet\.mjs$/);
  assert.equal(button.getAttribute("aria-pressed"), "true");
  assert.match(button.title, /Mute/);
  const wire = await h.pcm(generation, 0);
  const first = h.audioNodes[0];
  assert.deepEqual(first.options.outputChannelCount, [2]);
  assert.equal(first.messages.length, 1);
  assert.equal(first.messages[0].block.generation, generation);
  assert.equal(first.messages[0].block.sequence, 0n);
  assert.deepEqual([...first.messages[0].block.payload], [...new Uint8Array(wire, 64)]);
  await h.pcm(generation, 1);
  assert.equal(first.messages.length, 1, "the page cannot enqueue PCM behind an unacknowledged transfer");
  first.ack(0n);
  await h.pcm(generation, 2);
  assert.equal(first.messages.length, 2);

  await h.click("audio");
  assert.equal(h.audioContexts[0].state, "closed");
  assert.equal(first.closed, true);
  assert.equal(first.connected, false);
  assert.equal(button.getAttribute("aria-pressed"), "false");
  await h.pcm(generation, 3);
  await h.config({status: "available", generation: String(generation + 1n), sampleRate: 96000, channels: 1});
  assert.equal(h.audioContexts.length, 1, "a format change must preserve the mute choice");
  await h.click("audio");
  assert.equal(h.audioContexts[1].sampleRate, 96000);
  const second = h.audioNodes[1];
  assert.deepEqual(second.options.outputChannelCount, [1]);
  await h.pcm(generation, 4);
  assert.equal(second.messages.length, 0, "the prior audio generation cannot reach the replacement graph");
  await h.pcm(generation + 1n, 0, {sampleRate: 96000, channels: 1, sampleFrames: 1920});
  assert.equal(second.messages.length, 1);
  assert.equal(second.messages[0].block.payload.byteLength, 1920 * 2);

  await h.config({status: "off", generation: String(generation + 2n)});
  assert.equal(button.hidden, true);
  assert.equal(h.audioContexts[1].state, "closed");
  await h.config({status: "available", generation: String(generation + 3n), sampleRate: 48000, channels: 2});
  assert.equal(h.audioContexts.length, 3, "returning availability preserves the desired enabled choice");
  assert.equal(button.getAttribute("aria-pressed"), "true");
});

test("same-format page audio recovery keeps playback and orders reset before new-generation PCM", async t => {
  const h = await viewer(t, {nativeAudio: true});
  await h.config({status: "available", generation: "1", sampleRate: 48000, channels: 2});
  await h.click("audio");
  await h.pcm(1, 0);
  const node = h.audioNodes[0];
  await h.config({status: "available", generation: "2", sampleRate: 48000, channels: 2});
  assert.equal(h.audioContexts.length, 1);
  assert.equal(h.audioNodes.length, 1);
  assert.equal(h.audioContexts[0].state, "running");
  assert.equal(h.audioContexts[0].resumeCalls, 1);
  assert.equal(h.audioContexts[0].closeCalls, 0);
  assert.equal(h.elements.audio.getAttribute("aria-pressed"), "true");
  assert.equal(h.elements.audio.textContent, "Audio");
  assert.deepEqual(node.messages[1], {type: "reset", generation: 2n});
  await h.pcm(1, 1);
  await h.pcm(2, 0);
  assert.equal(node.messages.length, 2, "the old transfer still owns admission until acknowledged");
  node.ack(0n, 1n);
  await h.pcm(2, 0);
  assert.equal(node.messages[2].block.generation, 2n);
  node.ack(0n, 1n);
  await h.pcm(2, 1);
  assert.equal(node.messages.length, 3, "late old ACK cannot release the new generation's sequence0 transfer");
  node.ack(0n, 2n);
  await h.pcm(2, 1);
  assert.equal(node.messages[3].block.sequence, 1n);
  assert.equal(h.socket.closes.length, 0);
});

test("page reconnects keep the audio choice while ignoring old-socket PCM and closing graphs", async t => {
  const h = await viewer(t, {nativeAudio: true});
  await h.config({status: "available", generation: "1", sampleRate: 48000, channels: 2});
  await h.click("audio");
  await h.pcm(1, 0);
  const oldSocket = h.socket;
  let resolvePCM;
  const delayed = oldSocket.message({arrayBuffer: () => new Promise(resolve => { resolvePCM = resolve; })});
  oldSocket.close(1006, "reconnect");
  await settle();
  assert.equal(h.audioContexts[0].state, "closed");
  assert.equal(h.audioNodes[0].closed, true);
  assert.equal(h.elements.audio.hidden, true);
  h.clock.advance(500);
  await h.socket.open();
  await h.config({status: "available", generation: "2", sampleRate: 48000, channels: 2});
  assert.equal(h.audioContexts.length, 2);
  assert.equal(h.elements.audio.getAttribute("aria-pressed"), "true");
  resolvePCM(pcm(1, 99));
  await delayed;
  await oldSocket.message(JSON.stringify({type: "config", audio: {status: "off", generation: "999"}}));
  await settle();
  assert.equal(h.audioNodes[1].messages.length, 0, "a delayed old carrier cannot feed the new graph");
  assert.equal(h.elements.audio.hidden, false, "an old carrier cannot replace the new configuration");
  await h.pcm(2, 0);
  assert.equal(h.audioNodes[1].messages.length, 1);

  await h.click("audio");
  h.socket.close(1006, "muted reconnect");
  await settle();
  h.clock.advance(500);
  await h.socket.open();
  await h.config({status: "available", generation: "3", sampleRate: 48000, channels: 2});
  await h.pcm(3, 0);
  assert.equal(h.audioContexts.length, 2, "reconnect must not silently unmute");
  assert.equal(h.elements.audio.getAttribute("aria-pressed"), "false");
  await h.click("audio");
  assert.equal(h.audioContexts.length, 3);
  await h.window.fire("pagehide").done;
  await settle();
  assert.ok(h.audioContexts.every(context => context.state === "closed"));
  assert.ok(h.audioNodes.every(node => node.closed && !node.connected));
  h.clock.advance(10000);
  assert.equal(h.sockets.length, 3);
});

test("audio capability failures leave page video and keyboard/mouse input usable", async t => {
  for (const options of [{nativeAudio: true, missingWorklet: true}, {nativeAudio: true, secureContext: false}]) {
    await t.test(JSON.stringify(options), async t => {
      const h = await viewer(t, options);
      await h.click("view-only");
      await h.show();
      await h.config({status: "available", generation: "1", sampleRate: 48000, channels: 2});
      assert.equal(h.elements.audio.hidden, false);
      await h.click("audio");
      assert.equal(h.elements.audio.getAttribute("aria-pressed"), "false");
      assert.equal(h.elements.capabilities.hidden, false);
      assert.equal(h.elements.capabilities.open, true);
      assert.ok(h.elements["capability-list"].children.some(item => /AudioWorklet.*secure context/.test(item.textContent)));
      assert.equal(h.audioContexts.length, 0);
      await h.pcm(1, 0);
      await h.show(1, 2);
      h.key("keydown", "KeyA");
      h.key("keyup", "KeyA");
      h.mouse("mousedown", {buttons: 1});
      h.mouse("mouseup");
      assert.equal(h.draws.length, 2);
      assert.deepEqual(h.sent, [
        {type: "keydown", code: "KeyA"}, {type: "keyup", code: "KeyA"},
        {type: "mousedown", x: 0, y: 0, buttons: 1}, {type: "mouseup", x: 0, y: 0, buttons: 0},
      ]);
      assert.equal(h.socket.closes.length, 0, "an audio-only capability failure cannot close the shared stream");
      await h.config({status: "unavailable", generation: "2"});
      assert.equal(h.elements.audio.hidden, true);
    });
  }
});

test("the page audio button retries enabled but pending playback during a fresh gesture", async t => {
  const h = await viewer(t, {nativeAudio: true, resumeRequiresRetry: true});
  await h.config({status: "available", generation: "1", sampleRate: 48000, channels: 2});
  await h.click("audio");
  assert.equal(h.audioContexts[0].resumeCalls, 1);
  assert.equal(h.audioContexts[0].state, "suspended");
  assert.equal(h.elements.audio.getAttribute("aria-pressed"), "false");
  assert.match(h.elements.audio.title, /again/);
  await h.pcm(1, 0);
  assert.equal(h.audioNodes.length, 0);
  await h.click("audio");
  assert.equal(h.audioContexts.length, 1);
  assert.equal(h.audioContexts[0].resumeCalls, 2);
  assert.equal(h.elements.audio.getAttribute("aria-pressed"), "true");
  await h.pcm(1, 1);
  assert.equal(h.audioNodes[0].messages.length, 1);
});


test("a second page audio click cancels module loading and late completion stays muted", async t => {
  let finishLoad;
  const audioLoad = new Promise(resolve => { finishLoad = resolve; });
  const h = await viewer(t, {nativeAudio: true, audioLoad});
  await h.config({status: "available", generation: "1", sampleRate: 48000, channels: 2});
  await h.click("audio");
  assert.equal(h.audioContexts.length, 1);
  assert.equal(h.audioContexts[0].state, "running");
  assert.equal(h.audioNodes.length, 0);
  assert.equal(h.elements.audio.textContent, "Cancel audio");
  assert.equal(h.elements.audio.getAttribute("aria-pressed"), "false");
  await h.click("audio");
  assert.equal(h.audioContexts[0].state, "closed");
  finishLoad();
  await settle();
  assert.equal(h.audioContexts.length, 1, "cancel must not start another audio context");
  assert.equal(h.audioNodes.length, 0, "late module completion cannot unmute or connect a worklet");
  assert.equal(h.elements.audio.getAttribute("aria-pressed"), "false");
  assert.equal(h.elements.audio.textContent, "Audio");
  await h.pcm(1, 0);
  assert.equal(h.audioNodes.length, 0);
});


test("fragment authentication uses session storage before connection and survives reconnect", async t => {
  const h = await viewer(t, {href: "http://localhost:9330/#token=a%2Bb%3B%C3%A5"});
  assert.deepEqual(h.cookies, []);
  assert.deepEqual(h.historyChanges, [{state: null, title: "", url: "http://localhost:9330/"}]);
  assert.deepEqual(h.socket.bootstrap, {cookies: [], href: "http://localhost:9330/", token: "a+b;å"});
  assert.equal(h.socket.url, "ws://localhost:9330/ws");
  assert.deepEqual(h.socket.protocols, ["autopaws", "autopaws-token.612b623bc3a5"]);
  h.socket.close(1006, "reconnect");
  await settle();
  h.clock.advance(500);
  assert.equal(h.sockets.length, 2);
  assert.equal(h.socket.url, "ws://localhost:9330/ws");
  assert.deepEqual(h.socket.protocols, ["autopaws", "autopaws-token.612b623bc3a5"]);
  assert.deepEqual(h.cookies, []);
});

test("viewer reload reads session token without fragment", async t => {
  const storage = new Map([["autopaws_token", "a+b;å"]]);
  const h = await viewer(t, {storage});
  assert.deepEqual(h.historyChanges, []);
  assert.deepEqual(h.socket.protocols, ["autopaws", "autopaws-token.612b623bc3a5"]);
  assert.deepEqual(h.cookies, []);
});

test("empty fragment clears saved token", async t => {
  const storage = new Map([["autopaws_token", "stale-secret"]]);
  const h = await viewer(t, {href: "http://localhost:9330/#token=", storage});
  assert.equal(storage.has("autopaws_token"), false);
  assert.deepEqual(h.socket.protocols, []);
  assert.deepEqual(h.cookies, []);
});

test("blocked storage still permits token authentication for this page", async t => {
  const h = await viewer(t, {href: "http://localhost:9330/#token=a%2Bb%3B%C3%A5", storageBlocked: true});
  assert.deepEqual(h.socket.protocols, ["autopaws", "autopaws-token.612b623bc3a5"]);
  assert.deepEqual(h.cookies, []);
});

test("JPEG frames keep their MIME type and original bytes through the viewer decoder", async t => {
  const h = await viewer(t);
  await h.frame(1, 1, 42);
  assert.equal(h.decodes.length, 1);
  assert.equal(h.decodes[0].blob.type, "image/jpeg");
  assert.deepEqual([...new Uint8Array(await h.decodes[0].blob.arrayBuffer())],
    [255, 216, 255, 42]);
});


const near = (actual, expected, message) => assert.ok(Math.abs(actual - expected) < 1e-8,
  `${message}: ${actual} != ${expected}`);
function assertDisplayPixels(h, ratio, width, height) {
  const rect = h.elements.screen.getBoundingClientRect();
  near(rect.width * ratio, width, "physical image width");
  near(rect.height * ratio, height, "physical image height");
  near(rect.left * ratio, Math.round(rect.left * ratio), "physical left origin");
  near(rect.top * ratio, Math.round(rect.top * ratio), "physical top origin");
  assert.equal(h.elements.screen.width, 1280, "layout must preserve capture backing pixels");
  assert.equal(h.elements.screen.height, 720);
  return rect;
}

test("Fit never enlarges and uses one display pixel per capture pixel when the image fits", async t => {
  for (const ratio of [0.8, 1, 1.25, 1.5, 2, 2.5]) await t.test(`DPR ${ratio}`, async t => {
    const h = await viewer(t, {pixelRatio: ratio, layoutFromParent: true,
      viewportRect: {left: 12.2, top: 78.3, width: 1800, height: 1100}});
    await h.show();
    const rect = assertDisplayPixels(h, ratio, 1280, 720);
    const viewport = h.elements.viewport.getBoundingClientRect();
    assert.ok(rect.left >= viewport.left && rect.top >= viewport.top);
    assert.ok(rect.left + rect.width <= viewport.left + viewport.width);
    assert.ok(rect.top + rect.height <= viewport.top + viewport.height);
    assert.equal(h.elements.screen.style.imageRendering, "pixelated");
    assert.equal(h.elements.viewport.classList.contains("native-size"), false);
  });
});

test("Fit downsizes only when physical space is insufficient and keeps the image inside fractional bounds", async t => {
  const h = await viewer(t, {pixelRatio: 1.25, layoutFromParent: true,
    viewportRect: {left: 12.2, top: 78.3, width: 600, height: 400}});
  await h.show();
  const rect = assertDisplayPixels(h, 1.25, 749, 421);
  assert.ok(rect.left >= 12.2 && rect.top >= 78.3);
  assert.ok(rect.left + rect.width <= 612.2 && rect.top + rect.height <= 478.3);
  assert.equal(h.elements.screen.style.imageRendering, "auto");
});

test("1:1 retains capture pixels while scrolling and maps the measured canvas endpoints", async t => {
  const h = await viewer(t, {pixelRatio: 1.25, layoutFromParent: true,
    viewportRect: {left: 12.2, top: 78.3, width: 600, height: 400}});
  await h.show();
  await h.click("scaling");
  await h.click("view-only");
  assert.equal(h.elements.viewport.classList.contains("native-size"), true);
  assert.equal(h.elements.scaling.textContent, "1:1");
  const before = assertDisplayPixels(h, 1.25, 1280, 720);
  h.elements.viewport.scrollLeft = 103;
  h.elements.viewport.scrollTop = 77.5;
  h.elements.viewport.fire("scroll");
  const after = assertDisplayPixels(h, 1.25, 1280, 720);
  assert.ok(after.left < before.left && after.top < before.top, "scroll must move the image");
  h.mouse("mousedown", {clientX: after.left, clientY: after.top, buttons: 1});
  h.mouse("mouseup", {clientX: after.left + after.width - 1 / 1.25,
    clientY: after.top + after.height - 1 / 1.25, buttons: 0});
  assert.deepEqual(h.sent.slice(-2), [
    {type: "mousedown", x: 0, y: 0, buttons: 1},
    {type: "mouseup", x: 4095, y: 4095, buttons: 0},
  ]);
});

test("browser zoom updates physical sizing without touching captured pixels", async t => {
  const h = await viewer(t, {pixelRatio: 2, layoutFromParent: true,
    viewportRect: {left: 12.2, top: 78.3, width: 1800, height: 1100}});
  await h.show();
  assertDisplayPixels(h, 2, 1280, 720);
  const dimensions = h.dimensions.length;
  h.window.devicePixelRatio = 1.5;
  h.window.fire("resize");
  assertDisplayPixels(h, 1.5, 1280, 720);
  assert.equal(h.dimensions.length, dimensions, "zoom must not resize the canvas backing store");
});
