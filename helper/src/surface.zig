//! Pictures the host is shown, in memory or on the GPU, of which it is given handles.
const os = @import("builtin").os.tag;
const link = @import("link.zig");
const Memory = @import("surface_memory.zig").Memory;

/// What a frame message says its surface is.
pub const Kind = enum(u32) { iosurface = 1, memory = 2, d3d = 3, dmabuf = 4 };

/// The platform's textures. `Copier` fills one from a `Painted`, a picture of
/// CEF's on the GPU that is only there during its paint call; its init is null
/// where CEF is to paint in memory.
const gpu = switch (os) {
    .macos => @import("surface_mac.zig"),
    .windows => @import("surface_d3d.zig"),
    else => @import("surface_vulkan.zig"),
};
pub const Painted = gpu.Painted;
pub const Copier = gpu.Copier;

/// What pictures are in that the host reads, or that CEF painted in memory.
pub const in_memory: Kind = if (os == .macos) .iosurface else .memory;
/// What pictures are in that the GPU alone reads.
pub const on_gpu: Kind = gpu.Texture.kind;

/// A BGRA picture that the host can be given with `share`.
pub const Surface = if (os == .macos) gpu.Texture else union(enum) {
    memory: Memory,
    texture: gpu.Texture,

    pub fn create(k: Kind, width: u32, height: u32) !@This() {
        return if (k == .memory) .{ .memory = try .create(width, height) } else .{ .texture = try .create(width, height) };
    }

    pub fn destroy(s: *@This()) void {
        switch (s.*) {
            inline else => |*p| p.destroy(),
        }
    }

    /// A handle that stands for the surface. The caller owns it.
    pub fn share(s: @This()) !link.Handle {
        return switch (s) {
            inline else => |p| p.share(),
        };
    }

    /// The bytes from one row to the next, for a host that can not ask.
    pub fn stride(s: @This()) u32 {
        return switch (s) {
            inline else => |p| p.stride(),
        };
    }

    /// Fills the surface, which is width × height, from packed pixels.
    pub fn write(s: *@This(), pixels: [*]const u8, width: usize, height: usize) !void {
        return s.memory.write(pixels, width, height);
    }

    /// Fills it from a picture of CEF's.
    pub fn fill(s: *@This(), copier: *Copier, from: Painted, width: u32, height: u32) !void {
        return switch (s.*) {
            .memory => |*m| copier.read(from, m, width, height),
            .texture => |*t| copier.copy(from, t, width, height),
        };
    }
};

/// Whether the host takes the handle by the value in the frame message.
pub const handle_in_message = os == .windows;

test {
    _ = gpu;
    if (os != .macos) _ = @import("surface_memory.zig");
}
