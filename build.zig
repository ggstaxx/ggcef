const std = @import("std");

pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{ .whitelist = &.{
        .{ .cpu_arch = .aarch64, .os_tag = .macos },
        .{ .cpu_arch = .x86_64, .os_tag = .macos },
        .{ .cpu_arch = .aarch64, .os_tag = .linux, .abi = .gnu },
        .{ .cpu_arch = .x86_64, .os_tag = .linux, .abi = .gnu },
        .{ .cpu_arch = .aarch64, .os_tag = .windows, .abi = .gnu },
        .{ .cpu_arch = .x86_64, .os_tag = .windows, .abi = .gnu },
    } });
    // Not Debug: the helper copies every frame that comes in memory.
    const optimize = b.option(std.builtin.OptimizeMode, "optimize", "safe by default") orelse .safe;
    const os = target.result.os.tag;

    // As CEF names its builds, and scripts/fetch-cef.sh its directories.
    const platform = b.fmt("{s}{s}", .{
        switch (os) {
            .macos => "macos",
            .linux => "linux",
            .windows => "windows",
            else => std.debug.panic("ggcef does not build for {t}", .{os}),
        },
        switch (target.result.cpu.arch) {
            .aarch64 => "arm64",
            .x86_64 => if (os == .macos) "x64" else "64",
            else => |a| std.debug.panic("ggcef does not build for {t}", .{a}),
        },
    });
    const cef_dir = b.path(b.fmt("third_party/cef/{s}", .{platform}));
    const translated = b.addTranslateC(.{
        .root_source_file = b.path("helper/src/cef.h"),
        .target = target,
        .optimize = optimize,
        .link_libc = true,
    });
    translated.addIncludePath(cef_dir);
    if (os == .macos) translated.addIncludePath(b.path("helper/include"));
    // What the helper shares pictures on the GPU with.
    const gpu: ?*std.Build.Step.TranslateC = switch (os) {
        .windows => b.addTranslateC(.{
            .root_source_file = b.path("helper/src/d3d.h"),
            .target = target,
            .optimize = optimize,
            .link_libc = true,
        }),
        .linux => vulkan: {
            const headers = b.lazyDependency("vulkan_headers", .{}) orelse return; // once it is fetched
            const t = b.addTranslateC(.{
                .root_source_file = headers.path("include/vulkan/vulkan_core.h"),
                .target = target,
                .optimize = optimize,
                .link_libc = true,
            });
            t.addIncludePath(headers.path("include"));
            break :vulkan t;
        },
        else => null,
    };
    const p: Parts = .{ .b = b, .target = target, .optimize = optimize, .cef = translated.createModule(), .gpu = if (gpu) |g| g.createModule() else null, .cef_dir = cef_dir };

    switch (os) {
        .macos => p.macos(),
        .linux => p.linux(),
        else => p.windows(),
    }

    const tests = b.addTest(.{ .root_module = p.module("helper/src/tests.zig") });
    if (os == .macos) linkSurfaces(tests.root_module);
    b.step("test", "Run the helper's unit tests").dependOn(&b.addRunArtifact(tests).step);
    b.step("test-exe", "Install the helper's unit tests, to run elsewhere")
        .dependOn(&b.addInstallArtifact(tests, .{ .dest_dir = .{ .override = .prefix } }).step);
}

const companion_files = [_][]const u8{ "manifest.json", "page.html" };

fn linkSurfaces(m: *std.Build.Module) void {
    for ([_][]const u8{ "CoreFoundation", "IOSurface", "Metal" }) |f| m.linkFramework(f, .{});
    m.linkSystemLibrary("objc", .{});
}

const Parts = struct {
    b: *std.Build,
    target: std.Build.ResolvedTarget,
    optimize: std.builtin.OptimizeMode,
    cef: *std.Build.Module,
    gpu: ?*std.Build.Module,
    cef_dir: std.Build.LazyPath,

    fn module(p: Parts, root: []const u8) *std.Build.Module {
        const m = p.b.createModule(.{
            .root_source_file = p.b.path(root),
            .target = p.target,
            .optimize = p.optimize,
            .link_libc = true,
            .imports = &.{.{ .name = "cef", .module = p.cef }},
        });
        if (p.gpu) |g| m.addImport(if (p.target.result.os.tag == .windows) "d3d" else "vulkan", g);
        return m;
    }

    fn macos(p: Parts) void {
        const b = p.b;
        const browser = b.addExecutable(.{ .name = "ggcef", .root_module = p.module("helper/src/main.zig") });
        browser.root_module.linkFramework("AppKit", .{});
        linkSurfaces(browser.root_module);
        const subprocess = b.addExecutable(.{ .name = "ggcef-subprocess", .root_module = p.module("helper/src/subprocess.zig") });

        const bundle = b.addSystemCommand(&.{"scripts/bundle-macos.sh"});
        bundle.setCwd(b.path("."));
        bundle.addFileInput(b.path("scripts/bundle-macos.sh"));
        bundle.addFileInput(p.cef_dir.path(b, "include/cef_version.h"));
        bundle.addArtifactArg(browser);
        bundle.addArtifactArg(subprocess);
        bundle.addDirectoryArg(p.cef_dir);
        bundle.addDirectoryArg(b.path("helper/companion"));
        for (companion_files) |f| bundle.addFileInput(b.path(b.pathJoin(&.{ "helper/companion", f })));
        const app = bundle.addOutputDirectoryArg("ggcef.app");
        b.getInstallStep().dependOn(&b.addInstallDirectory(.{
            .source_dir = app,
            .install_dir = .prefix,
            .install_subdir = "ggcef.app",
        }).step);
    }

    /// Elsewhere CEF is a directory: its library and data beside the executable.
    fn linux(p: Parts) void {
        const exe = p.b.addExecutable(.{ .name = "ggcef", .root_module = p.module("helper/src/main.zig") });
        exe.root_module.addObjectFile(p.cef_dir.path(p.b, "Release/libcef.so"));
        exe.root_module.addRPathSpecial("$ORIGIN");
        exe.linker_allow_shlib_undefined = true; // libcef's own libraries
        p.install(exe.getEmittedBin(), "ggcef");
        p.data();
    }

    fn windows(p: Parts) void {
        const dll = p.b.addLibrary(.{ .name = "ggcef", .linkage = .dynamic, .root_module = p.module("helper/src/win.zig") });
        dll.root_module.linkSystemLibrary("shell32", .{});
        p.install(dll.getEmittedBin(), "ggcef.dll");
        p.install(p.cef_dir.path(p.b, "Release/bootstrap.exe"), "ggcef.exe");
        p.data();
    }

    fn install(p: Parts, from: std.Build.LazyPath, name: []const u8) void {
        p.b.getInstallStep().dependOn(&p.b.addInstallFile(from, p.b.fmt("ggcef/{s}", .{name})).step);
    }

    fn data(p: Parts) void {
        const b = p.b;
        for ([_][]const u8{ "Release", "Resources" }) |dir| b.getInstallStep().dependOn(&b.addInstallDirectory(.{
            .source_dir = p.cef_dir.path(b, dir),
            .install_dir = .prefix,
            .install_subdir = "ggcef",
            // chrome-sandbox is of use to root only; see docs/platforms.md.
            .exclude_extensions = &.{ "bootstrap.exe", "bootstrapc.exe", "libcef.lib", "chrome-sandbox" },
        }).step);
        for (companion_files) |f| {
            p.install(b.path(b.pathJoin(&.{ "helper/companion", f })), b.fmt("companion/{s}", .{f}));
        }
    }
};
