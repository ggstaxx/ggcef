//! One off-screen browser and the handlers CEF calls for it.
const std = @import("std");
const api = @import("api.zig");
const ref = @import("ref.zig");
const str = @import("str.zig");
const asks = @import("asks.zig");
const popups = @import("popups.zig");
const prompts = @import("prompts.zig");
const requests = @import("requests.zig");
const surface = @import("surface.zig");
const Surface = surface.Surface;
const Wheel = @import("wheel.zig").Wheel;
const link = @import("link.zig");
const Watch = @import("watch.zig").Watch;
const Host = @import("host.zig").Host;
const Incoming = @import("socket.zig").Socket.Incoming;
const Profile = @import("profile.zig").Profile;
const c = api.c;

const Browser = [*c]c.cef_browser_t;
const Frame = [*c]c.cef_frame_t;

/// The body of a frame message. A handle of the surface goes with it.
pub const FrameHeader = extern struct {
    surface: u32,
    element: u32,
    width: u32,
    height: u32,
    /// Where a popup (an open <select>) is, in the view's logical pixels.
    x: i32,
    y: i32,
    kind: surface.Kind,
    stride: u32 = 0,
    /// The handle itself, on Windows.
    handle: u64 = 0,
};

/// The pictures of a view or of its popup. The host may hold all but one of
/// them, so there is always one to paint in: what the host has not been sent
/// yet is painted over, and it gets the latest once it lets another go.
const Element = struct {
    const Picture = struct {
        surface: Surface,
        head: FrameHeader,
        state: enum { free, waiting, sent } = .free,
    };

    /// Made as they are needed: a host that lets go in time needs only two.
    pictures: [4]?Picture = @splat(null),

    /// A picture of the kind and size to paint in.
    fn take(e: *Element, id: *u32, kind: surface.Kind, width: u32, height: u32) !*Picture {
        for (&e.pictures) |*slot| if (slot.*) |p| {
            if (p.state != .sent and (p.head.kind != kind or p.head.width != width or p.head.height != height)) drop(slot);
        };
        var empty: ?*?Picture = null;
        var free: ?*Picture = null;
        for (&e.pictures) |*slot| if (slot.*) |*p| switch (p.state) {
            .waiting => return p,
            .free => free = p,
            .sent => {},
        } else {
            empty = slot;
        };
        if (free) |p| return p;
        const slot = empty.?;
        id.* += 1;
        slot.* = .{
            .surface = try .create(kind, width, height),
            .head = .{ .surface = id.*, .element = 0, .width = width, .height = height, .x = 0, .y = 0, .kind = kind },
        };
        return &slot.*.?;
    }

    fn drop(slot: *?Picture) void {
        slot.*.?.surface.destroy();
        slot.* = null;
    }

    /// Whether the host may be given another.
    fn hasRoom(e: *const Element) bool {
        var sent: usize = 0;
        for (e.pictures) |slot| if (slot) |p| {
            sent += @intFromBool(p.state == .sent);
        };
        return sent < e.pictures.len - 1;
    }

    fn find(e: *Element, state: @FieldType(Picture, "state")) ?*Picture {
        for (&e.pictures) |*slot| if (slot.*) |*p| if (p.state == state) return p;
        return null;
    }

    /// Frees the memory of what nobody is looking at.
    fn trim(e: *Element) void {
        for (&e.pictures) |*slot| if (slot.*) |p| if (p.state == .free) drop(slot);
    }
};

pub const View = struct {
    client: c.cef_client_t = undefined,
    life: c.cef_life_span_handler_t = undefined,
    load: c.cef_load_handler_t = undefined,
    display: c.cef_display_handler_t = undefined,
    render: c.cef_render_handler_t = undefined,
    menu: c.cef_context_menu_handler_t = undefined,
    dialog: c.cef_dialog_handler_t = undefined,
    download: c.cef_download_handler_t = undefined,
    request: c.cef_request_handler_t = undefined,
    resource: c.cef_resource_request_handler_t = undefined,
    js: c.cef_jsdialog_handler_t = undefined,
    permission: c.cef_permission_handler_t = undefined,
    observer: c.cef_dev_tools_message_observer_t = undefined,
    closer: c.cef_task_t = undefined,
    refs: ref.Count = .{},

    host: *Host,
    id: u32,
    profile: *Profile,
    url: []const u8,
    size: Size,
    fps: u8,
    /// Whether the host draws pictures with the GPU, and does not read them.
    textures: bool,
    /// Whether the host is asked before a page is loaded.
    navigations: bool,
    /// Whether the host takes what is opened in a tab or window of its own.
    popups: bool,
    /// If the view is as large as its page: within what.
    fit: ?Fit,
    /// Of a popup that Chromium makes.
    opener: ?popups.Opener = null,
    /// Whether the host's reference is still there, and the view in `Host.views`.
    held: bool = true,
    /// What the host has said to a view that is not open yet.
    early: std.ArrayList(Incoming) = .empty,
    /// How often the proxy has asked who is there since the page began to load.
    logins: std.atomic.Value(u32) = .init(0),
    browser: Browser = null,
    browser_host: [*c]c.cef_browser_host_t = null,
    observing: [*c]c.cef_registration_t = null,
    closing: bool = false,
    /// CEF is telling us of the browser, and goes on to use it after that.
    opening: bool = false,
    popup: c.cef_rect_t = std.mem.zeroes(c.cef_rect_t),
    elements: [2]Element = .{ .{}, .{} },
    last_surface: u32 = 0,
    asks: asks.Asks = .{},
    prompts: prompts.Prompts = .{},
    watch: Watch = .{},
    wheel: Wheel = .{},

    pub const Size = struct { width: u31, height: u31, scale: f32 = 1 };
    pub const Fit = struct { min_width: u31, min_height: u31, max_width: u31, max_height: u31 };
    pub const max_side = 16384;
    pub const Create = struct {
        url: []const u8 = "about:blank",
        width: u31,
        height: u31,
        scale: f32 = 1,
        fps: u8 = 60,
        textures: bool = false,
        navigations: bool = false,
        popups: bool = false,
        fit: ?Fit = null,
        profile: u32 = 0,
    };

    pub fn init(h: *Host, id: u32, profile: *Profile, p: Create) !*View {
        const size: Size = .{ .width = p.width, .height = p.height, .scale = p.scale };
        try checkSize(size);
        try checkFit(p.fit);
        const url = try h.gpa.dupe(u8, p.url);
        errdefer h.gpa.free(url);
        const v = try h.gpa.create(View);
        v.* = .{ .host = h, .id = id, .profile = profile, .url = url, .size = size, .fps = p.fps, .textures = p.textures, .navigations = p.navigations, .popups = p.popups, .fit = p.fit };
        _ = ref.retain(&profile.handler);
        inline for (.{ "client", "life", "load", "display", "render", "menu", "dialog", "download", "request", "resource", "js", "permission", "observer", "closer" }) |f| ref.init(View, f, v);
        v.client.get_life_span_handler = getter("life", c.cef_life_span_handler_t);
        v.client.get_load_handler = getter("load", c.cef_load_handler_t);
        v.client.get_display_handler = getter("display", c.cef_display_handler_t);
        v.client.get_render_handler = getter("render", c.cef_render_handler_t);
        v.client.get_context_menu_handler = getter("menu", c.cef_context_menu_handler_t);
        v.client.get_dialog_handler = getter("dialog", c.cef_dialog_handler_t);
        v.client.get_download_handler = getter("download", c.cef_download_handler_t);
        v.client.get_request_handler = getter("request", c.cef_request_handler_t);
        v.client.get_jsdialog_handler = getter("js", c.cef_jsdialog_handler_t);
        v.client.get_permission_handler = getter("permission", c.cef_permission_handler_t);
        asks.install(v);
        popups.install(v);
        prompts.install(v);
        requests.install(v);
        v.closer.execute = onCloser;
        v.life.on_after_created = onAfterCreated;
        v.life.on_before_close = onBeforeClose;
        v.load.on_loading_state_change = onLoadingState;
        v.load.on_load_error = onLoadError;
        v.display.on_address_change = onAddress;
        v.display.on_title_change = onTitle;
        v.display.on_console_message = onConsole;
        v.display.on_cursor_change = onCursor;
        v.display.on_auto_resize = onAutoResize;
        v.render.get_view_rect = getViewRect;
        v.render.get_screen_info = getScreenInfo;
        v.render.on_popup_show = onPopupShow;
        v.render.on_popup_size = onPopupSize;
        v.render.on_paint = onPaint;
        v.render.on_accelerated_paint = onAcceleratedPaint;
        v.render.on_ime_composition_range_changed = onCompositionRange;
        v.render.on_virtual_keyboard_requested = onKeyboardRequested;
        v.observer.on_dev_tools_message = onCdp;
        return v;
    }

    /// Asks CEF for the browser. onAfterCreated follows.
    pub fn open(v: *View) !void {
        var info: c.cef_window_info_t = std.mem.zeroes(c.cef_window_info_t);
        info.size = @sizeOf(c.cef_window_info_t);
        v.describe(&info);
        var settings: c.cef_browser_settings_t = std.mem.zeroes(c.cef_browser_settings_t);
        settings.size = @sizeOf(c.cef_browser_settings_t);
        settings.windowless_frame_rate = v.fps;
        settings.background_color = 0xffffffff;
        var url = str.from(v.url);
        defer str.clear(&url);
        if (api.call("cef_browser_host_create_browser", .{ &info, ref.retain(&v.client), &url, &settings, null, ref.retain(v.profile.context) }) == 0)
            return error.CreateFailed;
    }

    /// Says how CEF is to make the browser: without a window.
    pub fn describe(v: *View, info: *c.cef_window_info_t) void {
        info.windowless_rendering_enabled = 1;
        // Of a popup the host says only later whether it wants textures.
        const wanted = v.textures or v.id & popups.own_id != 0 or surface.in_memory == surface.on_gpu;
        info.shared_texture_enabled = @intFromBool(wanted and v.host.textures == .work);
        info.runtime_style = c.CEF_RUNTIME_STYLE_ALLOY;
    }

    pub fn destroy(v: *View) void {
        const gpa = v.host.gpa;
        for (v.early.items) |m| gpa.free(m.body);
        v.early.deinit(gpa);
        ref.release(&v.profile.handler);
        gpa.free(v.url);
        gpa.destroy(v);
    }

    /// Closes the browser, or has onAfterCreated do so if CEF is still making it.
    pub fn close(v: *View) void {
        v.closing = true;
        if (v.opening) return; // onAfterCreated sees to it
        if (v.browser_host != null) v.browser_host.*.close_browser.?(v.browser_host, 1);
    }

    fn onCloser(self: [*c]c.cef_task_t) callconv(.c) void {
        ref.parent(View, "closer", self).close();
    }

    /// Ends the host's part in a view that CEF has closed, or never made.
    pub fn letGo(v: *View) void {
        if (!v.held) return;
        v.held = false;
        v.closing = true; // should CEF make it after all
        v.host.viewClosed(v.id);
        ref.release(&v.client);
    }

    /// Whether the view is on its way, and is to be told of m once it is open.
    pub fn keep(v: *View, m: Incoming) bool {
        if (v.browser != null or v.closing) return false;
        const body = v.host.gpa.dupe(u8, m.body) catch return false;
        v.early.append(v.host.gpa, .{ .header = m.header, .body = body }) catch {
            v.host.gpa.free(body);
            return false;
        };
        return true;
    }

    pub fn sendCdp(v: *View, message: []const u8) void {
        if (v.browser_host == null) return;
        _ = v.browser_host.*.send_dev_tools_message.?(v.browser_host, message.ptr, message.len);
    }

    fn checkSize(s: Size) !void {
        if (s.width == 0 or s.height == 0 or s.width > max_side or s.height > max_side) return error.BadSize;
        if (!(s.scale >= 0.25 and s.scale <= 8)) return error.BadScale;
    }

    fn checkFit(fit: ?Fit) !void {
        const f = fit orelse return;
        try checkSize(.{ .width = f.min_width, .height = f.min_height });
        try checkSize(.{ .width = f.max_width, .height = f.max_height });
        if (f.min_width > f.max_width or f.min_height > f.max_height) return error.BadSize;
    }

    fn setFit(v: *View) void {
        const f = v.fit orelse return;
        const least: c.cef_size_t = .{ .width = f.min_width, .height = f.min_height };
        const most: c.cef_size_t = .{ .width = f.max_width, .height = f.max_height };
        v.browser_host.*.set_auto_resize_enabled.?(v.browser_host, 1, &least, &most);
    }

    // ---- commands ----

    /// Each is a method of the protocol, with its parameters.
    pub const Commands = struct {
        const None = struct {};

        pub fn close(v: *View, _: None) !void {
            v.close();
        }
        /// Closes the view unless the page has its user asked and they stay.
        pub fn request_close(v: *View, _: None) !void {
            _ = try ready(v);
            if (v.opening) return v.close(); // there is no page yet to ask
            v.browser_host.*.close_browser.?(v.browser_host, 0);
        }
        /// Takes a popup, as `create` would have made it.
        pub fn adopt(v: *View, p: Adopt) !void {
            _ = try ready(v);
            try checkSize(.{ .width = p.width, .height = p.height, .scale = p.scale });
            try checkFit(p.fit);
            v.fit = p.fit;
            v.setFit();
            v.fps = p.fps;
            v.textures = p.textures;
            v.navigations = p.navigations;
            v.popups = p.popups;
            v.browser_host.*.set_windowless_frame_rate.?(v.browser_host, v.fps);
            try resize(v, .{ .width = p.width, .height = p.height, .scale = p.scale });
        }
        const Adopt = struct { width: u31, height: u31, scale: f32 = 1, fps: u8 = 60, textures: bool = false, navigations: bool = false, popups: bool = false, fit: ?Fit = null };
        /// Opens url beside the page, as a link its user wants in a tab.
        pub fn open_link(v: *View, p: struct { url: []const u8 }) !void {
            _ = try ready(v);
            if (v.popups) try popups.openLink(v, p.url, c.CEF_WOD_NEW_FOREGROUND_TAB);
        }
        pub fn load_url(v: *View, p: struct { url: []const u8 }) !void {
            const f = (try ready(v)).*.get_main_frame.?(v.browser) orelse return error.NoFrame;
            defer ref.release(f);
            var url = str.from(p.url);
            defer str.clear(&url);
            prompts.withdrawDialog(v);
            f.*.load_url.?(f, &url);
        }
        pub fn back(v: *View, _: None) !void {
            _ = try ready(v);
            prompts.withdrawDialog(v);
            v.browser.*.go_back.?(v.browser);
        }
        pub fn forward(v: *View, _: None) !void {
            _ = try ready(v);
            prompts.withdrawDialog(v);
            v.browser.*.go_forward.?(v.browser);
        }
        pub fn reload(v: *View, p: struct { ignore_cache: bool = false }) !void {
            const b = try ready(v);
            prompts.withdrawDialog(v);
            if (p.ignore_cache) b.*.reload_ignore_cache.?(b) else b.*.reload.?(b);
        }
        pub fn stop(v: *View, _: None) !void {
            (try ready(v)).*.stop_load.?(v.browser);
        }
        pub fn resize(v: *View, p: Size) !void {
            _ = try ready(v);
            try checkSize(p);
            const scaled = p.scale != v.size.scale;
            v.size = p;
            if (scaled) v.browser_host.*.notify_screen_info_changed.?(v.browser_host);
            v.browser_host.*.was_resized.?(v.browser_host);
        }
        pub fn set_hidden(v: *View, p: struct { hidden: bool }) !void {
            _ = try ready(v);
            v.browser_host.*.was_hidden.?(v.browser_host, @intFromBool(p.hidden));
            if (p.hidden) for (&v.elements) |*e| e.trim();
        }
        pub fn set_focus(v: *View, p: struct { focus: bool }) !void {
            _ = try ready(v);
            v.browser_host.*.set_focus.?(v.browser_host, @intFromBool(p.focus));
        }
        /// The host's GPU can not use the textures after all.
        pub fn stop_textures(v: *View, _: None) !void {
            _ = try ready(v);
            v.textures = false;
            for ([_]c.cef_paint_element_type_t{ c.PET_VIEW, c.PET_POPUP }) |k| v.browser_host.*.invalidate.?(v.browser_host, k);
        }
        /// The host no longer reads the surface of a frame.
        pub fn release_surface(v: *View, p: struct { surface: u32 }) !void {
            for (&v.elements) |*e| for (&e.pictures) |*slot| if (slot.*) |*pic| {
                if (pic.head.surface != p.surface or pic.state != .sent) continue;
                pic.state = .free;
                return v.sendWaiting(e);
            };
            return error.NoSuchSurface;
        }
        pub fn mouse_move(v: *View, p: struct { x: c_int, y: c_int, modifiers: u32 = 0, leave: bool = false }) !void {
            _ = try ready(v);
            const ev: c.cef_mouse_event_t = .{ .x = p.x, .y = p.y, .modifiers = p.modifiers };
            v.browser_host.*.send_mouse_move_event.?(v.browser_host, &ev, @intFromBool(p.leave));
        }
        pub fn mouse_button(v: *View, p: struct {
            x: c_int,
            y: c_int,
            modifiers: u32 = 0,
            button: enum { left, middle, right },
            up: bool,
            clicks: c_int = 1,
        }) !void {
            _ = try ready(v);
            v.watch.input(v);
            const ev: c.cef_mouse_event_t = .{ .x = p.x, .y = p.y, .modifiers = p.modifiers };
            if (!p.up) v.asks.finishMenu(null); // or CEF ignores a press that asks for another
            const button = switch (p.button) {
                .left => c.MBT_LEFT,
                .middle => c.MBT_MIDDLE,
                .right => c.MBT_RIGHT,
            };
            v.browser_host.*.send_mouse_click_event.?(v.browser_host, &ev, @intCast(button), @intFromBool(p.up), p.clicks);
        }
        pub fn mouse_wheel(v: *View, p: struct { x: c_int, y: c_int, modifiers: u32 = 0, dx: c_int = 0, dy: c_int = 0 }) !void {
            _ = try ready(v);
            const ev: c.cef_mouse_event_t = .{ .x = p.x, .y = p.y, .modifiers = p.modifiers };
            v.watch.input(v);
            const dx, const dy = v.wheel.deltas(p.dx, p.dy);
            v.browser_host.*.send_mouse_wheel_event.?(v.browser_host, &ev, dx, dy);
        }
        /// The composing text, with the caret at `cursor` UTF-16 units into it.
        pub fn ime_set_composition(v: *View, p: struct { text: []const u8, cursor: u32 }) !void {
            _ = try ready(v);
            var text = str.from(p.text);
            defer str.clear(&text);
            const caret: c.cef_range_t = .{ .from = p.cursor, .to = p.cursor };
            const none: c.cef_range_t = .{ .from = std.math.maxInt(u32), .to = std.math.maxInt(u32) };
            v.browser_host.*.ime_set_composition.?(v.browser_host, &text, 0, null, &none, &caret);
        }
        pub fn ime_commit(v: *View, p: struct { text: []const u8 }) !void {
            _ = try ready(v);
            var text = str.from(p.text);
            defer str.clear(&text);
            const none: c.cef_range_t = .{ .from = std.math.maxInt(u32), .to = std.math.maxInt(u32) };
            v.browser_host.*.ime_commit_text.?(v.browser_host, &text, &none, 0);
        }
        pub fn ime_finish(v: *View, _: None) !void {
            _ = try ready(v);
            v.browser_host.*.ime_finish_composing_text.?(v.browser_host, 0);
        }
        pub fn ime_cancel(v: *View, _: None) !void {
            _ = try ready(v);
            v.browser_host.*.ime_cancel_composition.?(v.browser_host);
        }
        /// Gives a page the files it asked for, or none.
        pub fn answer_file_dialog(v: *View, p: struct { id: u32, paths: []const []const u8 = &.{} }) !void {
            try v.asks.answerDialog(p.id, p.paths);
        }
        /// Runs a command of CEF's from a context menu, or none.
        pub fn answer_context_menu(v: *View, p: struct { id: u32, command: ?c_int = null }) !void {
            try v.asks.answerMenu(p.id, p.command);
        }
        /// Goes on with what a "navigation" or "certificate_error" asked, or not.
        pub fn answer(v: *View, p: struct { id: u32, yes: bool }) !void {
            try v.asks.answerDecision(p.id, p.yes);
        }
        /// Logs in where a "login" asked to, or does not.
        pub fn answer_login(v: *View, p: struct { id: u32, with: ?@import("asks.zig").Asks.Credentials = null }) !void {
            try v.asks.answerLogin(p.id, p.with);
        }
        pub fn answer_js_dialog(v: *View, p: struct { id: u32, yes: bool, text: []const u8 = "" }) !void {
            try v.prompts.answerDialog(p.id, p.yes, p.text);
        }
        pub fn answer_permission(v: *View, p: struct { id: u32, result: prompts.Result }) !void {
            try v.prompts.answerPermission(p.id, p.result);
        }
        /// Ends the process of a page that hangs, or waits on.
        pub fn answer_unresponsive(v: *View, p: struct { id: u32, end: bool }) !void {
            try v.watch.answer(v, p.id, p.end);
        }
        /// Downloads url as if a link to it had been saved.
        pub fn start_download(v: *View, p: struct { url: []const u8 }) !void {
            _ = try ready(v);
            var url = str.from(p.url);
            defer str.clear(&url);
            v.browser_host.*.start_download.?(v.browser_host, &url);
        }
        pub fn save_download(v: *View, p: struct { id: u32, path: []const u8 }) !void {
            try v.asks.saveDownload(p.id, p.path);
        }
        pub fn control_download(v: *View, p: struct { id: u32, action: asks.Asks.DownloadAction }) !void {
            try v.asks.controlDownload(p.id, p.action);
        }
    };

    fn ready(v: *View) !Browser {
        return if (v.browser == null or v.closing) error.NotOpen else v.browser;
    }

    // ---- handlers ----

    fn getter(comptime field: []const u8, comptime T: type) *const fn ([*c]c.cef_client_t) callconv(.c) [*c]T {
        return struct {
            fn get(self: [*c]c.cef_client_t) callconv(.c) [*c]T {
                return ref.retain(&@field(ref.parent(View, "client", self), field));
            }
        }.get;
    }

    pub fn event(v: *View, name: []const u8, params: anytype) void {
        v.host.event(v.id, name, params);
    }

    /// Sends {field: s} as an event.
    fn textEvent(v: *View, name: []const u8, comptime field: []const u8, s: [*c]const c.cef_string_t) void {
        const t = str.toUtf8(v.host.gpa, s) catch return;
        defer v.host.gpa.free(t);
        var params: @Struct(.auto, null, &.{field}, &.{[]const u8}, &.{.{}}) = undefined;
        @field(params, field) = t;
        v.event(name, params);
    }

    fn onAfterCreated(self: [*c]c.cef_life_span_handler_t, b: Browser) callconv(.c) void {
        const v = ref.parent(View, "life", self);
        v.browser = b; // keeps the argument's reference
        v.browser_host = b.*.get_host.?(b);
        v.observing = v.browser_host.*.add_dev_tools_message_observer.?(v.browser_host, ref.retain(&v.observer));
        v.opening = true;
        defer {
            v.opening = false;
            if (v.closing) _ = api.call("cef_post_task", .{ c.TID_UI, ref.retain(&v.closer) });
        }
        if (v.closing) return;
        v.setFit();
        v.event("opened", .{});
        var early = v.early;
        v.early = .empty;
        defer early.deinit(v.host.gpa);
        for (early.items) |m| v.host.receive(m);
    }

    fn onBeforeClose(self: [*c]c.cef_life_span_handler_t, b: Browser) callconv(.c) void {
        ref.release(b);
        const v = ref.parent(View, "life", self);
        v.asks.close(v.host.gpa);
        v.prompts.close(v.host.gpa);
        popups.openerClosed(v);
        for (&v.elements) |*e| for (&e.pictures) |*slot| if (slot.* != null) Element.drop(slot);
        // These hold the view, through the client and the observer.
        ref.release(v.observing);
        ref.release(v.browser_host);
        ref.release(v.browser);
        v.observing = null;
        v.browser_host = null;
        v.browser = null;
        v.letGo();
    }

    fn onLoadingState(self: [*c]c.cef_load_handler_t, b: Browser, loading: c_int, back: c_int, forward: c_int) callconv(.c) void {
        ref.release(b);
        const v = ref.parent(View, "load", self);
        v.logins.store(0, .monotonic);
        v.event("loading", .{
            .loading = loading != 0,
            .can_go_back = back != 0,
            .can_go_forward = forward != 0,
        });
    }

    fn onLoadError(self: [*c]c.cef_load_handler_t, b: Browser, f: Frame, code: c.cef_errorcode_t, text: [*c]const c.cef_string_t, url: [*c]const c.cef_string_t) callconv(.c) void {
        ref.release(b);
        defer ref.release(f);
        if (f.*.is_main.?(f) == 0) return;
        const v = ref.parent(View, "load", self);
        const gpa = v.host.gpa;
        const t = str.toUtf8(gpa, text) catch return;
        defer gpa.free(t);
        const u = str.toUtf8(gpa, url) catch return;
        defer gpa.free(u);
        v.event("load_error", .{ .code = code, .text = t, .url = u });
    }

    fn onAddress(self: [*c]c.cef_display_handler_t, b: Browser, f: Frame, url: [*c]const c.cef_string_t) callconv(.c) void {
        ref.release(b);
        defer ref.release(f);
        if (f.*.is_main.?(f) != 0) ref.parent(View, "display", self).textEvent("url", "url", url);
    }

    fn onTitle(self: [*c]c.cef_display_handler_t, b: Browser, title: [*c]const c.cef_string_t) callconv(.c) void {
        ref.release(b);
        ref.parent(View, "display", self).textEvent("title", "title", title);
    }

    fn onConsole(self: [*c]c.cef_display_handler_t, b: Browser, level: c.cef_log_severity_t, message: [*c]const c.cef_string_t, source: [*c]const c.cef_string_t, line: c_int) callconv(.c) c_int {
        ref.release(b);
        const v = ref.parent(View, "display", self);
        const gpa = v.host.gpa;
        const m = str.toUtf8(gpa, message) catch return 1;
        defer gpa.free(m);
        const s = str.toUtf8(gpa, source) catch return 1;
        defer gpa.free(s);
        v.event("console", .{ .level = level, .message = m, .source = s, .line = line });
        return 1;
    }

    fn onCursor(self: [*c]c.cef_display_handler_t, b: Browser, _: c.cef_cursor_handle_t, kind: c.cef_cursor_type_t, _: [*c]const c.cef_cursor_info_t) callconv(.c) c_int {
        ref.release(b);
        ref.parent(View, "display", self).event("cursor", .{ .type = kind });
        return 1;
    }

    /// The page wants another size than the view has, which was made to follow it.
    fn onAutoResize(self: [*c]c.cef_display_handler_t, b: Browser, size: [*c]const c.cef_size_t) callconv(.c) c_int {
        ref.release(b);
        const v = ref.parent(View, "display", self);
        if (size.*.width <= 0 or size.*.height <= 0) return 1;
        v.size.width = @intCast(size.*.width);
        v.size.height = @intCast(size.*.height);
        v.browser_host.*.was_resized.?(v.browser_host);
        v.event("fitted", .{ .width = v.size.width, .height = v.size.height });
        return 1;
    }

    fn getViewRect(self: [*c]c.cef_render_handler_t, b: Browser, rect: [*c]c.cef_rect_t) callconv(.c) void {
        ref.release(b);
        const s = ref.parent(View, "render", self).size;
        rect.* = .{ .x = 0, .y = 0, .width = s.width, .height = s.height };
    }

    fn getScreenInfo(self: [*c]c.cef_render_handler_t, b: Browser, info: [*c]c.cef_screen_info_t) callconv(.c) c_int {
        ref.release(b);
        const s = ref.parent(View, "render", self).size;
        const rect: c.cef_rect_t = .{ .x = 0, .y = 0, .width = s.width, .height = s.height };
        info.*.device_scale_factor = s.scale;
        info.*.depth = 24;
        info.*.depth_per_component = 8;
        info.*.is_monochrome = 0;
        info.*.rect = rect;
        info.*.available_rect = rect;
        return 1;
    }

    fn onPopupShow(self: [*c]c.cef_render_handler_t, b: Browser, show: c_int) callconv(.c) void {
        ref.release(b);
        const v = ref.parent(View, "render", self);
        if (show != 0) return;
        const e = &v.elements[1];
        if (e.find(.waiting)) |p| p.state = .free;
        e.trim();
        v.event("popup_hidden", .{});
    }

    fn onPopupSize(self: [*c]c.cef_render_handler_t, b: Browser, rect: [*c]const c.cef_rect_t) callconv(.c) void {
        ref.release(b);
        ref.parent(View, "render", self).popup = rect.*;
    }

    /// Where the characters being composed are.
    fn onCompositionRange(self: [*c]c.cef_render_handler_t, b: Browser, _: [*c]const c.cef_range_t, count: usize, bounds: [*c]const c.cef_rect_t) callconv(.c) void {
        ref.release(b);
        if (count == 0) return;
        const first = bounds[0];
        const last = bounds[count - 1];
        ref.parent(View, "render", self).event("composition", .{
            .x = first.x,
            .y = first.y,
            // Of a composition that wraps, only where it begins.
            .width = if (last.y == first.y) last.x + last.width - first.x else first.width,
            .height = first.height,
        });
    }

    /// CEF asks for a screen keyboard when a text field gets the focus.
    fn onKeyboardRequested(self: [*c]c.cef_render_handler_t, b: Browser, mode: c.cef_text_input_mode_t) callconv(.c) void {
        ref.release(b);
        ref.parent(View, "render", self).event("text_input", .{ .active = mode != c.CEF_TEXT_INPUT_MODE_NONE });
    }

    fn onPaint(self: [*c]c.cef_render_handler_t, b: Browser, kind: c.cef_paint_element_type_t, _: usize, _: [*c]const c.cef_rect_t, pixels: ?*const anyopaque, width: c_int, height: c_int) callconv(.c) void {
        ref.release(b);
        const v = ref.parent(View, "render", self);
        v.paint(kind, @intCast(width), @intCast(height), .{ .memory = @ptrCast(pixels.?) }) catch |e| paintFailed(e);
    }

    fn onAcceleratedPaint(self: [*c]c.cef_render_handler_t, b: Browser, kind: c.cef_paint_element_type_t, _: usize, _: [*c]const c.cef_rect_t, info: [*c]const c.cef_accelerated_paint_info_t) callconv(.c) void {
        ref.release(b);
        const v = ref.parent(View, "render", self);
        if (info.*.format != c.CEF_COLOR_TYPE_BGRA_8888) return paintFailed(error.NotBgra);
        const part = info.*.extra.visible_rect;
        v.paint(kind, @intCast(part.width), @intCast(part.height), .{ .surface = .of(info) }) catch |e| paintFailed(e);
    }

    fn paintFailed(e: anyerror) void {
        std.debug.print("ggcef: lost a frame: {t}\n", .{e});
    }

    /// CEF's pixels, which are only there during its call.
    const Source = union(enum) {
        memory: [*]const u8,
        surface: surface.Painted,
    };

    fn paint(v: *View, kind: c.cef_paint_element_type_t, width: u32, height: u32, source: Source) !void {
        const popup = kind == c.PET_POPUP;
        const e = &v.elements[@intFromBool(popup)];
        const p = switch (source) {
            .memory => |pixels| p: {
                const p = try v.blank(e, surface.in_memory, width, height);
                try p.surface.write(pixels, width, height);
                break :p p;
            },
            .surface => |s| p: {
                if (v.textures) {
                    if (v.filled(e, surface.on_gpu, s, width, height)) |p| break :p p else |err| paintFailed(err);
                    v.textures = false; // the GPU has none to give, but may still be read
                }
                break :p try v.filled(e, surface.in_memory, s, width, height);
            },
        };
        p.head.stride = p.surface.stride();
        p.head.element = @intFromBool(popup);
        p.head.x = if (popup) v.popup.x else 0;
        p.head.y = if (popup) v.popup.y else 0;
        p.state = .waiting;
        v.sendWaiting(e);
    }

    /// A picture to paint in. What waited is lost if that fails halfway.
    fn blank(v: *View, e: *Element, kind: surface.Kind, width: u32, height: u32) !*Element.Picture {
        const p = try e.take(&v.last_surface, kind, width, height);
        p.state = .free;
        return p;
    }

    fn filled(v: *View, e: *Element, kind: surface.Kind, from: surface.Painted, width: u32, height: u32) !*Element.Picture {
        const p = try v.blank(e, kind, width, height);
        try p.surface.fill(&v.host.copier.?, from, width, height);
        return p;
    }

    fn sendWaiting(v: *View, e: *Element) void {
        if (!e.hasRoom()) return;
        const p = e.find(.waiting) orelse return;
        const handle = p.surface.share() catch |err| return paintFailed(err);
        if (surface.handle_in_message) p.head.handle = @intCast(handle);
        const body = v.host.gpa.dupe(u8, std.mem.asBytes(&p.head)) catch return link.release(handle);
        p.state = .sent;
        v.host.socket.sendWith(.frame, v.id, body, handle);
    }

    /// Everything DevTools says to this view, results and events alike.
    fn onCdp(self: [*c]c.cef_dev_tools_message_observer_t, b: Browser, message: ?*const anyopaque, len: usize) callconv(.c) c_int {
        ref.release(b);
        const v = ref.parent(View, "observer", self);
        const body = v.host.gpa.dupe(u8, @as([*]const u8, @ptrCast(message.?))[0..len]) catch return 1;
        v.host.socket.send(.cdp, v.id, body);
        return 1;
    }
};
