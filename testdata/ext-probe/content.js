chrome.runtime.sendMessage({ type: "hello" }).then((r) => {
  document.documentElement.dataset.probe = JSON.stringify({ id: chrome.runtime.id, ...r });
});
chrome.runtime.onMessage.addListener((m, _, reply) => {
  if (m === "title") reply(document.title);
});
