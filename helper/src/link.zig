//! The connection to the host: bytes both ways, and handles of surfaces that go
//! with them to the host.
const std = @import("std");

/// A platform's Link has `open`, which takes the connection from the
/// environment, `read` and `write`, which report false when the host is gone,
/// and `writeWith`, which gives the host `handle` along with a frame message. A
/// Handle is owned until it is given or released; 0 or less is none.
const platform = switch (@import("builtin").os.tag) {
    .macos => @import("link_mac.zig"),
    .linux => @import("link_linux.zig"),
    .windows => @import("link_win.zig"),
    else => |os| @compileError("ggcef has no link for " ++ @tagName(os)),
};
pub const Link = platform.Link;
pub const Handle = platform.Handle;
pub const none = platform.none;
pub const release = platform.release;

test {
    _ = platform;
}
