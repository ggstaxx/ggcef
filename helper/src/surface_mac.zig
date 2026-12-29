//! IOSurfaces the host is shown pictures in, and copying CEF's into them.
const std = @import("std");
const objc = @import("objc.zig");
const Id = objc.Id;

const Kind = @import("surface.zig").Kind;
const Port = @import("link_mac.zig").Handle;
const c = @import("cef");

pub const Ref = *opaque {};
extern "c" fn IOSurfaceCreate(properties: Id) ?Ref;
extern "c" fn IOSurfaceLock(s: Ref, options: u32, seed: ?*u32) c_int;
extern "c" fn IOSurfaceUnlock(s: Ref, options: u32, seed: ?*u32) c_int;
extern "c" fn IOSurfaceGetBaseAddress(s: Ref) ?[*]u8;
extern "c" fn IOSurfaceGetBytesPerRow(s: Ref) usize;
extern "c" fn IOSurfaceGetWidth(s: Ref) usize;
extern "c" fn IOSurfaceGetHeight(s: Ref) usize;
extern "c" fn IOSurfaceCreateMachPort(s: Ref) Port;
extern "c" const kIOSurfaceWidth: Id;
extern "c" const kIOSurfaceHeight: Id;
extern "c" const kIOSurfaceBytesPerElement: Id;
extern "c" const kIOSurfacePixelFormat: Id;
extern "c" fn CFRelease(o: *const anyopaque) void;
extern "c" fn CFNumberCreate(allocator: Id, kind: isize, value: *const i32) Id;
extern "c" fn CFDictionaryCreate(allocator: Id, keys: [*]const Id, values: [*]const Id, n: isize, key_callbacks: *const anyopaque, value_callbacks: *const anyopaque) Id;
extern "c" const kCFTypeDictionaryKeyCallBacks: anyopaque;
extern "c" const kCFTypeDictionaryValueCallBacks: anyopaque;
extern "c" fn MTLCreateSystemDefaultDevice() Id;

const bgra_fourcc = 0x42475241;
const mtl_bgra8 = 80; // MTLPixelFormatBGRA8Unorm
const mtl_completed = 4; // MTLCommandBufferStatusCompleted

/// A BGRA picture that other processes can be given.
pub const Texture = struct {
    pub const kind = .iosurface;
    ref: Ref,
    texture: Id = null, // made when the GPU first copies into it

    pub fn create(_: Kind, width: u32, height: u32) !Texture {
        const keys = [_]Id{ kIOSurfaceWidth, kIOSurfaceHeight, kIOSurfaceBytesPerElement, kIOSurfacePixelFormat };
        var values: [keys.len]Id = undefined;
        for ([_]u32{ width, height, 4, bgra_fourcc }, &values) |v, *n| n.* = CFNumberCreate(null, 3, &@bitCast(v)); // kCFNumberSInt32Type
        defer for (values) |n| CFRelease(n.?);
        const properties = CFDictionaryCreate(null, &keys, &values, keys.len, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
        defer CFRelease(properties.?);
        return .{ .ref = IOSurfaceCreate(properties) orelse return error.NoSurface };
    }

    pub fn destroy(s: *Texture) void {
        objc.objc_release(s.texture);
        CFRelease(s.ref);
    }

    /// A send right that stands for the surface. The caller owns it.
    pub fn share(s: Texture) !Port {
        const p = IOSurfaceCreateMachPort(s.ref);
        return if (p == 0) error.NoPort else p;
    }

    /// The bytes from one row to the next, for a host that can not ask.
    pub fn stride(_: Texture) u32 {
        return 0;
    }

    /// Fills it from a picture of CEF's.
    pub fn fill(s: *Texture, copier: *Copier, from: Painted, width: u32, height: u32) !void {
        return copier.copy(from, s, width, height);
    }

    /// Fills the surface, which is width × height, from packed pixels.
    pub fn write(s: Texture, pixels: [*]const u8, width: usize, height: usize) !void {
        if (IOSurfaceLock(s.ref, 0, null) != 0) return error.LockFailed;
        defer _ = IOSurfaceUnlock(s.ref, 0, null);
        const to = IOSurfaceGetBaseAddress(s.ref) orelse return error.LockFailed;
        const row = IOSurfaceGetBytesPerRow(s.ref);
        for (0..height) |y| @memcpy(to[y * row ..][0 .. width * 4], pixels[y * width * 4 ..][0 .. width * 4]);
    }
};

const Origin = extern struct { x: usize = 0, y: usize = 0, z: usize = 0 };
const Size = extern struct { width: usize, height: usize, depth: usize = 1 };

/// A picture of CEF's, which is there during its paint call: the part of a
/// surface at x, y.
pub const Painted = struct {
    ref: Ref,
    x: usize = 0,
    y: usize = 0,

    pub fn of(info: *const c.cef_accelerated_paint_info_t) Painted {
        const part = info.extra.visible_rect;
        return .{ .ref = @ptrCast(info.shared_texture_io_surface.?), .x = @intCast(part.x), .y = @intCast(part.y) };
    }
};

/// Copies surfaces on the GPU.
pub const Copier = struct {
    device: Id,
    queue: Id,

    /// Null where there is no GPU.
    pub fn init() ?Copier {
        const device = MTLCreateSystemDefaultDevice() orelse return null;
        const queue = objc.send(Id, device, "newCommandQueue", .{}) orelse return null;
        return .{ .device = device, .queue = queue };
    }

    fn texture(q: Copier, s: Ref) !Id {
        const desc = objc.send(Id, objc.objc_getClass("MTLTextureDescriptor"), "texture2DDescriptorWithPixelFormat:width:height:mipmapped:", .{
            @as(usize, mtl_bgra8), IOSurfaceGetWidth(s), IOSurfaceGetHeight(s), false,
        });
        return objc.send(Id, q.device, "newTextureWithDescriptor:iosurface:plane:", .{ desc, @as(Id, s), @as(usize, 0) }) orelse error.NoTexture;
    }

    /// Fills `to`, which is width × height. `from` has been read when this returns.
    pub fn copy(q: Copier, from: Painted, to: *Texture, width: usize, height: usize) !void {
        const pool = objc.objc_autoreleasePoolPush();
        defer objc.objc_autoreleasePoolPop(pool);
        if (from.x + width > IOSurfaceGetWidth(from.ref) or from.y + height > IOSurfaceGetHeight(from.ref)) return error.BadSize;
        if (to.texture == null) to.texture = try q.texture(to.ref);
        const source = try q.texture(from.ref);
        defer objc.objc_release(source);
        const commands = objc.send(Id, q.queue, "commandBuffer", .{});
        const blit = objc.send(Id, commands, "blitCommandEncoder", .{}) orelse return error.NoEncoder;
        objc.send(void, blit, "copyFromTexture:sourceSlice:sourceLevel:sourceOrigin:sourceSize:toTexture:destinationSlice:destinationLevel:destinationOrigin:", .{
            source,     @as(usize, 0), @as(usize, 0), Origin{ .x = from.x, .y = from.y }, Size{ .width = width, .height = height },
            to.texture, @as(usize, 0), @as(usize, 0), Origin{},
        });
        objc.send(void, blit, "endEncoding", .{});
        objc.send(void, commands, "commit", .{});
        objc.send(void, commands, "waitUntilCompleted", .{});
        if (objc.send(usize, commands, "status", .{}) != mtl_completed) return error.CopyFailed;
    }
};

test "a surface holds what is written, and the GPU copies a part of it" {
    const w, const h = .{ 37, 21 }; // rows that need padding
    var pixels: [w * h * 4]u8 = undefined;
    var prng: std.Random.DefaultPrng = .init(1);
    prng.random().bytes(&pixels);
    var a = try Texture.create(.iosurface, w, h);
    defer a.destroy();
    try a.write(&pixels, w, h);

    const copier = Copier.init() orelse return error.SkipZigTest;
    const x, const y, const pw, const ph = .{ 5, 3, 30, 17 };
    var b = try Texture.create(.iosurface, pw, ph);
    defer b.destroy();
    try copier.copy(.{ .ref = a.ref, .x = x, .y = y }, &b, pw, ph);
    try std.testing.expectError(error.BadSize, copier.copy(.{ .ref = a.ref, .x = x + 3, .y = y }, &b, pw, ph));

    try std.testing.expectEqual(0, IOSurfaceLock(b.ref, 1, null));
    defer _ = IOSurfaceUnlock(b.ref, 1, null);
    const got = IOSurfaceGetBaseAddress(b.ref).?;
    const stride = IOSurfaceGetBytesPerRow(b.ref);
    for (0..ph) |row| try std.testing.expectEqualSlices(u8, pixels[((y + row) * w + x) * 4 ..][0 .. pw * 4], got[row * stride ..][0 .. pw * 4]);
}
