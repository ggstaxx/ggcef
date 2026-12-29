//! ggcef.dll, the program of ggcef.exe. That is CEF's bootstrap.exe renamed: it
//! makes the sandbox of Chromium's children, which only code built with
//! Chromium's own compiler can, and runs the DLL of its own name in each process.
const std = @import("std");
const api = @import("api.zig");
const browser = @import("browser.zig");
const c = api.c;

extern "kernel32" fn GetCommandLineW() callconv(.winapi) [*:0]const u16;
extern "shell32" fn CommandLineToArgvW(line: [*:0]const u16, n: *c_int) callconv(.winapi) ?[*]const [*:0]const u16;

export fn RunWinMain(instance: c.HINSTANCE, _: [*:0]const u16, _: c_int, sandbox: ?*anyopaque, _: ?*anyopaque) callconv(.c) c_int {
    return run(instance, sandbox) catch |e| {
        std.debug.print("ggcef: {t}\n", .{e});
        return 1;
    };
}

fn run(instance: c.HINSTANCE, sandbox: ?*anyopaque) !c_int {
    try api.load("libcef.dll");
    const args: c.cef_main_args_t = .{ .instance = instance };
    const code = api.call("cef_execute_process", .{ &args, null, sandbox });
    if (code >= 0) return code;

    var arena: std.heap.ArenaAllocator = .init(std.heap.c_allocator);
    defer arena.deinit();
    var n: c_int = 0;
    const wide = CommandLineToArgvW(GetCommandLineW(), &n) orelse return error.BadArguments;
    const argv = try arena.allocator().alloc([*:0]const u8, @intCast(n));
    for (argv, wide[0..argv.len]) |*to, from| to.* = try std.unicode.wtf16LeToWtf8AllocZ(arena.allocator(), std.mem.span(from));
    return try browser.run(argv, &args, sandbox);
}
