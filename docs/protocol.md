# Helper protocol, version 4

The host makes a connection and starts the helper with one end of it. Losing the
connection ends the helper. What it is depends on the system, and so does the way
a picture's handle goes along with a frame message:

| | connection | handle of a picture |
|---|---|---|
| macOS | a stream socket, its descriptor in `GGCEF_FD` | the Mach port of an IOSurface, sent to a port the host has registered under the unguessable name in `GGCEF_PORT` |
| Linux | a stream socket, its descriptor in `GGCEF_FD` | a memfd, sent over the socket (`SCM_RIGHTS`) with the first bytes of the message |
| Windows | two pipes, the handles to read and to write in `GGCEF_PIPES` as `r,w` | a file mapping, its value in the helper written in the message |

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
the declarations of `View.Commands` in `helper/src/view.zig`, plus `create` and
`shutdown`. The first event is `ready`, with the protocol version.

**Frame** bodies, from the helper only, are 40 bytes:

| bytes | field |
|---|---|
| 0–3 | surface id |
| 4–7 | element: 0 view, 1 popup |
| 8–15 | width, height |
| 16–23 | the popup's x and y, signed |
| 24–27 | kind: 1 IOSurface, 2 memory |
| 28–31 | bytes in a row, of memory |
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

CEF takes its own surface back when its paint call returns, so on macOS the helper
copies it, once, on the GPU. Without a GPU, and on Linux and Windows, CEF paints in
memory and the helper copies that to the surface.

**CDP** bodies are Chrome DevTools Protocol messages, passed on unread.
