# Helper protocol, version 7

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

The host picks view ids and does not reuse them.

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
`close_profile` lets go of one; its views keep it until they are closed.

`navigation`, if `create` has `"navigations": true`, and `certificate_error` are
questions: what they are about waits until `answer` with their `id` and `yes`.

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
