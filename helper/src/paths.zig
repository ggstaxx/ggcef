//! Where the bundle's parts are, from the running executable.
const std = @import("std");

const framework = "Chromium Embedded Framework.framework";
pub const Path = [4096]u8;

/// Contents/Frameworks, `up` directories above the executable's own.
pub fn frameworks(buf: *Path, comptime up: []const u8, comptime rest: []const u8) ![:0]const u8 {
    var exe: Path = undefined;
    var len: u32 = exe.len;
    if (std.c._NSGetExecutablePath(&exe, &len) != 0) return error.NameTooLong;
    var real: Path = undefined;
    const p = std.c.realpath(@ptrCast(&exe), &real) orelse return error.NotFound;
    const dir = std.fs.path.dirname(std.mem.span(p)) orelse return error.NotFound;
    return std.fmt.bufPrintSentinel(buf, "{s}/" ++ up ++ rest, .{dir}, 0);
}

pub const framework_dir = framework;
pub const framework_lib = framework ++ "/Chromium Embedded Framework";
pub const sandbox_lib = framework ++ "/Libraries/libcef_sandbox.dylib";
