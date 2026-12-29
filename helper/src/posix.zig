//! A socket that is the whole of a Link's bytes.
const std = @import("std");

extern "c" fn unsetenv(name: [*:0]const u8) c_int;

/// Takes the environment variable `name`, which children are not to have.
pub fn take(buf: []u8, name: [*:0]const u8) ![:0]const u8 {
    const v = std.mem.span(std.c.getenv(name) orelse return error.NoHost);
    if (v.len >= buf.len) return error.NoHost;
    @memcpy(buf[0..v.len], v);
    buf[v.len] = 0;
    _ = unsetenv(name);
    return buf[0..v.len :0];
}

/// Takes the descriptor in the environment variable `name`, for this process only.
pub fn inherited(name: [*:0]const u8) !c_int {
    var buf: [16]u8 = undefined;
    const fd = try std.fmt.parseInt(c_int, try take(&buf, name), 10);
    // Chromium's children must not hold it open past our death.
    if (std.c.fcntl(fd, std.c.F.SETFD, @as(c_int, std.c.FD_CLOEXEC)) < 0) return error.BadSocket;
    return fd;
}

pub fn writeAll(fd: c_int, bytes: []const u8) bool {
    var rest = bytes;
    while (rest.len > 0) {
        const n = std.c.write(fd, rest.ptr, rest.len);
        if (n < 0 and std.c.errno(n) == .INTR) continue;
        if (n <= 0) return false;
        rest = rest[@intCast(n)..];
    }
    return true;
}

pub fn readAll(fd: c_int, buf: []u8) bool {
    var rest = buf;
    while (rest.len > 0) {
        const n = std.c.read(fd, rest.ptr, rest.len);
        if (n < 0 and std.c.errno(n) == .INTR) continue;
        if (n <= 0) return false;
        rest = rest[@intCast(n)..];
    }
    return true;
}
