async function () {
  "use strict";
  // Runs in a hidden page of an extension: its agent. It carries what the extension's
  // worker and pages ask to the host and what happens to them, and tells the
  // host of the extension's action. A channel is of one origin, so what comes
  // through it is the extension's.
  const channel = new BroadcastChannel("ggcef");
  const { action, permissions, proxy, runtime, sidePanel } = chrome;
  const manifest = runtime.getManifest();
  const icons = new Map(); // that setIcon has set: tab id, or 0 for all -> picture
  const send = (m) => ggcefHost(JSON.stringify(m));

  const base64 = async (blob) => {
    const bytes = new Uint8Array(await blob.arrayBuffer());
    let s = "";
    for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
    return btoa(s);
  };

  channel.onmessage = async ({ data }) => {
    if (!data.method) return; // of the agent's own kind
    try {
      switch (data.method) {
        case "icon":
          icons.set(data.params.tab, await base64(data.params.icon));
          data.method = "changed";
          data.params = {};
          break;
        case "notify":
        case "renotify": {
          const { note } = data.params;
          for (const picture of ["icon", "image"]) if (note[picture]) note[picture] = await base64(note[picture]);
          break;
        }
        case "capture":
          if (!(await permissions.contains({ origins: ["<all_urls>"] })))
            throw new Error("Either the '<all_urls>' or 'activeTab' permission is required.");
      }
      send(data);
    } catch (e) {
      channel.postMessage({ to: data.from, id: data.id, error: e.message });
    }
  };

  // That of the manifest, as a PNG.
  let own;
  const ownIcon = async () => {
    const of = manifest.action.default_icon ?? manifest.icons;
    if (!of) return "";
    const sizes = Object.keys(of).map(Number).sort((a, b) => a - b);
    const path = typeof of === "string" ? of : of[sizes.find((s) => s >= 32) ?? sizes.at(-1)];
    try {
      const picture = await createImageBitmap(await (await fetch(runtime.getURL(path))).blob());
      const canvas = new OffscreenCanvas(picture.width, picture.height);
      canvas.getContext("2d").drawImage(picture, 0, 0);
      return await base64(await canvas.convertToBlob({ type: "image/png" }));
    } catch {
      return ""; // no picture, or not of a kind that Chromium reads
    }
  };

  // Which command has its keys, for two extensions can want the same, is Chromium's to say.
  const { os } = await runtime.getPlatformInfo();
  const wanted = manifest.commands ?? {};
  const keys = (of) => (typeof of === "string" ? of : of?.[{ win: "windows", cros: "chromeos" }[os] ?? os] ?? of?.default ?? "");
  const commands = !chrome.commands ? [] : (await chrome.commands.getAll()).map(({ name, description, shortcut }) => ({
    name, description, key: shortcut && keys(wanted[name]?.suggested_key), global: !!wanted[name]?.global,
  }));

  globalThis.ggcef = {
    about: {
      name: manifest.name, version: manifest.version,
      worker: !!manifest.background?.service_worker,
      action: !!manifest.action,
      activeTab: manifest.permissions?.includes("activeTab") ?? false,
      login: !!chrome.webRequest,
      proxy: !!proxy,
      mac: os === "mac",
      commands,
    },
    async panel(tabId) {
      if (!sidePanel) return {};
      const [all, one] = await Promise.all([sidePanel.getOptions({}), sidePanel.getOptions({ tabId })]);
      const is = { ...all, ...one };
      return { url: is.enabled && is.path ? runtime.getURL(is.path) : "", own: one.path !== undefined && one.path !== all.path };
    },
    reply: (m) => channel.postMessage(m),
    emit(e) {
      if (e.event === "removed") icons.delete(e.tab);
      channel.postMessage(e);
    },
    // Chromium forgets what was set for a tab once that shows another page.
    navigated: (tab) => void icons.delete(tab),
    async action(tabId) {
      const of = { tabId };
      const [title, badge, color, textColor, popup, enabled, panel] = await Promise.all([
        action.getTitle(of), action.getBadgeText(of), action.getBadgeBackgroundColor(of), action.getBadgeTextColor(of),
        action.getPopup(of), action.isEnabled(tabId),
        sidePanel?.getPanelBehavior().then((b) => !!b.openPanelOnActionClick) ?? false,
      ]);
      return {
        name: manifest.name, title, color, textColor, popup, enabled, panel,
        badge: badge.startsWith("<<") ? "" : badge, // the count of declarativeNetRequest, which is not told
        icon: icons.get(tabId) ?? icons.get(0) ?? await (own ??= ownIcon()),
      };
    },
  };
  return ggcef.about;
}
