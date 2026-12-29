//! The browser process: one host on a socket, any number of off-screen views.
const std = @import("std");
const api = @import("api.zig");
const link = @import("link.zig");
const ref = @import("ref.zig");
const str = @import("str.zig");
const Host = @import("host.zig").Host;
const c = api.c;

var host: Host = undefined;

const App = struct {
    app: c.cef_app_t = undefined,
    process: c.cef_browser_process_handler_t = undefined,
    refs: ref.Count = .{},

    pub fn destroy(_: *App) void {} // static

    fn init(a: *App) void {
        ref.init(App, "app", a);
        ref.init(App, "process", a);
        a.app.get_browser_process_handler = getProcess;
        a.process.on_context_initialized = ready;
    }
    fn getProcess(self: [*c]c.cef_app_t) callconv(.c) [*c]c.cef_browser_process_handler_t {
        return ref.retain(&ref.parent(App, "app", self).process);
    }
    fn ready(_: [*c]c.cef_browser_process_handler_t) callconv(.c) void {
        host.start();
    }
};

var app: App = .{};

/// The value of --name=value.
fn flag(argv: []const [*:0]const u8, comptime name: []const u8) ?[]const u8 {
    for (argv) |a| {
        const s = std.mem.span(a);
        if (std.mem.startsWith(u8, s, "--" ++ name ++ "=")) return s[name.len + 3 ..];
    }
    return null;
}

/// Has Linux write no core of a page that crashes, unless the user has asked for
/// cores. Where a program such as systemd-coredump takes them, a limit of 0 does not
/// keep them from it, but 1 does. A page has so much memory mapped that it would
/// take minutes, in which Chromium does not get to know that it has ended.
fn dumpNoCores() void {
    var limit = std.posix.getrlimit(.CORE) catch return;
    if (limit.cur != 0) return;
    limit.cur = 1;
    std.posix.setrlimit(.CORE, limit) catch {}; // the user allows not even that
}

/// Runs the browser process, once CEF is loaded, and returns its exit code.
pub fn run(argv: []const [*:0]const u8, args: *const c.cef_main_args_t, sandbox: ?*anyopaque) !u8 {
    host = .init(std.heap.c_allocator, link.Link.open() catch |e| {
        std.debug.print("ggcef is started by its host\n", .{});
        return e;
    });
    app.init();
    if (@import("builtin").os.tag == .linux) dumpNoCores();

    var settings: c.cef_settings_t = std.mem.zeroes(c.cef_settings_t);
    settings.size = @sizeOf(c.cef_settings_t);
    settings.windowless_rendering_enabled = 1;
    settings.persist_session_cookies = 1;
    settings.log_severity = c.LOGSEVERITY_WARNING;
    if (flag(argv, "ggcef-data-dir")) |dir| {
        settings.root_cache_path = str.from(dir);
        settings.cache_path = str.from(dir);
    } else if (flag(argv, "ggcef-temp-dir")) |dir| {
        settings.root_cache_path = str.from(dir); // without a cache_path the profile is in memory
    }
    if (flag(argv, "ggcef-log-file")) |f| settings.log_file = str.from(f);
    if (flag(argv, "ggcef-keychain-service")) |s| settings.keychain_service_name = str.from(s);
    if (flag(argv, "ggcef-keychain-account")) |s| settings.keychain_account_name = str.from(s);
    defer for ([_]*c.cef_string_t{
        &settings.root_cache_path,       &settings.cache_path,            &settings.log_file,
        &settings.keychain_service_name, &settings.keychain_account_name,
    }) |s| str.clear(s);

    if (api.call("cef_initialize", .{ args, &settings, ref.retain(&app.app), sandbox }) == 0) {
        return @truncate(@as(c_uint, @bitCast(api.call("cef_get_exit_code", .{}))));
    }
    api.call("cef_run_message_loop", .{});
    host.flush();
    host.stop();
    api.call("cef_shutdown", .{});
    return 0;
}
