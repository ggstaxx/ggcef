# ggcef

Chromium for [ggui](https://github.com/ironpark/ggui), in a helper process.

- `helper/` is the process, in Zig over the C API of [CEF](https://github.com/chromiumembedded/cef). It draws pages off-screen.
- The Go package drives it over a socket. It is pure Go and needs no cgo.

An early prototype, and the API will change. It runs on macOS, Linux and Windows,
on x64 and arm64; see [the differences](docs/platforms.md).

## Build

Needs Zig 0.17.1, and on macOS the Xcode command line tools. On Windows run the
script in Git's bash.

    scripts/fetch-cef.sh        # 110 to 310 MB, checked against third_party/cef.lock
    zig build                   # zig-out/ggcef.app, signed ad hoc; elsewhere zig-out/ggcef/
    zig build test && go test ./...

`go test` runs the real helper when it is built. To also open the popups of
published extensions, unpack them side by side and set `GGCEF_TEST_EXTENSIONS`
to their parent directory.

## Use

`webview` is a page as a ggui widget. It takes the pointer, keys and input
methods, and shows the page's cursor and `<select>` lists:

```go
p, err := ggcef.Start(ctx, ggcef.Options{App: filepath.Join("zig-out", ggcef.AppName()), DataDir: dir})
page, err := webview.New(ctx, p.Default, ggcef.ViewOptions{URL: "https://example.com"})
// in a build:
widget.Expanded(page.Widget())
```

Files are asked for, and downloads saved, with the system's dialogs, and a right
click opens a menu. Dialogs of scripts, permissions, and what to do about a page that
hangs or has crashed are asked over the page, once it is seen. The functions of
`ViewOptions.Handler` replace each of these.

What a page opens in a tab or window of its own is given to `Handler.Popup`, which
takes it as another view that the page can go on to talk with, or has it closed:

```go
Popup: func(p *ggcef.Popup) {
	page, err := webview.Open(p, ggcef.ViewOptions{Handler: handler}) // before this returns
},
Closed: func() { /* by window.close, for one */ },
```

Scripts open none without the user having done something; `PopupBlocked` tells of those.

Cookies, storage, logins and the way to the network belong to a profile. There is
`p.Default`, and as many others as are opened, on disk or in memory:

```go
node, err := p.NewProfile(ctx, ggcef.ProfileOptions{
	Name:  "node-a", // none keeps nothing
	Proxy: &ggcef.Proxy{URL: "http://127.0.0.1:8123", Username: "u", Password: "p"},
})
page, err := webview.New(ctx, node, ggcef.ViewOptions{URL: "https://example.com"})
```

All of a profile goes through its proxy, also localhost, and WebRTC has no way
around it. `Navigation`, `CertificateError` and `External` of `ViewOptions.Handler`
decide where a page may go, which bad certificates to go on with, and what becomes
of a link such as `mailto:`.

Unpacked extensions are loaded with `Options.Extensions`. `StartExtensions` gives those of
a profile the tabs of the host's own window, and the host their buttons:

```go
x, err := p.Default.StartExtensions(ctx, ggcef.ExtensionHandler{OpenTab: openTab, ActivateTab: show})
err = x.SetTabs(ctx, ggcef.Tabs{Views: tabs, Active: tab}) // whenever they change
buttons, err := x.Actions(ctx, tab)                        // icons, badges and titles
popup, err := x.Click(ctx, buttons[0].Extension, tab)      // a page to show, or empty
```

`webview` has their items in the page's menu and runs their shortcuts. Side panels and
notifications are shown by the `ExtensionHandler`. Extensions that set a proxy, as those
of a VPN do, work in profiles that have none of their own.

A page that crashes takes nothing else along, and `Reload` brings it back. If the
helper itself ends, `Process.Done` is closed and so are all views: `Start` another in the
same `DataDir`.

`go run ./examples/browser https://example.com` is a small browser made of it.

Without ggui, a view gives its frames and takes its input by itself:

```go
v, err := p.Default.NewView(ctx, ggcef.ViewOptions{
	URL: "https://example.com", Width: 1280, Height: 800, Scale: 2,
	Handler: ggcef.Handler{Frame: func(f *ggcef.Frame) { frames <- f }},
})
err = v.Eval(ctx, `document.title`, &title)
```

A frame is in memory shared with the helper; `RGBA` and `ReadPixels` copy it. On
macOS it is an IOSurface, which ggfx draws without a copy:

```go
img, err := ggfx.NewExternalIOSurfaceImage(ggfx.IOSurfaceDesc{Surface: f.IOSurface(), Opaque: true}, f.Release)
```

With `ViewOptions.Textures` it stays on the GPU on Windows and Linux too, as a
`D3DTexture` or a `DMABuf`, and then can not be read. `webview` asks for that by
itself where ggfx can draw them; see [the platforms](docs/platforms.md#frames-on-the-gpu).

`GGCEF_BENCH=1 go test -run TestFrameRate -v` measures what frames cost.

### Not there yet

- A page that asks for the screen gets all of it: there is no choice of a window.
- A folder given to a page has its structure for scripts, but not in a form that
  the page has Chromium submit.
- Moving the focus out of a page with Tab.
- Key codes are those of a US layout, and a page gets no `keydown` for a key an
  input method took.
- While a window is resized, the page is centered until its next frame.

See [the protocol](docs/protocol.md) and [what works of extensions](docs/extensions.md).
