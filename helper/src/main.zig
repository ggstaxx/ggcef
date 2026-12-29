//! The browser process: one host on a socket, any number of off-screen views.
const std = @import("std");
const api = @import("api.zig");
const app_mac = @import("app_mac.zig");
const mach = @import("mach.zig");
const paths = @import("paths.zig");
const ref = @import("ref.zig");
const str = @import("str.zig");
const Host = @import("host.zig").Host;
const c = api.c;

extern "c" fn unsetenv(name: [*:0]const u8) c_int;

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

pub fn main(init: std.process.Init) !u8 {
    const argv = init.minimal.args.vector;
    const env = std.c.getenv("GGCEF_FD") orelse {
        std.debug.print("ggcef is started by its host, over GGCEF_FD\n", .{});
        return 2;
    };
    const fd = try std.fmt.parseInt(c_int, std.mem.span(env), 10);
    _ = unsetenv("GGCEF_FD");
    const ports = try mach.connect(std.c.getenv("GGCEF_PORT") orelse return error.NoHostPort);
    _ = unsetenv("GGCEF_PORT");
    // Chromium's children must not hold the socket open past our death.
    if (std.c.fcntl(fd, std.c.F.SETFD, @as(c_int, std.c.FD_CLOEXEC)) < 0) return error.BadSocket;

    var buf: paths.Path = undefined;
    try api.load(try paths.frameworks(&buf, "../Frameworks/", paths.framework_lib));
    try app_mac.init();
    host = .init(std.heap.c_allocator, fd, ports);
    app.init();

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

    const args: c.cef_main_args_t = .{ .argc = @intCast(argv.len), .argv = @ptrCast(@constCast(argv.ptr)) };
    if (api.call("cef_initialize", .{ &args, &settings, ref.retain(&app.app), null }) == 0) {
        return @truncate(@as(c_uint, @bitCast(api.call("cef_get_exit_code", .{}))));
    }
    api.call("cef_run_message_loop", .{});
    host.flush();
    api.call("cef_shutdown", .{});
    return 0;
}
