//! Scrolling by pixels. CEF takes its wheel deltas for pixels but on Windows,
//! where it takes them for a mouse's and scrolls by the lines of the user's
//! settings, which the host has seen to already.
const std = @import("std");
const windows = @import("builtin").os.tag == .windows;

extern "user32" fn SystemParametersInfoW(action: u32, param: u32, value: *u32, flags: u32) callconv(.winapi) c_int;

pub const Wheel = struct {
    owed: [2]c_int = .{ 0, 0 }, // pixels that no delta stood for exactly

    /// The deltas that scroll by dx and dy pixels.
    pub fn deltas(w: *Wheel, dx: c_int, dy: c_int) [2]c_int {
        if (!windows) return .{ dx, dy };
        const get_chars, const get_lines = .{ 0x6c, 0x68 };
        return .{ delta(&w.owed[0], dx, setting(get_chars, 1)), delta(&w.owed[1], dy, setting(get_lines, 3)) };
    }
};

fn setting(action: u32, otherwise: u32) u32 {
    var v = otherwise;
    _ = SystemParametersInfoW(action, 0, &v, 0);
    return v;
}

/// What CEF makes of a delta, in GetUiWheelEventOffset.
fn scrolled(d: c_int, lines: u32) c_int {
    const line: f32 = 100.0 / 3.0;
    return @trunc(@as(f32, @floatFromInt(d)) / 120 * (@as(f32, @floatFromInt(lines)) * line));
}

fn delta(owed: *c_int, pixels: c_int, lines: u32) c_int {
    if (pixels == 0 or lines == 0) return 0;
    const want = pixels +| owed.*;
    const per: f64 = @as(f64, @floatFromInt(lines)) * (100.0 / 3.0) / 120.0;
    const least: c_int = @ceil(@as(f64, @floatFromInt(@abs(want))) / per - 1e-6);
    var d = if (want < 0) -least else least;
    if (@abs(scrolled(d, lines)) < @abs(want)) d += std.math.sign(want);
    owed.* = want - scrolled(d, lines);
    return d;
}

test "every distance is scrolled, whatever the user's setting" {
    var prng: std.Random.DefaultPrng = .init(1);
    for ([_]u32{ 1, 2, 3, 4, 7, 20, 100 }) |lines| {
        var owed: c_int = 0;
        var asked: i64 = 0;
        var got: i64 = 0;
        for (0..20_000) |_| {
            const px = prng.random().intRangeAtMost(c_int, -3000, 3000);
            asked += px;
            got += scrolled(delta(&owed, px, lines), lines);
            // Up to 3 lines a delta is less than a pixel, and nothing is ever owed.
            const most: i64 = if (lines <= 3) 0 else lines;
            try std.testing.expect(@abs(asked - got) <= most);
        }
    }
}
