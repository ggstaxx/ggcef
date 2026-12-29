//! The little of the Objective-C runtime the helper needs.
pub const Id = ?*anyopaque;
pub const Imp = *const fn () callconv(.c) void;

pub extern "c" fn objc_getClass(name: [*:0]const u8) Id;
pub extern "c" fn objc_getProtocol(name: [*:0]const u8) Id;
pub extern "c" fn objc_allocateClassPair(super: Id, name: [*:0]const u8, extra: usize) Id;
pub extern "c" fn objc_registerClassPair(cls: Id) void;
pub extern "c" fn objc_autoreleasePoolPush() Id;
pub extern "c" fn objc_autoreleasePoolPop(pool: Id) void;
pub extern "c" fn objc_release(obj: Id) void;
pub extern "c" fn class_addMethod(cls: Id, sel: Id, imp: Imp, types: [*:0]const u8) bool;
pub extern "c" fn class_addProtocol(cls: Id, protocol: Id) bool;
pub extern "c" fn sel_registerName(name: [*:0]const u8) Id;
extern "c" fn objc_msgSend() void;

/// Sends `name` to obj. The arguments must have the exact types of the method.
pub fn send(comptime R: type, obj: Id, comptime name: [:0]const u8, args: anytype) R {
    const s = sel_registerName(name);
    const f = @typeInfo(@TypeOf(args)).@"struct".field_types;
    const call: *const anyopaque = @ptrCast(&objc_msgSend);
    return switch (f.len) {
        0 => @as(*const fn (Id, Id) callconv(.c) R, @ptrCast(@alignCast(call)))(obj, s),
        1 => @as(*const fn (Id, Id, f[0]) callconv(.c) R, @ptrCast(@alignCast(call)))(obj, s, args[0]),
        3 => @as(*const fn (Id, Id, f[0], f[1], f[2]) callconv(.c) R, @ptrCast(@alignCast(call)))(obj, s, args[0], args[1], args[2]),
        4 => @as(*const fn (Id, Id, f[0], f[1], f[2], f[3]) callconv(.c) R, @ptrCast(@alignCast(call)))(obj, s, args[0], args[1], args[2], args[3]),
        9 => @as(*const fn (Id, Id, f[0], f[1], f[2], f[3], f[4], f[5], f[6], f[7], f[8]) callconv(.c) R, @ptrCast(@alignCast(call)))(obj, s, args[0], args[1], args[2], args[3], args[4], args[5], args[6], args[7], args[8]),
        else => @compileError("add this arity"),
    };
}
