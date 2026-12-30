# Helper protocol, version 10

The host makes a connection and starts the helper with one end of it. Losing the
connection ends the helper. What it is depends on the system, and so does the way
a picture's handle goes along with a frame message:

| | connection | handle of a picture |
|---|---|---|
| macOS | a stream socket, its descriptor in `GGCEF_FD` | the Mach port of an IOSurface, sent to a port the host has registered under the unguessable name in `GGCEF_PORT` |
| Linux | a stream socket, its descriptor in `GGCEF_FD` | a memfd or a DMA-BUF, sent over the socket (`SCM_RIGHTS`) with the first bytes of the message |
| Windows | two pipes, the handles to read and to write in `GGCEF_PIPES` as `r,w` | a file mapping or a shared texture, its value in the helper written in the message |

Each message is a 12-byte header and a body. Integers are little-endian.

| bytes | field |
|---|---|
| 0–3 | body length, at most 256 MiB |
| 4 | kind: 1 control, 2 frame, 3 CDP |
| 5–7 | zero |
| 8–11 | view id; 0 for the process |

The host picks view ids below 2^31 and does not reuse them. Those from there on are
of views that the helper makes, for popups.

**Control** bodies are JSON. The host sends `{"id", "method", "params"}` and gets
`{"id"}` or `{"id", "error"}`; without an id it gets nothing, or a
`protocol_error` event. The helper sends `{"event", "params"}`. The methods are
the declarations of `View.Commands` in `helper/src/view.zig`, plus `create`,
`shutdown` and those of profiles. The first event is `ready`, with the protocol
version.

`create_profile` makes a profile with the id `profile`, picked by the host as those
of views are, kept in `path` or without one in memory. It is answered when views can
be made in it, by giving `create` the id. Profile 0 is always there. `set_proxy`
gives one a `proxy`, `{"server", "username", "password"}`, or with null the system's.
The login goes to that server only. An extension may have set another proxy, over which
nobody but itself has a say: both methods fail with `ProxyTaken` then, or without a
`proxy` leave it at that.
`close_profile` lets go of one; its views keep it until they are closed. It is answered
once the cookies are on disk, which one opened anew in the same `path` then has.

`popup` tells of a page's new tab or window, on the id of the page that opened it, if
`create` has `"popups": true`. It has the `view`, which the helper has made, its
`url`, `disposition`, `width` and `height`. The host takes it with `adopt`, which has
the parameters of `create`, or sends it `close`. The page in it is loaded meanwhile,
but for what its `navigation` waits for, which is asked until `adopt` says otherwise.
`popup_blocked` has the `url` of one that was not opened, as the user did nothing for
it. `open_link` has the helper open a `url` as a tab of the view.

Questions have an `id`, and what they are about waits for the answer:

| event | asks | answered with |
|---|---|---|
| `navigation`, if `create` has `"navigations": true` | whether to go to a page | `answer` `{"id", "yes"}` |
| `certificate_error` | whether to go on | `answer` `{"id", "yes"}` |
| `js_dialog` | what a script does, or whether to leave a page: `kind` is `alert`, `confirm`, `prompt` or `before_unload` | `answer_js_dialog` `{"id", "yes", "text"}` |
| `permission` | whether `origin` may use the `kinds` | `answer_permission` `{"id", "result"}`, `allow`, `deny` or `dismiss` |
| `login` | who is there: a site, or with `proxy` one that is not the profile's own, at `host` and `port`, with its `realm` and `scheme`, for the `url` | `answer_login` `{"id", "with"}`, `{"username", "password"}` or null |
| `unresponsive` | whether to wait for a page that takes no input | `answer_unresponsive` `{"id", "end"}` |

`withdrawn` takes the question `id` back: the page has gone, or takes input again.
`request_close` is a `close` that the page may have the user asked about.
`set_permission` of a profile sets what `origin` may do without being asked again.

With `"fit": {"min_width", "min_height", "max_width", "max_height"}` in `create` or `adopt`
the view is as large as its page wants. `fitted` has the `width` and `height`, each time
they change. `committed` says that the view has gone to another page.

`crashed` says that the process of the page has ended. The view stays, and `reload` or
`load_url` starts another. DevTools answers nothing that it was asked before.

**Frame** bodies, from the helper only, are 40 bytes:

| bytes | field |
|---|---|
| 0–3 | surface id |
| 4–7 | element: 0 view, 1 popup |
| 8–15 | width, height |
| 16–23 | the popup's x and y, signed |
| 24–27 | kind: 1 IOSurface, 2 memory, 3 Direct3D texture, 4 DMA-BUF |
| 28–31 | bytes in a row, of memory and of a DMA-BUF |
| 32–39 | the handle, on Windows; otherwise zero |

The picture is BGRA and of that size. There is one handle for each frame message,
in the same order, and it is the host's to close. On macOS the host must check
that the helper sent it. On Windows it takes the handle out of the helper with
`DuplicateHandle` and `DUPLICATE_CLOSE_SOURCE`. A memfd is sealed against
shrinking, which the host must check before it maps the memory.

The host may read the surface until it sends `release_surface` with the id. It
may hold three of an element at a time. The helper keeps painting in a fourth
meanwhile, and sends that when one is released: the host gets the latest picture
and never a queue of old ones.

CEF takes its own surface back when its paint call returns, so the helper copies it,
once, on the GPU, and sends the picture when the GPU has finished. Without a GPU, CEF
paints in memory and the helper copies that to the surface.

On macOS this is always so. On Linux and Windows a texture is of no use to a host
that can not draw it, so these get memory unless `create` has `"textures": true`.
Then a frame is a texture if the helper has a GPU for it:

- on Windows a `B8G8R8A8` texture of Direct3D 11 with an NT handle and no keyed
  mutex, on the GPU that Chromium uses;
- on Linux one plane of `XR24` from the beginning of a DMA-BUF, with the modifier
  `LINEAR`.

`stop_textures` has the view's frames come in memory from then on, the present one
again too. What the host was sent before stays its own until it releases it.

**CDP** bodies are Chrome DevTools Protocol messages, passed on unread.
