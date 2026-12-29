//! The host socket. Reads block on their own thread; writes are queued, so
//! CEF's UI thread never waits for the host.
const std = @import("std");
const wire = @import("wire.zig");
const mach = @import("mach.zig");

const Message = struct { header: [wire.header_len]u8, body: []u8, port: mach.Port, next: ?*Message = null };

pub const Socket = struct {
    fd: c_int,
    /// Where the ports that go with messages are sent.
    ports: mach.Port,
    gpa: std.mem.Allocator,
    mutex: std.c.pthread_mutex_t = .{},
    cond: std.c.pthread_cond_t = .{},
    head: ?*Message = null,
    tail: ?*Message = null,
    closed: bool = false,

    /// Queues a message and takes ownership of body.
    pub fn send(s: *Socket, kind: wire.Kind, view: u32, body: []u8) void {
        s.sendPort(kind, view, body, 0);
    }

    /// Queues a message that a Mach port goes with, and owns both. The host
    /// has the port by the time it reads the message.
    pub fn sendPort(s: *Socket, kind: wire.Kind, view: u32, body: []u8, port: mach.Port) void {
        const m = s.gpa.create(Message) catch @panic("out of memory");
        m.* = .{
            .header = (wire.Header{ .len = @intCast(body.len), .kind = kind, .view = view }).encode(),
            .body = body,
            .port = port,
        };
        _ = std.c.pthread_mutex_lock(&s.mutex);
        defer _ = std.c.pthread_mutex_unlock(&s.mutex);
        if (s.closed) return s.free(m);
        if (s.tail) |t| t.next = m else s.head = m;
        s.tail = m;
        _ = std.c.pthread_cond_signal(&s.cond);
    }

    fn free(s: *Socket, m: *Message) void {
        if (m.port != 0) mach.release(m.port);
        s.gpa.free(m.body);
        s.gpa.destroy(m);
    }

    /// Writes queued messages until the host goes away.
    pub fn writeLoop(s: *Socket) void {
        while (true) {
            _ = std.c.pthread_mutex_lock(&s.mutex);
            while (s.head == null) _ = std.c.pthread_cond_wait(&s.cond, &s.mutex);
            const m = s.head.?;
            s.head = m.next;
            if (s.head == null) s.tail = null;
            _ = std.c.pthread_mutex_unlock(&s.mutex);

            const ok = (m.port == 0 or mach.send(s.ports, m.port)) and s.writeAll(&m.header) and s.writeAll(m.body);
            s.free(m);
            if (!ok) return s.close();
        }
    }

    fn close(s: *Socket) void {
        _ = std.c.pthread_mutex_lock(&s.mutex);
        defer _ = std.c.pthread_mutex_unlock(&s.mutex);
        s.closed = true;
        while (s.head) |m| {
            s.head = m.next;
            s.free(m);
        }
        s.tail = null;
    }

    fn writeAll(s: *Socket, bytes: []const u8) bool {
        var rest = bytes;
        while (rest.len > 0) {
            const n = std.c.write(s.fd, rest.ptr, rest.len);
            if (n < 0 and std.c.errno(n) == .INTR) continue;
            if (n <= 0) return false;
            rest = rest[@intCast(n)..];
        }
        return true;
    }

    fn readAll(s: *Socket, buf: []u8) bool {
        var rest = buf;
        while (rest.len > 0) {
            const n = std.c.read(s.fd, rest.ptr, rest.len);
            if (n < 0 and std.c.errno(n) == .INTR) continue;
            if (n <= 0) return false;
            rest = rest[@intCast(n)..];
        }
        return true;
    }

    pub const Incoming = struct { header: wire.Header, body: []u8 };

    /// The next message, or null once the host is gone or broke the protocol.
    pub fn read(s: *Socket) ?Incoming {
        var raw: [wire.header_len]u8 = undefined;
        if (!s.readAll(&raw)) return null;
        const h = wire.Header.decode(&raw) catch return null;
        const body = s.gpa.alloc(u8, h.len) catch return null;
        if (!s.readAll(body)) {
            s.gpa.free(body);
            return null;
        }
        return .{ .header = h, .body = body };
    }
};
