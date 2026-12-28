//! The executable of Chromium's renderer, GPU and utility processes.
const std = @import("std");
const api = @import("api.zig");
const paths = @import("paths.zig");

pub fn main(init: std.process.Init.Minimal) !u8 {
    const argv = init.args.vector;
    var buf: paths.Path = undefined;
    // Chromium's own launcher passes the sandbox's parameters on the command
    // line; without them this does nothing.
    const lib = std.c.dlopen(try paths.frameworks(&buf, "../../../", paths.sandbox_lib), .{ .LAZY = true, .LOCAL = true }) orelse return error.SandboxNotFound;
    const enter: *const fn (c_int, [*]const [*:0]const u8) callconv(.c) ?*anyopaque =
        @ptrCast(@alignCast(std.c.dlsym(lib, "cef_sandbox_initialize") orelse return error.SandboxNotFound));
    const leave: *const fn (?*anyopaque) callconv(.c) void =
        @ptrCast(@alignCast(std.c.dlsym(lib, "cef_sandbox_destroy") orelse return error.SandboxNotFound));
    const sandbox = enter(@intCast(argv.len), @ptrCast(argv.ptr)) orelse return error.SandboxFailed;
    defer leave(sandbox);

    try api.load(try paths.frameworks(&buf, "../../../", paths.framework_lib));
    const args: api.c.cef_main_args_t = .{ .argc = @intCast(argv.len), .argv = @ptrCast(@constCast(argv.ptr)) };
    const code = api.call("cef_execute_process", .{ &args, null, null });
    return @truncate(@as(c_uint, @bitCast(code)));
}
