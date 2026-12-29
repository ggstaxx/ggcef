# ggcef

Chromium for [ggui](https://github.com/ironpark/ggui), in a helper process.

- `helper/` is the process, in Zig over the C API of [CEF](https://github.com/chromiumembedded/cef). It draws pages off-screen.
- The Go package drives it over a socket. It is pure Go and needs no cgo.

An early prototype: macOS on arm64 only, and the API will change.

## Build

Needs Zig 0.17.1 and the Xcode command line tools.

    scripts/fetch-cef.sh        # about 100 MB, checked against third_party/cef.lock
    zig build                   # zig-out/ggcef.app, signed ad hoc
    zig build test && go test ./...

`go test` runs the real helper when it is built. To also open the popups of
published extensions, unpack them side by side and set `GGCEF_TEST_EXTENSIONS`
to their parent directory.

## Use

```go
p, err := ggcef.Start(ctx, ggcef.Options{App: "zig-out/ggcef.app", DataDir: dir})
v, err := p.NewView(ctx, ggcef.ViewOptions{
	URL: "https://example.com", Width: 1280, Height: 800, Scale: 2,
	Handler: ggcef.Handler{Frame: func(f *ggcef.Frame) { frames <- f }},
})
err = v.Eval(ctx, `document.title`, &title)
```

A frame is an IOSurface shared with the helper. ggfx draws it without a copy:

```go
img, err := ggfx.NewExternalIOSurfaceImage(ggfx.IOSurfaceDesc{Surface: f.Surface(), Opaque: true}, f.Release)
```

`GGCEF_BENCH=1 go test -run TestFrameRate -v` measures what frames cost.

See [the protocol](docs/protocol.md) and [what works of extensions](docs/extensions.md).
