# Extensions in off-screen views

What was found with CEF 156.0.35, by the tests in `extension*_test.go`. No CEF patch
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
| no menus: Chromium keeps what `contextMenus` is told, and shows it to nobody | the shim tells the host too. `ContextMenu.ExtensionItems` and `Extensions.ActionMenu` are what Chrome would show, by its rules of contexts and addresses, and `MenuItem.Click` chooses one |
| no keys | `Extensions.Commands` has the shortcuts, of which Chromium has sorted out those that two extensions want. `View.RunShortcut` and `RunCommand` run them, and `webview` does so before the page gets the key |
| no side panel | the `ExtensionHandler` opens and closes it, and `Extensions.SidePanel` has the page for a tab |
| no notifications | the shim does all of `chrome.notifications`, with the `ExtensionHandler` to show them |
| extensions are not asked for logins (`webRequest.onAuthRequired`) | the helper asks the host, which has the shim ask the extension's listeners |
| the tab id of a view (`cef_browser_t::get_identifier` is not it, whatever its comment says) | the companion extension asks `chrome.debugger.getTargets` |

What a tab is comes from Chromium's `tabs.get`, called by the extension itself, so its
permissions decide what it sees. A shim that is not told of an address by it only
knows that there is another.

## VPNs and proxies

`chrome.proxy` is Chromium's own and works in views, workers and frames alike, with fixed
servers and PAC scripts, and so do `onProxyError` and the WebRTC policy of
`chrome.privacy`. An extension of a VPN also needs its login to be asked for, which is
the table's last but one row.

- Chromium asks nobody for what a worker requests, but remembers the logins of views. So
  once an extension has set a proxy a page of ours goes through it, to `ggcef.invalid`.
- A profile's own `Proxy` comes first. Extensions are told that the setting is
  `not_controllable`, what they had set is taken back, and the profile's login is never
  sent to another server. It is the shim that tells them: what an extension does where
  there is none, as in a frame of a site, could still set one.
- What an extension has set is kept with the profile, and there again before the
  extension's worker is.
- This is the browser's traffic only. An extension that needs a program beside the browser
  (`nativeMessaging`) was not tried.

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

A worker that ran before the agent was there starts again, once Chromium has it installed:
what it had asked of Chromium until then is not known. It would miss `onInstalled`, for
which the shim tells of that. Chromium says `install` each time it starts, as the
extensions are of its command line; the companion keeps which were there before, and they
hear `update` then.

Workers do not stop while DevTools is attached to them. That is also what has them
hear of tabs: Chromium wakes no worker for an event that is not its own.

Each profile that is kept has extensions of its own, with their own storage, workers
and tabs. One in memory has none, as a private window of Chrome's.

## Not done, or not known to work

- `activeTab`: a click lets the extension see the address and title of the tab, but not
  run scripts in it or take its picture. Only Chromium can grant that, and only for a
  toolbar of its own. This is the first thing a CEF patch would be worth it for.
- A worker that runs before `StartExtensions`, or before the agent is back after a crash,
  starts twice.
- `sidePanel.open` works without the user having done something, where Chrome's does not
- icons of menu items, `onclick` of `contextMenus.create`, and `contextMenus.refresh`
- an Option shortcut on macOS while an input method is on in a text field of the page
- pictures of notifications that are SVG
- a shortcut the user picks: the host can offer it with `RunCommand`
- a page of an extension that a site or a rule of `declarativeNetRequest` leads to has the
  shim late too, and one in a frame of a site has none
- the popup of an action has `sender.tab` in the messages it sends, where one of Chrome's has
  none
- `tabs.group`, `discard` and `highlight`, pinned tabs, moving a tab to another window, the
  favicon of a tab, and `windows.onFocusChanged`
- the number of blocked requests as a badge (`displayActionCountAsBadgeText`), and icons
  that `declarativeContent` sets
- the login of a profile's own `Proxy` for a worker, until a view of the profile has been
  through it
- installing from the Web Store, and changing extensions without a restart
- `chrome.runtime.reload()`: it unloads the extension, which then stays away until a restart
