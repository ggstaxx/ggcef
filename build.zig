const std = @import("std");

pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{});
    const optimize = b.standardOptimizeOption(.{});
    const os = target.result.os.tag;
    if (os != .macos) std.debug.panic("ggcef builds for macOS only so far, not {t}", .{os});

    const cef_dir = b.path("third_party/cef");
    const translated = b.addTranslateC(.{
        .root_source_file = b.path("helper/src/cef.h"),
        .target = target,
        .optimize = optimize,
        .link_libc = true,
    });
    translated.addIncludePath(cef_dir);
    translated.addIncludePath(b.path("helper/include"));
    const cef = translated.createModule();

    const browser = b.addExecutable(.{
        .name = "ggcef",
        .root_module = module(b, "helper/src/main.zig", target, optimize, cef),
    });
    browser.root_module.linkFramework("AppKit", .{});
    linkSurfaces(browser.root_module);
    const subprocess = b.addExecutable(.{
        .name = "ggcef-subprocess",
        .root_module = module(b, "helper/src/subprocess.zig", target, optimize, cef),
    });

    const bundle = b.addSystemCommand(&.{"scripts/bundle-macos.sh"});
    bundle.setCwd(b.path("."));
    bundle.addFileInput(b.path("scripts/bundle-macos.sh"));
    bundle.addFileInput(b.path("third_party/cef/include/cef_version.h"));
    bundle.addArtifactArg(browser);
    bundle.addArtifactArg(subprocess);
    bundle.addDirectoryArg(cef_dir);
    bundle.addDirectoryArg(b.path("helper/companion"));
    for ([_][]const u8{ "manifest.json", "page.html" }) |f| bundle.addFileInput(b.path(b.pathJoin(&.{ "helper/companion", f })));
    const app = bundle.addOutputDirectoryArg("ggcef.app");
    b.getInstallStep().dependOn(&b.addInstallDirectory(.{
        .source_dir = app,
        .install_dir = .prefix,
        .install_subdir = "ggcef.app",
    }).step);

    const tests = b.addTest(.{ .root_module = module(b, "helper/src/tests.zig", target, optimize, cef) });
    linkSurfaces(tests.root_module);
    b.step("test", "Run the helper's unit tests").dependOn(&b.addRunArtifact(tests).step);
}

fn linkSurfaces(m: *std.Build.Module) void {
    for ([_][]const u8{ "CoreFoundation", "IOSurface", "Metal" }) |f| m.linkFramework(f, .{});
    m.linkSystemLibrary("objc", .{});
}

fn module(
    b: *std.Build,
    root: []const u8,
    target: std.Build.ResolvedTarget,
    optimize: std.builtin.OptimizeMode,
    cef: *std.Build.Module,
) *std.Build.Module {
    return b.createModule(.{
        .root_source_file = b.path(root),
        .target = target,
        .optimize = optimize,
        .link_libc = true,
        .imports = &.{.{ .name = "cef", .module = cef }},
    });
}
