//! Notices a page that hangs, and has the host asked whether to wait. CEF would
//! say so itself, but not while DevTools is attached, which the keys come over.
const api = @import("api.zig");
const ref = @import("ref.zig");
const prompts = @import("prompts.zig");
const View = @import("view.zig").View;
const c = api.c;

/// Chromium takes a page to hang that has not taken an input for 15 seconds.
const patience = 15;

/// One look a second, from an input until the page must have taken it.
pub const Watch = struct {
    looking: bool = false,
    /// How many more looks a page is given that has taken everything so far.
    left: u32 = 0,
    /// The question whether to wait, or 0.
    asked: u32 = 0,
    /// How many looks until it is asked again.
    pause: u32 = 0,

    /// Called for each input.
    pub fn input(w: *Watch, v: *View) void {
        w.left = patience + 5;
        if (!w.looking) w.next(v);
    }

    fn next(w: *Watch, v: *View) void {
        w.looking = Look.post(v);
    }

    fn look(w: *Watch, v: *View) void {
        w.looking = false;
        if (v.browser == null or v.closing) return;
        // Scripts that wait for an answer do not take inputs, which is no hang.
        if (v.prompts.dialog == null and v.browser_host.*.is_render_process_unresponsive.?(v.browser_host) != 0) {
            if (w.pause > 0) {
                w.pause -= 1;
            } else if (w.asked == 0) {
                w.asked = v.asks.next();
                v.event("unresponsive", .{ .id = w.asked });
            }
        } else {
            w.withdraw(v);
            w.pause = 0;
            w.left -|= 1;
            if (w.left == 0) return;
        }
        w.next(v);
    }

    pub fn withdraw(w: *Watch, v: *View) void {
        if (w.asked == 0) return;
        const id = w.asked;
        w.asked = 0;
        prompts.withdrawn(v, id);
    }

    /// Ends the page's process, or waits on.
    pub fn answer(w: *Watch, v: *View, id: u32, end: bool) !void {
        if (id == 0 or id != w.asked) return error.NoSuchQuestion;
        w.asked = 0;
        w.pause = patience;
        if (end) try kill(v);
    }
};

/// Not with Page.crash of DevTools, which needs the page to run a script.
fn kill(v: *View) !void {
    const tasks = api.call("cef_task_manager_get", .{}) orelse return error.NoTaskManager;
    defer ref.release(tasks);
    const task = tasks.*.get_task_id_for_browser_id.?(tasks, v.browser.*.get_identifier.?(v.browser));
    if (tasks.*.kill_task.?(tasks, task) == 0) return error.CanNotEndProcess;
}

const Look = struct {
    task: c.cef_task_t = undefined,
    refs: ref.Count = .{},
    view: *View,

    fn post(v: *View) bool {
        const l = v.host.gpa.create(Look) catch return false;
        l.* = .{ .view = v };
        ref.init(Look, "task", l);
        l.task.execute = execute;
        _ = ref.retain(&v.client);
        return api.call("cef_post_delayed_task", .{ c.TID_UI, &l.task, 1000 }) != 0; // takes our reference
    }

    pub fn destroy(l: *Look) void {
        const gpa = l.view.host.gpa;
        ref.release(&l.view.client);
        gpa.destroy(l);
    }

    fn execute(self: [*c]c.cef_task_t) callconv(.c) void {
        const l = ref.parent(Look, "task", self);
        l.view.watch.look(l.view);
    }
};
