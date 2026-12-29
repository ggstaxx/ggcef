# Extensions in off-screen views

What was found with CEF 156.0.35 on macOS arm64, by the tests in
`helper_test.go`. No CEF patch is used.

Chromium runs MV3 extensions in Alloy-style off-screen views: content scripts,
workers, storage, messaging, `scripting.executeScript` and `tabs.get`. Every view
has a real tab id. As there is no browser window:

| missing | what ggcef does |
|---|---|
| `tabs.query` and `windows.*` are empty | `extension_shim.js` answers from the host's `SetTabs`, in extension pages and workers |
| the tab id of a view (`cef_browser_t::get_identifier` is not it, whatever its comment says) | the companion extension asks `chrome.debugger.getTargets` |
| the popup of an action | `NewExtensionView` opens its page as a view |

Each profile that is kept has extensions of its own, with their own storage, workers
and tabs: `SetTabs` and `NewExtensionView` are the profile's. One in memory has none,
as a private window of Chrome's.

Not done, or not known to work:

- `tabs.create`, `update`, `remove`, `windows.create` and the `tabs`/`windows` events
- clicks on actions without a popup (`action.onClicked`), and so the `activeTab` grant
- badges and icons of actions, context menus, commands, side panels, notifications
- a proxy's login for a worker, until a view of the profile has been through the proxy
- a worker's first moments: what it asks before `SetTabs` reaches it is answered by Chromium
- installing from the Web Store, and changing extensions without a restart
- `chrome.runtime.reload()`: it unloads the extension, which then stays away until a restart

A CEF patch is worth it for what can not be done from outside: `activeTab` is the
first candidate.
