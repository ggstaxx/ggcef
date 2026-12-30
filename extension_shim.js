function () {
  "use strict";
  // Runs in the worker and the pages of an extension before any script of its own. Gives
  // chrome.tabs, chrome.windows and chrome.action the window that off-screen views
  // do not have. What a tab is comes from Chromium's own chrome.tabs.get, so the
  // extension's permissions still decide what it may see of one; which tabs there are,
  // and what becomes of them, is asked of the host, through the extension's agent.
  const chrome = globalThis.chrome;
  if (location.protocol !== "chrome-extension:" || !chrome?.tabs || chrome.tabs.__ggcef) return;
  const { tabs, windows, action, runtime } = chrome;
  const own = tabs.getCurrent.bind(tabs);
  Object.defineProperty(tabs, "__ggcef", { value: { own } });
  const WINDOW = 1; // the one of the tabs; another's id is that of its only tab

  // ---- the agent ----

  const me = crypto.randomUUID();
  const channel = new BroadcastChannel("ggcef");
  const waiting = new Map();
  let last = 0;
  let events = Promise.resolve();
  const ask = (method, params = {}) => new Promise((resolve, reject) => {
    waiting.set(++last, { resolve, reject });
    channel.postMessage({ from: me, id: last, method, params });
  });
  channel.onmessage = ({ data }) => {
    if (data.event) {
      events = events.then(() => happened(data)).catch((e) => console.error(e));
    } else if (data.to === me) {
      const w = waiting.get(data.id);
      waiting.delete(data.id);
      if (data.error) w?.reject(new Error(data.error));
      else w?.resolve(data.result);
    }
  };

  // Chrome's functions take a callback or return a promise. fn has that of Chromium.
  const define = (api, name, make) => {
    const native = api[name].bind(api);
    const fn = make(native);
    api[name] = (...args) => {
      const callback = typeof args.at(-1) === "function" ? args.pop() : undefined;
      const result = Promise.resolve().then(() => fn(...args));
      if (!callback) return result;
      result.then(callback, (e) => {
        Object.defineProperty(runtime, "lastError", { value: { message: e.message }, configurable: true });
        try {
          callback();
        } finally {
          delete runtime.lastError;
        }
      });
    };
  };

  // ---- tabs ----

  const get = tabs.get.bind(tabs);
  const placed = (tab, s) => {
    const granted = s.granted[tab.id]; // what activeTab lets the extension see
    if (granted) tab = { ...granted, ...tab };
    if (s.windows.includes(tab.id)) return { ...tab, index: 0, windowId: tab.id, active: true, highlighted: true, selected: true };
    const index = s.tabs.indexOf(tab.id);
    if (index < 0) return tab;
    const active = tab.id === s.active;
    return { ...tab, index, windowId: WINDOW, active, highlighted: active, selected: active };
  };
  const tab = async (id) => {
    const [t, s] = await Promise.all([get(id), ask("state")]);
    return placed(t, s);
  };
  const those = async (ids, s) => {
    const got = await Promise.allSettled(ids.map((id) => get(id)));
    return got.filter((r) => r.status === "fulfilled").map((r) => placed(r.value, s));
  };
  const active = async (id) => id ?? (await ask("state")).active ?? fail("No active tab.");
  const fail = (message) => { throw new Error(message); };
  const absolute = (url) => (url === undefined ? "" : new URL(url, runtime.getURL("/")).href);

  const pattern = (p) => {
    if (p === "<all_urls>") return /^(https?|file|ftp|chrome-extension):/;
    const m = /^(\*|[a-z-]+):\/\/([^/]*)(\/.*)$/.exec(p);
    if (!m) throw new Error(`Invalid url pattern '${p}'`);
    const quote = (s) => s.replace(/[.+?^${}()|[\]\\]/g, "\\$&");
    const scheme = m[1] === "*" ? "https?" : quote(m[1]);
    const host = m[2] === "*" ? "[^/:]*" : m[2].startsWith("*.") ? `([^/]*\\.)?${quote(m[2].slice(2))}` : quote(m[2]);
    return new RegExp(`^${scheme}://${host}(:\\d+)?${quote(m[3]).replaceAll("*", ".*")}$`);
  };
  const glob = (p) => new RegExp(`^${p.replace(/[.+^${}()|[\]\\]/g, "\\$&").replaceAll("*", ".*").replaceAll("?", ".")}$`);
  const matches = (q, current) => {
    const tests = Object.entries(q).filter(([, v]) => v !== undefined && v !== null).map(([key, want]) => {
      switch (key) {
        case "currentWindow":
          return (tab) => (tab.windowId === current) === want;
        case "lastFocusedWindow":
          return (tab) => (tab.windowId === WINDOW) === want;
        case "windowId":
          return (tab) => tab.windowId === (want === windows.WINDOW_ID_CURRENT ? current : want);
        case "windowType":
          return (tab) => (tab.windowId === WINDOW ? "normal" : "popup") === want;
        case "url": {
          const patterns = [want].flat().map(pattern);
          return (tab) => tab.url !== undefined && patterns.some((p) => p.test(tab.url));
        }
        case "title": {
          const p = glob(want);
          return (tab) => tab.title !== undefined && p.test(tab.title);
        }
        case "muted":
          return (tab) => tab.mutedInfo?.muted === want;
        default:
          return (tab) => tab[key] === want;
      }
    });
    return (tab) => tests.every((t) => t(tab));
  };

  define(tabs, "query", () => async (q = {}) => {
    const s = await ask("state");
    const match = matches(q, await currentWindow(s));
    return (await those([...s.tabs, ...s.windows], s)).filter(match);
  });
  define(tabs, "get", () => tab);
  define(tabs, "getCurrent", () => async () => {
    const [t, s] = await Promise.all([own(), ask("state")]);
    // A popup of an action is no tab, though Chromium has it as one.
    return t && (s.tabs.includes(t.id) || s.windows.includes(t.id)) ? placed(t, s) : undefined;
  });
  const currentWindow = async (s) => {
    const id = globalThis.document && (await own())?.id;
    return s.windows.includes(id) ? id : WINDOW;
  };
  // A tab just opened. The host may have been so slow that its page is there already, but
  // whoever opened it listens for that only once they have the tab. It is told again, unless
  // the tab has gone on by then: those who wait for its next page must not take this for it.
  const opened = async (id) => {
    const t = await tab(id);
    if (t.status === "complete") setTimeout(() => channel.onmessage({ data: { event: "updated", tab: id, status: t.status, url: true, title: true, still: t } }));
    return t;
  };
  define(tabs, "create", () => async (p = {}) =>
    opened(await ask("create", { url: absolute(p.url), active: p.active ?? p.selected ?? true, index: p.index ?? -1, opener: p.openerTabId ?? 0 })));
  define(tabs, "duplicate", () => async (id) => opened(await ask("duplicate", { tab: id })));
  define(tabs, "update", (native) => async (...args) => {
    const p = args.pop() ?? {};
    const id = await active(args[0]);
    const { active: a, highlighted, selected, pinned, openerTabId, ...rest } = p;
    if (rest.url !== undefined) {
      rest.url = absolute(rest.url);
      if (rest.url.startsWith("chrome-extension:")) await ask("prepare", { tab: id });
    }
    if (Object.keys(rest).length > 0) await native(id, rest);
    if (a ?? highlighted ?? selected) await ask("activate", { tab: id });
    return tab(id);
  });
  define(tabs, "remove", () => async (ids) => void (await ask("remove", { tabs: [ids].flat() })));
  define(tabs, "move", () => async (ids, p) => {
    await ask("move", { tabs: [ids].flat(), index: p.index });
    return Array.isArray(ids) ? Promise.all(ids.map(tab)) : tab(ids);
  });
  define(tabs, "captureVisibleTab", () => async (...args) => {
    const o = args.find((a) => typeof a === "object" && a) ?? {};
    return ask("capture", { window: args.find((a) => typeof a === "number") ?? WINDOW, format: o.format ?? "jpeg", quality: o.quality ?? 92 });
  });
  // The tab may be left out, for the active one.
  for (const name of ["reload", "goBack", "goForward", "getZoom", "getZoomSettings", "setZoomSettings", "detectLanguage"]) {
    define(tabs, name, (native) => async (...args) => {
      const id = typeof args[0] === "number" ? args.shift() : (args[0] ?? args.shift(), await active());
      return native(id, ...args);
    });
  }
  define(tabs, "setZoom", (native) => async (...args) => native(await active(args.length > 1 ? args[0] : undefined), args.at(-1)));

  // ---- windows ----

  const window = async (id, options, s) => {
    s ??= await ask("state");
    if (id === windows.WINDOW_ID_CURRENT) id = await currentWindow(s);
    if (id !== WINDOW && !s.windows.includes(id)) throw new Error(`No window with id: ${id}.`);
    const its = await those(id === WINDOW ? s.tabs : [id], s);
    const shown = its.find((t) => t.active);
    const w = {
      id, type: id === WINDOW ? "normal" : "popup", state: "normal", focused: id === WINDOW, alwaysOnTop: false,
      incognito: false, left: 0, top: 0, width: shown?.width ?? 0, height: shown?.height ?? 0,
    };
    if (options?.populate) w.tabs = its;
    return w;
  };
  define(windows, "get", () => (id, options) => window(id, options));
  define(windows, "getCurrent", () => (options) => window(windows.WINDOW_ID_CURRENT, options));
  define(windows, "getLastFocused", () => (options) => window(WINDOW, options));
  define(windows, "getAll", () => async (options) => {
    const s = await ask("state");
    const all = await Promise.all([WINDOW, ...s.windows].map((id) => window(id, options, s)));
    return all.filter((w) => options?.windowTypes?.includes(w.type) ?? true);
  });
  define(windows, "create", () => async (p = {}) => {
    if (p.tabId !== undefined) throw new Error("Tabs can not be moved to a window of their own.");
    const [first, ...more] = [p.url].flat();
    const o = { active: p.focused ?? true, index: -1, opener: 0 };
    const id = await ask("create", { ...o, url: absolute(first), window: { type: p.type ?? "normal", width: p.width ?? 0, height: p.height ?? 0 } });
    for (const url of more) await ask("create", { ...o, url: absolute(url), active: false });
    return window((await opened(id)).windowId, { populate: true });
  });
  define(windows, "update", () => async (id, p = {}) => {
    const w = await window(id, { populate: true });
    if (p.focused) await ask("activate", { tab: w.tabs.find((t) => t.active)?.id ?? 0 });
    return window(w.id);
  });
  define(windows, "remove", () => async (id) => {
    const w = await window(id);
    if (w.id === WINDOW) throw new Error("The window can only be closed by its user.");
    await ask("remove", { tabs: [w.id] });
  });

  if (runtime.openOptionsPage) define(runtime, "openOptionsPage", () => async () => {
    const m = runtime.getManifest();
    const page = m.options_ui?.page ?? m.options_page ?? fail("Could not create an options page.");
    await ask("create", { url: absolute(page), active: true, index: -1, opener: 0 });
  });

  // ---- the action ----

  const png = async (bitmap) => {
    const canvas = new OffscreenCanvas(bitmap.width, bitmap.height);
    const context = canvas.getContext("2d");
    if (bitmap instanceof ImageData) context.putImageData(bitmap, 0, 0);
    else context.drawImage(bitmap, 0, 0);
    return canvas.convertToBlob({ type: "image/png" });
  };
  // The one to show, of {size: picture} or a picture alone.
  const pick = (icons) => {
    if (typeof icons !== "object" || icons instanceof ImageData) return icons;
    const sizes = Object.keys(icons).map(Number).sort((a, b) => a - b);
    return icons[sizes.find((s) => s >= 32) ?? sizes.at(-1)];
  };
  if (action) {
    for (const name of ["setTitle", "setBadgeText", "setBadgeBackgroundColor", "setBadgeTextColor", "setPopup", "enable", "disable"]) {
      if (action[name]) define(action, name, (native) => async (...args) => {
        await native(...args);
        await ask("changed");
      });
    }
    define(action, "setIcon", (native) => async (o) => {
      await native(o);
      const icon = o.imageData ? pick(o.imageData)
        : await createImageBitmap(await (await fetch(new URL(pick(o.path), location.href))).blob());
      // Chromium does not tell what it was given.
      await ask("icon", { tab: o.tabId ?? 0, icon: await png(icon) });
    });
    if (action.openPopup) define(action, "openPopup", () => async () => void (await ask("openPopup")));
    if (action.getUserSettings) define(action, "getUserSettings", () => async () => ({ isOnToolbar: true }));
  }

  // ---- events ----

  // To the listeners in this worker or page, also those from before this ran.
  const tell = async (event, args) => {
    if (event?.hasListeners()) event.dispatch(...(await args()));
  };
  const happened = async (e) => {
    const windowId = e.window || WINDOW;
    switch (e.event) {
      case "created":
        if (e.window) await tell(windows.onCreated, async () => [await window(windowId)]);
        return tell(tabs.onCreated, async () => [await tab(e.tab)]);
      case "removed":
        await tell(tabs.onRemoved, () => [e.tab, { windowId, isWindowClosing: !!e.window }]);
        return e.window && tell(windows.onRemoved, () => [windowId]);
      case "activated":
        await tell(tabs.onActivated, () => [{ tabId: e.tab, windowId }]);
        return tell(tabs.onHighlighted, () => [{ tabIds: [e.tab], windowId }]);
      case "moved":
        return tell(tabs.onMoved, () => [e.tab, { windowId, fromIndex: e.from, toIndex: e.to }]);
      case "updated": {
        if (!tabs.onUpdated.hasListeners()) return;
        const t = await tab(e.tab);
        if (e.still && (t.status !== e.still.status || t.url !== e.still.url)) return;
        const change = {};
        if (e.status) change.status = e.status;
        if (e.url && t.url !== undefined) change.url = t.url;
        if (e.title && t.title !== undefined) change.title = t.title;
        return Object.keys(change).length > 0 && tell(tabs.onUpdated, () => [e.tab, change, { ...t, ...(e.status && { status: e.status }) }]);
      }
      case "clicked":
        return tell(action?.onClicked, async () => [await tab(e.tab)]);
    }
  };
}
