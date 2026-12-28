# Helper protocol, version 1

The host makes a stream socket pair, starts the helper with one end and names
its descriptor in `GGCEF_FD`. Losing the socket ends the helper.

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

**Frame** bodies, from the helper only, are five 32-bit integers (element: 0 view
or 1 popup; width; height; popup x and y) and width × height BGRA pixels. After
each the helper waits for `frame_ack`, and then sends the latest picture only.

**CDP** bodies are Chrome DevTools Protocol messages, passed on unread.
