//! The messages of the host connection. Reads block on their own thread; writes
//! are queued, so CEF's UI thread never waits for the host.
const std = @import("std");
const wire = @import("wire.zig");
const link = @import("link.zig");
const thread = @import("thread.zig");

const Message = struct { header: [wire.header_len]u8, body: []u8, handle: link.Handle, next: ?*Message = null };

pub const Socket = struct {
    link: link.Link,
    gpa: std.mem.Allocator,
    mutex: thread.Mutex = .{},
    cond: thread.Cond = .{},
    head: ?*Message = null,
    tail: ?*Message = null,
    closed: bool = false,

    /// Queues a message and takes ownership of body.
    pub fn send(s: *Socket, kind: wire.Kind, view: u32, body: []u8) void {
        s.sendWith(kind, view, body, link.none);
    }

    /// Queues a message that a handle goes with, and owns both.
    pub fn sendWith(s: *Socket, kind: wire.Kind, view: u32, body: []u8, handle: link.Handle) void {
        const m = s.gpa.create(Message) catch @panic("out of memory");
        m.* = .{
            .header = (wire.Header{ .len = @intCast(body.len), .kind = kind, .view = view }).encode(),
            .body = body,
            .handle = handle,
        };
        s.mutex.lock();
        defer s.mutex.unlock();
        if (s.closed) return s.free(m);
        if (s.tail) |t| t.next = m else s.head = m;
        s.tail = m;
        s.cond.signal();
    }

    pub fn idle(s: *Socket) bool {
        s.mutex.lock();
        defer s.mutex.unlock();
        return s.head == null;
    }

    fn free(s: *Socket, m: *Message) void {
        if (m.handle != link.none) link.release(m.handle);
        s.gpa.free(m.body);
        s.gpa.destroy(m);
    }

    /// Writes queued messages until the host goes away.
    pub fn writeLoop(s: *Socket) void {
        while (true) {
            s.mutex.lock();
            while (s.head == null) s.cond.wait(&s.mutex);
            const m = s.head.?;
            s.head = m.next;
            if (s.head == null) s.tail = null;
            s.mutex.unlock();

            const handle = m.handle;
            m.handle = link.none;
            const ok = (if (handle == link.none) s.link.write(&m.header) else s.link.writeWith(handle, &m.header)) and s.link.write(m.body);
            s.free(m);
            if (!ok) return s.close();
        }
    }

    fn close(s: *Socket) void {
        s.mutex.lock();
        defer s.mutex.unlock();
        s.closed = true;
        while (s.head) |m| {
            s.head = m.next;
            s.free(m);
        }
        s.tail = null;
    }

    pub const Incoming = struct { header: wire.Header, body: []u8 };

    /// The next message, or null once the host is gone or broke the protocol.
    pub fn read(s: *Socket) ?Incoming {
        var raw: [wire.header_len]u8 = undefined;
        if (!s.link.read(&raw)) return null;
        const h = wire.Header.decode(&raw) catch return null;
        const body = s.gpa.alloc(u8, h.len) catch return null;
        if (!s.link.read(body)) {
            s.gpa.free(body);
            return null;
        }
        return .{ .header = h, .body = body };
    }
};
