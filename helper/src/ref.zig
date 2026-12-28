//! Reference counting for the objects we hand to CEF.
//!
//! CEF's rules: an object argument carries a reference its receiver must drop,
//! and a returned object carries one for the caller. `self` is not counted.
const std = @import("std");
const c = @import("cef");

const Base = c.cef_base_ref_counted_t;

pub const Count = struct {
    n: std.atomic.Value(usize) = .init(1),

    pub fn add(self: *Count) void {
        _ = self.n.fetchAdd(1, .monotonic);
    }
    /// Reports whether that was the last reference.
    pub fn drop(self: *Count) bool {
        return self.n.fetchSub(1, .acq_rel) == 1;
    }
};

/// The parent of the CEF struct `self`, which is its field `field`.
pub fn parent(comptime P: type, comptime field: []const u8, self: anytype) *P {
    const f: *@FieldType(P, field) = @ptrCast(@alignCast(self));
    return @alignCast(@fieldParentPtr(field, f));
}

/// Makes `field` of p a zeroed CEF struct that shares p's count. P has a
/// `refs: Count` and a `destroy(*P)` for when it reaches zero.
pub fn init(comptime P: type, comptime field: []const u8, p: *P) void {
    const T = @FieldType(P, field);
    const vtable = struct {
        fn of(b: [*c]Base) *P {
            return parent(P, field, b);
        }
        fn addRef(b: [*c]Base) callconv(.c) void {
            of(b).refs.add();
        }
        fn release(b: [*c]Base) callconv(.c) c_int {
            const o = of(b);
            if (!o.refs.drop()) return 0;
            o.destroy();
            return 1;
        }
        fn hasOne(b: [*c]Base) callconv(.c) c_int {
            return @intFromBool(of(b).refs.n.load(.acquire) == 1);
        }
        fn hasAny(b: [*c]Base) callconv(.c) c_int {
            return @intFromBool(of(b).refs.n.load(.acquire) >= 1);
        }
    };
    @field(p, field) = std.mem.zeroes(T);
    base(&@field(p, field)).* = .{
        .size = @sizeOf(T),
        .add_ref = vtable.addRef,
        .release = vtable.release,
        .has_one_ref = vtable.hasOne,
        .has_at_least_one_ref = vtable.hasAny,
    };
}

fn base(obj: anytype) *Base {
    return @ptrCast(@alignCast(obj));
}

/// Takes a reference and returns obj, for a value handed to CEF.
pub fn retain(obj: anytype) @TypeOf(obj) {
    base(obj).add_ref.?(base(obj));
    return obj;
}

pub fn release(obj: anytype) void {
    const b: ?*Base = @ptrCast(@alignCast(obj));
    if (b) |o| _ = o.release.?(o);
}
