//! Sends the host the Mach ports that go with messages on the socket.
const std = @import("std");

pub const Port = c_uint;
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

/// The port the host receives on, which it registered as `name`.
pub fn connect(name: [*:0]const u8) !Port {
    var p: Port = 0;
    return if (bootstrap_look_up(bootstrap_port, name, &p) == 0) p else error.NoHostPort;
}

/// Gives the host a copy of `port`. Waits while the host has too many unread,
/// and reports whether it is still there.
pub fn send(host: Port, port: Port) bool {
    var m: Message = .{ .remote = host, .port = port };
    return mach_msg(&m, 1, @sizeOf(Message), 0, 0, 0, 0) == 0; // MACH_SEND_MSG
}

pub fn release(port: Port) void {
    _ = mach_port_deallocate(mach_task_self_, port);
}
