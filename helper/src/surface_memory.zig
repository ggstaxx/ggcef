//! Pictures in plain memory that the host maps too.
const std = @import("std");
const c = @import("cef");
const link = @import("link.zig");
const windows = @import("builtin").os.tag == .windows;

const win = struct {
    extern "kernel32" fn CreateFileMappingW(file: usize, security: ?*anyopaque, protect: u32, high: u32, low: u32, name: ?[*:0]const u16) callconv(.winapi) usize;
    extern "kernel32" fn MapViewOfFile(mapping: usize, access: u32, high: u32, low: u32, len: usize) callconv(.winapi) ?[*]u8;
    extern "kernel32" fn UnmapViewOfFile(p: [*]const u8) callconv(.winapi) c_int;
    extern "kernel32" fn DuplicateHandle(from: usize, h: usize, to: usize, out: *usize, access: u32, inherit: c_int, options: u32) callconv(.winapi) c_int;
    const no_file = std.math.maxInt(usize);
    const this_process = std.math.maxInt(usize);
    const page_readwrite = 4;
    const map_write = 2;
    const map_read = 4;
};

const linux = struct {
    extern "c" fn memfd_create(name: [*:0]const u8, flags: c_uint) c_int;
    const cloexec = 1;
    const allow_sealing = 2;
    const add_seals = 1033;
    /// Against further seals, shrinking and growing: the host may read all of
    /// what it maps for as long as it likes.
    const seals = 1 | 2 | 4;
};

/// A BGRA picture that other processes can be given.
pub const Surface = struct {
    pub const kind = .memory;

    handle: link.Handle,
    pixels: []align(4096) u8,
    row: u32,

    pub fn create(width: u32, height: u32) !Surface {
        const row = width * 4;
        const len = @as(usize, row) * height;
        if (windows) {
            const h = win.CreateFileMappingW(win.no_file, null, win.page_readwrite, @truncate(len >> 32), @truncate(len), null);
            if (h == 0) return error.NoMemory;
            errdefer link.release(h);
            const p = win.MapViewOfFile(h, win.map_write, 0, 0, len) orelse return error.NoMemory;
            return .{ .handle = h, .pixels = @alignCast(p[0..len]), .row = row };
        }
        const fd = linux.memfd_create("ggcef", linux.cloexec | linux.allow_sealing);
        if (fd < 0) return error.NoMemory;
        errdefer link.release(fd);
        if (std.c.ftruncate(fd, @intCast(len)) != 0) return error.NoMemory;
        if (std.c.fcntl(fd, linux.add_seals, @as(c_int, linux.seals)) != 0) return error.NoMemory;
        const p = std.c.mmap(null, len, .{ .READ = true, .WRITE = true }, .{ .TYPE = .SHARED }, fd, 0);
        if (p == std.c.MAP_FAILED) return error.NoMemory;
        return .{ .handle = fd, .pixels = @as([*]align(4096) u8, @ptrCast(@alignCast(p)))[0..len], .row = row };
    }

    pub fn destroy(s: Surface) void {
        if (windows) _ = win.UnmapViewOfFile(s.pixels.ptr) else _ = std.c.munmap(s.pixels.ptr, s.pixels.len);
        link.release(s.handle);
    }

    /// A handle of its own that stands for the surface. The caller owns it.
    pub fn share(s: Surface) !link.Handle {
        if (windows) {
            var h: usize = 0;
            if (win.DuplicateHandle(win.this_process, s.handle, win.this_process, &h, win.map_read, 0, 0) == 0) return error.NoHandle;
            return h;
        }
        const fd = std.c.fcntl(s.handle, std.c.F.DUPFD_CLOEXEC, @as(c_int, 3));
        return if (fd < 0) error.NoHandle else fd;
    }

    pub fn stride(s: Surface) u32 {
        return s.row;
    }

    /// Fills the surface, which is width × height, from packed pixels.
    pub fn write(s: Surface, pixels: [*]const u8, width: usize, height: usize) !void {
        @memcpy(s.pixels, pixels[0 .. width * height * 4]);
    }
};

pub const Painted = struct {
    pub fn of(_: *const c.cef_accelerated_paint_info_t) Painted {
        return .{};
    }
};

/// There is none: CEF paints in memory.
pub const Copier = struct {
    pub fn init() ?Copier {
        return null;
    }
    pub fn copy(_: Copier, _: Painted, _: *Surface, _: usize, _: usize) !void {
        return error.NoGpu;
    }
};

test "what is written is in the memory shared" {
    const w, const h = .{ 37, 21 };
    var pixels: [w * h * 4]u8 = undefined;
    var prng: std.Random.DefaultPrng = .init(1);
    prng.random().bytes(&pixels);
    const s = try Surface.create(w, h);
    defer s.destroy();
    try s.write(&pixels, w, h);
    const shared = try s.share();
    defer link.release(shared);
    if (windows) {
        const p = win.MapViewOfFile(shared, win.map_read, 0, 0, pixels.len) orelse return error.NoMemory;
        defer _ = win.UnmapViewOfFile(p);
        try std.testing.expectEqualSlices(u8, &pixels, p[0..pixels.len]);
        return;
    }
    const p = std.c.mmap(null, pixels.len, .{ .READ = true }, .{ .TYPE = .SHARED }, shared, 0);
    try std.testing.expect(p != std.c.MAP_FAILED);
    defer _ = std.c.munmap(@alignCast(p), pixels.len);
    try std.testing.expectEqualSlices(u8, &pixels, @as([*]const u8, @ptrCast(p))[0..pixels.len]);
    try std.testing.expect(std.c.ftruncate(shared, 1) != 0); // sealed
}
