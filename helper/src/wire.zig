//! Message framing on the host socket. See docs/protocol.md.
const std = @import("std");

pub const header_len = 12;
pub const max_body = 256 << 20;

pub const Kind = enum(u8) { control = 1, frame = 2, cdp = 3 };

pub const Header = struct {
    len: u32,
    kind: Kind,
    view: u32,

    pub fn encode(h: Header) [header_len]u8 {
        var b: [header_len]u8 = @splat(0);
        std.mem.writeInt(u32, b[0..4], h.len, .little);
        b[4] = @backingInt(h.kind);
        std.mem.writeInt(u32, b[8..12], h.view, .little);
        return b;
    }

    pub fn decode(b: *const [header_len]u8) error{Malformed}!Header {
        const len = std.mem.readInt(u32, b[0..4], .little);
        if (len > max_body or b[5] != 0 or b[6] != 0 or b[7] != 0) return error.Malformed;
        return .{
            .len = len,
            .kind = std.enums.fromInt(Kind, b[4]) orelse return error.Malformed,
            .view = std.mem.readInt(u32, b[8..12], .little),
        };
    }
};

test "headers round-trip and reject what they can not mean" {
    var prng: std.Random.DefaultPrng = .init(1);
    const r = prng.random();
    for (0..100_000) |_| {
        var b: [header_len]u8 = undefined;
        r.bytes(&b);
        if (r.boolean()) {
            b[3] = 0;
            b[4] = r.uintLessThan(u8, 5);
            @memset(b[5..8], 0);
        }
        const h = Header.decode(&b) catch continue;
        try std.testing.expectEqualSlices(u8, &b, &h.encode());
        try std.testing.expect(h.len <= max_body);
    }
}
