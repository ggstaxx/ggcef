globalThis.clicked = [];
chrome.action.onClicked.addListener((tab) => clicked.push(tab));
