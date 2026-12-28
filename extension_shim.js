function (state) {
  "use strict";
  // Runs in an extension's pages and worker, again whenever the tabs change. Gives chrome.tabs
  // and chrome.windows the window that off-screen views do not have. What a tab
  // is comes from chrome.tabs.get, so the extension's permissions still decide
  // what it may see of it.
  const chrome = globalThis.chrome;
  if (!chrome?.tabs) return;
  if (chrome.tabs.__ggcef) return chrome.tabs.__ggcef(state);
  const WINDOW = 1;
  const tabs = chrome.tabs;
  const get = tabs.get.bind(tabs);
  Object.defineProperty(tabs, "__ggcef", { value: (next) => void (state = next) });

  // Chrome's functions take a callback or return a promise.
  const define = (api, name, fn) => {
    api[name] = (...args) => {
      const callback = typeof args.at(-1) === "function" ? args.pop() : undefined;
      const result = fn(...args);
      if (!callback) return result;
      result.then(callback, (e) => {
        console.error(e);
        callback();
      });
    };
  };

  const place = (tab) => {
    const index = state.tabs.indexOf(tab.id);
    if (index < 0) return tab; // one of the extension's own pages
    const active = tab.id === state.active;
    return { ...tab, index, windowId: WINDOW, active, highlighted: active, selected: active };
  };
  const all = async () => {
    const got = await Promise.allSettled(state.tabs.map((id) => get(id)));
    return got.filter((r) => r.status === "fulfilled").map((r) => place(r.value));
  };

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
  const matches = (q) => {
    const tests = Object.entries(q).filter(([, v]) => v !== undefined && v !== null).map(([key, want]) => {
      switch (key) {
        case "currentWindow":
        case "lastFocusedWindow":
          return () => want;
        case "windowId":
          return () => want === WINDOW || want === chrome.windows.WINDOW_ID_CURRENT;
        case "windowType":
          return () => want === "normal";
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

  define(tabs, "query", async (q = {}) => {
    const match = matches(q);
    return (await all()).filter(match);
  });
  define(tabs, "get", async (id) => place(await get(id)));

  const windows = chrome.windows;
  if (!windows) return;
  const window = async (options) => {
    const w = {
      id: WINDOW, type: "normal", state: "normal", focused: true, alwaysOnTop: false,
      incognito: false, left: 0, top: 0, width: 1280, height: 800,
    };
    if (options?.populate) w.tabs = await all();
    return w;
  };
  define(windows, "getCurrent", window);
  define(windows, "getLastFocused", window);
  define(windows, "getAll", async (options) => [await window(options)]);
  define(windows, "get", async (id, options) => {
    if (id !== WINDOW && id !== windows.WINDOW_ID_CURRENT) throw new Error(`No window with id: ${id}.`);
    return window(options);
  });
}
