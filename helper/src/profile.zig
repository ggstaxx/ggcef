//! What pages keep and share: cookies, storage, the cache, and the way to the
//! network. Profile 0 is CEF's global context, the others are the host's.
const std = @import("std");
const api = @import("api.zig");
const ref = @import("ref.zig");
const str = @import("str.zig");
const thread = @import("thread.zig");
const permissions = @import("permissions.zig");
const Host = @import("host.zig").Host;
const c = api.c;

const Context = [*c]c.cef_request_context_t;

pub const Proxy = struct {
    /// As Chromium writes it: scheme://host:port.
    server: []const u8,
    username: []const u8 = "",
    password: []const u8 = "",

    /// Whether this is the server at host:port. An IPv6 address may be in brackets.
    fn is(p: Proxy, host: []const u8, port: c_int) bool {
        const at = std.mem.indexOf(u8, p.server, "://") orelse return false;
        const colon = std.mem.lastIndexOfScalar(u8, p.server, ':') orelse return false;
        if (colon < at + 3) return false;
        const own_port = std.fmt.parseInt(c_int, p.server[colon + 1 ..], 10) catch return false;
        return own_port == port and std.ascii.eqlIgnoreCase(bare(p.server[at + 3 .. colon]), bare(host));
    }

    fn bare(host: []const u8) []const u8 {
        return std.mem.trimEnd(u8, std.mem.trimStart(u8, host, "["), "]");
    }

    test is {
        const p: Proxy = .{ .server = "http://Proxy.test:8080" };
        try std.testing.expect(p.is("proxy.test", 8080));
        try std.testing.expect(!p.is("proxy.test", 8081));
        try std.testing.expect(!p.is("test", 8080));
        const six: Proxy = .{ .server = "https://[::1]:443" };
        try std.testing.expect(six.is("::1", 443) and six.is("[::1]", 443) and !six.is("::2", 443));
        try std.testing.expect(!(Proxy{ .server = "http://none" }).is("none", 80));
    }
};

pub const PermissionState = enum { ask, allow, deny };

pub const Profile = struct {
    handler: c.cef_request_context_handler_t = undefined,
    refs: ref.Count = .{},

    host: *Host,
    id: u32,
    /// The request that made it, which is answered once CEF has.
    request: u64 = 0,
    first_proxy: ?Proxy = null,
    kept: bool = false,
    context: Context = null,

    /// Guards the login, which is asked for on CEF's IO thread.
    mutex: thread.Mutex = .{},
    login: ?Proxy = null,

    pub const Create = struct {
        profile: u32,
        /// Where it is kept. Without one it is in memory.
        path: ?[]const u8 = null,
        proxy: ?Proxy = null,
    };

    /// CEF's global context, which there is from the start.
    pub fn global(h: *Host) !*Profile {
        const p = try init(h, 0);
        p.context = api.call("cef_request_context_get_global_context", .{});
        p.forgetExceptions(p.context);
        try reportPopups(p.context);
        return p;
    }

    /// One that `open` is to follow.
    pub fn init(h: *Host, id: u32) !*Profile {
        const p = try h.gpa.create(Profile);
        p.* = .{ .host = h, .id = id };
        ref.init(Profile, "handler", p);
        p.handler.on_request_context_initialized = onInitialized;
        return p;
    }

    /// Asks CEF for the context. The host is answered in onInitialized.
    pub fn open(p: *Profile, params: Create, request: u64) !void {
        p.request = request;
        if (params.proxy) |proxy| {
            p.first_proxy = .{ .server = try p.host.gpa.dupe(u8, proxy.server) };
            try p.setLogin(proxy);
        }
        var settings: c.cef_request_context_settings_t = std.mem.zeroes(c.cef_request_context_settings_t);
        settings.size = @sizeOf(c.cef_request_context_settings_t);
        settings.persist_session_cookies = 1;
        if (params.path) |path| settings.cache_path = str.from(path);
        p.kept = params.path != null;
        defer str.clear(&settings.cache_path);
        p.context = api.call("cef_request_context_create_context", .{ &settings, ref.retain(&p.handler) });
        if (p.context == null) return error.CreateFailed;
    }

    pub fn destroy(p: *Profile) void {
        const gpa = p.host.gpa;
        if (p.first_proxy) |proxy| gpa.free(proxy.server);
        p.freeLogin();
        gpa.destroy(p);
    }

    /// Lets go of the context, which its views still have.
    pub fn close(p: *Profile) void {
        // Or one opened anew would go on with these, whatever their certificate.
        if (p.id != 0 and p.context != null) p.context.*.close_all_connections.?(p.context, done());
        ref.release(p.context);
        p.context = null;
        ref.release(&p.handler); // the host's reference
    }

    fn onInitialized(self: [*c]c.cef_request_context_handler_t, context: Context) callconv(.c) void {
        defer ref.release(context);
        const p = ref.parent(Profile, "handler", self);
        p.host.profileOpened(p, p.prepare(context));
    }

    fn prepare(p: *Profile, context: Context) !void {
        if (p.kept) {
            // CEF makes one in memory of a path it does not take.
            const path = context.*.get_cache_path.?(context) orelse return error.NotKept;
            api.call("cef_string_userfree_utf16_free", .{path});
        }
        p.forgetExceptions(context);
        try reportPopups(context);
        // Also without one, for a profile on disk has kept its last.
        try route(context, if (p.first_proxy) |proxy| proxy.server else null);
    }

    /// Chromium remembers for days which bad certificates were accepted. Here
    /// that is for as long as the profile is open.
    fn forgetExceptions(_: *Profile, context: Context) void {
        context.*.clear_certificate_exceptions.?(context, null);
    }

    pub fn setProxy(p: *Profile, proxy: ?Proxy) !void {
        try p.setLogin(proxy);
        try route(p.context, if (proxy) |x| x.server else null);
        p.context.*.clear_http_auth_credentials.?(p.context, done());
        p.context.*.close_all_connections.?(p.context, done());
    }

    /// Changes what Chromium remembers to have been answered to a site.
    pub fn setPermission(p: *Profile, origin: []const u8, kind: []const u8, state: PermissionState) !void {
        const setting = permissions.setting(kind) orelse return error.NotRemembered;
        var url = str.from(origin);
        defer str.clear(&url);
        p.context.*.set_content_setting.?(p.context, &url, &url, setting, switch (state) {
            .ask => c.CEF_CONTENT_SETTING_VALUE_DEFAULT,
            .allow => c.CEF_CONTENT_SETTING_VALUE_ALLOW,
            .deny => c.CEF_CONTENT_SETTING_VALUE_BLOCK,
        });
    }

    fn setLogin(p: *Profile, proxy: ?Proxy) !void {
        const gpa = p.host.gpa;
        var next: ?Proxy = null;
        if (proxy) |x| if (x.username.len > 0) {
            const server = try gpa.dupe(u8, x.server);
            errdefer gpa.free(server);
            const username = try gpa.dupe(u8, x.username);
            errdefer gpa.free(username);
            next = .{ .server = server, .username = username, .password = try gpa.dupe(u8, x.password) };
        };
        p.mutex.lock();
        defer p.mutex.unlock();
        p.freeLogin();
        p.login = next;
    }

    fn freeLogin(p: *Profile) void {
        if (p.login) |l| {
            p.host.gpa.free(l.server);
            p.host.gpa.free(l.username);
            p.host.gpa.free(l.password);
        }
        p.login = null;
    }

    /// Answers the question of the proxy at host:port who is there, if it is the
    /// profile's own: an extension may have put another in its place. Any thread. False
    /// if there is no answer, and callback is the caller's still.
    pub fn logIn(p: *Profile, host: []const u8, port: c_int, callback: [*c]c.cef_auth_callback_t) bool {
        p.mutex.lock();
        defer p.mutex.unlock();
        const login = p.login orelse return false;
        if (!login.is(host, port)) return false;
        var username = str.from(login.username);
        defer str.clear(&username);
        var password = str.from(login.password);
        defer str.clear(&password);
        callback.*.cont.?(callback, &username, &password);
        return true;
    }
};

/// Answers the host once the cookies of a profile are on disk, and lets go of it.
/// Chromium writes them half a minute late, and a profile that is opened anew before
/// that has not got the last ones.
pub const Closing = struct {
    callback: c.cef_completion_callback_t = undefined,
    refs: ref.Count = .{},
    host: *Host,
    profile: *Profile,
    request: u64,

    pub fn begin(p: *Profile, request: u64) !void {
        const closing = try p.host.gpa.create(Closing);
        closing.* = .{ .host = p.host, .profile = p, .request = request };
        _ = ref.retain(&p.handler);
        ref.init(Closing, "callback", closing);
        closing.callback.on_complete = onComplete;
        defer ref.release(&closing.callback);
        const cookies = p.context.*.get_cookie_manager.?(p.context, null) orelse return error.NoCookies;
        defer ref.release(cookies);
        if (cookies.*.flush_store.?(cookies, ref.retain(&closing.callback)) == 0) return error.NoCookies;
    }

    pub fn destroy(self: *Closing) void {
        const gpa = self.host.gpa;
        ref.release(&self.profile.handler);
        gpa.destroy(self);
    }

    fn onComplete(self: [*c]c.cef_completion_callback_t) callconv(.c) void {
        const closing = ref.parent(Closing, "callback", self);
        closing.host.profileFlushed(closing.profile, closing.request);
    }
};

/// CEF calls some completion callbacks also when there is none.
const Done = struct {
    callback: c.cef_completion_callback_t = std.mem.zeroes(c.cef_completion_callback_t),
    refs: ref.Count = .{},

    pub fn destroy(_: *Done) void {} // static
    fn onComplete(_: [*c]c.cef_completion_callback_t) callconv(.c) void {}
};

var nothing: Done = .{};

/// A callback for CEF that does nothing. UI thread only.
fn done() [*c]c.cef_completion_callback_t {
    if (nothing.callback.on_complete == null) {
        ref.init(Done, "callback", &nothing);
        nothing.callback.on_complete = Done.onComplete;
    }
    return ref.retain(&nothing.callback);
}

/// Turns off Chromium's own popup blocker, which tells nobody. popups.zig opens
/// none that the user did not ask for either.
fn reportPopups(context: Context) !void {
    const allow = api.call("cef_value_create", .{});
    _ = allow.*.set_int.?(allow, c.CEF_CONTENT_SETTING_VALUE_ALLOW);
    try setPreference(context, "profile.default_content_setting_values.popups", allow);
}

/// Has everything go through the proxy, or as the system has it without one.
/// Chromium itself would leave out this computer's addresses, and send WebRTC's
/// packets around it. Nobody can change what an extension has set, which is then
/// error.ProxyTaken. Without one it is the extension's to say.
fn route(context: Context, server: ?[]const u8) !void {
    const s = server orelse {
        setPreference(context, "proxy", null) catch {};
        setPreference(context, "webrtc.ip_handling_policy", null) catch {};
        return;
    };
    const dict = api.call("cef_dictionary_value_create", .{});
    inline for (.{ .{ "mode", "fixed_servers" }, .{ "server", s }, .{ "bypass_list", "<-loopback>" } }) |entry| {
        var key = str.from(entry[0]);
        defer str.clear(&key);
        var text = str.from(entry[1]);
        defer str.clear(&text);
        _ = dict.*.set_string.?(dict, &key, &text);
    }
    const proxy = api.call("cef_value_create", .{});
    _ = proxy.*.set_dictionary.?(proxy, dict);
    const policy = api.call("cef_value_create", .{});
    var text = str.from("disable_non_proxied_udp");
    defer str.clear(&text);
    _ = policy.*.set_string.?(policy, &text);
    setPreference(context, "webrtc.ip_handling_policy", policy) catch {
        ref.release(proxy);
        return error.ProxyTaken;
    };
    setPreference(context, "proxy", proxy) catch return error.ProxyTaken;
}

/// Sets a preference, or its default for null, and takes value.
fn setPreference(context: Context, comptime name: []const u8, value: [*c]c.cef_value_t) !void {
    var key = str.from(name);
    defer str.clear(&key);
    var why: c.cef_string_t = std.mem.zeroes(c.cef_string_t);
    defer str.clear(&why);
    const manager = &context.*.base;
    if (manager.set_preference.?(manager, &key, value, &why) == 0) return error.PreferenceRefused;
}
