//! The executable of the browser process and, on Linux, of its children.
const std = @import("std");
const api = @import("api.zig");
const browser = @import("browser.zig");
const macos = @import("builtin").os.tag == .macos;

pub fn main(init: std.process.Init.Minimal) !u8 {
    // The standard library looks at the environment the first time it prints,
    // and by then Chromium has taken variables out of it.
    var buffer: [0]u8 = .{};
    _ = std.debug.lockStderr(&buffer);
    std.debug.unlockStderr();

    const argv = init.args.vector;
    const args: api.c.cef_main_args_t = .{ .argc = @intCast(argv.len), .argv = @ptrCast(@constCast(argv.ptr)) };
    if (macos) {
        const paths = @import("paths.zig");
        var buf: paths.Path = undefined;
        try api.load(try paths.frameworks(&buf, "../Frameworks/", paths.framework_lib));
        try @import("app_mac.zig").init();
    } else {
        try api.load("libcef.so");
        const code = api.call("cef_execute_process", .{ &args, null, null });
        if (code >= 0) return @truncate(@as(c_uint, @bitCast(code)));
    }
    return browser.run(argv, &args, null);
}
