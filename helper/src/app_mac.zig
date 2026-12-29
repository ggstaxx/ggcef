//! Chromium requires NSApp to be an NSApplication that can say whether it is
//! handling an event (CrAppControlProtocol). The helper has no windows.
const objc = @import("objc.zig");
const Id = objc.Id;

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
    const cls = objc.objc_allocateClassPair(objc.objc_getClass("NSApplication"), "GGCEFApplication", 0) orelse return error.AppClass;
    _ = objc.class_addMethod(cls, objc.sel_registerName("isHandlingSendEvent"), @ptrCast(&isHandling), "B@:");
    _ = objc.class_addMethod(cls, objc.sel_registerName("setHandlingSendEvent:"), @ptrCast(&setHandling), "v@:B");
    for ([_][*:0]const u8{ "CrAppProtocol", "CrAppControlProtocol" }) |name| {
        const p = objc.objc_getProtocol(name) orelse return error.AppProtocol;
        _ = objc.class_addProtocol(cls, p);
    }
    objc.objc_registerClassPair(cls);
    if (objc.send(Id, cls, "sharedApplication", .{}) == null) return error.AppInstance;
}
