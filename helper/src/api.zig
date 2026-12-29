//! CEF's exported functions, resolved at run time: macOS needs the sandbox
//! entered before the framework is loaded, so it can not be linked.
const std = @import("std");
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
    "cef_currently_on",
    "cef_browser_host_create_browser",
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

pub fn load(path: [*:0]const u8) LoadError!void {
    const lib = std.c.dlopen(path, .{ .LAZY = true, .LOCAL = true, .FIRST = true }) orelse {
        if (std.c.dlerror()) |e| std.debug.print("ggcef: {s}\n", .{e});
        return error.FrameworkNotFound;
    };
    inline for (names, 0..) |name, i| {
        table[i] = std.c.dlsym(lib, name) orelse return error.MissingSymbol;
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
    const f: *const @TypeOf(@field(c, name)) = @ptrCast(@alignCast(table[comptime index(name)]));
    return @call(.auto, f, args);
}
