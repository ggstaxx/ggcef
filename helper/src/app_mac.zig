//! Chromium requires NSApp to be an NSApplication that can say whether it is
//! handling an event (CrAppControlProtocol). The helper has no windows.
const std = @import("std");

const Id = ?*anyopaque;
const Imp = *const fn () callconv(.c) void;
extern "c" fn objc_getClass(name: [*:0]const u8) Id;
extern "c" fn objc_getProtocol(name: [*:0]const u8) Id;
extern "c" fn objc_allocateClassPair(super: Id, name: [*:0]const u8, extra: usize) Id;
extern "c" fn objc_registerClassPair(cls: Id) void;
extern "c" fn class_addMethod(cls: Id, sel: Id, imp: Imp, types: [*:0]const u8) bool;
extern "c" fn class_addProtocol(cls: Id, protocol: Id) bool;
extern "c" fn sel_registerName(name: [*:0]const u8) Id;
extern "c" fn objc_msgSend() void;

var handling_send_event = false;

fn isHandling(_: Id, _: Id) callconv(.c) bool {
    return handling_send_event;
}
fn setHandling(_: Id, _: Id, v: bool) callconv(.c) void {
    handling_send_event = v;
}

/// Makes NSApp. Call it after the framework is loaded, which is what defines
/// the protocols, and before cef_initialize.
pub fn init() !void {
    const cls = objc_allocateClassPair(objc_getClass("NSApplication"), "GGCEFApplication", 0) orelse return error.AppClass;
    _ = class_addMethod(cls, sel_registerName("isHandlingSendEvent"), @ptrCast(&isHandling), "B@:");
    _ = class_addMethod(cls, sel_registerName("setHandlingSendEvent:"), @ptrCast(&setHandling), "v@:B");
    for ([_][*:0]const u8{ "CrAppProtocol", "CrAppControlProtocol" }) |name| {
        const p = objc_getProtocol(name) orelse return error.AppProtocol;
        _ = class_addProtocol(cls, p);
    }
    objc_registerClassPair(cls);
    const send: *const fn (Id, Id) callconv(.c) Id = @ptrCast(&objc_msgSend);
    if (send(cls, sel_registerName("sharedApplication")) == null) return error.AppInstance;
}
