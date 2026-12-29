//! What a page or its user opens in a tab or window of its own. That is a view
//! of the helper's making, which the host is told of and adopts, or closes.
const std = @import("std");
const ref = @import("ref.zig");
const str = @import("str.zig");
const requests = @import("requests.zig");
const View = @import("view.zig").View;
const c = @import("api.zig").c;

const Browser = [*c]c.cef_browser_t;
const Frame = [*c]c.cef_frame_t;

/// The ids of views the helper makes have this bit, the host's have not.
pub const own_id: u32 = 1 << 31;

/// Which popup a view is, as CEF counts those of the page that opened it.
pub const Opener = struct { view: u32, popup: c_int };

/// The members of View's handlers that open one.
pub fn install(v: *View) void {
    v.life.on_before_popup = onBeforePopup;
    v.life.on_before_popup_aborted = onAborted;
    v.request.on_open_urlfrom_tab = onOpenFromTab;
}

/// A script's window.open, a link with a target, or a form with one. The window
/// is Chromium's own, so the two pages know each other as they expect to.
fn onBeforePopup(
    self: [*c]c.cef_life_span_handler_t,
    b: Browser,
    f: Frame,
    popup: c_int,
    url: [*c]const c.cef_string_t,
    _: [*c]const c.cef_string_t,
    disposition: c.cef_window_open_disposition_t,
    gesture: c_int,
    features: [*c]const c.cef_popup_features_t,
    info: [*c]c.cef_window_info_t,
    client: [*c][*c]c.cef_client_t,
    _: [*c]c.cef_browser_settings_t,
    extra: [*c][*c]c.cef_dictionary_value_t,
    _: [*c]c_int,
) callconv(.c) c_int {
    ref.release(b);
    ref.release(f);
    ref.release(extra.*);
    ref.release(client.*); // the opener's
    const v = ref.parent(View, "life", self);
    const text = str.toUtf8(v.host.gpa, url) catch return 1;
    defer v.host.gpa.free(text);
    if (!mayOpen(v, text, disposition, gesture != 0)) return 1;
    var size = v.size;
    if (features.*.widthSet != 0) size.width = side(features.*.width);
    if (features.*.heightSet != 0) size.height = side(features.*.height);
    const w = make(v, "", size) catch return 1;
    w.opener = .{ .view = v.id, .popup = popup };
    w.describe(info);
    client.* = ref.retain(&w.client);
    tell(v, w, text, disposition, .{
        .width = if (features.*.widthSet != 0) size.width else 0,
        .height = if (features.*.heightSet != 0) size.height else 0,
    });
    return 0;
}

fn side(n: c_int) u31 {
    return @intCast(std.math.clamp(n, 1, View.max_side));
}

/// Called for a popup that CEF does not make after all.
fn onAborted(self: [*c]c.cef_life_span_handler_t, b: Browser, popup: c_int) callconv(.c) void {
    ref.release(b);
    const v = ref.parent(View, "life", self);
    var it = v.host.views.valueIterator();
    while (it.next()) |w| {
        const opener = w.*.opener orelse continue;
        if (w.*.browser == null and opener.view == v.id and opener.popup == popup) return w.*.letGo();
    }
}

/// Called by a view that is closed.
pub fn openerClosed(v: *View) void {
    var it = v.host.views.valueIterator();
    while (it.next()) |w| {
        const opener = w.*.opener orelse continue;
        if (opener.view != v.id or w.*.browser != null) continue;
        w.*.letGo();
        return openerClosed(v); // that changed the map
    }
}

/// A link that was clicked with the middle button or a key that asks for a tab.
/// Without this the page it is on would go there.
fn onOpenFromTab(self: [*c]c.cef_request_handler_t, b: Browser, f: Frame, url: [*c]const c.cef_string_t, disposition: c.cef_window_open_disposition_t, gesture: c_int) callconv(.c) c_int {
    ref.release(b);
    ref.release(f);
    switch (disposition) {
        c.CEF_WOD_NEW_FOREGROUND_TAB, c.CEF_WOD_NEW_BACKGROUND_TAB, c.CEF_WOD_NEW_POPUP, c.CEF_WOD_NEW_WINDOW => {},
        else => return 0,
    }
    const v = ref.parent(View, "request", self);
    const text = str.toUtf8(v.host.gpa, url) catch return 1;
    defer v.host.gpa.free(text);
    if (mayOpen(v, text, disposition, gesture != 0)) openLink(v, text, disposition) catch {};
    return 1;
}

/// Opens url beside v, as if its user had asked for that on a link.
pub fn openLink(v: *View, url: []const u8, disposition: c.cef_window_open_disposition_t) !void {
    const w = try make(v, url, v.size);
    tell(v, w, url, disposition, .{ .width = 0, .height = 0 });
    w.open() catch w.letGo();
}

fn mayOpen(v: *View, url: []const u8, disposition: c.cef_window_open_disposition_t, gesture: bool) bool {
    if (requests.isExternal(url)) {
        v.event("external", .{ .url = url, .main_frame = true, .user_gesture = gesture });
        return false;
    }
    // Chromium can make the last only with its own windows.
    if (!v.popups or disposition == c.CEF_WOD_NEW_PICTURE_IN_PICTURE) return false;
    if (!gesture) v.event("popup_blocked", .{ .url = url });
    return gesture;
}

/// A view like v, which has the host asked about everything until it is adopted.
fn make(v: *View, url: []const u8, size: View.Size) !*View {
    const h = v.host;
    if (h.closing or v.closing or v.profile.context == null) return error.ShuttingDown;
    h.last_popup += 1;
    const id = own_id | h.last_popup;
    const w = try View.init(h, id, v.profile, .{
        .url = url,
        .width = size.width,
        .height = size.height,
        .scale = size.scale,
        .fps = v.fps,
        .navigations = true,
        .popups = true,
    });
    h.views.put(h.gpa, id, w) catch |e| {
        ref.release(&w.client);
        return e;
    };
    return w;
}

fn tell(v: *View, w: *View, url: []const u8, disposition: c.cef_window_open_disposition_t, size: struct { width: u31, height: u31 }) void {
    v.event("popup", .{ .view = w.id, .url = url, .disposition = disposition, .width = size.width, .height = size.height });
}
