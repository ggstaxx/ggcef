globalThis.first = !!chrome.tabs.__ggcef; // before anything else has run
globalThis.seen = []; // the events, as they come
const note = (name, of) => of[name].addListener((...a) => seen.push([name, ...a]));
for (const name of ["onCreated", "onRemoved", "onActivated", "onMoved", "onUpdated"]) note(name, chrome.tabs);
chrome.windows.onRemoved.addListener((id) => seen.push(["windowRemoved", id]));

// Answers with what the browser tells a worker of the sender's tab, and of the active one.
chrome.runtime.onMessage.addListener((m, sender, reply) => {
  if (m.type === "active") {
    chrome.tabs.query({ active: true, currentWindow: true }).then((t) => reply(t.map((t) => t.title).join()));
    return true;
  }
  if (m.type !== "hello") return;
  chrome.storage.local.set({ lastURL: sender.url }).then(async () => {
    const { lastURL } = await chrome.storage.local.get("lastURL");
    reply({ tab: sender.tab ?? null, stored: lastURL });
  });
  return true;
});
