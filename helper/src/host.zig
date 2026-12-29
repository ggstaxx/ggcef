//! The host's commands, run on CEF's UI thread, and what is sent back.
const std = @import("std");
const api = @import("api.zig");
const ref = @import("ref.zig");
const wire = @import("wire.zig");
const link = @import("link.zig");
const thread = @import("thread.zig");
const surface = @import("surface.zig");
const Probe = @import("probe.zig").Probe;
const Socket = @import("socket.zig").Socket;
const View = @import("view.zig").View;
const c = api.c;

pub const protocol_version = 6;

pub const Host = struct {
    gpa: std.mem.Allocator,
    socket: Socket,
    /// UI thread only. A view is here from its creation until CEF closed it.
    views: std.AutoHashMapUnmanaged(u32, *View) = .empty,
    closing: bool = false,
    copier: ?surface.Copier = null,
    /// Whether CEF's textures can be copied to those the host is given.
    textures: enum { unknown, work, fail } = .unknown,
    probe: ?*Probe = null,
    /// Requests that wait for the probe.
    waiting: std.ArrayList(Socket.Incoming) = .empty,

    pub fn init(gpa: std.mem.Allocator, l: link.Link) Host {
        return .{
            .gpa = gpa,
            .socket = .{ .link = l, .gpa = gpa },
        };
    }

    /// Runs once CEF can make browsers.
    pub fn start(h: *Host) void {
        if (surface.in_memory == surface.on_gpu) { // there is nothing to choose
            h.copier = .init();
            h.textures = if (h.copier != null) .work else .fail;
        }
        h.event(0, "ready", .{
            .protocol = protocol_version,
            .cef = c.CEF_VERSION,
            .chromium = c.CHROME_VERSION_MAJOR,
        });
        thread.spawn(Host, writeLoop, h);
        thread.spawn(Host, readLoop, h);
    }

    fn writeLoop(h: *Host) void {
        h.socket.writeLoop();
    }

    fn readLoop(h: *Host) void {
        while (h.socket.read()) |m| Task.post(h, m);
        Task.post(h, null);
        // The host is gone. Whatever keeps CEF from closing, do not outlive it for
        // long. A busy computer takes seconds, and a profile is being written.
        thread.sleep(15_000);
        std.c._exit(1);
    }

    /// Lets the writer drain what was queued before the loop ended.
    pub fn flush(h: *Host) void {
        for (0..100) |_| {
            if (h.socket.idle()) return;
            thread.sleep(5);
        }
    }

    pub fn event(h: *Host, view: u32, name: []const u8, params: anytype) void {
        h.sendJson(view, .{ .event = name, .params = params });
    }

    fn sendJson(h: *Host, view: u32, value: anytype) void {
        const body = std.json.Stringify.valueAlloc(h.gpa, value, .{}) catch return;
        h.socket.send(.control, view, body);
    }

    /// Called by a view CEF has closed.
    pub fn viewClosed(h: *Host, id: u32) void {
        _ = h.views.remove(id);
        h.event(id, "closed", .{});
        h.quitWhenEmpty();
    }

    fn quitWhenEmpty(h: *Host) void {
        if (h.closing and h.views.count() == 0 and h.probe == null) api.call("cef_quit_message_loop", .{});
    }

    fn shutdown(h: *Host) void {
        if (h.closing) return;
        h.closing = true;
        var it = h.views.valueIterator();
        while (it.next()) |v| v.*.close();
        if (h.probe) |p| p.answer(false);
        h.quitWhenEmpty();
    }

    /// Has the request made again once `textures` is known.
    fn probeFirst(h: *Host, view: u32, body: []const u8) !void {
        const again = try h.gpa.dupe(u8, body);
        errdefer h.gpa.free(again);
        try h.waiting.append(h.gpa, .{ .header = .{ .len = @intCast(body.len), .kind = .control, .view = view }, .body = again });
        errdefer _ = h.waiting.pop();
        if (h.probe != null) return;
        h.copier = .init();
        if (h.copier == null) return h.probed(false);
        h.probe = try Probe.start(h);
    }

    pub fn probed(h: *Host, works: bool) void {
        h.textures = if (works) .work else .fail;
        var requests = h.waiting;
        h.waiting = .empty;
        defer requests.deinit(h.gpa);
        for (requests.items) |m| h.receive(m);
    }

    pub fn probeClosed(h: *Host) void {
        h.probe = null;
        h.quitWhenEmpty();
    }

    fn receive(h: *Host, m: ?Socket.Incoming) void {
        const msg = m orelse return h.shutdown();
        defer h.gpa.free(msg.body);
        switch (msg.header.kind) {
            .control => h.control(msg.header.view, msg.body),
            .cdp => if (h.views.get(msg.header.view)) |v| v.sendCdp(msg.body),
            .frame => {}, // only ever sent by us
        }
    }

    const Request = struct { id: u64 = 0, method: []const u8, params: std.json.Value = .null };

    fn control(h: *Host, view: u32, body: []const u8) void {
        var arena: std.heap.ArenaAllocator = .init(h.gpa);
        defer arena.deinit();
        const req = std.json.parseFromSliceLeaky(Request, arena.allocator(), body, .{ .ignore_unknown_fields = true }) catch {
            return h.event(view, "protocol_error", .{ .message = "malformed request" });
        };
        const result = h.dispatch(arena.allocator(), view, req) catch |e| switch (e) {
            error.NotProbed => if (h.probeFirst(view, body)) return else |failed| failed,
            else => e,
        };
        if (req.id == 0) {
            result catch |e| h.event(view, "protocol_error", .{ .method = req.method, .message = @errorName(e) });
        } else if (result) |_| {
            h.sendJson(view, .{ .id = req.id });
        } else |e| {
            h.sendJson(view, .{ .id = req.id, .@"error" = @errorName(e) });
        }
    }

    fn dispatch(h: *Host, arena: std.mem.Allocator, id: u32, req: Request) !void {
        if (std.mem.eql(u8, req.method, "shutdown")) return h.shutdown();
        if (std.mem.eql(u8, req.method, "create")) {
            if (h.closing) return error.ShuttingDown;
            if (id == 0 or h.views.contains(id)) return error.BadViewId;
            const params = try parseParams(View.Create, arena, req.params);
            if (params.textures and h.textures == .unknown) return error.NotProbed;
            const v = try View.create(h, id, params);
            try h.views.put(h.gpa, id, v);
            v.open() catch |e| {
                _ = h.views.remove(id);
                ref.release(&v.client);
                return e;
            };
            return;
        }
        const v = h.views.get(id) orelse return error.NoSuchView;
        inline for (comptime std.meta.declarations(View.Commands)) |name| {
            if (std.mem.eql(u8, req.method, name)) {
                const f = @field(View.Commands, name);
                const P = @typeInfo(@TypeOf(f)).@"fn".param_types[1].?;
                return f(v, try parseParams(P, arena, req.params));
            }
        }
        return error.UnknownMethod;
    }

    fn parseParams(comptime P: type, arena: std.mem.Allocator, v: std.json.Value) !P {
        const src: std.json.Value = if (v == .null) .{ .object = .empty } else v;
        return std.json.parseFromValueLeaky(P, arena, src, .{ .ignore_unknown_fields = true });
    }
};

/// Carries one message from the reading thread to CEF's UI thread.
const Task = struct {
    task: c.cef_task_t = undefined,
    refs: ref.Count = .{},
    host: *Host,
    message: ?Socket.Incoming,

    fn post(h: *Host, m: ?Socket.Incoming) void {
        const t = h.gpa.create(Task) catch @panic("out of memory");
        t.* = .{ .host = h, .message = m };
        ref.init(Task, "task", t);
        t.task.execute = execute;
        _ = api.call("cef_post_task", .{ c.TID_UI, &t.task }); // takes our reference
    }
    pub fn destroy(t: *Task) void {
        t.host.gpa.destroy(t);
    }
    fn execute(self: [*c]c.cef_task_t) callconv(.c) void {
        const t = ref.parent(Task, "task", self);
        t.host.receive(t.message);
    }
};
