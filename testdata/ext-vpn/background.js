globalThis.asked = []; // the logins
chrome.webRequest.onAuthRequired.addListener(
  (details, answer) => {
    asked.push(details);
    answer(details.isProxy ? { authCredentials: { username: "vpn", password: "pass:word" } } : {});
  },
  { urls: ["<all_urls>"] },
  ["asyncBlocking"],
);
globalThis.connect = (port) =>
  chrome.proxy.settings.set({
    value: { mode: "fixed_servers", rules: { singleProxy: { scheme: "http", host: "127.0.0.1", port }, bypassList: ["<-loopback>"] } },
    scope: "regular",
  });
