//! CEF's exported functions. They are resolved at run time where a sandbox is
//! entered before CEF is loaded; on Linux CEF has to be linked, for it replaces
//! functions of libc and has thread-local storage of the kind only a linked
//! library is sure to get.
const std = @import("std");
const os = @import("builtin").os.tag;
pub const c = @import("cef");

const names = .{
    "cef_api_hash",
    "cef_execute_process",
    "cef_initialize",
    "cef_get_exit_code",
    "cef_shutdown",
    "cef_run_message_loop",
    "cef_quit_message_loop",
    "cef_post_task",
    "cef_post_delayed_task",
    "cef_task_manager_get",
    "cef_currently_on",
    "cef_browser_host_create_browser",
    "cef_request_context_get_global_context",
    "cef_request_context_create_context",
    "cef_value_create",
    "cef_dictionary_value_create",
    "cef_string_utf8_to_utf16",
    "cef_string_utf16_to_utf8",
    "cef_string_utf16_clear",
    "cef_string_utf8_clear",
    "cef_string_userfree_utf16_free",
    "cef_string_list_alloc",
    "cef_string_list_size",
    "cef_string_list_value",
    "cef_string_list_append",
    "cef_string_list_free",
};

var table: [names.len]*anyopaque = undefined;

pub const LoadError = error{ FrameworkNotFound, MissingSymbol, ApiMismatch };

const win = struct {
    extern "kernel32" fn LoadLibraryA(name: [*:0]const u8) callconv(.winapi) ?*anyopaque;
    extern "kernel32" fn GetProcAddress(lib: *anyopaque, name: [*:0]const u8) callconv(.winapi) ?*anyopaque;
};

pub fn load(path: [*:0]const u8) LoadError!void {
    switch (os) {
        .linux => {},
        .windows => {
            const lib = win.LoadLibraryA(path) orelse return error.FrameworkNotFound;
            inline for (names, 0..) |name, i| table[i] = win.GetProcAddress(lib, name) orelse return error.MissingSymbol;
        },
        else => {
            const lib = std.c.dlopen(path, .{ .LAZY = true, .LOCAL = true, .FIRST = true }) orelse {
                if (std.c.dlerror()) |e| std.debug.print("ggcef: {s}\n", .{e});
                return error.FrameworkNotFound;
            };
            inline for (names, 0..) |name, i| table[i] = std.c.dlsym(lib, name) orelse return error.MissingSymbol;
        },
    }
    // The first call also tells CEF which struct layouts we were built with.
    const got = std.mem.span(call("cef_api_hash", .{ c.CEF_API_VERSION, 0 }));
    if (!std.mem.eql(u8, got, expected_hash)) return error.ApiMismatch;
}

const expected_hash = @field(c, std.fmt.comptimePrint("CEF_API_HASH_{d}", .{c.CEF_API_VERSION}));

fn index(comptime name: []const u8) usize {
    inline for (names, 0..) |n, i| if (comptime std.mem.eql(u8, n, name)) return i;
    @compileError("not in the CEF function table: " ++ name);
}

pub fn call(comptime name: []const u8, args: anytype) @typeInfo(@TypeOf(@field(c, name))).@"fn".return_type.? {
    const F = *const @TypeOf(@field(c, name));
    const f: F = if (os == .linux) @extern(F, .{ .name = name }) else @ptrCast(@alignCast(table[comptime index(name)]));
    return @call(.auto, f, args);
}
