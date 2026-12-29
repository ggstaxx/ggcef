//! A socket that carries bytes and, along with them, descriptors.
const std = @import("std");
const posix = @import("posix.zig");

pub const Handle = c_int;
pub const none: Handle = -1;

/// cmsghdr and one descriptor, padded as CMSG_SPACE is.
const Control = extern struct {
    len: usize = 20,
    level: c_int = std.c.SOL.SOCKET,
    kind: c_int = 1, // SCM_RIGHTS
    fd: c_int,
    pad: c_int = 0,
};

extern "c" fn sendmsg(fd: c_int, msg: *const std.os.linux.msghdr_const, flags: c_uint) isize;

pub const Link = struct {
    fd: c_int,

    pub fn open() !Link {
        return .{ .fd = try posix.inherited("GGCEF_FD") };
    }

    pub fn read(l: *Link, buf: []u8) bool {
        return posix.readAll(l.fd, buf);
    }

    pub fn write(l: *Link, bytes: []const u8) bool {
        return posix.writeAll(l.fd, bytes);
    }

    /// The host has the descriptor once it has read the first byte.
    pub fn writeWith(l: *Link, handle: Handle, bytes: []const u8) bool {
        defer release(handle);
        const part = [1]std.posix.iovec_const{.{ .base = bytes.ptr, .len = bytes.len }};
        var control: Control = .{ .fd = handle };
        const msg: std.os.linux.msghdr_const = .{
            .name = null,
            .namelen = 0,
            .iov = &part,
            .iovlen = 1,
            .control = &control,
            .controllen = @sizeOf(Control),
            .flags = 0,
        };
        while (true) {
            const n = sendmsg(l.fd, &msg, 0);
            if (n < 0 and std.c.errno(n) == .INTR) continue;
            return n > 0 and l.write(bytes[@intCast(n)..]);
        }
    }
};

pub fn release(handle: Handle) void {
    _ = std.c.close(handle);
}
