//! Finds out whether CEF's textures can be had here, with a page nobody sees.
//! Where Chromium has a GPU but can not share what is on it, a browser that is
//! to paint in textures never paints at all, and it can not be told otherwise
//! once it is made.
const std = @import("std");
const api = @import("api.zig");
const ref = @import("ref.zig");
const str = @import("str.zig");
const surface = @import("surface.zig");
const Host = @import("host.zig").Host;
const c = api.c;

const Browser = [*c]c.cef_browser_t;

pub const Probe = struct {
    client: c.cef_client_t = undefined,
    life: c.cef_life_span_handler_t = undefined,
    render: c.cef_render_handler_t = undefined,
    timeout: c.cef_task_t = undefined,
    finish: c.cef_task_t = undefined,
    closer: c.cef_task_t = undefined,
    refs: ref.Count = .{},

    host: *Host,
    browser_host: [*c]c.cef_browser_host_t = null,
    answered: bool = false,
    /// What a paint has shown, once one has.
    works: ?bool = null,

    const size = 16;
    const patience_ms = 3000;

    /// Has the host's `probed` called with the answer, and later `probeClosed`.
    pub fn start(h: *Host) !*Probe {
        const p = try h.gpa.create(Probe);
        p.* = .{ .host = h };
        inline for (.{ "client", "life", "render", "timeout", "finish", "closer" }) |f| ref.init(Probe, f, p);
        errdefer ref.release(&p.client);
        p.client.get_life_span_handler = getLife;
        p.client.get_render_handler = getRender;
        p.life.on_after_created = onAfterCreated;
        p.life.on_before_close = onBeforeClose;
        p.render.get_view_rect = getViewRect;
        p.render.on_paint = onPaint;
        p.render.on_accelerated_paint = onAcceleratedPaint;
        p.timeout.execute = onTimeout;
        p.finish.execute = onFinish;
        p.closer.execute = onCloser;

        var info: c.cef_window_info_t = std.mem.zeroes(c.cef_window_info_t);
        info.size = @sizeOf(c.cef_window_info_t);
        info.windowless_rendering_enabled = 1;
        info.shared_texture_enabled = 1;
        info.runtime_style = c.CEF_RUNTIME_STYLE_ALLOY;
        var settings: c.cef_browser_settings_t = std.mem.zeroes(c.cef_browser_settings_t);
        settings.size = @sizeOf(c.cef_browser_settings_t);
        var url = str.from("about:blank");
        defer str.clear(&url);
        if (api.call("cef_browser_host_create_browser", .{ &info, ref.retain(&p.client), &url, &settings, null, null }) == 0)
            return error.CreateFailed;
        _ = api.call("cef_post_delayed_task", .{ c.TID_UI, ref.retain(&p.timeout), patience_ms });
        return p;
    }

    pub fn destroy(p: *Probe) void {
        p.host.gpa.destroy(p);
    }

    /// Ends the probe, if it has not ended yet. Not for a paint call: closing the
    /// browser frees what CEF makes that call from.
    pub fn answer(p: *Probe, works: bool) void {
        if (p.answered) return;
        p.answered = true;
        p.close();
        p.host.probed(works);
    }

    /// Ends the probe after the paint call this is in.
    fn painted(p: *Probe, works: bool) void {
        if (p.answered or p.works != null) return;
        p.works = works;
        _ = api.call("cef_post_task", .{ c.TID_UI, ref.retain(&p.finish) });
    }

    fn onFinish(self: [*c]c.cef_task_t) callconv(.c) void {
        const p = ref.parent(Probe, "finish", self);
        p.answer(p.works.?);
    }

    /// Closes the browser, or has onAfterCreated do so if CEF is still making it.
    fn close(p: *Probe) void {
        if (p.browser_host != null) p.browser_host.*.close_browser.?(p.browser_host, 1);
    }

    fn onCloser(self: [*c]c.cef_task_t) callconv(.c) void {
        ref.parent(Probe, "closer", self).close();
    }

    fn getLife(self: [*c]c.cef_client_t) callconv(.c) [*c]c.cef_life_span_handler_t {
        return ref.retain(&ref.parent(Probe, "client", self).life);
    }
    fn getRender(self: [*c]c.cef_client_t) callconv(.c) [*c]c.cef_render_handler_t {
        return ref.retain(&ref.parent(Probe, "client", self).render);
    }

    fn onAfterCreated(self: [*c]c.cef_life_span_handler_t, b: Browser) callconv(.c) void {
        defer ref.release(b);
        const p = ref.parent(Probe, "life", self);
        p.browser_host = b.*.get_host.?(b);
        // CEF goes on to use the browser after this.
        if (p.answered) _ = api.call("cef_post_task", .{ c.TID_UI, ref.retain(&p.closer) });
    }

    fn onBeforeClose(self: [*c]c.cef_life_span_handler_t, b: Browser) callconv(.c) void {
        ref.release(b);
        const p = ref.parent(Probe, "life", self);
        ref.release(p.browser_host);
        p.browser_host = null;
        p.answer(false);
        p.host.probeClosed();
        ref.release(&p.client); // the host's reference
    }

    fn getViewRect(_: [*c]c.cef_render_handler_t, b: Browser, rect: [*c]c.cef_rect_t) callconv(.c) void {
        ref.release(b);
        rect.* = .{ .x = 0, .y = 0, .width = size, .height = size };
    }

    /// Chromium has no GPU.
    fn onPaint(self: [*c]c.cef_render_handler_t, b: Browser, _: c.cef_paint_element_type_t, _: usize, _: [*c]const c.cef_rect_t, _: ?*const anyopaque, _: c_int, _: c_int) callconv(.c) void {
        ref.release(b);
        ref.parent(Probe, "render", self).painted(false);
    }

    fn onAcceleratedPaint(self: [*c]c.cef_render_handler_t, b: Browser, _: c.cef_paint_element_type_t, _: usize, _: [*c]const c.cef_rect_t, info: [*c]const c.cef_accelerated_paint_info_t) callconv(.c) void {
        ref.release(b);
        const p = ref.parent(Probe, "render", self);
        if (p.answered or p.works != null) return;
        p.painted(if (p.copy(info)) true else |e| no: {
            std.debug.print("ggcef: no textures: {t}\n", .{e});
            break :no false;
        });
    }

    fn copy(p: *Probe, info: *const c.cef_accelerated_paint_info_t) !void {
        const part = info.extra.visible_rect;
        const width: u32, const height: u32 = .{ @intCast(part.width), @intCast(part.height) };
        var to: surface.Surface = try .create(surface.on_gpu, width, height);
        defer to.destroy();
        try to.fill(&p.host.copier.?, .of(info), width, height);
    }

    fn onTimeout(self: [*c]c.cef_task_t) callconv(.c) void {
        const p = ref.parent(Probe, "timeout", self);
        if (p.answered) return;
        std.debug.print("ggcef: no textures: Chromium paints none\n", .{});
        p.answer(false);
    }
};
