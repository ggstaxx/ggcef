//! cef_string_t (UTF-16) to and from UTF-8.
const std = @import("std");
const api = @import("api.zig");
const c = api.c;

/// An owned cef_string_t; free it with `clear`.
pub fn from(utf8: []const u8) c.cef_string_t {
    var out: c.cef_string_t = std.mem.zeroes(c.cef_string_t);
    _ = api.call("cef_string_utf8_to_utf16", .{ utf8.ptr, utf8.len, &out });
    return out;
}

pub fn clear(s: *c.cef_string_t) void {
    api.call("cef_string_utf16_clear", .{s});
}

/// Copies s as UTF-8. A null string is empty.
pub fn toUtf8(gpa: std.mem.Allocator, s: ?*const c.cef_string_t) ![]u8 {
    const src = s orelse return gpa.alloc(u8, 0);
    if (src.length == 0) return gpa.alloc(u8, 0);
    var tmp: c.cef_string_utf8_t = std.mem.zeroes(c.cef_string_utf8_t);
    defer api.call("cef_string_utf8_clear", .{&tmp});
    _ = api.call("cef_string_utf16_to_utf8", .{ src.str, src.length, &tmp });
    return gpa.dupe(u8, tmp.str[0..tmp.length]);
}
