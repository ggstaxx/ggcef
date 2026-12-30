//! What a page has its user asked and the host answers: dialogs of scripts and
//! permissions. A page that goes away takes back what it asked, which the host is
//! told of with "withdrawn".
const std = @import("std");
const ref = @import("ref.zig");
const str = @import("str.zig");
const permissions = @import("permissions.zig");
const View = @import("view.zig").View;
const c = @import("api.zig").c;

const Browser = [*c]c.cef_browser_t;
const Frame = [*c]c.cef_frame_t;
const DialogCallback = [*c]c.cef_jsdialog_callback_t;

const Permission = struct {
    id: u32,
    asked: u32,
    by: union(enum) {
        media: [*c]c.cef_media_access_callback_t,
        prompt: struct { id: u64, callback: [*c]c.cef_permission_prompt_callback_t },
    },

    fn finish(p: Permission, result: Result) void {
        switch (p.by) {
            .media => |m| {
                defer ref.release(m);
                if (result == .allow) m.*.cont.?(m, p.asked) else m.*.cancel.?(m);
            },
            .prompt => |q| {
                defer ref.release(q.callback);
                q.callback.*.cont.?(q.callback, switch (result) {
                    .allow => c.CEF_PERMISSION_RESULT_ACCEPT,
                    .deny => c.CEF_PERMISSION_RESULT_DENY,
                    .dismiss => c.CEF_PERMISSION_RESULT_DISMISS,
                });
            },
        }
    }
};

pub const Result = enum { allow, deny, dismiss };

/// The questions of a view that are open. A page can ask one thing at a time
/// with a dialog, for its scripts wait for that.
pub const Prompts = struct {
    dialog: ?struct { id: u32, callback: DialogCallback } = null,
    permissions: std.ArrayList(Permission) = .empty,

    /// Answers what is open with no.
    pub fn close(p: *Prompts, gpa: std.mem.Allocator) void {
        p.finishDialog(false, "");
        while (p.permissions.pop()) |q| q.finish(.dismiss);
        p.permissions.deinit(gpa);
        p.permissions = .empty;
    }

    // Each takes the question before it answers, for CEF may call back in between.

    fn finishDialog(p: *Prompts, yes: bool, text: []const u8) void {
        const d = p.dialog orelse return;
        p.dialog = null;
        defer ref.release(d.callback);
        var s = str.from(text);
        defer str.clear(&s);
        d.callback.*.cont.?(d.callback, @intFromBool(yes), &s);
    }

    // ---- the host's answers ----

    pub fn answerDialog(p: *Prompts, id: u32, yes: bool, text: []const u8) !void {
        if (p.dialog == null or p.dialog.?.id != id) return error.NoSuchQuestion;
        p.finishDialog(yes, text);
    }

    pub fn answerPermission(p: *Prompts, id: u32, result: Result) !void {
        for (p.permissions.items, 0..) |q, i| if (q.id == id) return p.permissions.swapRemove(i).finish(result);
        return error.NoSuchQuestion;
    }
};

/// The members of View's handlers that ask.
pub fn install(v: *View) void {
    v.js.on_jsdialog = onDialog;
    v.js.on_before_unload_dialog = onBeforeUnload;
    v.js.on_reset_dialog_state = onReset;
    v.permission.on_request_media_access_permission = onMedia;
    v.permission.on_show_permission_prompt = onPrompt;
    v.permission.on_dismiss_permission_prompt = onDismissed;
    v.request.on_render_process_terminated = onCrash;
    v.load.on_load_start = onLoadStart;
}

pub fn withdrawn(v: *View, id: u32) void {
    v.event("withdrawn", .{ .id = id });
}

/// Also what has to happen before the host sends the view elsewhere: the page can
/// not go while its scripts wait, and CEF does not say that it should.
pub fn withdrawDialog(v: *View) void {
    const d = v.prompts.dialog orelse return;
    v.prompts.finishDialog(false, "");
    withdrawn(v, d.id);
}

// ---- dialogs ----

fn onDialog(
    self: [*c]c.cef_jsdialog_handler_t,
    b: Browser,
    url: [*c]const c.cef_string_t,
    kind: c.cef_jsdialog_type_t,
    message: [*c]const c.cef_string_t,
    default: [*c]const c.cef_string_t,
    callback: DialogCallback,
    _: [*c]c_int,
) callconv(.c) c_int {
    ref.release(b);
    ask(ref.parent(View, "js", self), callback, switch (kind) {
        c.JSDIALOGTYPE_CONFIRM => "confirm",
        c.JSDIALOGTYPE_PROMPT => "prompt",
        else => "alert",
    }, url, message, default, false);
    return 1;
}

fn onBeforeUnload(self: [*c]c.cef_jsdialog_handler_t, b: Browser, _: [*c]const c.cef_string_t, reload: c_int, callback: DialogCallback) callconv(.c) c_int {
    ref.release(b);
    ask(ref.parent(View, "js", self), callback, "before_unload", null, null, null, reload != 0);
    return 1;
}

fn ask(
    v: *View,
    callback: DialogCallback,
    kind: []const u8,
    url: ?*const c.cef_string_t,
    message: ?*const c.cef_string_t,
    default: ?*const c.cef_string_t,
    reload: bool,
) void {
    withdrawDialog(v);
    const id = v.asks.next();
    v.prompts.dialog = .{ .id = id, .callback = callback };
    if (v.closing) return v.prompts.finishDialog(false, "");
    var arena: std.heap.ArenaAllocator = .init(v.host.gpa);
    defer arena.deinit();
    v.event("js_dialog", .{
        .id = id,
        .kind = kind,
        .url = str.toUtf8(arena.allocator(), url) catch "",
        .message = str.toUtf8(arena.allocator(), message) catch "",
        .default = str.toUtf8(arena.allocator(), default) catch "",
        .reload = reload,
    });
}

/// CEF calls this after an answer too, when there is nothing left to take back.
fn onReset(self: [*c]c.cef_jsdialog_handler_t, b: Browser) callconv(.c) void {
    ref.release(b);
    withdrawDialog(ref.parent(View, "js", self));
}

// ---- permissions ----

/// The camera, the microphone and the screen, of which Chromium remembers nothing.
fn onMedia(
    self: [*c]c.cef_permission_handler_t,
    b: Browser,
    f: Frame,
    origin: [*c]const c.cef_string_t,
    asked: u32,
    callback: [*c]c.cef_media_access_callback_t,
) callconv(.c) c_int {
    ref.release(b);
    ref.release(f);
    const v = ref.parent(View, "permission", self);
    askPermission(v, .{ .id = v.asks.next(), .asked = asked, .by = .{ .media = callback } }, origin, permissions.media);
    return 1;
}

fn onPrompt(
    self: [*c]c.cef_permission_handler_t,
    b: Browser,
    prompt: u64,
    origin: [*c]const c.cef_string_t,
    asked: u32,
    callback: [*c]c.cef_permission_prompt_callback_t,
) callconv(.c) c_int {
    ref.release(b);
    const v = ref.parent(View, "permission", self);
    askPermission(v, .{ .id = v.asks.next(), .asked = asked, .by = .{ .prompt = .{ .id = prompt, .callback = callback } } }, origin, permissions.prompts);
    return 1;
}

fn askPermission(v: *View, p: Permission, origin: [*c]const c.cef_string_t, known: []const permissions.Named) void {
    if (v.closing) return p.finish(.dismiss);
    v.prompts.permissions.append(v.host.gpa, p) catch return p.finish(.dismiss);
    var names: [32][]const u8 = undefined;
    const from = str.toUtf8(v.host.gpa, origin) catch return;
    defer v.host.gpa.free(from);
    v.event("permission", .{ .id = p.id, .origin = from, .kinds = permissions.names(known, p.asked, &names) });
}

/// Called after an answer too.
fn onDismissed(self: [*c]c.cef_permission_handler_t, b: Browser, prompt: u64, _: c.cef_permission_request_result_t) callconv(.c) void {
    ref.release(b);
    const v = ref.parent(View, "permission", self);
    for (v.prompts.permissions.items, 0..) |p, i| switch (p.by) {
        .media => {},
        .prompt => |q| if (q.id == prompt) {
            _ = v.prompts.permissions.swapRemove(i);
            ref.release(q.callback);
            return withdrawn(v, p.id);
        },
    };
}

/// CEF does not say when the page that asked for a camera is gone.
fn withdrawMedia(v: *View) void {
    var i: usize = 0;
    while (i < v.prompts.permissions.items.len) {
        if (v.prompts.permissions.items[i].by != .media) {
            i += 1;
            continue;
        }
        const p = v.prompts.permissions.swapRemove(i);
        p.finish(.dismiss);
        withdrawn(v, p.id);
    }
}

// ---- the page's process ----

fn onLoadStart(self: [*c]c.cef_load_handler_t, b: Browser, f: Frame, _: c.cef_transition_type_t) callconv(.c) void {
    ref.release(b);
    defer ref.release(f);
    if (f.*.is_main.?(f) == 0) return;
    const v = ref.parent(View, "load", self);
    withdrawDialog(v);
    withdrawMedia(v);
    v.event("committed", .{});
}

fn onCrash(self: [*c]c.cef_request_handler_t, b: Browser, status: c.cef_termination_status_t, code: c_int, text: [*c]const c.cef_string_t) callconv(.c) void {
    ref.release(b);
    const v = ref.parent(View, "request", self);
    withdrawDialog(v);
    withdrawMedia(v);
    v.watch.withdraw(v);
    const t = str.toUtf8(v.host.gpa, text) catch return;
    defer v.host.gpa.free(t);
    v.event("crashed", .{
        .reason = @as([]const u8, switch (status) {
            c.TS_PROCESS_WAS_KILLED => "killed",
            c.TS_PROCESS_CRASHED => "crashed",
            c.TS_PROCESS_OOM => "out_of_memory",
            c.TS_LAUNCH_FAILED => "launch_failed",
            c.TS_INTEGRITY_FAILURE => "integrity_failure",
            else => "abnormal",
        }),
        .code = code,
        .text = t,
    });
}
