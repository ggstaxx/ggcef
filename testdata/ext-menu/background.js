globalThis.seen = []; // the events, as they come
const note = (of, name) => of[name].addListener((...a) => seen.push([name, ...a]));
note(chrome.contextMenus, "onClicked");
note(chrome.commands, "onCommand");
note(chrome.action, "onClicked");
for (const name of ["onClicked", "onButtonClicked", "onClosed"]) note(chrome.notifications, name);

// For the tests of webview, which see no worker.
const tell = (message) => chrome.notifications.create({ type: "basic", iconUrl: "icon.png", title: "seen", message }).then(chrome.notifications.clear);
chrome.contextMenus.onClicked.addListener((info, tab) => tell(`${info.menuItemId} on ${tab.title}`));
chrome.commands.onCommand.addListener((name, tab) => tell(`${name} on ${tab.title}`));
chrome.action.onClicked.addListener((tab) => tell(`click on ${tab.title}`));

// As most extensions do, and only here.
chrome.runtime.onInstalled.addListener((details) => {
  seen.push(["installed", details]);
  const add = (o) => chrome.contextMenus.create(o);
  add({ id: "page", title: "&Page && more" });
  add({ id: "find", title: "Find '%s'", contexts: ["selection"] });
  add({ id: "link", title: "Open", contexts: ["link"], targetUrlPatterns: ["*://*/two*"] });
  add({ id: "elsewhere", title: "Elsewhere", contexts: ["all"], documentUrlPatterns: ["https://example.com/*"] });
  add({ id: "more", title: "More", contexts: ["page", "action"] });
  add({ id: "on", parentId: "more", type: "checkbox", title: "On", contexts: ["page", "action"] });
  add({ id: "line", parentId: "more", type: "separator", contexts: ["page", "action"] });
  for (const id of ["a", "b"]) add({ id, parentId: "more", type: "radio", title: id, contexts: ["page", "action"] });
  chrome.contextMenus.update("b", {}, () => tell("installed")); // all are made by then
});
