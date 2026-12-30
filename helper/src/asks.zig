//! What a page asks of its user and the host answers: where to save a
//! download, which files to give, what to do from a context menu, and whether
//! to go on with what requests.zig asks.
const std = @import("std");
const api = @import("api.zig");
const ref = @import("ref.zig");
const str = @import("str.zig");
const View = @import("view.zig").View;
const c = api.c;

const Browser = [*c]c.cef_browser_t;
const Frame = [*c]c.cef_frame_t;

const Download = struct {
    /// Null once the host has said where to save it.
    before: [*c]c.cef_before_download_callback_t = null,
    item: [*c]c.cef_download_item_callback_t = null,
    /// CEF may tell of a download's progress before it asks where to save it.
    announced: bool = false,
};

/// The questions of a view that are open.
pub const Asks = struct {
    last: u32 = 0,
    dialogs: std.AutoHashMapUnmanaged(u32, [*c]c.cef_file_dialog_callback_t) = .empty,
    menu: [*c]c.cef_run_context_menu_callback_t = null, // whose question is `menu_id`
    menu_id: u32 = 0,
    downloads: std.AutoHashMapUnmanaged(u32, Download) = .empty,
    decisions: std.AutoHashMapUnmanaged(u32, [*c]c.cef_callback_t) = .empty,
    logins: std.AutoHashMapUnmanaged(u32, [*c]c.cef_auth_callback_t) = .empty,

    /// An id for a question.
    pub fn next(a: *Asks) u32 {
        a.last += 1;
        return a.last;
    }

    /// Answers every question with no, and ends the downloads.
    pub fn close(a: *Asks, gpa: std.mem.Allocator) void {
        var dialogs = a.dialogs.valueIterator();
        while (dialogs.next()) |d| finishDialog(d.*, null);
        a.dialogs.deinit(gpa);
        a.dialogs = .empty;
        a.finishMenu(null);
        var decisions = a.decisions.valueIterator();
        while (decisions.next()) |d| finishDecision(d.*, false);
        a.decisions.deinit(gpa);
        a.decisions = .empty;
        var logins = a.logins.valueIterator();
        while (logins.next()) |l| finishLogin(l.*, null);
        a.logins.deinit(gpa);
        a.logins = .empty;
        var downloads = a.downloads.valueIterator();
        while (downloads.next()) |d| {
            if (d.item != null) d.item.*.cancel.?(d.item);
            drop(d.*);
        }
        a.downloads.deinit(gpa);
        a.downloads = .empty;
    }

    fn drop(d: Download) void {
        ref.release(d.before); // unanswered, which cancels the download
        ref.release(d.item);
    }

    fn finishDialog(d: [*c]c.cef_file_dialog_callback_t, paths: ?[]const []const u8) void {
        defer ref.release(d);
        const given = paths orelse return d.*.cancel.?(d);
        if (given.len == 0) return d.*.cancel.?(d);
        const list = api.call("cef_string_list_alloc", .{});
        defer api.call("cef_string_list_free", .{list});
        for (given) |p| {
            var s = str.from(p);
            defer str.clear(&s);
            api.call("cef_string_list_append", .{ list, &s });
        }
        d.*.cont.?(d, list);
    }

    pub fn finishMenu(a: *Asks, command: ?c_int) void {
        const m = a.menu;
        if (m == null) return;
        a.menu = null;
        defer ref.release(m);
        if (command) |id| m.*.cont.?(m, id, c.EVENTFLAG_NONE) else m.*.cancel.?(m);
    }

    /// Takes a question that is answered with yes or no, and returns its id. One
    /// that can not be asked any more is answered with no.
    pub fn decide(a: *Asks, v: *View, callback: [*c]c.cef_callback_t) ?u32 {
        const id = a.next();
        if (v.browser == null or v.closing) {
            finishDecision(callback, false);
            return null;
        }
        a.decisions.put(v.host.gpa, id, callback) catch {
            finishDecision(callback, false);
            return null;
        };
        return id;
    }

    fn finishDecision(callback: [*c]c.cef_callback_t, yes: bool) void {
        defer ref.release(callback);
        if (yes) callback.*.cont.?(callback) else callback.*.cancel.?(callback);
    }

    /// Takes a question for a login, and returns its id, as decide does.
    pub fn login(a: *Asks, v: *View, callback: [*c]c.cef_auth_callback_t) ?u32 {
        const id = a.next();
        if (v.browser == null or v.closing) {
            finishLogin(callback, null);
            return null;
        }
        a.logins.put(v.host.gpa, id, callback) catch {
            finishLogin(callback, null);
            return null;
        };
        return id;
    }

    pub const Credentials = struct { username: []const u8, password: []const u8 };

    fn finishLogin(callback: [*c]c.cef_auth_callback_t, with: ?Credentials) void {
        defer ref.release(callback);
        const l = with orelse return callback.*.cancel.?(callback);
        var username = str.from(l.username);
        defer str.clear(&username);
        var password = str.from(l.password);
        defer str.clear(&password);
        callback.*.cont.?(callback, &username, &password);
    }

    // ---- the host's answers ----

    pub fn answerLogin(a: *Asks, id: u32, with: ?Credentials) !void {
        const l = a.logins.fetchRemove(id) orelse return error.NoSuchQuestion;
        finishLogin(l.value, with);
    }

    pub fn answerDecision(a: *Asks, id: u32, yes: bool) !void {
        const d = a.decisions.fetchRemove(id) orelse return error.NoSuchQuestion;
        finishDecision(d.value, yes);
    }

    pub fn answerDialog(a: *Asks, id: u32, paths: []const []const u8) !void {
        const d = a.dialogs.fetchRemove(id) orelse return error.NoSuchDialog;
        finishDialog(d.value, paths);
    }

    pub fn answerMenu(a: *Asks, id: u32, command: ?c_int) !void {
        if (id != a.menu_id or a.menu == null) return error.NoSuchMenu;
        a.finishMenu(command);
    }

    pub fn saveDownload(a: *Asks, id: u32, path: []const u8) !void {
        const d = a.downloads.getPtr(id) orelse return error.NoSuchDownload;
        if (d.before == null) return error.AlreadySaved;
        const before = d.before;
        d.before = null;
        defer ref.release(before);
        var s = str.from(path);
        defer str.clear(&s);
        before.*.cont.?(before, &s, 0);
    }

    pub const DownloadAction = enum { cancel, pause, @"resume" };

    pub fn controlDownload(a: *Asks, id: u32, action: DownloadAction) !void {
        const d = a.downloads.getPtr(id) orelse return error.NoSuchDownload;
        if (d.item == null) {
            if (action != .cancel) return error.NotStarted;
            drop(a.downloads.fetchRemove(id).?.value);
            return;
        }
        const item = ref.retain(d.item); // what it does may forget the download
        defer ref.release(item);
        switch (action) {
            .cancel => item.*.cancel.?(item),
            .pause => item.*.pause.?(item),
            .@"resume" => item.*.@"resume".?(item),
        }
    }
};

/// The members of View's download, dialog and menu handlers.
pub fn install(v: *View) void {
    v.download.can_download = canDownload;
    v.download.on_before_download = onBeforeDownload;
    v.download.on_download_updated = onDownloadUpdated;
    v.dialog.on_file_dialog = onFileDialog;
    v.menu.run_context_menu = runContextMenu;
}

fn canDownload(_: [*c]c.cef_download_handler_t, b: Browser, _: [*c]const c.cef_string_t, _: [*c]const c.cef_string_t) callconv(.c) c_int {
    ref.release(b);
    return 1; // onBeforeDownload asks
}

fn onBeforeDownload(
    self: [*c]c.cef_download_handler_t,
    b: Browser,
    item: [*c]c.cef_download_item_t,
    name: [*c]const c.cef_string_t,
    callback: [*c]c.cef_before_download_callback_t,
) callconv(.c) c_int {
    ref.release(b);
    defer ref.release(item);
    const v = ref.parent(View, "download", self);
    const id = item.*.get_id.?(item);
    const slot = v.asks.downloads.getOrPutValue(v.host.gpa, id, .{}) catch {
        ref.release(callback);
        return 1;
    };
    ref.release(slot.value_ptr.before);
    slot.value_ptr.before = callback;
    slot.value_ptr.announced = true;
    var arena: std.heap.ArenaAllocator = .init(v.host.gpa);
    defer arena.deinit();
    v.event("download", .{
        .id = id,
        .url = str.take(arena.allocator(), item.*.get_url.?(item)),
        .name = str.toUtf8(arena.allocator(), name) catch "",
        .mime = str.take(arena.allocator(), item.*.get_mime_type.?(item)),
        .size = item.*.get_total_bytes.?(item),
    });
    return 1;
}

fn onDownloadUpdated(
    self: [*c]c.cef_download_handler_t,
    b: Browser,
    item: [*c]c.cef_download_item_t,
    callback: [*c]c.cef_download_item_callback_t,
) callconv(.c) void {
    ref.release(b);
    defer ref.release(item);
    const v = ref.parent(View, "download", self);
    const id = item.*.get_id.?(item);
    const state: enum { downloading, paused, complete, canceled, interrupted } =
        if (item.*.is_complete.?(item) != 0) .complete //
        else if (item.*.is_canceled.?(item) != 0) .canceled //
        else if (item.*.is_interrupted.?(item) != 0) .interrupted //
        else if (item.*.is_paused.?(item) != 0) .paused //
        else .downloading;
    const over = state == .complete or state == .canceled;
    // One that was refused is heard of again, and has been forgotten.
    if (over and !v.asks.downloads.contains(id)) return ref.release(callback);
    const slot = v.asks.downloads.getOrPutValue(v.host.gpa, id, .{}) catch return ref.release(callback);
    ref.release(slot.value_ptr.item);
    slot.value_ptr.item = callback;
    if (slot.value_ptr.announced) {
        var arena: std.heap.ArenaAllocator = .init(v.host.gpa);
        defer arena.deinit();
        v.event("download_updated", .{
            .id = id,
            .state = state,
            .received = item.*.get_received_bytes.?(item),
            .size = item.*.get_total_bytes.?(item),
            .speed = item.*.get_current_speed.?(item),
            .path = str.take(arena.allocator(), item.*.get_full_path.?(item)),
            .reason = item.*.get_interrupt_reason.?(item),
        });
    }
    if (over) Asks.drop(v.asks.downloads.fetchRemove(id).?.value);
}

fn onFileDialog(
    self: [*c]c.cef_dialog_handler_t,
    b: Browser,
    mode: c.cef_file_dialog_mode_t,
    title: [*c]const c.cef_string_t,
    path: [*c]const c.cef_string_t,
    filters: c.cef_string_list_t,
    extensions: c.cef_string_list_t,
    descriptions: c.cef_string_list_t,
    callback: [*c]c.cef_file_dialog_callback_t,
) callconv(.c) c_int {
    ref.release(b);
    const v = ref.parent(View, "dialog", self);
    const id = v.asks.next();
    v.asks.dialogs.put(v.host.gpa, id, callback) catch {
        Asks.finishDialog(callback, null);
        return 1;
    };
    var arena: std.heap.ArenaAllocator = .init(v.host.gpa);
    defer arena.deinit();
    const gpa = arena.allocator();
    v.event("file_dialog", .{
        .id = id,
        .mode = @as([]const u8, switch (mode) {
            c.FILE_DIALOG_OPEN_MULTIPLE => "open_multiple",
            c.FILE_DIALOG_OPEN_FOLDER => "open_folder",
            c.FILE_DIALOG_SAVE => "save",
            else => "open",
        }),
        .title = str.toUtf8(gpa, title) catch "",
        .path = str.toUtf8(gpa, path) catch "",
        .filters = str.list(gpa, filters),
        .extensions = str.list(gpa, extensions),
        .descriptions = str.list(gpa, descriptions),
    });
    return 1;
}

fn runContextMenu(
    self: [*c]c.cef_context_menu_handler_t,
    b: Browser,
    f: Frame,
    params: [*c]c.cef_context_menu_params_t,
    model: [*c]c.cef_menu_model_t,
    callback: [*c]c.cef_run_context_menu_callback_t,
) callconv(.c) c_int {
    ref.release(b);
    ref.release(f);
    ref.release(model);
    defer ref.release(params);
    const v = ref.parent(View, "menu", self);
    v.asks.finishMenu(null);
    v.asks.menu_id = v.asks.next();
    v.asks.menu = callback;
    var arena: std.heap.ArenaAllocator = .init(v.host.gpa);
    defer arena.deinit();
    const gpa = arena.allocator();
    const suggestions = api.call("cef_string_list_alloc", .{});
    defer api.call("cef_string_list_free", .{suggestions});
    _ = params.*.get_dictionary_suggestions.?(params, suggestions);
    v.event("context_menu", .{
        .id = v.asks.menu_id,
        .x = params.*.get_xcoord.?(params),
        .y = params.*.get_ycoord.?(params),
        .page = str.take(gpa, params.*.get_page_url.?(params)),
        .frame = str.take(gpa, params.*.get_frame_url.?(params)),
        .link = str.take(gpa, params.*.get_unfiltered_link_url.?(params)),
        .media = params.*.get_media_type.?(params),
        .source = str.take(gpa, params.*.get_source_url.?(params)),
        .selection = str.take(gpa, params.*.get_selection_text.?(params)),
        .editable = params.*.is_editable.?(params) != 0,
        .can = params.*.get_edit_state_flags.?(params),
        .misspelled = str.take(gpa, params.*.get_misspelled_word.?(params)),
        .suggestions = str.list(gpa, suggestions),
    });
    return 1;
}
