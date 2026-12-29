//! Pictures the host is shown, in memory it is given handles of.
const os = @import("builtin").os.tag;

/// What a frame message says its surface is.
pub const Kind = enum(u32) { iosurface = 1, memory = 2 };

/// The platform's `Surface` is a BGRA picture that the host can be given with
/// `share`. Its `Copier` fills one on the GPU from a `Painted`, a picture of
/// CEF's that is only there during its paint call; init is null where CEF is to
/// paint in memory.
const platform = if (os == .macos) @import("surface_mac.zig") else @import("surface_memory.zig");
pub const Surface = platform.Surface;
pub const Painted = platform.Painted;
pub const Copier = platform.Copier;

/// Whether the host takes the handle by the value in the frame message.
pub const handle_in_message = os == .windows;

test {
    _ = platform;
}
