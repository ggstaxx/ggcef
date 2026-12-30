# Extensions in off-screen views

What was found with CEF 156.0.35, by the tests in `extension_test.go`. No CEF patch
is used.

Chromium runs MV3 extensions in Alloy-style off-screen views: content scripts,
workers, storage, messaging, `scripting.executeScript` and `tabs.get`. Every view
has a real tab id. What it lacks is a browser window, which `Profile.StartExtensions`
gives them:

| missing | what ggcef does |
|---|---|
| `tabs.query`, `create`, `update`, `move`, `remove`, `captureVisibleTab`, `windows.*` and `runtime.openOptionsPage` have no window to work on. `windows.create` opens a real one of Chrome's | `extension_shim.js` answers from the host's `SetTabs`, and has the `ExtensionHandler` do the rest |
| no events of tabs | the shim gives them to the extension's listeners, from `SetTabs` and what happens in the views |
| no toolbar | `Extensions.Actions` has the buttons with their badges and icons, `Click` clicks one, and `ViewOptions.Fit` has a view be as large as the popup in it |
| the tab id of a view (`cef_browser_t::get_identifier` is not it, whatever its comment says) | the companion extension asks `chrome.debugger.getTargets` |

What a tab is comes from Chromium's `tabs.get`, called by the extension itself, so its
permissions decide what it sees. A shim that is not told of an address by it only
knows that there is another.

## How the shim gets there

Each extension has an *agent*: a hidden view of its `manifest.json`, which has the
extension's origin and functions but none of its scripts.

- DevTools attaches to the extension's worker through the agent's page, which has the
  worker wait before it starts. A breakpoint before the first script is where Chromium's
  functions are there and the extension has not run yet: the shim goes in.
- The shim talks to the agent over a `BroadcastChannel`, which only pages and workers
  of the same origin have, and the agent to the host over a DevTools binding.
- A view gets the shim as a script for new documents before it goes to a page of an
  extension. It does nothing in others.

Workers do not stop while DevTools is attached to them. That is also what has them
hear of tabs: Chromium wakes no worker for an event that is not its own.

Each profile that is kept has extensions of its own, with their own storage, workers
and tabs. One in memory has none, as a private window of Chrome's.

## Not done, or not known to work

- `activeTab`: a click lets the extension see the address and title of the tab, but not
  run scripts in it or take its picture. Only Chromium can grant that, and only for a
  toolbar of its own. This is the first thing a CEF patch would be worth it for.
- A worker that runs before `StartExtensions`, or before the agent is back after a
  crash, has the shim a moment late. It does right after an extension was installed.
  Its listeners hear of everything all the same, but what it asked before was answered
  by Chromium.
- a page of an extension that a site or a rule of `declarativeNetRequest` leads to has the
  shim late too, and one in a frame of a site has none
- the popup of an action has `sender.tab` in the messages it sends, where one of Chrome's has
  none
- `tabs.group`, `discard` and `highlight`, pinned tabs, moving a tab to another window, the
  favicon of a tab, and `windows.onFocusChanged`
- the number of blocked requests as a badge (`displayActionCountAsBadgeText`), and icons
  that `declarativeContent` sets
- context menus, commands, side panels and notifications
- a proxy's login for a worker, until a view of the profile has been through the proxy
- installing from the Web Store, and changing extensions without a restart
- `chrome.runtime.reload()`: it unloads the extension, which then stays away until a restart
