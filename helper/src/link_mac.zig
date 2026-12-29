//! A socket for bytes and a Mach port for the ports of IOSurfaces, which a socket
//! can not carry.
const std = @import("std");
const posix = @import("posix.zig");

const Port = c_uint;
pub const Handle = Port;
pub const none: Handle = 0;
extern "c" var bootstrap_port: Port;
extern "c" var mach_task_self_: Port;
extern "c" fn bootstrap_look_up(bootstrap: Port, name: [*:0]const u8, out: *Port) c_int;
extern "c" fn mach_port_deallocate(task: Port, name: Port) c_int;
extern "c" fn mach_msg(m: *Message, option: c_int, send: c_uint, receive: c_uint, from: Port, timeout: c_uint, notify: Port) c_int;

/// mach_msg_header_t, mach_msg_body_t and one mach_msg_port_descriptor_t.
const Message = extern struct {
    bits: u32 = 0x8000_0000 | copy_send, // MACH_MSGH_BITS_COMPLEX
    size: u32 = @sizeOf(Message),
    remote: Port,
    local: Port = 0,
    voucher: Port = 0,
    id: c_int = 0,
    descriptors: u32 = 1,
    port: Port,
    pad: u32 = 0,
    kind: u32 = copy_send << 16, // disposition; the type of a port is 0
};
const copy_send = 19; // MACH_MSG_TYPE_COPY_SEND
comptime {
    std.debug.assert(@sizeOf(Message) == 40);
}

pub const Link = struct {
    fd: c_int,
    /// Where the host receives ports.
    host: Port,

    pub fn open() !Link {
        const fd = try posix.inherited("GGCEF_FD");
        var host: Port = 0;
        var buf: [128]u8 = undefined;
        const name = try posix.take(&buf, "GGCEF_PORT");
        if (bootstrap_look_up(bootstrap_port, name, &host) != 0) return error.NoHost;
        return .{ .fd = fd, .host = host };
    }

    pub fn read(l: *Link, buf: []u8) bool {
        return posix.readAll(l.fd, buf);
    }

    pub fn write(l: *Link, bytes: []const u8) bool {
        return posix.writeAll(l.fd, bytes);
    }

    /// Waits while the host has too many ports unread. It has this one by the
    /// time it reads the bytes.
    pub fn writeWith(l: *Link, handle: Handle, bytes: []const u8) bool {
        var m: Message = .{ .remote = l.host, .port = handle };
        const sent = mach_msg(&m, 1, @sizeOf(Message), 0, 0, 0, 0) == 0; // MACH_SEND_MSG
        release(handle);
        return sent and l.write(bytes);
    }
};

pub fn release(handle: Handle) void {
    _ = mach_port_deallocate(mach_task_self_, handle);
}
