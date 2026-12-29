# Helper protocol, version 3

The host makes a stream socket pair, starts the helper with one end and names
its descriptor in `GGCEF_FD`. Losing the socket ends the helper. On macOS it
also registers a Mach receive port under an unguessable name, given in
`GGCEF_PORT`, because a socket can not carry the ports of IOSurfaces.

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

**Frame** bodies, from the helper only, are six 32-bit integers: surface id,
element (0 view, 1 popup), width, height, and the popup's x and y. The picture is
a BGRA IOSurface of that size. Its Mach port is sent to `GGCEF_PORT` before the
message is written, one for each frame message and in the same order, so the host
takes the next one. It must check that the helper is the sender.

The host may read the surface until it sends `release_surface` with the id. It
may hold three of an element at a time. The helper keeps painting in a fourth
meanwhile, and sends that when one is released: the host gets the latest picture
and never a queue of old ones.

CEF takes its own surface back when its paint call returns, so the helper copies
it, once, on the GPU. Without a GPU it writes CEF's pixels to the same surfaces.

**CDP** bodies are Chrome DevTools Protocol messages, passed on unread.
