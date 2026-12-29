//! DMA-BUFs the host is shown pictures in, and copying CEF's into them.
const std = @import("std");
const c = @import("cef");
const v = @import("vulkan");
const link = @import("link.zig");
const Memory = @import("surface_memory.zig").Memory;

const bgra = v.VK_FORMAT_B8G8R8A8_UNORM;
const dma_buf = v.VK_EXTERNAL_MEMORY_HANDLE_TYPE_DMA_BUF_BIT_EXT;
const linear: u64 = 0; // DRM_FORMAT_MOD_LINEAR, which every GPU reads

const extensions = [_][*:0]const u8{
    "VK_KHR_external_memory_fd",
    "VK_EXT_external_memory_dma_buf",
    "VK_EXT_image_drm_format_modifier",
    "VK_KHR_image_format_list", // which that one needs
    "VK_EXT_queue_family_foreign",
};

const names = [_][:0]const u8{
    "vkEnumeratePhysicalDevices",          "vkEnumerateDeviceExtensionProperties",     "vkGetPhysicalDeviceProperties",
    "vkGetPhysicalDeviceMemoryProperties", "vkGetPhysicalDeviceQueueFamilyProperties", "vkGetPhysicalDeviceFormatProperties2",
    "vkCreateDevice",                      "vkDestroyDevice",                          "vkGetDeviceQueue",
    "vkCreateCommandPool",                 "vkDestroyCommandPool",                     "vkAllocateCommandBuffers",
    "vkBeginCommandBuffer",                "vkEndCommandBuffer",                       "vkCmdPipelineBarrier",
    "vkCmdCopyImage",                      "vkCmdCopyImageToBuffer",                   "vkQueueSubmit",
    "vkCreateFence",                       "vkDestroyFence",                           "vkWaitForFences",
    "vkResetFences",                       "vkDeviceWaitIdle",                         "vkCreateImage",
    "vkDestroyImage",                      "vkGetImageMemoryRequirements",             "vkGetImageSubresourceLayout",
    "vkCreateBuffer",                      "vkDestroyBuffer",                          "vkGetBufferMemoryRequirements",
    "vkAllocateMemory",                    "vkFreeMemory",                             "vkBindImageMemory",
    "vkBindBufferMemory",                  "vkMapMemory",                              "vkGetMemoryFdKHR",
    "vkGetMemoryFdPropertiesKHR",
};
var table: [names.len]*const anyopaque = undefined;

fn Pfn(comptime name: []const u8) type {
    return @typeInfo(@field(v, "PFN_" ++ name)).optional.child;
}

fn call(comptime name: [:0]const u8, args: anytype) @typeInfo(@typeInfo(Pfn(name)).pointer.child).@"fn".return_type.? {
    const i = comptime for (names, 0..) |n, i| {
        if (std.mem.eql(u8, n, name)) break i;
    } else @compileError(name ++ " is not loaded");
    return @call(.auto, @as(Pfn(name), @ptrCast(@alignCast(table[i]))), args);
}

fn check(r: v.VkResult) !void {
    if (r != v.VK_SUCCESS) {
        std.debug.print("ggcef: Vulkan: {d}\n", .{r});
        return error.Vulkan;
    }
}

/// A BGRA picture that other processes' GPU work can read, in one linear plane
/// from the beginning of a DMA-BUF.
pub const Texture = struct {
    pub const kind = .dmabuf;

    width: u32,
    height: u32,
    /// Made when the first picture is copied, for it has to be on the GPU of that.
    on: ?struct { device: v.VkDevice, image: Image, row: u32, fd: c_int } = null,

    pub fn create(width: u32, height: u32) !Texture {
        return .{ .width = width, .height = height };
    }

    pub fn destroy(t: *Texture) void {
        const on = t.on orelse return;
        on.image.destroy(on.device);
        link.release(on.fd);
        t.on = null;
    }

    pub fn share(t: Texture) !link.Handle {
        const fd = std.c.fcntl((t.on orelse return error.NoTexture).fd, std.c.F.DUPFD_CLOEXEC, @as(c_int, 3));
        return if (fd < 0) error.NoHandle else fd;
    }

    pub fn stride(t: Texture) u32 {
        return if (t.on) |on| on.row else 0;
    }

    /// The image on the GPU given.
    fn of(t: *Texture, g: *Gpu) !v.VkImage {
        if (t.on) |on| return on.image.image;
        const modifiers: v.VkImageDrmFormatModifierListCreateInfoEXT = .{
            .sType = v.VK_STRUCTURE_TYPE_IMAGE_DRM_FORMAT_MODIFIER_LIST_CREATE_INFO_EXT,
            .drmFormatModifierCount = 1,
            .pDrmFormatModifiers = &linear,
        };
        const image = try g.image(&modifiers, t.width, t.height, v.VK_IMAGE_USAGE_TRANSFER_DST_BIT, null);
        errdefer image.destroy(g.device);
        var layout: v.VkSubresourceLayout = undefined;
        const plane: v.VkImageSubresource = .{ .aspectMask = v.VK_IMAGE_ASPECT_MEMORY_PLANE_0_BIT_EXT };
        call("vkGetImageSubresourceLayout", .{ g.device, image.image, &plane, &layout });
        if (layout.offset != 0) return error.OddLayout;
        const get: v.VkMemoryGetFdInfoKHR = .{ .sType = v.VK_STRUCTURE_TYPE_MEMORY_GET_FD_INFO_KHR, .memory = image.memory, .handleType = dma_buf };
        var fd: c_int = -1;
        try check(call("vkGetMemoryFdKHR", .{ g.device, &get, &fd }));
        t.on = .{ .device = g.device, .image = image, .row = @intCast(layout.rowPitch), .fd = fd };
        return image.image;
    }
};

const Image = struct {
    image: v.VkImage,
    memory: v.VkDeviceMemory,

    fn destroy(i: Image, device: v.VkDevice) void {
        call("vkDestroyImage", .{ device, i.image, null });
        call("vkFreeMemory", .{ device, i.memory, null });
    }
};

/// A picture of CEF's, which is there during its paint call: the part of a
/// DMA-BUF at x, y.
pub const Painted = struct {
    fd: c_int,
    modifier: u64,
    planes: [4]v.VkSubresourceLayout = std.mem.zeroes([4]v.VkSubresourceLayout),
    plane_count: u32,
    width: u32, // of all of it
    height: u32,
    x: u32 = 0,
    y: u32 = 0,

    pub fn of(info: *const c.cef_accelerated_paint_info_t) Painted {
        const part = info.extra.visible_rect;
        var p: Painted = .{
            .fd = info.planes[0].fd,
            .modifier = info.modifier,
            .plane_count = @intCast(info.plane_count),
            .width = @intCast(info.extra.coded_size.width),
            .height = @intCast(info.extra.coded_size.height),
            .x = @intCast(part.x),
            .y = @intCast(part.y),
        };
        for (p.planes[0..p.plane_count], info.planes[0..p.plane_count]) |*to, from| to.* = .{ .offset = from.offset, .rowPitch = from.stride };
        return p;
    }
};

/// Copies pictures on the GPU they are on.
pub const Copier = struct {
    gpus: [8]Gpu = undefined,
    count: usize = 0,

    /// Null where no GPU takes and gives DMA-BUFs. One in software would only
    /// make the copy slower that CEF makes by itself, so it is for tests alone.
    pub fn init() ?Copier {
        return find(std.c.getenv("GGCEF_SOFTWARE_TEXTURES") != null) catch null;
    }

    fn find(in_software: bool) !Copier {
        const lib = std.c.dlopen("libvulkan.so.1", .{ .LAZY = true }) orelse return error.NoVulkan;
        const get: Pfn("vkGetInstanceProcAddr") = @ptrCast(@alignCast(std.c.dlsym(lib, "vkGetInstanceProcAddr") orelse return error.NoVulkan));
        const create: Pfn("vkCreateInstance") = @ptrCast(get(null, "vkCreateInstance") orelse return error.NoVulkan);
        const app: v.VkApplicationInfo = .{ .sType = v.VK_STRUCTURE_TYPE_APPLICATION_INFO, .apiVersion = v.VK_API_VERSION_1_1 };
        var instance: v.VkInstance = null;
        if (create(&.{ .sType = v.VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO, .pApplicationInfo = &app }, null, &instance) != v.VK_SUCCESS) return error.NoVulkan;
        for (names, &table) |name, *f| f.* = @ptrCast(get(instance, name) orelse return error.NoVulkan);

        var devices: [8]v.VkPhysicalDevice = undefined;
        var n: u32 = devices.len;
        if (call("vkEnumeratePhysicalDevices", .{ instance, &n, &devices }) < 0) return error.NoVulkan;
        var q: Copier = .{};
        for (devices[0..n]) |d| {
            var properties: v.VkPhysicalDeviceProperties = undefined;
            call("vkGetPhysicalDeviceProperties", .{ d, &properties });
            if ((properties.deviceType == v.VK_PHYSICAL_DEVICE_TYPE_CPU) != in_software or properties.apiVersion < v.VK_API_VERSION_1_1) continue;
            q.gpus[q.count] = Gpu.init(d) catch continue;
            q.gpus[q.count].software = in_software;
            q.count += 1;
        }
        return if (q.count == 0) error.NoGpu else q;
    }

    fn forget(q: *Copier, i: usize) void {
        q.gpus[i].deinit();
        q.count -= 1;
        std.mem.copyForwards(Gpu, q.gpus[i..q.count], q.gpus[i + 1 .. q.count + 1]);
    }

    /// Fills `to`, which is width × height. `from` has been read when this returns.
    pub fn copy(q: *Copier, from: Painted, to: *Texture, width: u32, height: u32) !void {
        const g, const source = try q.open(from, width, height);
        defer source.destroy(g.device);
        if (to.on) |on| if (on.device != g.device) to.destroy();
        const image = try to.of(g);
        try g.begin(source.image);
        call("vkCmdPipelineBarrier", .{
            g.commands,                                                                                                                                                                    v.VK_PIPELINE_STAGE_TOP_OF_PIPE_BIT, v.VK_PIPELINE_STAGE_TRANSFER_BIT, 0, 0, null, 0, null, 1,
            &barrier(image, 0, v.VK_ACCESS_TRANSFER_WRITE_BIT, v.VK_IMAGE_LAYOUT_UNDEFINED, v.VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL, v.VK_QUEUE_FAMILY_IGNORED, v.VK_QUEUE_FAMILY_IGNORED),
        });
        const region: v.VkImageCopy = .{
            .srcSubresource = color,
            .srcOffset = .{ .x = @intCast(from.x), .y = @intCast(from.y) },
            .dstSubresource = color,
            .extent = .{ .width = width, .height = height, .depth = 1 },
        };
        call("vkCmdCopyImage", .{ g.commands, source.image, v.VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL, image, v.VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL, 1, &region });
        call("vkCmdPipelineBarrier", .{
            g.commands,                                                                                                                                                     v.VK_PIPELINE_STAGE_TRANSFER_BIT, v.VK_PIPELINE_STAGE_BOTTOM_OF_PIPE_BIT, 0, 0, null, 0, null, 1,
            &barrier(image, v.VK_ACCESS_TRANSFER_WRITE_BIT, 0, v.VK_IMAGE_LAYOUT_TRANSFER_DST_OPTIMAL, v.VK_IMAGE_LAYOUT_GENERAL, g.family, v.VK_QUEUE_FAMILY_FOREIGN_EXT),
        });
        try g.finish();
    }

    /// Does the same for a picture in memory.
    pub fn read(q: *Copier, from: Painted, to: *Memory, width: u32, height: u32) !void {
        const g, const source = try q.open(from, width, height);
        defer source.destroy(g.device);
        const len = @as(usize, width) * height * 4;
        const pixels = try g.readable(len);
        try g.begin(source.image);
        const region: v.VkBufferImageCopy = .{
            .imageSubresource = color,
            .imageOffset = .{ .x = @intCast(from.x), .y = @intCast(from.y) },
            .imageExtent = .{ .width = width, .height = height, .depth = 1 },
        };
        call("vkCmdCopyImageToBuffer", .{ g.commands, source.image, v.VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL, g.buffer, 1, &region });
        const written: v.VkMemoryBarrier = .{ .sType = v.VK_STRUCTURE_TYPE_MEMORY_BARRIER, .srcAccessMask = v.VK_ACCESS_TRANSFER_WRITE_BIT, .dstAccessMask = v.VK_ACCESS_HOST_READ_BIT };
        call("vkCmdPipelineBarrier", .{ g.commands, v.VK_PIPELINE_STAGE_TRANSFER_BIT, v.VK_PIPELINE_STAGE_HOST_BIT, 0, 1, &written, 0, null, 0, null });
        try g.finish();
        try to.write(pixels, width, height);
    }

    /// The picture as an image, and the GPU that takes it.
    fn open(q: *Copier, from: Painted, width: u32, height: u32) !struct { *Gpu, Image } {
        if (from.x + width > from.width or from.y + height > from.height) return error.BadSize;
        if (q.count == 0) return error.NoSuchGpu;
        const unknown = 0x00ff_ffff_ffff_ffff; // DRM_FORMAT_MOD_INVALID
        // Drivers in software do not name the one layout they have.
        const modifier = if (from.modifier != unknown) from.modifier else if (q.gpus[0].software) linear else return error.UnknownLayout;
        // What Chromium's GPU process has not finished yet.
        var fds = [_]std.c.pollfd{.{ .fd = from.fd, .events = std.c.POLL.IN, .revents = 0 }};
        _ = std.c.poll(&fds, 1, 1000);
        const layout: v.VkImageDrmFormatModifierExplicitCreateInfoEXT = .{
            .sType = v.VK_STRUCTURE_TYPE_IMAGE_DRM_FORMAT_MODIFIER_EXPLICIT_CREATE_INFO_EXT,
            .drmFormatModifier = modifier,
            .drmFormatModifierPlaneCount = from.plane_count,
            .pPlaneLayouts = &from.planes,
        };
        while (q.count > 0) {
            const g = &q.gpus[0];
            if (g.reads(modifier, from.plane_count)) {
                if (g.image(&layout, from.width, from.height, v.VK_IMAGE_USAGE_TRANSFER_SRC_BIT, from.fd)) |i| return .{ g, i } else |_| {}
            }
            q.forget(0); // it is not Chromium's
        }
        return error.NoSuchGpu;
    }
};

const color: v.VkImageSubresourceLayers = .{ .aspectMask = v.VK_IMAGE_ASPECT_COLOR_BIT, .layerCount = 1 };

fn barrier(image: v.VkImage, from: u32, to: u32, old: v.VkImageLayout, new: v.VkImageLayout, old_family: u32, new_family: u32) v.VkImageMemoryBarrier {
    return .{
        .sType = v.VK_STRUCTURE_TYPE_IMAGE_MEMORY_BARRIER,
        .srcAccessMask = from,
        .dstAccessMask = to,
        .oldLayout = old,
        .newLayout = new,
        .srcQueueFamilyIndex = old_family,
        .dstQueueFamilyIndex = new_family,
        .image = image,
        .subresourceRange = .{ .aspectMask = v.VK_IMAGE_ASPECT_COLOR_BIT, .levelCount = 1, .layerCount = 1 },
    };
}

const Gpu = struct {
    software: bool = false,
    physical: v.VkPhysicalDevice,
    device: v.VkDevice,
    family: u32,
    queue: v.VkQueue,
    pool: v.VkCommandPool = null,
    commands: v.VkCommandBuffer = null,
    done: v.VkFence = null,
    types: v.VkPhysicalDeviceMemoryProperties,
    buffer: v.VkBuffer = null, // for pictures that go to memory
    buffer_memory: v.VkDeviceMemory = null,
    buffer_len: usize = 0,
    buffer_at: [*]const u8 = undefined,

    fn init(physical: v.VkPhysicalDevice) !Gpu {
        var known: [512]v.VkExtensionProperties = undefined;
        var n: u32 = known.len;
        if (call("vkEnumerateDeviceExtensionProperties", .{ physical, null, &n, &known }) < 0) return error.NoExtensions;
        for (extensions) |want| {
            for (known[0..n]) |*k| {
                if (std.mem.orderZ(u8, want, @ptrCast(&k.extensionName)) == .eq) break;
            } else return error.NoExtensions;
        }
        var families: [16]v.VkQueueFamilyProperties = undefined;
        n = families.len;
        call("vkGetPhysicalDeviceQueueFamilyProperties", .{ physical, &n, &families });
        const family: u32 = for (families[0..n], 0..) |f, i| {
            if (f.queueFlags & v.VK_QUEUE_GRAPHICS_BIT != 0) break @intCast(i);
        } else return error.NoQueue;

        const priority: f32 = 1;
        const queues: v.VkDeviceQueueCreateInfo = .{ .sType = v.VK_STRUCTURE_TYPE_DEVICE_QUEUE_CREATE_INFO, .queueFamilyIndex = family, .queueCount = 1, .pQueuePriorities = &priority };
        const info: v.VkDeviceCreateInfo = .{
            .sType = v.VK_STRUCTURE_TYPE_DEVICE_CREATE_INFO,
            .queueCreateInfoCount = 1,
            .pQueueCreateInfos = &queues,
            .enabledExtensionCount = extensions.len,
            .ppEnabledExtensionNames = @ptrCast(&extensions),
        };
        var g: Gpu = .{ .physical = physical, .device = null, .family = family, .queue = null, .types = undefined };
        try check(call("vkCreateDevice", .{ physical, &info, null, &g.device }));
        errdefer g.deinit();
        call("vkGetDeviceQueue", .{ g.device, family, 0, &g.queue });
        call("vkGetPhysicalDeviceMemoryProperties", .{ physical, &g.types });
        const pool: v.VkCommandPoolCreateInfo = .{ .sType = v.VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO, .flags = v.VK_COMMAND_POOL_CREATE_RESET_COMMAND_BUFFER_BIT, .queueFamilyIndex = family };
        try check(call("vkCreateCommandPool", .{ g.device, &pool, null, &g.pool }));
        const commands: v.VkCommandBufferAllocateInfo = .{ .sType = v.VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO, .commandPool = g.pool, .level = v.VK_COMMAND_BUFFER_LEVEL_PRIMARY, .commandBufferCount = 1 };
        try check(call("vkAllocateCommandBuffers", .{ g.device, &commands, &g.commands }));
        const fence: v.VkFenceCreateInfo = .{ .sType = v.VK_STRUCTURE_TYPE_FENCE_CREATE_INFO };
        try check(call("vkCreateFence", .{ g.device, &fence, null, &g.done }));
        return g;
    }

    fn deinit(g: *Gpu) void {
        _ = call("vkDeviceWaitIdle", .{g.device});
        g.dropBuffer();
        call("vkDestroyFence", .{ g.device, g.done, null });
        call("vkDestroyCommandPool", .{ g.device, g.pool, null });
        call("vkDestroyDevice", .{ g.device, null });
    }

    /// Whether pictures laid out so can be copied from.
    fn reads(g: *Gpu, modifier: u64, planes: u32) bool {
        var known: [256]v.VkDrmFormatModifierPropertiesEXT = undefined;
        var list: v.VkDrmFormatModifierPropertiesListEXT = .{
            .sType = v.VK_STRUCTURE_TYPE_DRM_FORMAT_MODIFIER_PROPERTIES_LIST_EXT,
            .drmFormatModifierCount = known.len,
            .pDrmFormatModifierProperties = &known,
        };
        var properties: v.VkFormatProperties2 = .{ .sType = v.VK_STRUCTURE_TYPE_FORMAT_PROPERTIES_2, .pNext = &list };
        call("vkGetPhysicalDeviceFormatProperties2", .{ g.physical, bgra, &properties });
        for (known[0..list.drmFormatModifierCount]) |k| {
            if (k.drmFormatModifier == modifier)
                return k.drmFormatModifierPlaneCount == planes and k.drmFormatModifierTilingFeatures & v.VK_FORMAT_FEATURE_TRANSFER_SRC_BIT != 0;
        }
        return false;
    }

    /// An image whose layout the structure `modifier` gives, in the DMA-BUF
    /// `from` or else in one of its own.
    fn image(g: *Gpu, modifier: *const anyopaque, width: u32, height: u32, usage: u32, from: ?c_int) !Image {
        const external: v.VkExternalMemoryImageCreateInfo = .{ .sType = v.VK_STRUCTURE_TYPE_EXTERNAL_MEMORY_IMAGE_CREATE_INFO, .pNext = modifier, .handleTypes = dma_buf };
        const info: v.VkImageCreateInfo = .{
            .sType = v.VK_STRUCTURE_TYPE_IMAGE_CREATE_INFO,
            .pNext = &external,
            .imageType = v.VK_IMAGE_TYPE_2D,
            .format = bgra,
            .extent = .{ .width = width, .height = height, .depth = 1 },
            .mipLevels = 1,
            .arrayLayers = 1,
            .samples = v.VK_SAMPLE_COUNT_1_BIT,
            .tiling = v.VK_IMAGE_TILING_DRM_FORMAT_MODIFIER_EXT,
            .usage = usage,
            .sharingMode = v.VK_SHARING_MODE_EXCLUSIVE,
            .initialLayout = v.VK_IMAGE_LAYOUT_UNDEFINED,
        };
        var made: Image = .{ .image = null, .memory = null };
        try check(call("vkCreateImage", .{ g.device, &info, null, &made.image }));
        errdefer made.destroy(g.device);
        var needs: v.VkMemoryRequirements = undefined;
        call("vkGetImageMemoryRequirements", .{ g.device, made.image, &needs });

        var dedicated: v.VkMemoryDedicatedAllocateInfo = .{ .sType = v.VK_STRUCTURE_TYPE_MEMORY_DEDICATED_ALLOCATE_INFO, .image = made.image };
        var give: v.VkExportMemoryAllocateInfo = .{ .sType = v.VK_STRUCTURE_TYPE_EXPORT_MEMORY_ALLOCATE_INFO, .pNext = &dedicated, .handleTypes = dma_buf };
        var take: v.VkImportMemoryFdInfoKHR = .{ .sType = v.VK_STRUCTURE_TYPE_IMPORT_MEMORY_FD_INFO_KHR, .pNext = &dedicated, .handleType = dma_buf };
        var next: *const anyopaque = &give;
        if (from) |fd| {
            var there: v.VkMemoryFdPropertiesKHR = .{ .sType = v.VK_STRUCTURE_TYPE_MEMORY_FD_PROPERTIES_KHR };
            try check(call("vkGetMemoryFdPropertiesKHR", .{ g.device, dma_buf, fd, &there }));
            needs.memoryTypeBits &= there.memoryTypeBits;
            take.fd = std.c.fcntl(fd, std.c.F.DUPFD_CLOEXEC, @as(c_int, 3)); // Vulkan's to close once it has taken it
            if (take.fd < 0) return error.NoHandle;
            next = &take;
        }
        errdefer if (from != null and made.memory == null) link.release(take.fd);
        const memory: v.VkMemoryAllocateInfo = .{
            .sType = v.VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO,
            .pNext = next,
            .allocationSize = needs.size,
            .memoryTypeIndex = try g.memoryType(needs.memoryTypeBits, 0, v.VK_MEMORY_PROPERTY_DEVICE_LOCAL_BIT),
        };
        try check(call("vkAllocateMemory", .{ g.device, &memory, null, &made.memory }));
        try check(call("vkBindImageMemory", .{ g.device, made.image, made.memory, 0 }));
        return made;
    }

    fn memoryType(g: *Gpu, of: u32, need: u32, like: u32) !u32 {
        for ([_]u32{ need | like, need }) |flags| for (g.types.memoryTypes[0..g.types.memoryTypeCount], 0..) |t, i| {
            if (of >> @intCast(i) & 1 != 0 and t.propertyFlags & flags == flags) return @intCast(i);
        };
        return error.NoMemoryType;
    }

    /// Where a copy to `buffer` of len bytes can be read.
    fn readable(g: *Gpu, len: usize) ![*]const u8 {
        if (g.buffer_len >= len) return g.buffer_at;
        g.dropBuffer();
        errdefer g.dropBuffer();
        const info: v.VkBufferCreateInfo = .{ .sType = v.VK_STRUCTURE_TYPE_BUFFER_CREATE_INFO, .size = len, .usage = v.VK_BUFFER_USAGE_TRANSFER_DST_BIT };
        try check(call("vkCreateBuffer", .{ g.device, &info, null, &g.buffer }));
        var needs: v.VkMemoryRequirements = undefined;
        call("vkGetBufferMemoryRequirements", .{ g.device, g.buffer, &needs });
        const host = v.VK_MEMORY_PROPERTY_HOST_VISIBLE_BIT | v.VK_MEMORY_PROPERTY_HOST_COHERENT_BIT;
        const memory: v.VkMemoryAllocateInfo = .{
            .sType = v.VK_STRUCTURE_TYPE_MEMORY_ALLOCATE_INFO,
            .allocationSize = needs.size,
            .memoryTypeIndex = try g.memoryType(needs.memoryTypeBits, host, v.VK_MEMORY_PROPERTY_HOST_CACHED_BIT),
        };
        try check(call("vkAllocateMemory", .{ g.device, &memory, null, &g.buffer_memory }));
        try check(call("vkBindBufferMemory", .{ g.device, g.buffer, g.buffer_memory, 0 }));
        var at: ?*anyopaque = null;
        try check(call("vkMapMemory", .{ g.device, g.buffer_memory, 0, v.VK_WHOLE_SIZE, 0, &at }));
        g.buffer_at = @ptrCast(at.?);
        g.buffer_len = len;
        return g.buffer_at;
    }

    fn dropBuffer(g: *Gpu) void {
        call("vkDestroyBuffer", .{ g.device, g.buffer, null });
        call("vkFreeMemory", .{ g.device, g.buffer_memory, null });
        g.buffer = null;
        g.buffer_memory = null;
        g.buffer_len = 0;
    }

    /// Starts commands that read `source`, which is Chromium's.
    fn begin(g: *Gpu, source: v.VkImage) !void {
        const once: v.VkCommandBufferBeginInfo = .{ .sType = v.VK_STRUCTURE_TYPE_COMMAND_BUFFER_BEGIN_INFO, .flags = v.VK_COMMAND_BUFFER_USAGE_ONE_TIME_SUBMIT_BIT };
        try check(call("vkBeginCommandBuffer", .{ g.commands, &once }));
        call("vkCmdPipelineBarrier", .{
            g.commands,                                                                                                                                                     v.VK_PIPELINE_STAGE_TOP_OF_PIPE_BIT, v.VK_PIPELINE_STAGE_TRANSFER_BIT, 0, 0, null, 0, null, 1,
            &barrier(source, 0, v.VK_ACCESS_TRANSFER_READ_BIT, v.VK_IMAGE_LAYOUT_GENERAL, v.VK_IMAGE_LAYOUT_TRANSFER_SRC_OPTIMAL, v.VK_QUEUE_FAMILY_FOREIGN_EXT, g.family),
        });
    }

    /// Runs the commands and waits until they are done.
    fn finish(g: *Gpu) !void {
        try check(call("vkEndCommandBuffer", .{g.commands}));
        const work: v.VkSubmitInfo = .{ .sType = v.VK_STRUCTURE_TYPE_SUBMIT_INFO, .commandBufferCount = 1, .pCommandBuffers = &g.commands };
        try check(call("vkQueueSubmit", .{ g.queue, 1, &work, g.done }));
        try check(call("vkWaitForFences", .{ g.device, 1, &g.done, v.VK_TRUE, 2_000_000_000 }));
        try check(call("vkResetFences", .{ g.device, 1, &g.done }));
    }
};

test "a part of a picture is copied, on the GPU and to memory" {
    const w, const h = .{ 37, 21 };
    var pixels: [w * h * 4]u8 = undefined;
    var prng: std.Random.DefaultPrng = .init(1);
    prng.random().bytes(&pixels);

    var copier = Copier.find(false) catch Copier.find(true) catch return error.SkipZigTest;
    defer while (copier.count > 0) copier.forget(0);
    // One of ours stands for CEF's.
    var a = try Texture.create(w, h);
    defer a.destroy();
    _ = try a.of(&copier.gpus[0]);
    const len = a.stride() * h;
    const p = std.c.mmap(null, len, .{ .READ = true, .WRITE = true }, .{ .TYPE = .SHARED }, a.on.?.fd, 0);
    if (p == std.c.MAP_FAILED) return error.SkipZigTest;
    defer _ = std.c.munmap(@alignCast(p), len);
    for (0..h) |y| @memcpy(@as([*]u8, @ptrCast(p))[y * a.stride() ..][0 .. w * 4], pixels[y * w * 4 ..][0 .. w * 4]);

    const x, const y, const pw, const ph = .{ 5, 3, 30, 17 };
    var from: Painted = .{ .fd = a.on.?.fd, .modifier = linear, .plane_count = 1, .width = w, .height = h, .x = x, .y = y };
    from.planes[0].rowPitch = a.stride();
    var b = try Texture.create(pw, ph);
    defer b.destroy();
    try copier.copy(from, &b, pw, ph);
    var copied: Painted = .{ .fd = b.on.?.fd, .modifier = linear, .plane_count = 1, .width = pw, .height = ph };
    copied.planes[0].rowPitch = b.stride();
    var m = try Memory.create(pw, ph);
    defer m.destroy();
    try copier.read(copied, &m, pw, ph);
    for (0..ph) |row| try std.testing.expectEqualSlices(u8, pixels[((y + row) * w + x) * 4 ..][0 .. pw * 4], m.pixels[row * m.row ..][0 .. pw * 4]);
    from.x += 3;
    try std.testing.expectError(error.BadSize, copier.copy(from, &b, pw, ph));
}
