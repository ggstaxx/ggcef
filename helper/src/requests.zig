//! Where a view may go: the host is asked before a page is loaded and when its
//! certificate is bad, told of links to other programs, and the proxy is told
//! who we are. CEF calls most of these on its IO thread.
const std = @import("std");
const api = @import("api.zig");
const ref = @import("ref.zig");
const str = @import("str.zig");
const View = @import("view.zig").View;
const c = api.c;

const Browser = [*c]c.cef_browser_t;
const Frame = [*c]c.cef_frame_t;
const Request = [*c]c.cef_request_t;

/// Chromium asks again for a login that was refused. This many connections may
/// ask at once before the first has been answered.
const max_logins = 32;

/// The members of View's request and resource handlers.
pub fn install(v: *View) void {
    v.request.on_before_browse = onBeforeBrowse;
    v.request.get_resource_request_handler = getResourceHandler;
    v.request.get_auth_credentials = getCredentials;
    v.request.on_certificate_error = onCertificateError;
    v.resource.on_before_resource_load = onBeforeLoad;
}

fn getResourceHandler(
    self: [*c]c.cef_request_handler_t,
    b: Browser,
    f: Frame,
    r: Request,
    is_navigation: c_int,
    _: c_int,
    _: [*c]const c.cef_string_t,
    _: [*c]c_int,
) callconv(.c) [*c]c.cef_resource_request_handler_t {
    ref.release(b);
    ref.release(f);
    ref.release(r);
    if (is_navigation == 0) return null;
    return ref.retain(&ref.parent(View, "request", self).resource);
}

fn onBeforeLoad(
    self: [*c]c.cef_resource_request_handler_t,
    b: Browser,
    f: Frame,
    r: Request,
    callback: [*c]c.cef_callback_t,
) callconv(.c) c.cef_return_value_t {
    ref.release(b);
    ref.release(f);
    defer ref.release(r);
    const v = ref.parent(View, "resource", self);
    const main = switch (r.*.get_resource_type.?(r)) {
        c.RT_MAIN_FRAME => true,
        c.RT_SUB_FRAME => false,
        else => return letGo(callback, c.RV_CONTINUE),
    };
    if (!v.navigations) return letGo(callback, c.RV_CONTINUE);
    Navigation.post(v, callback, str.take(v.host.gpa, r.*.get_url.?(r)), main) catch return letGo(callback, c.RV_CANCEL);
    return c.RV_CONTINUE_ASYNC;
}

fn letGo(callback: [*c]c.cef_callback_t, value: c.cef_return_value_t) c.cef_return_value_t {
    ref.release(callback);
    return value;
}

/// Takes the question of a navigation to CEF's UI thread, where the view is.
const Navigation = struct {
    task: c.cef_task_t = undefined,
    refs: ref.Count = .{},
    view: *View,
    callback: [*c]c.cef_callback_t,
    url: []const u8,
    main: bool,

    /// Takes the callback, unless it fails, and the URL.
    fn post(v: *View, callback: [*c]c.cef_callback_t, url: []const u8, main: bool) !void {
        const gpa = v.host.gpa;
        const n = gpa.create(Navigation) catch |e| {
            gpa.free(url);
            return e;
        };
        n.* = .{ .view = v, .callback = callback, .url = url, .main = main };
        ref.init(Navigation, "task", n);
        n.task.execute = execute;
        _ = ref.retain(&v.client);
        _ = api.call("cef_post_task", .{ c.TID_UI, &n.task }); // takes our reference
    }

    pub fn destroy(n: *Navigation) void {
        const gpa = n.view.host.gpa;
        gpa.free(n.url);
        if (n.callback != null) { // CEF goes on with what is not answered
            n.callback.*.cancel.?(n.callback);
            ref.release(n.callback);
        }
        ref.release(&n.view.client);
        gpa.destroy(n);
    }

    fn execute(self: [*c]c.cef_task_t) callconv(.c) void {
        const n = ref.parent(Navigation, "task", self);
        const callback = n.callback;
        n.callback = null;
        const id = n.view.asks.decide(n.view, callback) orelse return;
        n.view.event("navigation", .{ .id = id, .url = n.url, .main_frame = n.main });
    }
};

/// What Chromium has a page for, or runs. The rest is for other programs.
const own_schemes = [_][]const u8{
    "http",       "https",  "about",    "data",             "blob",         "file",             "filesystem",
    "javascript", "chrome", "devtools", "chrome-extension", "chrome-error", "chrome-untrusted", "view-source",
};

pub fn isExternal(url: []const u8) bool {
    const scheme = url[0 .. std.mem.indexOfScalar(u8, url, ':') orelse return false];
    for (own_schemes) |own| if (std.ascii.eqlIgnoreCase(scheme, own)) return false;
    return true;
}

/// Keeps the page where it links to another program, such as with mailto:, for
/// Chromium would show an error in its place.
fn onBeforeBrowse(self: [*c]c.cef_request_handler_t, b: Browser, f: Frame, r: Request, gesture: c_int, _: c_int) callconv(.c) c_int {
    ref.release(b);
    defer ref.release(f);
    defer ref.release(r);
    const v = ref.parent(View, "request", self);
    const url = str.take(v.host.gpa, r.*.get_url.?(r));
    defer v.host.gpa.free(url);
    if (!isExternal(url)) return 0;
    v.event("external", .{ .url = url, .main_frame = f.*.is_main.?(f) != 0, .user_gesture = gesture != 0 });
    return 1;
}

test isExternal {
    for ([_][]const u8{ "mailto:a@b", "MAILTO:a@b", "tel:1", "vscode://x", "ws://x", "https+x://y" }) |url| try std.testing.expect(isExternal(url));
    for ([_][]const u8{ "", "https://x", "HTTPS://x", "about:blank", "blob:https://x/1", "chrome-extension://a/b" }) |url| try std.testing.expect(!isExternal(url));
}

/// The profile's proxy is answered here, and of others and of sites the host is asked.
fn getCredentials(
    self: [*c]c.cef_request_handler_t,
    b: Browser,
    url: [*c]const c.cef_string_t,
    is_proxy: c_int,
    host: [*c]const c.cef_string_t,
    port: c_int,
    realm: [*c]const c.cef_string_t,
    scheme: [*c]const c.cef_string_t,
    callback: [*c]c.cef_auth_callback_t,
) callconv(.c) c_int {
    ref.release(b);
    const v = ref.parent(View, "request", self);
    if (v.logins.fetchAdd(1, .monotonic) >= max_logins) {
        ref.release(callback);
        return 0;
    }
    Login.post(v, callback, .{ .url = url, .host = host, .realm = realm, .scheme = scheme }, port, is_proxy != 0) catch return 0;
    return 1;
}

/// Takes the question of a login to CEF's UI thread, where the view is.
const Login = struct {
    task: c.cef_task_t = undefined,
    refs: ref.Count = .{},
    view: *View,
    callback: [*c]c.cef_auth_callback_t,
    arena: std.heap.ArenaAllocator,
    url: []const u8 = "",
    host: []const u8 = "",
    realm: []const u8 = "",
    scheme: []const u8 = "",
    port: c_int,
    is_proxy: bool,

    const Texts = struct { url: Text, host: Text, realm: Text, scheme: Text };
    const Text = [*c]const c.cef_string_t;

    /// Takes the callback.
    fn post(v: *View, callback: [*c]c.cef_auth_callback_t, texts: Texts, port: c_int, is_proxy: bool) !void {
        const l = v.host.gpa.create(Login) catch |e| {
            ref.release(callback);
            return e;
        };
        l.* = .{ .view = v, .callback = callback, .arena = .init(v.host.gpa), .port = port, .is_proxy = is_proxy };
        ref.init(Login, "task", l);
        l.task.execute = execute;
        _ = ref.retain(&v.client);
        inline for (comptime std.meta.fieldNames(Texts)) |name| {
            @field(l, name) = str.toUtf8(l.arena.allocator(), @field(texts, name)) catch "";
        }
        if (is_proxy and v.profile.logIn(l.host, port, callback)) {
            ref.release(&l.task);
            return;
        }
        _ = api.call("cef_post_task", .{ c.TID_UI, &l.task }); // takes our reference
    }

    pub fn destroy(l: *Login) void {
        const gpa = l.view.host.gpa;
        ref.release(l.callback); // unanswered, which cancels
        l.arena.deinit();
        ref.release(&l.view.client);
        gpa.destroy(l);
    }

    fn execute(self: [*c]c.cef_task_t) callconv(.c) void {
        const l = ref.parent(Login, "task", self);
        const callback = l.callback;
        l.callback = null;
        const id = l.view.asks.login(l.view, callback) orelse return;
        l.view.event("login", .{
            .id = id,
            .url = l.url,
            .proxy = l.is_proxy,
            .host = l.host,
            .port = l.port,
            .realm = l.realm,
            .scheme = l.scheme,
        });
    }
};

fn onCertificateError(
    self: [*c]c.cef_request_handler_t,
    b: Browser,
    code: c.cef_errorcode_t,
    url: [*c]const c.cef_string_t,
    info: [*c]c.cef_sslinfo_t,
    callback: [*c]c.cef_callback_t,
) callconv(.c) c_int {
    ref.release(b);
    defer ref.release(info);
    const v = ref.parent(View, "request", self);
    var arena: std.heap.ArenaAllocator = .init(v.host.gpa);
    defer arena.deinit();
    const certificate = encoded(arena.allocator(), info) catch "";
    const text = str.toUtf8(arena.allocator(), url) catch "";
    const id = v.asks.decide(v, callback) orelse return 1;
    v.event("certificate_error", .{ .id = id, .url = text, .code = code, .certificate = certificate });
    return 1;
}

/// The certificate as DER in base64.
fn encoded(arena: std.mem.Allocator, info: [*c]c.cef_sslinfo_t) ![]const u8 {
    const certificate = info.*.get_x509_certificate.?(info) orelse return "";
    defer ref.release(certificate);
    const der = certificate.*.get_derencoded.?(certificate) orelse return "";
    defer ref.release(der);
    const bytes = @as([*]const u8, @ptrCast(der.*.get_raw_data.?(der) orelse return ""))[0..der.*.get_size.?(der)];
    const base64 = std.base64.standard.Encoder;
    return base64.encode(try arena.alloc(u8, base64.calcSize(bytes.len)), bytes);
}
