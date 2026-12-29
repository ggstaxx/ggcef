//! Threads and locks, for code that must not wait on CEF's.
const std = @import("std");
const windows = @import("builtin").os.tag == .windows;

const win = struct {
    const Lock = extern struct { p: ?*anyopaque = null }; // SRWLOCK, CONDITION_VARIABLE
    extern "kernel32" fn AcquireSRWLockExclusive(l: *Lock) callconv(.winapi) void;
    extern "kernel32" fn ReleaseSRWLockExclusive(l: *Lock) callconv(.winapi) void;
    extern "kernel32" fn SleepConditionVariableSRW(c: *Lock, l: *Lock, ms: u32, flags: u32) callconv(.winapi) c_int;
    extern "kernel32" fn WakeConditionVariable(c: *Lock) callconv(.winapi) void;
    extern "kernel32" fn CreateThread(security: ?*anyopaque, stack: usize, f: *const fn (?*anyopaque) callconv(.winapi) u32, arg: ?*anyopaque, flags: u32, id: ?*u32) callconv(.winapi) ?*anyopaque;
    extern "kernel32" fn CloseHandle(h: *anyopaque) callconv(.winapi) c_int;
    extern "kernel32" fn Sleep(ms: u32) callconv(.winapi) void;
};

pub const Mutex = struct {
    m: if (windows) win.Lock else std.c.pthread_mutex_t = .{},

    pub fn lock(m: *Mutex) void {
        if (windows) win.AcquireSRWLockExclusive(&m.m) else _ = std.c.pthread_mutex_lock(&m.m);
    }
    pub fn unlock(m: *Mutex) void {
        if (windows) win.ReleaseSRWLockExclusive(&m.m) else _ = std.c.pthread_mutex_unlock(&m.m);
    }
};

pub const Cond = struct {
    c: if (windows) win.Lock else std.c.pthread_cond_t = .{},

    pub fn wait(c: *Cond, m: *Mutex) void {
        if (windows) {
            _ = win.SleepConditionVariableSRW(&c.c, &m.m, std.math.maxInt(u32), 0);
        } else _ = std.c.pthread_cond_wait(&c.c, &m.m);
    }
    pub fn signal(c: *Cond) void {
        if (windows) win.WakeConditionVariable(&c.c) else _ = std.c.pthread_cond_signal(&c.c);
    }
};

/// Runs f on a thread of its own that nobody waits for.
pub fn spawn(comptime T: type, comptime f: fn (*T) void, arg: *T) void {
    if (windows) {
        const entry = struct {
            fn run(p: ?*anyopaque) callconv(.winapi) u32 {
                f(@ptrCast(@alignCast(p)));
                return 0;
            }
        };
        const h = win.CreateThread(null, 0, entry.run, arg, 0, null) orelse @panic("no thread");
        _ = win.CloseHandle(h);
        return;
    }
    const entry = struct {
        fn run(p: ?*anyopaque) callconv(.c) ?*anyopaque {
            f(@ptrCast(@alignCast(p)));
            return null;
        }
    };
    var thread: std.c.pthread_t = undefined;
    if (std.c.pthread_create(&thread, null, entry.run, arg) != .SUCCESS) @panic("no thread");
    _ = std.c.pthread_detach(thread);
}

pub fn sleep(ms: u32) void {
    if (windows) return win.Sleep(ms);
    _ = std.c.nanosleep(&.{ .sec = @intCast(ms / 1000), .nsec = @intCast(ms % 1000 * 1_000_000) }, null);
}
