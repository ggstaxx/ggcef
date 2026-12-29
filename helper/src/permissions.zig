//! The names the protocol has for what a page may be allowed.
const std = @import("std");
const c = @import("api.zig").c;

pub const Named = struct {
    name: []const u8,
    /// Of cef_permission_request_types_t, or cef_media_access_permission_types_t.
    bit: u32,
    /// Where Chromium keeps the answer for a site, if the site alone decides it.
    setting: ?c.cef_content_setting_types_t = null,
};

pub const media: []const Named = &.{
    .{ .name = "microphone", .bit = c.CEF_MEDIA_PERMISSION_DEVICE_AUDIO_CAPTURE },
    .{ .name = "camera", .bit = c.CEF_MEDIA_PERMISSION_DEVICE_VIDEO_CAPTURE },
    .{ .name = "system_audio", .bit = c.CEF_MEDIA_PERMISSION_DESKTOP_AUDIO_CAPTURE },
    .{ .name = "screen", .bit = c.CEF_MEDIA_PERMISSION_DESKTOP_VIDEO_CAPTURE },
};

pub const prompts: []const Named = &.{
    .{ .name = "ambient_login", .bit = c.CEF_PERMISSION_TYPE_AMBIENT_LOGIN },
    .{ .name = "ar", .bit = c.CEF_PERMISSION_TYPE_AR_SESSION, .setting = c.CEF_CONTENT_SETTING_TYPE_AR },
    .{ .name = "camera", .bit = c.CEF_PERMISSION_TYPE_CAMERA_STREAM },
    .{ .name = "camera_pan_tilt_zoom", .bit = c.CEF_PERMISSION_TYPE_CAMERA_PAN_TILT_ZOOM, .setting = c.CEF_CONTENT_SETTING_TYPE_CAMERA_PAN_TILT_ZOOM },
    .{ .name = "captured_surface_control", .bit = c.CEF_PERMISSION_TYPE_CAPTURED_SURFACE_CONTROL, .setting = c.CEF_CONTENT_SETTING_TYPE_CAPTURED_SURFACE_CONTROL },
    .{ .name = "clipboard", .bit = c.CEF_PERMISSION_TYPE_CLIPBOARD, .setting = c.CEF_CONTENT_SETTING_TYPE_CLIPBOARD_READ_WRITE },
    .{ .name = "disk_quota", .bit = c.CEF_PERMISSION_TYPE_DISK_QUOTA },
    .{ .name = "file_system", .bit = c.CEF_PERMISSION_TYPE_FILE_SYSTEM_ACCESS },
    .{ .name = "geolocation", .bit = c.CEF_PERMISSION_TYPE_GEOLOCATION, .setting = c.CEF_CONTENT_SETTING_TYPE_GEOLOCATION },
    .{ .name = "hand_tracking", .bit = c.CEF_PERMISSION_TYPE_HAND_TRACKING, .setting = c.CEF_CONTENT_SETTING_TYPE_HAND_TRACKING },
    .{ .name = "identity_provider", .bit = c.CEF_PERMISSION_TYPE_IDENTITY_PROVIDER },
    .{ .name = "idle_detection", .bit = c.CEF_PERMISSION_TYPE_IDLE_DETECTION, .setting = c.CEF_CONTENT_SETTING_TYPE_IDLE_DETECTION },
    .{ .name = "keyboard_lock", .bit = c.CEF_PERMISSION_TYPE_KEYBOARD_LOCK, .setting = c.CEF_CONTENT_SETTING_TYPE_KEYBOARD_LOCK },
    .{ .name = "local_fonts", .bit = c.CEF_PERMISSION_TYPE_LOCAL_FONTS, .setting = c.CEF_CONTENT_SETTING_TYPE_LOCAL_FONTS },
    .{ .name = "local_network", .bit = c.CEF_PERMISSION_TYPE_LOCAL_NETWORK, .setting = c.CEF_CONTENT_SETTING_TYPE_LOCAL_NETWORK },
    .{ .name = "loopback_network", .bit = c.CEF_PERMISSION_TYPE_LOOPBACK_NETWORK, .setting = c.CEF_CONTENT_SETTING_TYPE_LOOPBACK_NETWORK },
    .{ .name = "microphone", .bit = c.CEF_PERMISSION_TYPE_MIC_STREAM },
    .{ .name = "midi", .bit = c.CEF_PERMISSION_TYPE_MIDI_SYSEX, .setting = c.CEF_CONTENT_SETTING_TYPE_MIDI_SYSEX },
    .{ .name = "multiple_downloads", .bit = c.CEF_PERMISSION_TYPE_MULTIPLE_DOWNLOADS, .setting = c.CEF_CONTENT_SETTING_TYPE_AUTOMATIC_DOWNLOADS },
    .{ .name = "notifications", .bit = c.CEF_PERMISSION_TYPE_NOTIFICATIONS, .setting = c.CEF_CONTENT_SETTING_TYPE_NOTIFICATIONS },
    .{ .name = "pointer_lock", .bit = c.CEF_PERMISSION_TYPE_POINTER_LOCK, .setting = c.CEF_CONTENT_SETTING_TYPE_POINTER_LOCK },
    .{ .name = "protected_media", .bit = c.CEF_PERMISSION_TYPE_PROTECTED_MEDIA_IDENTIFIER, .setting = c.CEF_CONTENT_SETTING_TYPE_PROTECTED_MEDIA_IDENTIFIER },
    .{ .name = "protocol_handler", .bit = c.CEF_PERMISSION_TYPE_REGISTER_PROTOCOL_HANDLER },
    .{ .name = "sensors", .bit = c.CEF_PERMISSION_TYPE_SENSORS, .setting = c.CEF_CONTENT_SETTING_TYPE_SENSORS },
    .{ .name = "storage_access", .bit = c.CEF_PERMISSION_TYPE_STORAGE_ACCESS },
    .{ .name = "top_level_storage_access", .bit = c.CEF_PERMISSION_TYPE_TOP_LEVEL_STORAGE_ACCESS },
    .{ .name = "vr", .bit = c.CEF_PERMISSION_TYPE_VR_SESSION, .setting = c.CEF_CONTENT_SETTING_TYPE_VR },
    .{ .name = "web_app_installation", .bit = c.CEF_PERMISSION_TYPE_WEB_APP_INSTALLATION, .setting = c.CEF_CONTENT_SETTING_TYPE_WEB_APP_INSTALLATION },
    .{ .name = "window_management", .bit = c.CEF_PERMISSION_TYPE_WINDOW_MANAGEMENT, .setting = c.CEF_CONTENT_SETTING_TYPE_WINDOW_MANAGEMENT },
};

/// The names of what asked has the bits of, in the room buf has. A bit without a
/// name is "other", so that nobody allows what they were not told of.
pub fn names(known: []const Named, asked: u32, buf: *[32][]const u8) []const []const u8 {
    var n: usize = 0;
    var rest = asked;
    for (known) |k| if (asked & k.bit != 0) {
        buf[n] = k.name;
        n += 1;
        rest &= ~k.bit;
    };
    if (rest != 0) {
        buf[n] = "other";
        n += 1;
    }
    return buf[0..n];
}

pub fn setting(name: []const u8) ?c.cef_content_setting_types_t {
    for (prompts) |k| if (std.mem.eql(u8, k.name, name)) return k.setting;
    return null;
}

test "every bit has a name" {
    var buf: [32][]const u8 = undefined;
    const every = names(prompts, std.math.maxInt(u32), &buf);
    try std.testing.expectEqual(prompts.len + 1, every.len);
    try std.testing.expectEqualStrings("other", every[every.len - 1]);
    try std.testing.expectEqual(0, names(media, 0, &buf).len);
    var seen: u32 = 0;
    for (prompts) |k| {
        try std.testing.expectEqual(1, @popCount(k.bit));
        try std.testing.expectEqual(0, seen & k.bit);
        seen |= k.bit;
    }
}
