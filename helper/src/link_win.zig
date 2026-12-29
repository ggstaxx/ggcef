//! A pipe each way. The host takes handles out of this process itself, by the
//! value it finds in the message.
const std = @import("std");

pub const Handle = usize;
pub const none: Handle = 0;

extern "kernel32" fn ReadFile(h: Handle, buf: [*]u8, len: u32, n: *u32, overlapped: ?*anyopaque) callconv(.winapi) c_int;
extern "kernel32" fn WriteFile(h: Handle, buf: [*]const u8, len: u32, n: *u32, overlapped: ?*anyopaque) callconv(.winapi) c_int;
extern "kernel32" fn CloseHandle(h: Handle) callconv(.winapi) c_int;
extern "kernel32" fn SetHandleInformation(h: Handle, mask: u32, flags: u32) callconv(.winapi) c_int;
extern "kernel32" fn SetEnvironmentVariableA(name: [*:0]const u8, value: ?[*:0]const u8) callconv(.winapi) c_int;
extern "kernel32" fn GetEnvironmentVariableA(name: [*:0]const u8, buf: [*]u8, len: u32) callconv(.winapi) u32;

pub const Link = struct {
    in: Handle,
    out: Handle,

    pub fn open() !Link {
        var buf: [64]u8 = undefined;
        const n = GetEnvironmentVariableA("GGCEF_PIPES", &buf, buf.len);
        if (n == 0 or n >= buf.len) return error.NoHost;
        _ = SetEnvironmentVariableA("GGCEF_PIPES", null);
        var it = std.mem.splitScalar(u8, buf[0..n], ',');
        const l: Link = .{
            .in = try std.fmt.parseInt(usize, it.next().?, 10),
            .out = try std.fmt.parseInt(usize, it.next() orelse return error.NoHost, 10),
        };
        // Chromium's children must not hold them open past our death.
        const inherit = 1;
        if (SetHandleInformation(l.in, inherit, 0) == 0 or SetHandleInformation(l.out, inherit, 0) == 0) return error.BadPipe;
        return l;
    }

    pub fn read(l: *Link, buf: []u8) bool {
        var rest = buf;
        while (rest.len > 0) {
            var n: u32 = 0;
            if (ReadFile(l.in, rest.ptr, @intCast(rest.len), &n, null) == 0 or n == 0) return false;
            rest = rest[n..];
        }
        return true;
    }

    pub fn write(l: *Link, bytes: []const u8) bool {
        var rest = bytes;
        while (rest.len > 0) {
            var n: u32 = 0;
            if (WriteFile(l.out, rest.ptr, @intCast(rest.len), &n, null) == 0) return false;
            rest = rest[n..];
        }
        return true;
    }

    /// The host closes the handle here as it takes it.
    pub fn writeWith(l: *Link, _: Handle, bytes: []const u8) bool {
        return l.write(bytes);
    }
};

pub fn release(handle: Handle) void {
    _ = CloseHandle(handle);
}
