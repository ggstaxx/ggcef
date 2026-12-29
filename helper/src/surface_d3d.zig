//! Direct3D 11 textures the host is shown pictures in, and copying CEF's into them.
const std = @import("std");
const c = @import("cef");
const d = @import("d3d");
const link = @import("link.zig");
const Memory = @import("surface_memory.zig").Memory;

const bgra = d.DXGI_FORMAT_B8G8R8A8_UNORM;
const this_process: d.HANDLE = @ptrFromInt(std.math.maxInt(usize));

// Loaded once there is something to copy: Chromium's sandboxed children run
// this library too, and have no business with a GPU.
extern "kernel32" fn LoadLibraryA(name: [*:0]const u8) callconv(.winapi) ?*anyopaque;
extern "kernel32" fn GetProcAddress(lib: *anyopaque, name: [*:0]const u8) callconv(.winapi) ?*anyopaque;
extern "kernel32" fn CreateEventW(security: ?*anyopaque, manual: c_int, set: c_int, name: ?[*:0]const u16) callconv(.winapi) d.HANDLE;
extern "kernel32" fn WaitForSingleObject(h: d.HANDLE, ms: u32) callconv(.winapi) u32;
extern "kernel32" fn CloseHandle(h: d.HANDLE) callconv(.winapi) c_int;
extern "kernel32" fn DuplicateHandle(from: d.HANDLE, h: d.HANDLE, to: d.HANDLE, out: *d.HANDLE, access: u32, inherit: c_int, options: u32) callconv(.winapi) c_int;

fn function(comptime F: type, library: [*:0]const u8, name: [*:0]const u8) !F {
    const lib = LoadLibraryA(library) orelse return error.NoDirect3D;
    return @ptrCast(@alignCast(GetProcAddress(lib, name) orelse return error.NoDirect3D));
}

fn check(hr: d.HRESULT) !void {
    if (hr < 0) {
        std.debug.print("ggcef: Direct3D: {x}\n", .{@as(u32, @bitCast(hr))});
        return error.Direct3D;
    }
}

fn release(o: anytype) void {
    _ = o.*.lpVtbl.*.Release.?(o);
}

/// The interface called name of o, a reference of the caller's.
fn as(comptime name: []const u8, o: anytype) !*@field(d, name) {
    var p: ?*@field(d, name) = null;
    if (o.*.lpVtbl.*.QueryInterface.?(o, &@field(d, "IID_" ++ name), @ptrCast(&p)) < 0) return error.OldDirect3D;
    return p.?;
}

/// A BGRA picture that other processes' GPU work can read.
pub const Texture = struct {
    pub const kind = .d3d;

    width: u32,
    height: u32,
    /// Made when the first picture is copied, for it has to be on the GPU of that.
    on: ?struct { gpu: *d.ID3D11Device5, texture: *d.ID3D11Texture2D, handle: d.HANDLE } = null,

    pub fn create(width: u32, height: u32) !Texture {
        return .{ .width = width, .height = height };
    }

    pub fn destroy(t: *Texture) void {
        const on = t.on orelse return;
        _ = CloseHandle(on.handle);
        release(on.texture);
        t.on = null;
    }

    pub fn share(t: Texture) !link.Handle {
        const same_access = 2;
        var h: d.HANDLE = null;
        if (DuplicateHandle(this_process, (t.on orelse return error.NoTexture).handle, this_process, &h, 0, 0, same_access) == 0) return error.NoHandle;
        return @intFromPtr(h);
    }

    pub fn stride(_: Texture) u32 {
        return 0;
    }

    /// The texture on the GPU given.
    fn of(t: *Texture, gpu: *d.ID3D11Device5) !*d.ID3D11Texture2D {
        if (t.on) |on| {
            if (on.gpu == gpu) return on.texture;
            t.destroy();
        }
        const desc = description(t.width, t.height, d.D3D11_USAGE_DEFAULT, d.D3D11_BIND_SHADER_RESOURCE, 0, d.D3D11_RESOURCE_MISC_SHARED | d.D3D11_RESOURCE_MISC_SHARED_NTHANDLE);
        var texture: ?*d.ID3D11Texture2D = null;
        try check(gpu.lpVtbl.*.CreateTexture2D.?(gpu, &desc, null, @ptrCast(&texture)));
        errdefer release(texture.?);
        const resource = try as("IDXGIResource1", texture.?);
        defer release(resource);
        var handle: d.HANDLE = null;
        try check(resource.lpVtbl.*.CreateSharedHandle.?(resource, null, d.DXGI_SHARED_RESOURCE_READ, null, &handle));
        t.on = .{ .gpu = gpu, .texture = texture.?, .handle = handle };
        return texture.?;
    }
};

fn description(width: u32, height: u32, usage: c_uint, bind: c_uint, cpu: c_uint, misc: c_uint) d.D3D11_TEXTURE2D_DESC {
    return .{
        .Width = width,
        .Height = height,
        .MipLevels = 1,
        .ArraySize = 1,
        .Format = bgra,
        .SampleDesc = .{ .Count = 1, .Quality = 0 },
        .Usage = usage,
        .BindFlags = bind,
        .CPUAccessFlags = cpu,
        .MiscFlags = misc,
    };
}

/// A picture of CEF's, which is there during its paint call: the part of a
/// texture at x, y.
pub const Painted = struct {
    handle: d.HANDLE,
    x: u32 = 0,
    y: u32 = 0,

    pub fn of(info: *const c.cef_accelerated_paint_info_t) Painted {
        const part = info.extra.visible_rect;
        return .{ .handle = @ptrCast(info.shared_texture_handle), .x = @intCast(part.x), .y = @intCast(part.y) };
    }
};

/// Copies textures on the GPU they are on.
pub const Copier = struct {
    gpu: ?Gpu = null, // that of the last picture

    /// Without a GPU, CEF paints in memory by itself.
    pub fn init() ?Copier {
        return .{};
    }

    /// Fills `to`, which is width × height. `from` has been read when this returns.
    pub fn copy(q: *Copier, from: Painted, to: *Texture, width: u32, height: u32) !void {
        const source = try q.open(from);
        defer release(source);
        errdefer q.forget();
        const gpu = &q.gpu.?;
        try gpu.run(source, try to.of(gpu.device), from, width, height);
    }

    /// Does the same for a picture in memory.
    pub fn read(q: *Copier, from: Painted, to: *Memory, width: u32, height: u32) !void {
        const source = try q.open(from);
        defer release(source);
        errdefer q.forget();
        const gpu = &q.gpu.?;
        const staging = try gpu.stagingOf(width, height);
        try gpu.run(source, staging, from, width, height);
        var map: d.D3D11_MAPPED_SUBRESOURCE = undefined;
        try check(gpu.context.lpVtbl.*.Map.?(gpu.context, @ptrCast(staging), 0, d.D3D11_MAP_READ, 0, &map));
        defer gpu.context.lpVtbl.*.Unmap.?(gpu.context, @ptrCast(staging), 0);
        const pixels: [*]const u8 = @ptrCast(map.pData.?);
        for (0..height) |y| @memcpy(to.pixels[y * to.row ..][0 .. width * 4], pixels[y * map.RowPitch ..][0 .. width * 4]);
    }

    /// The device may be lost, and the next picture then needs another.
    fn forget(q: *Copier) void {
        q.gpu.?.deinit();
        q.gpu = null;
    }

    fn open(q: *Copier, from: Painted) !*d.ID3D11Texture2D {
        if (q.gpu) |*gpu| {
            if (gpu.open(from.handle)) |t| return t;
            q.forget(); // Chromium has moved to another
        }
        const Create = *const fn (*const d.GUID, *?*d.IDXGIFactory1) callconv(.winapi) d.HRESULT;
        var factory: ?*d.IDXGIFactory1 = null;
        try check((try function(Create, "dxgi.dll", "CreateDXGIFactory1"))(&d.IID_IDXGIFactory1, &factory));
        defer release(factory.?);
        var i: u32 = 0;
        while (true) : (i += 1) {
            var adapter: ?*d.IDXGIAdapter1 = null;
            if (factory.?.lpVtbl.*.EnumAdapters1.?(factory.?, i, @ptrCast(&adapter)) < 0) return error.NoSuchGpu;
            defer release(adapter.?);
            var gpu = Gpu.init(adapter.?) catch continue;
            if (gpu.open(from.handle)) |t| {
                q.gpu = gpu;
                return t;
            }
            gpu.deinit();
        }
    }
};

const Gpu = struct {
    device: *d.ID3D11Device5,
    context: *d.ID3D11DeviceContext4,
    fence: *d.ID3D11Fence,
    done: d.HANDLE,
    copies: u64 = 0,
    staging: ?*d.ID3D11Texture2D = null,
    staging_width: u32 = 0,
    staging_height: u32 = 0,

    fn init(adapter: *d.IDXGIAdapter1) !Gpu {
        const create = try function(@typeInfo(d.PFN_D3D11_CREATE_DEVICE).optional.child, "d3d11.dll", "D3D11CreateDevice");
        var plain: ?*d.ID3D11Device = null;
        var plain_context: ?*d.ID3D11DeviceContext = null;
        try check(create(@ptrCast(adapter), d.D3D_DRIVER_TYPE_UNKNOWN, null, d.D3D11_CREATE_DEVICE_BGRA_SUPPORT, null, 0, d.D3D11_SDK_VERSION, @ptrCast(&plain), null, @ptrCast(&plain_context)));
        defer release(plain.?);
        defer release(plain_context.?);
        const device = try as("ID3D11Device5", plain.?);
        errdefer release(device);
        const context = try as("ID3D11DeviceContext4", plain_context.?);
        errdefer release(context);
        var fence: ?*d.ID3D11Fence = null;
        try check(device.lpVtbl.*.CreateFence.?(device, 0, d.D3D11_FENCE_FLAG_NONE, &d.IID_ID3D11Fence, @ptrCast(&fence)));
        errdefer release(fence.?);
        const done = CreateEventW(null, 0, 0, null) orelse return error.NoEvent;
        return .{ .device = device, .context = context, .fence = fence.?, .done = done };
    }

    fn deinit(g: *Gpu) void {
        if (g.staging) |s| release(s);
        _ = CloseHandle(g.done);
        release(g.fence);
        release(g.context);
        release(g.device);
    }

    /// Null if it is on another GPU.
    fn open(g: *Gpu, handle: d.HANDLE) ?*d.ID3D11Texture2D {
        var t: ?*d.ID3D11Texture2D = null;
        if (g.device.lpVtbl.*.OpenSharedResource1.?(g.device, handle, &d.IID_ID3D11Texture2D, @ptrCast(&t)) < 0) return null;
        return t;
    }

    fn stagingOf(g: *Gpu, width: u32, height: u32) !*d.ID3D11Texture2D {
        if (g.staging) |s| {
            if (g.staging_width == width and g.staging_height == height) return s;
            release(s);
            g.staging = null;
        }
        const desc = description(width, height, d.D3D11_USAGE_STAGING, 0, d.D3D11_CPU_ACCESS_READ, 0);
        try check(g.device.lpVtbl.*.CreateTexture2D.?(g.device, &desc, null, @ptrCast(&g.staging)));
        g.staging_width = width;
        g.staging_height = height;
        return g.staging.?;
    }

    /// Copies and waits until that is done.
    fn run(g: *Gpu, source: *d.ID3D11Texture2D, to: *d.ID3D11Texture2D, from: Painted, width: u32, height: u32) !void {
        var desc: d.D3D11_TEXTURE2D_DESC = undefined;
        source.lpVtbl.*.GetDesc.?(source, &desc);
        if (desc.Format != bgra or from.x + width > desc.Width or from.y + height > desc.Height) return error.BadSize;
        const box: d.D3D11_BOX = .{ .left = from.x, .top = from.y, .front = 0, .right = from.x + width, .bottom = from.y + height, .back = 1 };
        g.context.lpVtbl.*.CopySubresourceRegion.?(g.context, @ptrCast(to), 0, 0, 0, 0, @ptrCast(source), 0, &box);
        g.copies += 1;
        try check(g.context.lpVtbl.*.Signal.?(g.context, g.fence, g.copies));
        try check(g.fence.lpVtbl.*.SetEventOnCompletion.?(g.fence, g.copies, g.done));
        g.context.lpVtbl.*.Flush.?(g.context);
        if (WaitForSingleObject(g.done, 2000) != 0) return error.SlowGpu;
        try check(g.device.lpVtbl.*.GetDeviceRemovedReason.?(g.device));
    }
};

test "a part of a texture is copied, on the GPU and to memory" {
    const w, const h = .{ 37, 21 };
    var pixels: [w * h * 4]u8 = undefined;
    var prng: std.Random.DefaultPrng = .init(1);
    prng.random().bytes(&pixels);

    // A texture of this device's stands for CEF's.
    const Create = *const fn (*const d.GUID, *?*d.IDXGIFactory1) callconv(.winapi) d.HRESULT;
    var factory: ?*d.IDXGIFactory1 = null;
    try check((try function(Create, "dxgi.dll", "CreateDXGIFactory1"))(&d.IID_IDXGIFactory1, &factory));
    defer release(factory.?);
    var adapter: ?*d.IDXGIAdapter1 = null;
    if (factory.?.lpVtbl.*.EnumAdapters1.?(factory.?, 0, @ptrCast(&adapter)) < 0) return error.SkipZigTest;
    defer release(adapter.?);
    var gpu = try Gpu.init(adapter.?);
    defer gpu.deinit();
    var a = try Texture.create(w, h);
    defer a.destroy();
    const texture = try a.of(gpu.device);
    gpu.context.lpVtbl.*.UpdateSubresource.?(gpu.context, @ptrCast(texture), 0, null, &pixels, w * 4, 0);
    gpu.context.lpVtbl.*.Flush.?(gpu.context);

    var copier = Copier.init().?;
    defer if (copier.gpu != null) copier.forget();
    const x, const y, const pw, const ph = .{ 5, 3, 30, 17 };
    const from: Painted = .{ .handle = a.on.?.handle, .x = x, .y = y };
    var b = try Texture.create(pw, ph);
    defer b.destroy();
    try copier.copy(from, &b, pw, ph);
    var m = try Memory.create(pw, ph);
    defer m.destroy();
    try copier.read(.{ .handle = b.on.?.handle }, &m, pw, ph);
    for (0..ph) |row| try std.testing.expectEqualSlices(u8, pixels[((y + row) * w + x) * 4 ..][0 .. pw * 4], m.pixels[row * m.row ..][0 .. pw * 4]);
    try std.testing.expectError(error.BadSize, copier.copy(.{ .handle = a.on.?.handle, .x = x + 3, .y = y }, &b, pw, ph));
}
